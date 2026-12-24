# Pocket Buddy operations and recovery

This runbook is for the existing Cloudflare Worker, Render API, Neon PostgreSQL, Brevo, and GitHub Actions setup. It adds no service or paid infrastructure. It does not promise uptime or an exact recovery time on free tiers.

See [Phase 4A release readiness](phase4-release-readiness.md) for the product-quality audit, known limitations, backup recommendation requiring owner approval, and the deferred Phase 4B default-branch migration plan.

## Release flow

Production changes are currently merged by pull request into `feat/production-deployment-readiness`. `Quality gates` and `Secret scan` remain required. CI runs on all pull requests and pushes to `master` or the protected production branch; no path filters can leave required checks pending. During branch consolidation, the deployment workflow listens on both candidate branches but only deploys the branch named by repository variable `PRODUCTION_RELEASE_BRANCH`. If that variable is unset, it defaults to the current production branch for backward compatibility. Never authorize both branches concurrently.

### Release ordering

The first deployment workflow failed on merge `b78e1f8`. Its push-triggered GitHub check waited for Render's API to report the same commit. Render **After CI Checks Pass** waits for all detected GitHub checks on that commit, including the frontend deployment job. This made Render wait for a check whose job was waiting for Render. The preflight timed out after 150 seconds with HTTP 404 from `/api/version` because the API had not deployed. Render documents that it waits for all detected checks, not only the two branch-protection requirements ([Render CI integration](https://render.com/docs/deploys#integrating-with-ci)).

The corrected workflow is push-triggered on the protected production branch. It first waits for `Quality gates` and `Secret scan` to finish successfully using GitHub's checks API. Render auto-deploy must be **Off**, so the release workflow can explicitly trigger the API only after those gates pass without Render waiting for the release job's check. The per-service Render deploy hook deploys an exact commit using its `ref` parameter; no Render API key is needed ([Render deploy hooks](https://render.com/docs/deploys#deploying-a-specific-commit)). This avoids a `workflow_run` dependency on a file existing in default `master`; GitHub requires that workflow file to be on the default branch for `workflow_run` triggers ([GitHub workflow events](https://docs.github.com/en/actions/reference/workflows-and-actions/events-that-trigger-workflows#workflow_run)).

Render Blueprint **Auto Sync** must remain disabled. `render.yaml` declares `autoDeployTrigger: off`, matching the new dashboard Auto-Deploy **Off** setting. The owner confirmed Render Root Directory `services/api` with empty Included Paths and Ignored Paths. The workflow derives the frontend release SHA separately from the latest history commit that changed `services/api`. If the live API already reports the expected API SHA, it does not trigger Render. Otherwise it sends one hook request for that exact API SHA. Thus frontend-only releases do not deploy the API when it is already current, and root-directory filtering cannot prevent a needed backend deployment because the hook names its commit explicitly.

After the hook is accepted, readiness waits up to 15 minutes, checking API revision before database health so old code does not wake Neon. It retries safe GET checks only. Registration rejection is probed once after the expected API becomes ready. The Worker is built from the frontend release SHA; immediately before Cloudflare upload, the workflow rechecks the production branch tip and exact API revision. The final smoke test verifies frontend identity, same-origin proxy, distinct expected API revision, headers, and disabled registration.

Old release runs are skipped when their SHA is no longer the protected branch tip. A single concurrency group serializes releases. Render and Cloudflare still have no cross-provider atomic lock; keep API changes compatible with both the previous and pending frontend. A deploy-hook request is sent once and is not automatically retried because a network timeout could occur after Render accepted it.

### Required GitHub settings and secrets

- Repository Actions **variable**: `ENABLE_PRODUCTION_DEPLOYMENT=true` (currently owner-confirmed; setting it to `false` or removing it disables the Cloudflare deployment job).
- Repository Actions **secrets**: `CLOUDFLARE_API_TOKEN` and `CLOUDFLARE_ACCOUNT_ID`.
- Repository Actions **secret**: `RENDER_DEPLOY_HOOK_URL`, a single-service deploy-hook URL for `pocket-buddy-api`. It can trigger that service only; do not place it in logs or source control.
- Repository Actions **variable**: `ENABLE_RENDER_DEPLOY_HOOK=true` only after the Render dashboard is set to Auto-Deploy **Off** and the hook secret is installed. When unset/false, the release job is inert even if the existing `ENABLE_PRODUCTION_DEPLOYMENT=true` remains set.
- Repository Actions **variable**: `PRODUCTION_RELEASE_BRANCH` selects exactly `feat/production-deployment-readiness` or `master`. While unset, only the existing production branch is authorized. Set it to `master` only during the documented cutover after master contains the complete protected production history and Render tracks master. Do not create separate deployment workflows for the two branches.
- Cloudflare supports account-owned API tokens scoped to individual existing Workers. Grant **Editor** only for the existing `pocketbuddy` Worker; Wrangler's documented minimum for deploying an existing Worker is that per-Worker Editor role. This workflow does not modify routes or custom domains, so it should not need zone-level Workers Routes Write. Creating a new Worker requires broader product-level Admin and is intentionally outside this workflow. Do not use a global API key or broad account-wide permissions. `CLOUDFLARE_ACCOUNT_ID` is an identifier, not an authentication credential, but is stored as a secret to keep deployment configuration together.
- The workflow has only `contents: read` and `checks: read`; checkout credentials are not persisted. Actions are pinned to commit SHAs. It runs first-party commands from the npm lockfile rather than a separate deploy action.
- `RENDER_DEPLOY_HOOK_URL` is the only new deployment credential. It is a service-specific URL, not a Render API key. The workflow never prints it and exposes it only to the single Render trigger step.

### Owner activation sequence

1. Before activating the fix, set Render service Auto-Deploy to **Off**. Keep Blueprint **Auto Sync disabled**. Generate a deploy hook for only `pocket-buddy-api` and save its URL as GitHub secret `RENDER_DEPLOY_HOOK_URL`. Do not expose the URL in logs or issues.
2. Keep `ENABLE_PRODUCTION_DEPLOYMENT=true` and `PUBLIC_REGISTRATION_ENABLED=false`. Set `ENABLE_RENDER_DEPLOY_HOOK=true` only after verifying the Render setting and secret. This additional gate prevents merging the code fix from starting a release before setup is complete. No owner configuration was changed as part of this task.
3. Merge a reviewed PR only when a release from the currently selected `PRODUCTION_RELEASE_BRANCH` is intended. The workflow waits for both required CI checks, skips obsolete revisions, checks the expected API revision, triggers at most one exact-commit Render hook if needed, waits up to 15 minutes, then builds and deploys the frontend. Feature-branch and PR pushes cannot deploy.
4. If the workflow times out or fails after the hook call, inspect Render Events before recovery. Do not immediately rerun because the hook may have been accepted while its response was lost. After confirming no matching deploy is queued/running, use **Re-run failed jobs** on that same protected-branch push run. It verifies current CI and branch tip again, and checks API revision before sending another hook. After this workflow is present on default `master`, manual recovery is also available through `workflow_dispatch`; select the currently authorized branch and confirm its exact tip before dispatching.
5. If the Worker upload succeeds but final smoke checks fail, use Cloudflare Workers → `pocketbuddy` → **Deployments** to restore the last known-good Worker version. Check migration compatibility before any API rollback. Never run a destructive database rollback automatically.

### Phase 4B branch cutover (owner-operated; not executed)

Current fetched topology at the preparation revision: `master` is `27d5290142d03a48b0010f2235b9a73a862d5ca6`; the production branch is `51984d4ec752cdc8245b8a9bb5506c0343917d14`. Their merge base is master, with zero master-only commits and 25 production-only commits. Re-fetch and recalculate immediately before any cutover; do not rely on these SHAs if either branch moved. The Git remote's symbolic default points to `master`; verify the repository default branch in GitHub Settings before relying on that observation.

**Preparation and approval checkpoints**

1. Freeze merges to both protected branches. Record current branch SHAs, current backend/frontend revisions, required-check names, and the last known-good release. Confirm no production release or Render deploy is in flight.
2. Before merging any branch-reconciliation PR, set `ENABLE_PRODUCTION_DEPLOYMENT=false` and `ENABLE_RENDER_DEPLOY_HOOK=false`. This preserves the live release while making all new workflow runs inert. Do not change `PRODUCTION_RELEASE_BRANCH` yet. Keep registration disabled and Gemini unset.
3. Re-fetch and require `git merge-base --is-ancestor origin/master origin/feat/production-deployment-readiness` plus `git rev-list --left-right --count origin/master...origin/feat/production-deployment-readiness` to show zero left-only commits. If master has unique commits, stop and reconcile them through reviewed PRs; do not reset or force-push either branch.
4. Open and review a PR from the protected production branch to `master`. Require `Quality gates` and `Secret scan`, up-to-date status, and owner review. Merge only after confirming the deployment gates remain false. **workflow_dispatch is available only after** the workflow definition is part of default `master`. Verify the merged `master` tip contains the exact prepared production tree and has successful required checks. This merge must not release while both deployment gates are false.

**Production-affecting cutover**

5. In Render, keep Auto-Deploy **Off** and Blueprint Auto Sync **disabled**. Change the service's tracked branch to `master`; confirm no deployment was started by the branch-setting change. `render.yaml` continues to say `autoDeployTrigger: off`. If Render starts a deployment, stop the cutover and inspect Events before proceeding.
6. In GitHub Actions Variables, set `PRODUCTION_RELEASE_BRANCH=master`. Leave both deployment gates false while verifying Render branch, existing `RENDER_DEPLOY_HOOK_URL`, Cloudflare token and account secrets, and the protected ruleset. Do not read or rotate secret values. Keep the same Cloudflare Worker `pocketbuddy`; no Cloudflare branch setting or permission change is needed.
7. Recheck there are no in-flight release runs. Confirm master is still at the reviewed SHA, required checks passed for that SHA, Render tracks master with Auto-Deploy Off, and the Worker still serves the last known-good release. Then set `ENABLE_RENDER_DEPLOY_HOOK=true` and `ENABLE_PRODUCTION_DEPLOYMENT=true`. Variable changes alone do not dispatch a workflow. In Actions, manually run **Deploy production frontend** with branch `master`. The workflow validates the selected ref, exact SHA, required checks, current master tip, expected API revision, and stale status before any Render/Cloudflare action. It deploys the API only when its revision differs, waits for database readiness, then builds/deploys the Worker and runs the full read-only smoke suite.
8. Verify the workflow run names the approved master SHA; `/api/version` returns its expected API-tree revision; the Worker reports the exact master frontend SHA; the same-origin API proxy is healthy; security/cache headers are present; registration remains disabled; and representative routes pass. Inspect Render and Cloudflare deployment histories. Keep merges frozen until all checks pass.
9. After the release is stable and no old-branch runs remain, update the ruleset to protect master as the sole production branch. Retire the old production branch only after confirming no owner needs it for recovery, its last release is recorded, and the single-branch gate is still `master`. Branch deletion is a separate owner-approved action; never force-push or delete it as part of migration.

**Rollback**

If any cutover step fails before the dispatch, leave both deployment gates false and keep the current Worker/API release serving. If the workflow fails, inspect its summary and Render Events before retrying; do not blindly repeat a possibly accepted deploy hook. If the frontend was updated but smoke checks fail, restore the last known-good Worker version after checking API compatibility. To return to the old branch, first disable both deployment gates, set Render's tracked branch back to `feat/production-deployment-readiness` while Auto-Deploy remains Off, set `PRODUCTION_RELEASE_BRANCH` to that branch, verify no in-flight runs, then re-enable the gates only when an owner-approved recovery release is ready. Use **workflow_dispatch** on the old branch if its workflow definition is present, or a reviewed push to that branch. Re-run the same exact-revision, readiness, and smoke checks. Never roll back the database schema automatically; API rollback is allowed only if it is compatible with the current schema.

If `Quality gates` or `Secret scan` fails, the workflow does not request a Render deploy or upload a Worker. Render Auto-Deploy is Off, so there is no independent deploy path that can bypass those gates. If the API reports a different API-root SHA, the workflow explicitly deploys only the expected commit and fails closed if readiness/revision verification does not succeed.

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

The smoke client sends a descriptive `PocketBuddy-ReleaseSmoke/1.0` User-Agent. The default Python urllib identity can receive Cloudflare error 1010 on `workers.dev` because Browser Integrity Check treats it as a non-browser client; error 1010 is a Cloudflare edge response, not an application middleware denial. The smoke script logs only status, sanitized target, a safe error classification, and selected response headers such as `CF-Ray`; it does not log response bodies, cookies, or query strings. A 403 is a hard failure and is never retried or accepted. Read-only frontend GET checks retry only bounded transient network errors and statuses 404, 502, 503, and 504. Registration POST probes remain single-attempt and are never retried.

Frontend GET retries share a 45-second total deadline by default (three attempts per request, two-second interval). Each request is separately capped by `--request-timeout-seconds`. Backend readiness also applies the remaining overall deadline to each API request. Success messages are printed only after their corresponding readiness and registration-policy checks finish.

The backend readiness/revision loop is bounded to 15 minutes with five-second request timeouts and 15-second intervals. Immediately before Worker deployment, a second check is bounded to two minutes. Version is checked before health so old API revisions do not wake the database. Only safe version/readiness GET requests are retried; registration POST probes are attempted once after API readiness and fail closed if registration is enabled.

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
2. **Failed Cloudflare build/upload:** the backend may already be newer. Check the current Worker deployment/version and run the smoke script. Do not roll back the database. After checking the original release run and confirming the same SHA remains the production branch tip, use **Re-run failed jobs** on that run. The workflow revalidates CI, branch-tip, and API revision before deployment. Do not retry the obsolete failed orchestration run from commit `b78e1f8`.
3. **Frontend deployment succeeded but smoke failed:** inspect Worker status and `/api/version` proxy path. Use Cloudflare's Deployments page to roll back to the last known-good Worker version. If the same release SHA remains the production branch tip and the failure is understood, **Re-run failed jobs** on the original run; otherwise prepare a new approved protected-branch change. Keep API changes backward compatible with the previous frontend.
4. **Database unavailable/quota exhausted:** check Render and Neon dashboards, connection/compute/storage usage, and service events. Do not add health-poll traffic or repeatedly restart the service. Wait for provider recovery or restore only after the backup/deletion checks above.
5. **Database recovery:** stop application rollout, keep the original branch/database untouched, restore to an isolated target, verify schema and sample relationships, reconcile deletions and post-backup user changes, then prepare a reviewed cutover. Never run a down migration or overwrite production as an automatic rollback.
6. **Brevo outage/quota:** keep public registration disabled. Existing sign-in and financial use should remain available. Avoid retrying a potentially accepted email request; users can request again after cooldown. Review quota/delivery status and do not paste message/token contents into logs.
7. **Credential compromise:** revoke the affected Cloudflare token, Brevo key, or Neon credential in its provider dashboard; create a least-scope replacement; update only GitHub Secrets/Render environment as applicable; restart/redeploy the affected service and verify. Rotate the Cloudflare API token and run an approved redeployment. Do not reuse exposed credentials.
8. **Registration unexpectedly enabled:** set Render `PUBLIC_REGISTRATION_ENABLED=false` and deploy/restart the API. Verify `/api/auth/config` is false and the API rejects registration. Do not remove accounts created during the exposure without the owner's privacy/incident decision.
9. **Suspected data exposure:** pause releases and registration, preserve provider event/log evidence without exporting financial payloads, restrict access, rotate credentials, determine affected routes/accounts from request IDs and provider telemetry, and follow applicable privacy notification obligations. Do not restore an old backup over evidence or silently delete records.

## Database migration sequencing

Use expand/migrate/contract: first add backward-compatible columns/tables/defaults, deploy code that can read both representations, backfill in bounded resumable batches, switch writes/reads, and remove old structures only in a later release after all running app versions are compatible. Render's API migration runs at startup. Keep down migrations for local development only; production rollback means application rollback only when the current schema remains compatible. A failed or dirty migration requires investigation and a verified restore plan, never an unconditional down migration.
