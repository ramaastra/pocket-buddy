# Local tests and CI

Pocket Buddy's GitHub Actions workflow validates pull requests and pushes that touch application, test, dependency, documentation, or workflow files. It runs the frontend quality checks, Go tests against disposable local PostgreSQL and Mailpit containers, and a browser account-lifecycle test. It does not deploy to Render or Cloudflare.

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

The Go integration suite applies migrations to the disposable test database and covers auth links, account deletion, category and transaction ownership, budgets, recurring transactions, demo write protection, and other database-backed behavior. `TestAuthMailpitEndToEnd` sends only to a generated `example.test` address captured by local Mailpit. The mocked Brevo tests run in the ordinary Go suite and never send email.

CI also runs `scripts/test-api-image.sh`. It builds the production API Dockerfile, creates a uniquely named database inside the existing disposable PostgreSQL service, starts the image against that database, then checks `/api/health` and `/api/live`. The script removes the temporary container, image, and database on exit. No production endpoint, credentials, or external service are used.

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

## Required GitHub checks and branch protection

The repository is public and owned by a personal GitHub account. GitHub documents protected branches and rulesets as available for public repositories on GitHub Free, so the settings below do not require a paid plan ([protected branches](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/about-protected-branches), [rulesets](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/about-rulesets)). The deployment-readiness branch was unprotected when this workflow was added.

After the first successful CI run, the repository owner should protect `master`:

1. Open **Settings → Rules → Rulesets → New branch ruleset** (or **Settings → Branches → Add branch protection rule**).
2. Name it `Protect master`, target the branch name `master`, and set enforcement to **Active**.
3. Require a pull request before merging. For a single-owner repository, zero required approving reviews avoids making merges impossible; add an approval requirement if another reviewer is available.
4. Require these status checks: **CI / Quality gates** and **CI / Secret scan**. They appear after the workflow has run on GitHub.
5. Keep force pushes and branch deletion blocked. No deployment or paid feature is required.

Do not add CI deploy credentials or production secrets to this workflow. CI builds use a placeholder API origin and local synthetic data only.
