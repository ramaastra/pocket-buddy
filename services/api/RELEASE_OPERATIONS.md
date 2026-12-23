# API production release notes

The API and Cloudflare Worker are released from the same protected production
branch commit. A production pull request merge authorizes a release; feature
branch pushes and pull request checks do not deploy either component.

## First automated release

The owner-approved configuration is:

- Render Auto-Deploy: **After CI Checks Pass** for
  `feat/production-deployment-readiness`.
- Render Blueprint Auto Sync: **disabled**. Keep it disabled while the
  checked-in `render.yaml` sets `autoDeployTrigger: off`; a Blueprint sync can
  apply that value to the dashboard service.
- GitHub Actions variable: `ENABLE_PRODUCTION_DEPLOYMENT=true`.
- GitHub Actions secrets: `CLOUDFLARE_API_TOKEN` and
  `CLOUDFLARE_ACCOUNT_ID`. The token is scoped to the existing `pocketbuddy`
  Worker with Individual Workers Editor access.
- Render environment: `PUBLIC_REGISTRATION_ENABLED=false`.

After an approved PR merges, Render waits for the configured CI checks and
deploys the API. The GitHub frontend release workflow checks the direct API's
readiness and exact `/api/version` revision, builds the Worker from the merge
commit, repeats the API check immediately before deployment, deploys the
Worker, then runs the read-only production smoke checks. No account, email, or
financial mutation is part of that smoke test.

The service's `rootDir` is `services/api`; Render's default root-directory
filter triggers a build for a changed file beneath that directory. The checked
in Blueprint has no explicit `buildFilter`. If dashboard-only build filters
have been set, they must include this file or another path in the API root for
the first release commit to trigger Render. Confirm those service settings
before merging the activation PR.

## Failure handling

- If Render fails, readiness fails, or the API revision differs from the merge
  SHA, the Worker workflow stops before Cloudflare deployment. Inspect Render
  Events and safe application logs. Do not deploy a frontend against a
  mismatched API.
- If Cloudflare build or upload fails, the new API may already be active. Keep
  API changes compatible with the previous Worker. Use the same GitHub Actions
  run's **Re-run failed jobs** only after reviewing the failure; the workflow
  rechecks the protected branch tip and exact API revision.
- If post-deploy smoke checks detect a bad Worker, restore the last known-good
  Worker version in Cloudflare Workers → `pocketbuddy` → **Deployments**. Check
  database migration compatibility before rolling application code back. Do
  not automatically reverse a production migration.

GitHub's manual workflow dispatch is unavailable until this workflow exists on
the repository's default branch (`master`). A future protected PR may add the
same workflow there if an owner-reviewed manual recovery path is needed; until
then, release runs come from approved pushes to the protected production
branch. Never use an arbitrary feature branch as a release source.
