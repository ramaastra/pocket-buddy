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
| Medium recovery gap | A manual encrypted production backup has been verified, but archive restoration, independent off-device storage, retention enforcement, and deletion reconciliation remain unverified. | Keep the manual before-major-release/migration process. Do not claim a tested production restore or automated backup guarantee. |

No broad refactor or new dependency is warranted by this audit. The frontend bundle baseline was 103 kB shared first-load JavaScript plus small route-specific chunks; no optimization was made without a measured bottleneck.

## Production configuration and release operations

Keep `PUBLIC_REGISTRATION_ENABLED=false` during the pilot and Gemini disabled. Production deployment uses protected `master` and the gated GitHub Actions release workflow. Required `Quality gates` and `Secret scan` must pass. Follow [operations.md](operations.md) for exact release sequencing, revision verification, smoke checks, and recovery. Do not use PR/preview deployments with production secrets or data.

The release workflow has a pre-deploy revision check and a post-deploy smoke check, but Cloudflare and Render do not share an atomic deployment lock. Keep API changes backward compatible with the previous frontend and use expand/contract database migrations. A post-deploy mismatch can be detected after traffic changes; it cannot make a cross-provider release atomic.

## Production backup status and recovery limits

Managed Neon history is not a Pocket Buddy backup guarantee. Current project documentation notes that Neon Free has limited instant-restore history and no scheduled snapshot guarantee; confirm current plan terms in the Neon console before relying on them. The owner reports that the first manual production archive was created, decrypted, archive-validated, signed, and checksum-verified. It was not restored into a production database. No daily automation is configured.

The approved operating intent is manual encrypted backups before major releases and database migrations. The following controls still need owner verification or completion:

1. The tested synthetic restore tooling is not a production archive restore. Schedule an isolated recovery rehearsal before relying on a production recovery path; never put a production dump in ordinary CI or use the disposable restore script against a remote target.
2. The owner must confirm ciphertext is stored on encrypted, access-controlled off-device media, and document retention and key custody. Do not store dumps in Git, ordinary CI artifacts, issues, or unencrypted cloud storage.
3. Pocket Buddy has no independent deletion ledger. A restored archive can resurrect accounts, sessions, tokens, and financial records deleted later. Before exposing restored data, reconstruct post-backup deletion/purge requests from an independently retained source, reapply those deletions, revoke recovered sessions and auth tokens, then verify counts and relationships. If deletions cannot be reconciled, do not expose that restore.

The recovery point is the timestamp of the latest successfully verified manual archive; between backups it is unbounded. No production RTO is established. Do not promise recovery time until the actual archive has been restored and timed in an isolated rehearsal.

## Known limits and deferred validation

- Public account registration is disabled. Live verification and reset delivery through Brevo, production email URLs, and actual production account deletion remain intentionally untested.
- Production archive restore, independent off-device storage confirmation, retention enforcement, and post-backup deletion reconciliation remain open. Daily automation is deferred until public launch preparation.
- Free Render, Neon, and Cloudflare quotas, sleep, and upstream provider behavior can change; there is no SLA. Brevo delivery/quota and optional Gemini availability require owner monitoring.
- Session cleanup and scheduled work cannot be guaranteed while Render is asleep. User-triggered/API startup catch-up is bounded and should be monitored after waking; exact timing is not guaranteed.
- Browser and automated accessibility checks are not a WCAG 2.2 AA certification. Manual screen-reader and contrast review remains necessary.
- Production smoke tests validate non-mutating routes and registration rejection only; they do not validate authenticated workflows or live email.

## Phase 4B — default branch consolidation (deployment verified; retirement pending)

PR #12 merged the complete production history into default `master` at `e0c5f1f81ff38fef3c382d31a1cecbaa9fc1a64e`. The initial branch reconciliation had zero commits unique to master and preserved all production commits. Master CI #34 passed. Production deployment #9 ([run 51560570202](https://github.com/ramaastra/pocket-buddy/actions/runs/51560570202)) passed all 17 steps. The deployed frontend revision is `e0c5f1f81ff38fef3c382d31a1cecbaa9fc1a64e`; the API revision is `29302cfe948c3558fe5dad2a2c586cbb364c9f26`. The owner confirmed all nine acceptance checks and that existing accounts and financial records remain accessible.

The owner confirms Render tracks `master`, Auto-Deploy is Off, Blueprint Auto Sync is disabled, and `PRODUCTION_RELEASE_BRANCH=master`. Both deployment gates are enabled. The next approved PR merge into master is the first normal push-triggered production release from master. Keep the old branch until that release passes; then retire it through an owner-approved branch/ruleset action. The finalization PR removes the legacy branch from active workflow triggers and fails closed unless master is explicitly authorized.
