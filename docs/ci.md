# Local tests and CI

Pocket Buddy's GitHub Actions workflow validates every pull request and pushes to `master`. It does not use path filters, so required checks cannot be skipped by changing a file outside an allowlist. Feature branch pushes are checked through the pull request workflow, avoiding duplicate feature-push runs. The production workflow accepts only `master` pushes or a manually dispatched run on `master`. It requires `PRODUCTION_RELEASE_BRANCH=master`; missing or invalid authorization fails before checkout or deployment credentials are exposed. `ENABLE_PRODUCTION_DEPLOYMENT` and `ENABLE_RENDER_DEPLOY_HOOK` are additional gates. No pull request or legacy-branch push can deploy.

The workflow pins GitHub Actions by commit SHA, installs frontend dependencies with `npm ci`, resolves Go modules from the checked-in `go.mod` and `go.sum`, caches dependencies, limits job runtime, and cancels older runs for the same branch or pull request. CI checks the latest Go 1.26 patch on each run; `go.mod` sets Go 1.26.12 as the minimum. `npm audit` and `govulncheck` check known dependency advisories. Gitleaks scans the full Git history. The test database and Mailpit use a unique Compose project for each workflow run; an unconditional cleanup removes the containers and database volume.

Weekly Dependabot updates cover Go modules, the API Dockerfile, and the root Docker Compose images. The API Dockerfile pins its Go builder to `golang:1.26.12-alpine`; its runtime stage uses `alpine:3.22`, whose patch version follows the upstream tag.

## Frontend checks

Run these from the repository root:

```sh
npm ci
npm run --workspace @pocket-buddy/web lint
npm run --workspace @pocket-buddy/web typecheck
npm test --workspace @pocket-buddy/web
npm audit --audit-level=high
npm run build --workspace @pocket-buddy/web
API_ORIGIN=https://ci-api.invalid npm run cf:build --workspace @pocket-buddy/web
```

The ESLint configuration uses the Next.js 15.5 Core Web Vitals and TypeScript presets. The lint command is non-interactive and reports existing warnings without suppressing them.

## Isolated Go, PostgreSQL, and Mailpit tests

Do not use a Neon URL or any production database for tests. Integration tests accept only a PostgreSQL URL on `localhost` or a loopback IP whose database name is exactly `pocket_buddy_test`. The test helper refuses a remote hostname or another database name before running migrations. CI uses a PostgreSQL 17 container and never receives production credentials.

The local commands below create a uniquely named Compose project, so the test's database volume is separate from any normal local development project. Use a fresh project name for each run:

```sh
export COMPOSE_PROJECT_NAME="pocket-buddy-test-$(date +%s)"
docker compose --env-file /dev/null up --detach --wait db mailpit
docker compose --env-file /dev/null exec --no-TTY db createdb -U pocket_buddy pocket_buddy_test

cd services/api
export TEST_DATABASE_URL='postgres://pocket_buddy:local_dev_only@127.0.0.1:5432/pocket_buddy_test?sslmode=disable'
export TEST_MAILPIT=true
export TEST_MAILPIT_API_URL='http://127.0.0.1:8025/api/v1'
export MAILPIT_HOST=127.0.0.1
go test -count=1 ./...
go vet ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
cd ..
cd ..
```

The Go integration suite applies migrations to the disposable test database and covers auth links, account deletion, category and transaction ownership, budgets, recurring transactions, temporary demo provisioning, quotas, reset, cleanup, and legacy retirement, and other database-backed behavior. `TestAuthMailpitEndToEnd` sends only to a generated `example.test` address captured by local Mailpit. The mocked Brevo tests run in the ordinary Go suite and never send email.

The Go test process sets GORM's default logger to `Silent`. SQL diagnostics can include bound session/token hashes and financial test values, so database statements must not be copied into CI logs.

`.gitleaksignore` contains one owner-approved, fingerprint-specific exception for a historical synthetic session/CSRF cookie fixture in the migration rehearsal. The fixture now uses curl's cookie option; the exception is scoped to that prior commit, file, rule, and line and does not suppress later findings.

CI also runs `scripts/test-demo-migration-upgrade.sh`. It reads migrations 000001–000010 from the verified production target commit `8f18cdbb94ecdf822cfbe30aeb4c39060b74cbfb`, seeds two isolated PostgreSQL 17 databases with synthetic registered users, active sessions/tokens, financial records, and soft-deleted rows, then starts the revised API so its embedded migration runner applies 000011. One database exercises required legacy retirement and repeat startup; the other exercises `not_present`, disabled/demo-enabled startup, registration and financial routes, quota enforcement, and expired-demo cleanup. Both scenarios assert migration state, ownership relationships, session behavior, and unchanged registered data. The script creates and drops only temporary `pocket_buddy_*_$$` databases in the loopback Compose PostgreSQL service. Run it after the Go integration suite with the same `TEST_DATABASE_URL` and `COMPOSE_PROJECT_NAME` values.

CI also runs `scripts/test-api-image.sh`. It builds the production API Dockerfile, creates a uniquely named database inside the existing disposable PostgreSQL service, starts the image against that database, then checks `/api/health` and `/api/live`. The script removes the temporary container, image, and database on exit. No production endpoint, credentials, or external service are used.

CI runs mocked tests for `scripts/production-smoke.py`, validates workflow syntax with actionlint, and exercises encrypted PostgreSQL backup/restore with synthetic registered and demo lifecycle records, sessions, quota state, and a retirement tombstone. The rehearsal restores to a disposable database, starts the API with demo disabled to revoke and reconcile restored demos, verifies registered-data integrity, then verifies an old demo session cannot revive after local re-enablement. An ephemeral GPG key is used. No production credentials, external endpoint, real mail provider, or retained artifact is used. The local backup test removes its temporary API containers/image, disposable databases, keyring, and encrypted dump.

The Node `DEP0190` warning comes from upstream deployment tooling: OpenNext's `run-wrangler.js` invokes a package-manager child process with `shell: true` and escapes the generated arguments; Wrangler's bundled CLI also contains shell-based subprocess calls. Pocket Buddy application code does not spawn subprocesses. The build/deploy arguments come from repository-controlled configuration and workflow inputs, not request data, so this warning does not currently identify an application request-injection path. It remains an upstream toolchain warning; this change does not suppress it or upgrade unrelated tooling to hide it.

## Browser account-lifecycle test

The browser script needs local Google Chrome/Chromium plus the local API, frontend, PostgreSQL, and Mailpit started under the same unique `COMPOSE_PROJECT_NAME` above. Keep this separate from any normal development stack.

In one terminal, from `services/api`, start the API against the Compose project's local application database:

```sh
DATABASE_URL='postgres://pocket_buddy:local_dev_only@127.0.0.1:5432/pocket_buddy?sslmode=disable' \
WEB_ORIGIN='http://localhost:3000' MAIL_PROVIDER=mailpit MAILPIT_HOST=127.0.0.1 \
go run ./cmd/server
```

In a second terminal, from the repository root:

```sh
NEXT_PUBLIC_API_URL='http://localhost:8080' npm run dev --workspace @pocket-buddy/web
```

In a third terminal, from the repository root, with the same `COMPOSE_PROJECT_NAME`:

```sh
scripts/test-auth-browser.sh
```

The browser test creates a random temporary `example.test` account, receives verification and reset messages only through Mailpit, checks token reuse, checks session persistence and revocation, logs out, removes its Mailpit messages, and deletes its temporary database row. Stop the API and web processes, then remove only that uniquely named test project:

```sh
docker compose --env-file /dev/null down --volumes --remove-orphans
```

The browser test does not exercise production email delivery. Production sender activation, inbox placement, link origin, and real delivery still need the separate owner-controlled production smoke test in [deployment.md](deployment.md).

## Isolated demo lifecycle browser test

With the same disposable local PostgreSQL and local API/frontend services above, enable `DEMO_ENABLED=true` only in the local test process. Run `node scripts/test-demo-browser.mjs` with `COMPOSE_PROJECT_NAME` set to the isolated test project. The script opens separate temporary Chrome profiles and covers backend-controlled CTA visibility, one-click provisioning, account isolation, backend-backed mutation/reload, reset, cumulative quota exhaustion at the configured limit, receipt denial, expiry and notice, outage retry, disabled demo configuration, and legacy local-storage/credential-prefill absence. It deletes only synthetic demo rows in the named disposable test project.

## Required GitHub checks and branch protection

The repository is public and owned by a personal GitHub account. GitHub documents protected branches and rulesets as available for public repositories on GitHub Free, so the settings do not require a paid plan ([protected branches](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/about-protected-branches), [rulesets](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/about-rulesets)). The required `Quality gates` and `Secret scan` checks remain unchanged. Production release triggers are limited to `master`; the former `feat/production-deployment-readiness` branch is absent and must not be recreated. This workflow change does not edit branch protection; the owner should verify whether the ruleset has a stale entry for the former branch.

Do not add CI deploy credentials or production secrets to the quality workflow. CI builds use a placeholder API origin and local synthetic data only. For deployment secrets, the owner-controlled release workflow and activation steps are in [operations.md](operations.md).
