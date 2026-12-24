# Phase 4A release readiness

This review is based on the protected production branch at `36e6a18a0c674281ade759002b0c261370d60cd8`, local disposable PostgreSQL 17/Mailpit tests, source inspection, and read-only browser checks. It does not include a production database connection, live account lifecycle, or deployment.

## Supported application behavior

The implementation includes account registration (currently disabled in production), email verification and password reset, sessions, account deletion/restoration, transaction CRUD and filtering, CSV import/export, categories, budgets, recurring drafts, account settings, receipt extraction drafts, and an anonymous browser-local demo. API integration tests exercise PostgreSQL ownership boundaries and shared server demo write protection. Production email delivery and actual production account lifecycle remain unverified by design.

The anonymous dashboard demo stores data in that browser's local storage; it is not a read-only shared server account. Visitors can change their own local sample. The separately configured API demo account is server protected against writes. This distinction should remain clear in user-facing copy and future tests. Fresh local demo seed dates now follow the visitor's local calendar; an existing `pocket-buddy-demo-v1` snapshot is preserved to avoid discarding visitor edits and can therefore retain older dates.

## Confirmed findings and disposition

| Severity | Finding | Disposition |
| --- | --- | --- |
| High functional | Signed-in account loading rejected every non-IDR currency despite API support for IDR, USD, SGD, and AUD and existing fractional-unit UI logic. Reloading such an account could block financial screens. | Accept the complete supported currency set and add conversion/precision regression tests. |
| Medium product quality | Fresh browser demo transactions and recurring schedules had fixed 2026 dates, making the demo stale and current-period summaries unrepresentative over time. | Generate dates from local calendar offsets and test month/year rollover. Existing visitor snapshots are not migrated automatically. |
| Low maintainability | Receipt blob previews used raw `<img>`, generating two Next image lint warnings. | Use Next `Image` with `unoptimized` for local blob URLs and explicit intrinsic dimensions. |
| Medium operational limitation | Render free-tier sleep can delay requests and time-sensitive background work; no SLA or always-on scheduler is provided. | Document as a limitation; use existing startup catch-up/idempotent paths and avoid promising execution while asleep. |
| Medium recovery gap | Production backup schedule, destination, retention, and key custody have not been owner-approved or configured. | See backup recommendation below. This remains an owner decision and a production data-protection gap. |

No broad refactor or new dependency is warranted by this audit. The frontend bundle baseline was 103 kB shared first-load JavaScript plus small route-specific chunks; no optimization was made without a measured bottleneck.

## Production configuration and release operations

Keep `PUBLIC_REGISTRATION_ENABLED=false` during the pilot. Keep Gemini unset unless its data handling and quota are separately approved. Production deployment continues through the protected production branch and the gated GitHub Actions release workflow. Required `Quality gates` and `Secret scan` must pass. Follow [operations.md](operations.md) for exact release sequencing, revision verification, smoke checks, and recovery. Do not use PR/preview deployments with production secrets or data.

The release workflow has a pre-deploy revision check and a post-deploy smoke check, but Cloudflare and Render do not share an atomic deployment lock. Keep API changes backward compatible with the previous frontend and use expand/contract database migrations. A post-deploy mismatch can be detected after traffic changes; it cannot make a cross-provider release atomic.

## Backup and recovery recommendation (not approved or activated)

Managed Neon history is not a Pocket Buddy backup guarantee. Current project documentation notes that Neon Free has limited instant-restore history and no scheduled snapshot guarantee; confirm the current plan terms in the Neon console before relying on them. No production backup was run or configured for this review.

Rp0 starting proposal, pending owner approval:

1. Use the existing `scripts/backup-postgres.sh` with PostgreSQL 17 tools to create a logical custom-format dump, streaming directly through GPG so plaintext is not stored. Run it daily and immediately before a material migration. Keep the production connection URL only in a private operator environment; never put it in CI.
2. Store encrypted files only on an owner-approved encrypted/offline device or already-paid encrypted storage. Retain seven daily copies plus a pre-migration copy; securely remove expired copies. Keep the GPG private key separate from the files, with a documented recovery custodian and protected second copy of the key. Do not put dumps in Git, ordinary CI artifacts, issue trackers, or unencrypted cloud storage.
3. Verify archive integrity after each backup and perform a restore exercise monthly and before relying on a recovery. Existing `scripts/restore-postgres-disposable.sh` and `scripts/test-postgres-backup-restore.sh` enforce disposable loopback targets and synthetic local records; never relax those checks to restore production.
4. Treat restore as a privacy event as well as a technical recovery. A point-in-time or older logical backup can resurrect accounts, sessions, tokens, or financial records deleted after its timestamp. Before a restored database is exposed, compare post-backup account deletion/purge and privacy requests from an independently retained, access-controlled deletion ledger; reapply deletions, revoke all sessions and outstanding auth tokens, rotate credentials where indicated, then verify counts and ownership relationships. Define the ledger and retention policy before the first production backup.

Suggested operational targets only (not guarantees): daily backup gives a nominal 24-hour RPO; manual restore work and free-tier wake-up can make RTO several hours or longer. Actual RPO/RTO depend on a successful backup, available key, owner availability, and current Neon limits. Do not promise these targets until timed recovery exercises establish them.

## Known limits and deferred validation

- Public account registration is disabled. Live verification and reset delivery through Brevo, production email URLs, and actual production account deletion remain intentionally untested.
- No production backup destination, schedule, retention, or key custody has been approved. Neon history alone must not be described as a complete backup plan.
- Free Render, Neon, and Cloudflare quotas, sleep, and upstream provider behavior can change; there is no SLA. Brevo delivery/quota and optional Gemini availability require owner monitoring.
- Session cleanup and scheduled work cannot be guaranteed while Render is asleep. User-triggered/API startup catch-up is bounded and should be monitored after waking; exact timing is not guaranteed.
- Browser and automated accessibility checks are not a WCAG 2.2 AA certification. Manual screen-reader and contrast review remains necessary.
- Production smoke tests validate non-mutating routes and registration rejection only; they do not validate authenticated workflows or live email.

## Phase 4B — default branch migration plan (not started)

At fetch time, `origin/master` was `27d5290142d03a48b0010f2235b9a73a862d5ca6`; `master` was an ancestor of the production branch, with zero master-only commits and 19 production-only commits. This is a point-in-time observation and must be rechecked before migration.

1. After Phase 4A is approved and deployed, freeze merges and record both branch SHAs, required checks, current live API/Worker revisions, and last-known-good release. Review all 19 commits and ensure no default-branch-only changes appeared.
2. Prepare a review PR reconciling the production branch into `master` while keeping production deployment disabled. Preserve required CI checks and apply equivalent branch protection to `master`; do not delete the temporary branch.
3. In a separate reviewed change, update every production workflow trigger, branch-tip check, event parser, release planner, and documentation reference to `master`. Verify `workflow_dispatch` only after the workflow file exists on the repository default branch; its first default-branch presence must not deploy while the deployment gate is false.
4. Coordinate Render's configured branch and deployment mode with the GitHub workflow. Keep Blueprint Auto Sync disabled while checked-in `render.yaml` says `autoDeployTrigger: off`; do not leave two backend deployment triggers. Preserve exact API SHA checks, CI gates, concurrency, stale-release protection, and frontend-only release detection.
5. Validate workflows with mocked events and no-op gates; keep deployment disabled, then have the owner activate the single agreed path. Observe the first approved release and smoke tests before retiring the old production branch. If anything fails, disable the deployment gate, restore the last known-good Worker/API only after schema compatibility review, and leave the old branch intact for recovery.

No branch migration, infrastructure change, production deployment, or owner setting change is included in Phase 4A.
