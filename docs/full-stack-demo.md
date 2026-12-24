# Full-stack temporary demo

This document describes the implementation on `feat/full-stack-demo`. The feature is disabled by default. Enabling it publicly requires the release prerequisites below; a merge alone must not activate it.

## Approved decisions

| Decision | Implementation |
|---|---|
| ADR-4D-001 lifetime | Validated configurable sliding inactivity deadline (default 30 minutes, never over 30 minutes) and hard lifetime (default 24 hours, never over 24 hours); backend checks both on each authenticated request. |
| ADR-4D-002 receipt scanning | Extraction is rejected by demo lifecycle middleware before any provider call; frontend scan entry is hidden. |
| ADR-4D-003 reset | Account and current-session row locks in one transaction; canonical reseed preserves identity, hard expiry, current session, and revokes other sessions. A database event table enforces a true rolling 60-minute cap. |
| ADR-4D-004 expiry UX | `demo_expired` returns 401; frontend clears session state and routes to sign-in with an expiry notice. No implicit re-provisioning or local fallback. |
| ADR-4D-005 resource caps | PostgreSQL advisory admission lock and durable daily counter; retained/active account limits; per-account trigger counters. |
| ADR-4D-006 emergency disable | `DEMO_ENABLED=false` blocks access and provisioning; startup durably revokes demo accounts and deletes sessions. Restart is required for environment changes. |
| ADR-4D-007 legacy retirement | Shared credential/local demo removed. Production requires an explicit `required` or owner-attested `not_present` mode. `required` verifies the exact UUID together with a separately confirmed email marker; it never selects an account by email or immediately deletes financial rows. |
| ADR-4D-008 quotas | Configurable limits and UTC daily window; account quotas count cumulative user creates and are not refunded by delete/reset/restore. Per-IP request limiter is process-local and supplementary. |
| ADR-4D-009 activity persistence | Explicit activity signals from trusted pointer, keyboard, touch, or wheel input extend idle expiry at most once per configured interval (default one minute, never more than one minute). Ordinary reads, `/auth/me`, logout, recurring sync, failed/forbidden requests, invalid routes, and background polling do not extend it. Hard expiry never changes. |
| ADR-4D-010 logging | Reuses `slog` and `X-Request-ID`; event metadata excludes IPs, financial fields, secrets, bodies, and raw URLs. Provider retention remains unverified. |
| ADR-4D-011 recovery | Pre-exposure restore checklist requires demo disabled, session revocation, expiry reconciliation, registered-data verification, and owner approval. A synthetic local backup/restore rehearsal covers lifecycle, session, quota, and retirement state; restored production databases still require the owner-controlled checklist. |

## Architecture and lifecycle

```mermaid
sequenceDiagram
  participant Browser
  participant API
  participant PostgreSQL
  Browser->>API: GET /api/auth/config
  API-->>Browser: registration and demo flags
  Browser->>API: POST /api/auth/demo
  API->>PostgreSQL: admission lock, quotas, account, seed, session
  PostgreSQL-->>API: committed isolated account
  API-->>Browser: secure session and CSRF cookie
  Browser->>API: account-scoped requests
  API->>PostgreSQL: ownership and lifecycle checks
```

Temporary users have `account_type=demo`, a hard expiry, idle expiry, and a durable revocation timestamp. The hard expiry is 24 hours from provisioning and is never extended. The frontend sends `POST /api/auth/demo/activity` only after trusted pointer, keyboard, touch, or wheel input, with client-side coalescing at the configured interval. It does not use a timer, route-load event, focus event, passive API response, or recurring synchronization as activity. The endpoint requires a valid demo session, Origin, and CSRF token. Only a durable activity update refreshes browser cookies; failed or forbidden requests do not. The backend coalesces writes to at most once per minute and caps idle expiry at the fixed hard expiry. A browser cookie expires at the persisted idle deadline. Every authenticated request checks enabled status and both deadlines in PostgreSQL, so cleanup timing does not authorize access.

```mermaid
stateDiagram-v2
  [*] --> Active: atomic provisioning
  Active --> Active: qualifying activity / reset (hard expiry unchanged)
  Active --> Expired: idle deadline or hard deadline
  Active --> Revoked: emergency disable or other-session reset
  Expired --> Deleted: bounded cleanup when API is awake
  Revoked --> Deleted: bounded cleanup when API is awake
```

Provisioning takes one PostgreSQL transaction-scoped advisory lock for global admission, then checks retained, active, and UTC daily counts. Account, seed records, usage row, daily counter, and session are committed together. A failed transaction leaves none of them. Demo IDs and all resource ownership come from authenticated server context.

Reset locks the account and authenticated session rows, confirms the session is still present and unexpired, applies a three-resets-per-rolling-60-minute event limit, removes the account’s sample resources, reseeds through the canonical seed function, preserves hard expiry and the current session, and deletes other sessions in one transaction. A current-session update must affect exactly one row or the reset rolls back. Mutations acquire the account lock and revalidate their session after acquiring that lock, so a request that was authenticated before another reset cannot mutate the newly seeded dataset afterward. Resource writes also lock the owning account and durable quota triggers count cumulative creates; deletion and reset do not refund write budget. Seed inserts use a transaction-local bypass and remain distinct from visitor-created usage.

## API

| Method and route | Access | Behavior |
|---|---|---|
| `GET /api/auth/config` | Public | Returns `publicRegistrationEnabled`, `demoEnabled`, and the public `demoActivityIntervalMilliseconds` coalescing value; no credentials. |
| `POST /api/auth/demo/activity` | Demo session, Origin and CSRF required | Explicit trusted-user activity signal. `204` accepted/coalesced, `401 demo_expired`, `403` prohibited or failed origin/CSRF, `503 demo_unavailable` on persistence failure. Only a persisted renewal refreshes cookies. |
| `POST /api/auth/demo` | Public, exact configured Origin | Creates an isolated account and session. `201`; `503 demo_disabled` / `demo_capacity`; `429 demo_rate_limited` with `Retry-After`; `500 demo_unavailable` on unexpected failure. Safe retry creates a new account rather than taking over a prior one. |
| `POST /api/auth/demo/reset` | Demo session, Origin and CSRF required | Atomically reseeds, keeps current session and original expiry; `200`, `401 demo_expired`, `403 demo_forbidden`, or `429 demo_limit_reached`. |
| `GET /api/auth/me` | Existing session | Returns identity with `accountType`; demo identity includes `expiresAt`. |

Demo sessions use the existing secure, HttpOnly, SameSite cookie and CSRF architecture. Receipt extraction and account deletion return `403` for demos. Verification, password recovery and credential routes are not usable to turn a demo into a registered account. Registration availability remains independent.

## Schema and quotas

Migration `000011_temporary_demo_accounts` adds lifecycle fields and checks to users, last activity to sessions, `demo_daily_provisions`, `demo_usage`, `demo_reset_events`, singleton `demo_limits`, and a minimal legacy-retirement tombstone so API startup remains idempotent after the normal 30-day account purge. The demo expiry index supports cleanup. Triggers enforce cumulative create quotas and serialize demo resource mutation against reset. The down migration removes only these demo structures; production rollback must use the operational rollback procedure rather than applying it blindly.

Resource limits are configurable using positive integer environment variables. Lifecycle settings use Go duration values: `DEMO_INACTIVITY_TIMEOUT=30m`, `DEMO_MAX_LIFETIME=24h`, `DEMO_ACTIVITY_PERSIST_INTERVAL=1m`, and `DEMO_CLEANUP_INTERVAL=60m`. They may be lowered for stricter operation; values above the approved maximums, invalid values, zero, and inactivity longer than hard lifetime fail startup. Resource defaults are active accounts 25, daily provisioning 100 per UTC calendar day, retained accounts 150 (including logically expired accounts awaiting deletion), new transactions 100, user-created categories 30, budgets 20, recurring schedules 20, occurrences 100, resets 3 in any rolling 60-minute interval, and 5 creation requests per observed peer IP in a process-local rolling hour. Seed data is excluded from visitor cumulative write counters. Deletes, soft deletes, reset, and restoration do not refund cumulative create budgets. The daily counter is stored durably until the next day; cleanup removes older counter rows. Global active/retained/daily admissions are serialized in PostgreSQL and survive process restarts.

The IP limiter is supplementary and process-local. Trusted forwarded headers remain disabled; behind a proxy, Gin may observe a proxy peer rather than an end-user address. We do not introduce proxy trust or store raw IPs. Global caps remain the hard resource boundary. Receipt scans are capped at zero for demo accounts and no external provider is called.

## Events and privacy

Demo events use Go `log/slog` and the Phase 3 request correlation ID. Event metadata is limited to event/reason, request ID, and demo account ID where available. Never log IP, financial data, cookies, CSRF, tokens, bodies, receipt content, or raw URL. Request URL logging remains disabled because query parameters can contain financial search terms. Logs currently represent request-time/maintenance-time events only; this is not durable product analytics. Provider-side retention has not been verified and remains an owner release prerequisite.

## Cleanup, recovery, and operations

Startup runs a cleanup batch; an in-process timer runs hourly while the API is awake. Each cleanup removes at most 25 expired/revoked demo users with `FOR UPDATE SKIP LOCKED`, cascading only their account-owned records. Render Free sleep/restart delays physical erasure; hard and idle expiry still deny access. The retained-account cap limits accumulation while cleanup is delayed. No keep-alive or paid scheduler is used.

Emergency disablement: set `DEMO_ENABLED=false` in the API environment and restart the API. On startup, the service durably marks every temporary demo account revoked and deletes its sessions. New provisioning is rejected; protected demo requests are rejected even if an old session cookie remains. Re-enabling does not clear revocation. Do not re-enable until the owner has reviewed retained demo data and capacity.

Before any restored database is exposed, keep demo disabled and restart the API to revoke restored demo sessions, reconcile expired/revoked demo accounts, verify registered-account integrity and quota state, then obtain owner approval before enabling demos. A disposable synthetic PostgreSQL backup/restore rehearsal was exercised during implementation validation; production recovery still requires this owner-controlled checklist and approval.

## Legacy account and release gates

The old shared account is not classified or selected by email. Before deployment, the owner must use a trusted private administrative process to confirm both the exact legacy account UUID and its expected email marker. Set `LEGACY_SHARED_DEMO_RETIREMENT=required`, `LEGACY_SHARED_DEMO_USER_ID`, and `LEGACY_SHARED_DEMO_EXPECTED_EMAIL`. Startup verifies both markers on the exact registered account, then atomically converts it to `retired_demo`, stamps revocation, clears credential/verification state, marks it soft-deleted, and deletes sessions and auth tokens. Financial rows remain under the existing 30-day recovery/purge policy. A wrong UUID with a mismatched marker fails closed. If the owner confirms that no legacy account exists, explicitly set `LEGACY_SHARED_DEMO_RETIREMENT=not_present` with the ID and email values unset. Missing/invalid mode fails startup. A retirement tombstone makes repeat startup idempotent after account purge and survives backup/restore when the tombstone is in the backup. Never use email-only matching or broad deletion. Remove legacy `DEMO_ACCOUNT_EMAIL` / `DEMO_ACCOUNT_PASSWORD` and frontend-prefill settings.

Release order: review and merge additive API migration/backend first while `DEMO_ENABLED=false`; satisfy legacy retirement gate; deploy API and verify registered-user paths; deploy frontend; validate synthetic/controlled demo behavior; only then consider owner-controlled demo activation. Existing Phase 3 release gates remain authoritative. Rollback to a backend without demo enforcement requires demo disablement, durable revocation, and owner-controlled retirement/deletion of temporary accounts before older code is exposed. Additive schema compatibility alone is insufficient.

## Local testing and known limitations

Use the repository’s disposable PostgreSQL 17 development/test services and never production data. Set `DEMO_ENABLED=true` only in local development to show the CTA. `render.yaml` keeps it false. Database-backed tests should use the repository test URL guard for a local database named `pocket_buddy_test`.

Known limitations to review before release: the per-IP creation limiter is process-local; current API logging and account cleanup are not guaranteed while Render sleeps; free-tier capacity and provider log retention were not independently measured; demo settings are intentionally limited to existing safe account-scoped APIs; production restore rehearsal and owner retirement steps remain mandatory. No paid dependency is added.

## Release acceptance checklist

- Unauthenticated `/` ends at sign-in; demo CTA appears only when `GET /api/auth/config` says enabled; backend outage is shown as unavailable, not signed out.
- Successful provisioning creates one unique account, seven synthetic categories, ten recent transactions, three budgets, two recurring schedules, and one secure session in one transaction.
- Two accounts cannot read or mutate each other’s resource IDs; signed-in registered workflows continue to pass their existing regression suite.
- Idle expiry, hard expiry, and emergency revocation each deny protected API requests before physical cleanup. Re-enabling does not restore old sessions.
- Reset preserves user ID, hard expiry, and current session; other sessions stop working; rows match a fresh canonical seed; concurrent reset/mutations leave either the prior or reset state, never a partial mix.
- At each configured quota boundary, the next write/provision is rejected without a partial record, and concurrent requests cannot exceed the cap.
- Demo requests never call receipt extraction or email delivery; password recovery, account deletion, and registration conversion remain unavailable.
- Logs contain event, safe reason, route template/status where applicable, request ID, and demo ID only; synthetic sentinel secrets, IPs, amounts, descriptions, notes, and bodies are absent.
- Cleanup deletes only expired/revoked demo accounts in bounded batches; registered and `retired_demo` rows remain untouched. Repeat cleanup succeeds after interruption.
- Before restore exposure: keep disabled, restart to revoke restored demo sessions, inspect and reconcile expired demo accounts and relevant deletion state, verify registered-account integrity, exercise recovery with synthetic data, and obtain owner approval.

The local Go suite validates migration, provisioning, quota enforcement, concurrent admission, reset, cleanup exclusion, and exact legacy retirement. Chrome tests cover demo expiry/reset/two-account isolation, session database-outage retry, backend configuration outage retry, and the registered authentication lifecycle. Local synthetic backup/restore is exercised; provider log-retention verification and production smoke remain owner or environment checks.
