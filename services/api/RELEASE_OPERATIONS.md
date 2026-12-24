# API production release notes

The API and Cloudflare Worker are released from approved protected production
branch commits. GitHub Actions triggers the API deploy hook only after the
required CI checks pass. Render auto-deploy is **Off** so it cannot wait on the
frontend workflow's check for the same commit.

## First automated release

The owner-approved configuration is:

- Render Auto-Deploy: **Off** for the one service tracked by the active
  production release branch. This prevents a deployment workflow check from
  blocking the API deploy it awaits. During branch migration, Render must
  track the same branch selected by `PRODUCTION_RELEASE_BRANCH`.
- Render Blueprint Auto Sync: **disabled**. Keep it disabled while the
  checked-in `render.yaml` sets `autoDeployTrigger: off`; a Blueprint sync can
  apply that value to the dashboard service.
- GitHub Actions variable: `ENABLE_PRODUCTION_DEPLOYMENT=true`.
- GitHub Actions variable: `ENABLE_RENDER_DEPLOY_HOOK=true` only after Render
  Auto-Deploy is Off and the service-specific hook secret is configured.
- GitHub Actions secret: `RENDER_DEPLOY_HOOK_URL`, generated for
  `pocket-buddy-api` only.
- GitHub Actions secrets: `CLOUDFLARE_API_TOKEN` and
  `CLOUDFLARE_ACCOUNT_ID`. The token is scoped to the existing `pocketbuddy`
  Worker with Individual Workers Editor access.
- Render environment: `PUBLIC_REGISTRATION_ENABLED=false`.

After a protected production push, the GitHub workflow waits for `Quality
gates` and `Secret scan`, then derives the expected API SHA from the latest
commit that changed this `services/api` root. If the API is already on that
SHA, no API deploy is triggered. Otherwise one deploy-hook request names the
exact API SHA. The workflow waits up to 15 minutes for that revision and
database readiness, builds the Worker from the frontend release SHA, rechecks
both production branch tip and API revision immediately before deployment,
deploys the Worker, then runs read-only production smoke checks. No account,
email, or financial mutation is part of the smoke test.

The service's `rootDir` is `services/api`; Render's default root-directory
filter skips frontend-only commits. The confirmed Included Paths and Ignored
Paths are empty. The checked-in Blueprint has no explicit `buildFilter`. The
workflow resolves the last commit affecting that root and triggers an exact
deploy-hook ref only if the running API reports a different revision.

## Failure handling

- If Render fails, readiness fails, or the API revision differs from the
  expected last `services/api` commit, the Worker workflow stops before
  Cloudflare deployment. Inspect Render Events and safe application logs. A
  frontend-only release compares the API with that last service commit, not
  the frontend merge SHA. Do not deploy a frontend against a mismatched API.
- If Cloudflare build or upload fails, the new API may already be active. Keep
  API changes compatible with the previous Worker. Use the same GitHub Actions
  run's **Re-run failed jobs** only after reviewing the failure; the workflow
  rechecks the protected branch tip and exact API revision.
- If post-deploy smoke checks detect a bad Worker, restore the last known-good
  Worker version in Cloudflare Workers → `pocketbuddy` → **Deployments**. Check
  database migration compatibility before rolling application code back. Do
  not automatically reverse a production migration.

The workflow accepts protected-branch pushes and, after its definition exists
on default `master`, owner-triggered `workflow_dispatch`. Repository variable
`PRODUCTION_RELEASE_BRANCH` selects exactly one authorized branch; it defaults
to `feat/production-deployment-readiness` until the owner completes cutover.
For recovery after an ambiguous hook failure, inspect Render Events before
re-running failed jobs because a request might have reached Render before the
runner timed out. The workflow always rejects stale production SHAs.
