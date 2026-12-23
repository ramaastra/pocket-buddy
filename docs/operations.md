# Pocket Buddy operations and recovery

This runbook is for the existing Cloudflare Worker, Render API, Neon PostgreSQL, Brevo, and GitHub Actions setup. It adds no service or paid infrastructure. It does not promise uptime or an exact recovery time on free tiers.

## Release flow

Production changes must be merged by pull request into `feat/production-deployment-readiness`. The `Quality gates` and `Secret scan` checks remain required. CI runs for every pull request and for pushes to `master` or the protected production branch; feature branch pushes rely on their open PR check, avoiding a duplicate push run. No path filters are used, so required checks do not disappear when a change touches an unlisted file.

Render remains the only API deploy trigger. The checked-in Blueprint declares `autoDeployTrigger: off`, while the owner has configured the existing service's dashboard Auto-Deploy mode as **After CI Checks Pass**. Blueprint **Auto Sync** is disabled. Keep it disabled: syncing the Blueprint would apply the checked-in `off` value and could change the dashboard behavior or redeploy the service. No Render setting was inspected or changed in this assignment. Do not add a Render deploy hook or GitHub Render API credential.

The GitHub frontend deployment workflow triggers on a push to the protected production branch, or `workflow_dispatch` when GitHub makes that event available. The owner has enabled the repository Actions variable `ENABLE_PRODUCTION_DEPLOYMENT=true`. It waits for the direct Render API to become database-ready and report the exact release SHA, checks registration is disabled, builds the frontend, then repeats the backend readiness/revision check immediately before Cloudflare deployment. After deployment, a read-only smoke check verifies HTML, routes, direct and same-origin API behavior, headers, registration rejection, and API revision. Merging an approved production PR now intentionally starts the release sequence; do not merge a documentation-only PR as a no-op.

An old push run is skipped if a newer production commit is already at the branch tip. A single concurrency group serializes frontend deployments. No PR or feature branch can deploy. The owner-confirmed configuration means a merge to the production branch is now an intentional release authorization.

### Required GitHub settings and secrets

- Repository Actions **variable**: `ENABLE_PRODUCTION_DEPLOYMENT=true` (currently owner-confirmed; setting it to `false` or removing it disables the Cloudflare deployment job).
- Repository Actions **secrets**: `CLOUDFLARE_API_TOKEN` and `CLOUDFLARE_ACCOUNT_ID`.
- Cloudflare supports account-owned API tokens scoped to individual existing Workers. Grant **Editor** only for the existing `pocketbuddy` Worker; Wrangler's documented minimum for deploying an existing Worker is that per-Worker Editor role. This workflow does not modify routes or custom domains, so it should not need zone-level Workers Routes Write. Creating a new Worker requires broader product-level Admin and is intentionally outside this workflow. Do not use a global API key or broad account-wide permissions. `CLOUDFLARE_ACCOUNT_ID` is an identifier, not an authentication credential, but is stored as a secret to keep deployment configuration together.
- The workflow has only `contents: read`; checkout credentials are not persisted. Actions are pinned to commit SHAs. It runs first-party commands from the npm lockfile rather than a separate deploy action.
- No Render secret is used. No Render deploy hook is used. Do not add one.

### Owner activation sequence

1. The owner has confirmed the first-release configuration: Render Auto-Deploy **After CI Checks Pass**, Blueprint **Auto Sync disabled**, GitHub secrets `CLOUDFLARE_API_TOKEN` and `CLOUDFLARE_ACCOUNT_ID` present, `ENABLE_PRODUCTION_DEPLOYMENT=true`, and Render `PUBLIC_REGISTRATION_ENABLED=false`. Keep these settings unchanged through the first release. Because `render.yaml` says `autoDeployTrigger: off`, do not manually sync the Blueprint while relying on the dashboard's `checksPass` setting; a later intentional Blueprint sync would set it back to `off`.
2. Merge this reviewed activation PR only when ready to authorize the first automated release. The merge push must pass required CI. Render then deploys the merged revision after its checks pass. The frontend workflow runs from that same merge SHA and waits for the direct API to become ready and report the exact SHA before building; it checks that revision again immediately before Cloudflare deploy and performs read-only smoke checks afterward. This PR changes an operations document beneath `services/api`, the Render service `rootDir`, so it matches Render's default root-directory build filter. `render.yaml` has no explicit `buildFilter`; the Render dashboard's custom filters were not accessible for inspection. If custom filters are configured there, verify they include `services/api/RELEASE_OPERATIONS.md` (or otherwise include the API root) before merge. Do not broaden Cloudflare token scope or manually start a deployment.
3. Do not rely on the **Run workflow** button for first release or recovery yet. GitHub requires the workflow file to exist on the repository's default branch (`master`) before `workflow_dispatch` is available in the Actions UI. The workflow currently exists only on the production branch, so UI dispatch remains unavailable until a separately reviewed change adds this workflow to `master`.
4. For a failed push-triggered release after activation, use GitHub Actions **Re-run failed jobs** on that specific run. The workflow reuses the same commit, rechecks that it is still the production-branch tip, rechecks Render's exact revision, and deploys only if the API matches. The workflow file is not on default `master`, so GitHub's manual **Run workflow** UI is not available yet. If a failed run cannot be safely rerun, prepare a new approved production PR after investigation; do not manually deploy from Render or Cloudflare as an unreviewed substitute.
5. If a new Worker was deployed but post-deploy verification detects a mismatch, use Cloudflare Workers → `pocketbuddy` → **Deployments** to restore the last known-good Worker version, then investigate the backend revision. Do not use a workflow-dispatch SHA override until it is available on default `master` and independently reviewed.

If `Quality gates` or `Secret scan` fails, Render's checks-pass mode must not deploy that commit. If Render is healthy on a different SHA, the workflow refuses to build/deploy the frontend. The owner should inspect Render's deployment events/logs rather than changing the expected SHA to bypass the check.

## Production smoke test

The smoke script is read-only except for one direct and one same-origin registration POST after both auth-config GET requests prove registration is disabled. Those requests contain only generated `example.test` synthetic values and must return 403 before account creation or email dispatch. The smoke script never logs request bodies, response bodies, cookies, tokens, or credentials. It never writes financial records.

CI exercises it against local mock HTTP servers, not production. The release workflow runs the backend-only stage before frontend build/deploy and the full stage after deploy. To run it manually, use only after an owner-approved production release:

```sh
python3 scripts/production-smoke.py \
  --stage full \
  --web-origin https://pocketbuddy.ramaastra.workers.dev \
  --api-origin https://pocket-buddy-api.onrender.com \
  --expected-revision <full-approved-commit-sha>
```

The initial backend readiness/revision loop is bounded to 30 attempts at five seconds. Immediately before Worker deployment, a second check uses at most six attempts at two seconds; only safe readiness/version GET requests are retried. Registration POST probes are attempted once at each phase and fail closed if registration is enabled.

The final pre-deploy recheck narrows, but cannot eliminate, the cross-provider race: Render can deploy another commit after that check and while Cloudflare is uploading/activating the Worker. The post-deploy smoke test catches a mismatched API revision, but the Worker may already be serving traffic when it detects one. Keep backend changes backward-compatible with the currently serving frontend and use expand/migrate/contract migrations. If the check fails, restore the last known-good Worker deployment or deploy a compatible frontend, then investigate; there is no atomic lock across Render and Cloudflare.

## Database backup and restore

Neon Free currently documents a six-hour instant-restore history (up to 1 GB of changes), one manual snapshot, one day of monitoring history, and no scheduled backup snapshots. These are provider features and limits, not a Pocket Buddy backup guarantee. Confirm current plan terms in the Neon console before relying on them. No automated production backup is configured by this PR.

The scripts provide an owner-operated logical backup path using PostgreSQL 17-compatible `pg_dump`/`pg_restore` and GPG:

- `scripts/backup-postgres.sh` streams a custom-format logical dump directly into GPG encryption. Plaintext is not written to disk. It rejects a destination inside the Git worktree, refuses overwrite, and sets file mode 0600. `DATABASE_URL`, `BACKUP_GPG_RECIPIENT`, and an absolute `BACKUP_FILE` ending `.pgdump.gpg` must be provided in the process environment. Use a direct Neon URL for production dumps, not a pooler URL.
- Keep GPG private keys separate from backup files. Store encrypted copies only on an owner-approved encrypted/offline storage target, with separate access control and tested key recovery. Do not attach dumps to issues, PRs, ordinary CI artifacts, or unencrypted cloud storage. CI uses only synthetic local records and ephemeral keys.
- `scripts/restore-postgres-disposable.sh` requires a destination database named `pocket_buddy_restore_*`, refuses anything except a loopback host and a non-empty database, verifies the encrypted archive, restores in one PostgreSQL transaction, and requires a clean `schema_migrations` state. Do not weaken these checks to restore production.

### Local exercise

Run in a disposable worktree with Docker access. The script uses the existing local PostgreSQL 17 service, builds the local API image to apply the real embedded migrations, inserts synthetic records, encrypts the dump with a throwaway GPG key, rejects a fake public Neon target, restores to an empty disposable local database, and verifies migration state and user/category/transaction relationships. Cleanup removes only the generated databases, temporary image/container, keyring, and encrypted dump. It does not connect to production.

```sh
scripts/test-postgres-backup-restore.sh
```

### Owner-operated production procedure (not yet approved or executed)

1. First approve the destination and encryption key custodians. Suggested Rp0 starting retention is seven daily copies, with one additional copy before schema migrations; store them only on the approved encrypted/offline destination and delete expired copies and retired keys securely. This is a recommendation, not configured automation. Align it with the account deletion policy before taking the first production copy. Keep this workflow manual; do not put production `DATABASE_URL` in GitHub Actions.
2. In a private shell, read the direct Neon connection string without putting it in shell history, then export the variables without printing them. Use the GPG public-key fingerprint already approved for the backup recipient and an absolute encrypted/offline destination path outside the repo.
3. Run `scripts/backup-postgres.sh` with PostgreSQL 17 client tools. The URI is parsed into libpq environment fields and removed from child process arguments. Keep the backup immutable until GPG decryption plus `pg_restore --list` validation succeeds. CI's local exercise validates the script mechanics only; it does not validate production access, provider grants, or storage.
4. On recovery, create a separate empty Neon project/database or local isolated PostgreSQL target, never the live database. Do not overwrite the current production branch. Restore with the disposable tool only to a local target; use Neon Console restore/PITR or an owner-reviewed migration plan for a managed destination.
5. Inspect migration version, constraints, representative counts, account deletion status, and recent known user changes before any production recovery. Stop if these do not reconcile.

**RPO/RTO:** with a successful owner-run daily dump, a 24-hour RPO and 4-hour RTO may be operational targets, not provider guarantees. Without that owner-run schedule, the only documented Neon Free point-in-time window is currently six hours; successful recovery is not guaranteed. Local exercise duration is not a production RTO. There is no offsite automated backup, on-call response, or SLA in the current Rp0 setup.

**Deletion recovery constraint:** an old backup can contain accounts or records deleted after that backup. Pocket Buddy has no independent deletion ledger that survives loss of the database. Before promoting any restored data, the owner must identify and reapply all account deletion and permanent-purge requests received since the backup. If those requests cannot be reconstructed, do not restore that copy into a user-accessible service. Encrypted backup copies extend data retention until the corresponding files and key copies age out or are securely destroyed; the owner must include this in the published deletion policy.

## Monitoring and signals

- **Cloudflare:** inspect Workers → `pocketbuddy` → Analytics/Logs after releases and when the frontend smoke check fails. Use the Cloudflare dashboard's request/error views; do not enable a paid logging product or send financial request bodies to logs.
- **Render:** inspect service Events/Deploys and runtime logs for startup/migration errors, failed health checks, and cold-start symptoms. The API now emits JSON structured error records with a generated `X-Request-ID`; it does not log request bodies, raw URLs, tokens, financial values, or client-supplied IDs. Share the response ID with the owner when diagnosing an error.
- **Neon:** review Console compute, storage, connection, egress and history usage after an incident or periodic owner review. Do not use an uptime ping to keep compute awake.
- **Brevo:** review transactional delivery/bounce/quota dashboards; production lifecycle delivery remains a separate owner-controlled test. Do not enable provider retries for token emails without an idempotency/delivery design.
- **GitHub:** enable the repository owner's normal notifications for failed Actions runs and review the Actions page after each release. The workflow summary records only revision and pass/failure state.

No external uptime polling is configured. A health check can wake Neon and does not keep the free Render instance awake.

## Background processing and limits

Recurring occurrences are materialized only when an authenticated user's recurring sync endpoint is called. The database transaction locks due schedule rows and a unique `(recurring_transaction_id, scheduled_date)` constraint prevents duplicates. Catch-up is limited to 250 occurrences per user sync; subsequent visits continue from the saved next date. A rolled-back request leaves both schedule and occurrence writes rolled back. Cleanup runs at startup and hourly while Render is awake, one bounded batch per run (500 expired transactions and 25 expired accounts); SQL row locks with `SKIP LOCKED` allow safe concurrent instances. A restart or free-instance sleep delays the next cleanup. These jobs have no deadline guarantee while asleep.

Rate limits remain in-memory, reset on restarts, and use the direct Render-observed peer IP because no forwarding header is trusted. Render may aggregate visitors through shared proxies. Do not fix this by accepting `CF-Connecting-IP` or `X-Forwarded-For` unauthenticated. A separate safe design would require a dedicated Cloudflare Worker proxy boundary that strips user-supplied assertions, signs timestamped client-IP metadata with a rotated shared secret, and has Render verify signature, freshness, and request binding. It also needs a direct-origin fail-closed policy and replay tests. That boundary is not implemented here because the current OpenNext rewrite path does not expose a validated signing seam and untested trust would weaken controls. Redis or frequent database writes are not justified on the free tier.

## Incident and rollback procedure

1. **Failed Render deploy/readiness/revision mismatch:** frontend deployment is blocked. Leave the current Worker serving. Inspect Render Events and safe startup logs. If needed, deploy the last known-good backend commit from Render's Deploys page only after checking its migration compatibility. Do not proceed with frontend deployment until `/api/version` matches the intended commit.
2. **Failed Cloudflare build/upload:** the backend may already be newer. Check the current Worker deployment/version and run the smoke script. Do not roll back the database. If the push-triggered workflow actually failed, use **Re-run failed jobs** on that same run; it revalidates branch-tip and API revision before deployment. Workflow dispatch is not available yet on this repository because the file is not on default `master`.
3. **Frontend deployment succeeded but smoke failed:** inspect Worker status and `/api/version` proxy path. Use Cloudflare's Deployments page to roll back to the last known-good Worker version. For another source deployment, wait for an approved protected-branch push; keep API changes backward compatible with the previous frontend.
4. **Database unavailable/quota exhausted:** check Render and Neon dashboards, connection/compute/storage usage, and service events. Do not add health-poll traffic or repeatedly restart the service. Wait for provider recovery or restore only after the backup/deletion checks above.
5. **Database recovery:** stop application rollout, keep the original branch/database untouched, restore to an isolated target, verify schema and sample relationships, reconcile deletions and post-backup user changes, then prepare a reviewed cutover. Never run a down migration or overwrite production as an automatic rollback.
6. **Brevo outage/quota:** keep public registration disabled. Existing sign-in and financial use should remain available. Avoid retrying a potentially accepted email request; users can request again after cooldown. Review quota/delivery status and do not paste message/token contents into logs.
7. **Credential compromise:** revoke the affected Cloudflare token, Brevo key, or Neon credential in its provider dashboard; create a least-scope replacement; update only GitHub Secrets/Render environment as applicable; restart/redeploy the affected service and verify. Rotate the Cloudflare API token and run an approved redeployment. Do not reuse exposed credentials.
8. **Registration unexpectedly enabled:** set Render `PUBLIC_REGISTRATION_ENABLED=false` and deploy/restart the API. Verify `/api/auth/config` is false and the API rejects registration. Do not remove accounts created during the exposure without the owner's privacy/incident decision.
9. **Suspected data exposure:** pause releases and registration, preserve provider event/log evidence without exporting financial payloads, restrict access, rotate credentials, determine affected routes/accounts from request IDs and provider telemetry, and follow applicable privacy notification obligations. Do not restore an old backup over evidence or silently delete records.

## Database migration sequencing

Use expand/migrate/contract: first add backward-compatible columns/tables/defaults, deploy code that can read both representations, backfill in bounded resumable batches, switch writes/reads, and remove old structures only in a later release after all running app versions are compatible. Render's API migration runs at startup. Keep down migrations for local development only; production rollback means application rollback only when the current schema remains compatible. A failed or dirty migration requires investigation and a verified restore plan, never an unconditional down migration.
