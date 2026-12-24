# Phase 4D engineering handoff

## Delivery status

Remediation is being prepared on the existing `feat/full-stack-demo` branch in `/home/zero/Documents/Projects/pocket-buddy-demo`, based on `36e6a18a0c674281ade759002b0c261370d60cd8`. PR #9 remains open and draft. Record the final remediation commit and fresh GitHub CI result after pushing; no merge or production deployment is authorized.

## Implemented

- **F-4D-01 — reset/session race: confirmed and fixed.** Mutations lock the account and revalidate session identity after acquiring that lock. Reset checks the current session inside its transaction, requires exactly one session update, and rolls back if the session was revoked or expired. Concurrent-reset/stale-mutation coverage verifies stale writes cannot affect reseeded data.
- **F-4D-02 — legacy retirement: confirmed and fixed.** Production requires explicit `required` or owner-attested `not_present` mode. Required retirement checks the exact UUID and separately verified identity marker; it never selects by email. Wrong identity fails without mutation. A durable tombstone makes repeat startup safe after purge and restore.
- **F-4D-03 — activity before authorization: confirmed and fixed.** Passive reads, invalid routes, failed CSRF/origin checks, forbidden operations, and non-success responses do not persist activity. Only successful authorized mutations qualify; activity writes are coalesced.
- **F-4D-04 — database outage treated as sign-out: confirmed and fixed.** Missing/invalid sessions and expired/revoked demos remain 401; database failures return sanitized 503 responses. Frontend session restoration keeps a retry state. Revoked registered sessions clear to sign-in.
- **F-4D-05 — lifecycle settings hardcoded: confirmed and fixed.** Four duration settings validate at startup. Defaults remain 30m inactivity, 24h hard lifetime, 1m coalescing, and 60m cleanup; invalid values and values above approved ceilings fail startup.
- **F-4D-06 — reset limit window: confirmed and fixed.** Three resets are allowed in any rolling 60-minute interval, enforced with database events and locks.
- **F-4D-07 — cookie attributes: confirmed and fixed.** Provision, refresh, reset, clear, expiry, and logout use one secure-cookie policy with Strict SameSite, HttpOnly session cookie, shared path/domain, and bounded expiry.
- The expiry browser test exposed a frontend race where a generic sign-in redirect could overwrite its expiry notice. Explicit notice state now preserves it. Registered account recovery coverage now verifies reset revokes a live session.

## Validation performed

- `TEST_DATABASE_URL=postgres://pocket_buddy:local_dev_only@127.0.0.1:5432/pocket_buddy_test?sslmode=disable TEST_MAILPIT=true go test -count=1 ./...` — passed on disposable local PostgreSQL 17; `go vet ./...` — passed.
- `npm test` — passed (4 files); `npm run lint` — passed with no warnings; `npx tsc --noEmit --tsBuildInfoFile /tmp/pocket-buddy-web-tsconfig.tsbuildinfo` — passed.
- `npm run build` and `npm run cf:build` — passed.
- `npm audit --audit-level=high` — zero vulnerabilities; `go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...` — no known vulnerabilities.
- `bash -n scripts/*.sh`, actionlint, and Python workflow/smoke tests — passed (32 tests).
- `scripts/test-api-image.sh` — passed against disposable local PostgreSQL.
- `scripts/test-auth-browser.sh` — passed registration, verification, password reset, token reuse, session revocation, re-login, and logout through Chrome/Mailpit.
- `node scripts/test-demo-browser.mjs` — passed CTA, isolated provisioning, account isolation, mutation/reload, reset, cumulative quota, receipt denial, backend expiry, expiry notice, outage retry, disabled demo, and legacy-storage checks.
- `scripts/test-postgres-backup-restore.sh` — passed encrypted local backup/restore with registered, active, expired, revoked, and retired synthetic accounts, sessions, quota counters, reset events, and retirement tombstone. Disabled startup revoked/reconciled restored demos while preserving registered data; re-enable did not revive the prior session.
- `git diff --check` — passed. No production smoke test was run.

The earlier PR CI run #24 failed only at `TestDemoProvisioningCapacityAndResetIntegration`: PostgreSQL returned `TIMESTAMPTZ` at microsecond precision while the test compared an exact Go nanosecond value. The expectation now truncates to database precision. A fresh GitHub CI run is required after push.

## Known limitations and release gates

- Demo access defaults off. Production activation requires owner review and is not included in this change.
- Production startup requires the exact legacy shared demo account UUID privately verified by the owner. Do not guess or match by email. Startup fails closed if the value is absent or invalid.
- The observed-peer creation limiter is process-local and supplementary. Trusted forwarded headers remain disabled; this is not a per-person identity control. Database active, retained, daily, and per-account caps are the durable resource boundaries.
- Render sleep delays physical cleanup; logical expiry rejects access independently.
- Provider log retention and actual free-tier allowances remain unverified.
- Local synthetic recovery was rehearsed; every restored production database still requires the documented owner-controlled pre-exposure recovery checklist.
- Provider log retention, actual free-tier allowances, and production capacity remain unverified.

## Owner actions before production exposure

1. Review PR #9 and its fresh GitHub CI run after the branch push.
2. Keep the PR draft until owner code review and fresh GitHub CI complete.
3. Privately verify the legacy shared-account UUID and identity marker, or attest that the account is not present; choose the production retirement mode.
4. Deploy API/migration first with demo disabled, validate registered-user behavior, then deploy the frontend.
5. Review the recovery checklist and provider log-retention/free-tier allowance prerequisites; run production smoke checks with registration and demo disabled.
6. Only after approval, enable demo access through the backend environment. No production deployment or activation was performed by this work.

## Safety

The production checkout and its owner changes were not modified. No production credentials, databases, financial records, infrastructure settings, or live endpoints were accessed. No deployment, registration activation, demo activation, or PR merge occurred. No paid service was introduced.
