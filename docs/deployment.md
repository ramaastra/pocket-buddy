# Production deployment guide

This guide describes a $0 public pilot path without a purchased domain. It uses a Cloudflare Worker for the Next.js application, Render Free for the Go API, Neon Free for PostgreSQL, Brevo for transactional mail, and Gemini only when the owner enables receipt extraction. This is not a high availability or regulated-finance hosting plan: Render explicitly says its Free service is for hobby/testing, it sleeps after 15 minutes and takes about a minute to wake, has 750 shared monthly instance hours, and loses local files on restart. Cloudflare Workers Free currently allows 100,000 requests/day with 10 ms CPU per invocation. Keep usage within each provider's current limits and do not promise an SLA. Check current terms before launch. ([Render Free](https://render.com/docs/free), [Cloudflare Workers pricing](https://developers.cloudflare.com/workers/platform/pricing/))

## Readiness and limits

The Render Blueprint selects Brevo's HTTPS API by default; Gmail API remains an alternative, and Mailpit remains local-only. Brevo's current help says unverified or free-domain senders may be temporarily replaced with a Brevo-managed sender domain. This avoids buying a domain for the pilot, but the visible sender may be unfamiliar and this is a stopgap, not a deliverability guarantee. Brevo's send endpoint requires a registered, verified sender. The account must be activated and the owner must test real verification and reset emails before public registration. ([Brevo sender replacement](https://help.brevo.com/hc/en-us/articles/14925263522578), [transactional API](https://developers.brevo.com/reference/send-transac-email))

Render Free services sleep after 15 idle minutes, share 750 monthly instance hours, and use ephemeral local storage. First requests after idle take about a minute. Neon Free can suspend inactive compute. The database is the only persistent store. Rate limits and cleanup timers are in process and reset on restart; multiple instances, the free instance's restart behavior, or a cold start mean those limits are best effort rather than distributed enforcement. Render Free blocks outbound SMTP ports 25, 465, and 587; mail must use HTTPS. These limits make this suitable only as a small public pilot where users accept downtime and no service guarantee.

Gemini free-tier eligibility and model access depend on region, account, model, and current Google terms. Google may use data submitted to unpaid services to improve products. For financial privacy, keep extraction disabled until reviewed, tell users before upload (the UI does), and use only synthetic/redacted receipts during free-tier use. Manual transaction entry remains available. Never promise confidential handling for free-tier AI inputs.

## Architecture

```text
Browser
  └─ https://pocketbuddy.ramaastra.workers.dev (Next.js via OpenNext)
       └─ /api/* rewrite over HTTPS
            └─ https://<render-service>.onrender.com (Go/Gin)
                 ├─ Neon PostgreSQL (TLS required)
                 ├─ Brevo or Gmail API (registration/reset mail)
                 └─ Gemini API (optional receipt drafts)
```

The browser uses relative `/api` requests in production. Cloudflare rewrites those requests to Render, so the browser sees same-origin responses and host-only `Secure`, `HttpOnly`, `SameSite=Strict` session cookies. Set `WEB_ORIGIN=https://pocketbuddy.ramaastra.workers.dev` in Render. Do not set `NEXT_PUBLIC_API_URL` in the production build. The Render URL remains directly reachable; origin and CSRF checks protect cookie-authenticated writes, while credentials and tokens remain server-side. The API ignores client-supplied forwarding headers; Render proxy addresses may be shared by many visitors, so the existing process-local per-IP limits can produce false positives. `/api/live` is process liveness; `/api/health` does a two-second bounded PostgreSQL ping cached for five seconds and may wake suspended Neon compute.

## 1. Create Neon first

1. Create a Neon account and a new project on the Free plan. Select a region near Render if available.
2. Create a fresh database for Pocket Buddy. Do not connect an old or shared database. Existing unversioned Pocket Buddy tables are deliberately rejected at startup.
3. Copy the pooled connection string from Neon. Use the pooled hostname for the API and ensure the query includes `sslmode=require` (or `sslmode=verify-full`). Keep the password in the Render secret field only.
4. Do not run migrations manually. On first API start, the service checks for an unversioned application schema and applies the embedded migrations in order. Migration errors stop startup. Back up before later schema changes.
5. Keep Neon backups/exports within the available free features and verify restore procedures before storing real financial data.

## 2. Create the Render API

1. Create a Web Service from the repository. Use the included `render.yaml` Blueprint, or set runtime to Docker, root directory `services/api`, Dockerfile `./Dockerfile`, plan Free, and health path `/api/health`.
2. Set these values in the Render environment panel:
   - `APP_ENV=production`
   - `PORT=8080`
   - `COOKIE_SECURE=true`
   - `DATABASE_URL=<Neon pooled URL with sslmode=require>`
   - `WEB_ORIGIN=https://pocketbuddy.ramaastra.workers.dev`
   - `MAIL_PROVIDER=brevo` (the Blueprint default)
   - `BREVO_API_KEY`, `BREVO_SENDER_EMAIL`, and `BREVO_SENDER_NAME` from the Brevo setup below
   - `LEGACY_SHARED_DEMO_RETIREMENT=required` plus `LEGACY_SHARED_DEMO_USER_ID` and `LEGACY_SHARED_DEMO_EXPECTED_EMAIL` only after the owner privately verifies both identity markers. If the owner confirms no legacy account exists, use `LEGACY_SHARED_DEMO_RETIREMENT=not_present` and leave both identity fields unset. Missing or mismatched configuration fails startup.
   - `DEMO_ENABLED=false` (default; do not enable during rollout).
   - Optional `GEMINI_API_KEY` and `GEMINI_MODEL` only after deciding the privacy/terms trade-off
3. Do not configure shared demo credentials. Before first deployment, privately verify the legacy UUID and independent expected email marker, or explicitly attest that no account exists. Startup applies migration 000011, then atomically matches both markers on that exact account, marks it retired and soft-deleted, revokes sessions/tokens, and preserves financial rows under the normal recovery window.
4. Deploy and copy the `https://...onrender.com` URL. Confirm `/api/health` returns HTTP 200. Do not place credentials or account identifiers in repository files, URLs, or logs.

The Docker image builds the API and runs it directly. Render's `PORT` is read by the server. Temporary demo access remains disabled unless `DEMO_ENABLED=true`; when disabled, startup durably revokes temporary demos. Account, transaction, and demo purge loops run while the instance is awake and once at startup; free-tier sleep can delay physical cleanup.

## 3. Set up transactional email (Brevo)

Brevo's API uses HTTPS and avoids Render's blocked SMTP egress. Its published free plan currently provides 300 email sends/day with no credit card required. After that, Brevo may hold up to 1,000 transactional emails in its own retry queue; any email delivered after its one-hour token expiry has an unusable link and must be re-requested. Confirm current account limits and activation status in the dashboard. ([Brevo free-plan limits](https://help.brevo.com/hc/en-us/articles/208580669-FAQs-What-are-the-limits-of-the-Free-plan))

1. Create/activate a Brevo account and enable transactional email. Confirm the account's sending allowance and sender status in its dashboard; the free tier does not guarantee account activation.
2. Add a sender in Brevo and complete its verification. Set `BREVO_SENDER_EMAIL` to the verified address and `BREVO_SENDER_NAME=Pocket Buddy`. A free mailbox or unauthenticated domain may be rewritten to a Brevo-managed sender domain; the app does not require or assume a custom domain.
3. Create a dedicated API v3 key with only the access needed to send transactional email. Put it in Render as `BREVO_API_KEY`; never add it to the repository, browser variables, or chat. The server posts JSON to `https://api.brevo.com/v3/smtp/email` with the `api-key` header and sends plain-text verification/reset links.
4. The request sets `contactPixelTrackingConsent=false`. Brevo does not expose a per-message click-tracking switch in the send API. In Brevo, enable anonymous tracking for transactional email at **Settings → Automations → Transactional emails → Tracking**; this anonymizes logged open/click events but does not prevent link redirect tracking. Verify actual link behavior and sender replacement in the received message. ([API request and tracking fields](https://developers.brevo.com/reference/send-transac-email), [anonymous transactional tracking](https://help.brevo.com/hc/en-us/articles/11643306229906-Can-I-anonymize-the-tracking-of-opens-and-clicks-for-my-emails))
5. Send one real verification and one reset email to accounts controlled by the owner. Check delivery, spam placement, displayed sender, link origin, and that each link expires after one hour. Do not claim live delivery until this test passes. Brevo errors and quota exhaustion are returned internally without logging message bodies, provider response bodies, or API keys. The app does not automatically retry sends because a timed-out request may already have been accepted; users can request another email after the per-account one-minute cooldown. Token confirmation checks expiry in the database, so a delayed email cannot extend token validity.

### Gmail API alternative

The Gmail API integration remains available for operators who have a production-usable OAuth grant. Set `MAIL_PROVIDER=gmail_api` and add `GMAIL_SENDER_EMAIL`, `GMAIL_CLIENT_ID`, `GMAIL_CLIENT_SECRET`, and `GMAIL_REFRESH_TOKEN` to Render's environment. Its HTTPS API avoids SMTP egress restrictions. Google consent-screen Testing refresh tokens expire after seven days, and public use of `gmail.send` may require verification. See the [Gmail setup details in Google docs](https://developers.google.com/identity/protocols/oauth2). Production startup validates either Gmail or Brevo configuration and rejects Mailpit.

## 4. Configure Cloudflare

1. The exact OpenNext and Wrangler versions are recorded in `apps/web/package.json` and the root lockfile. Production builds use `npm ci` in GitHub Actions and build the exact approved `master` commit.
2. Production frontend releases use `.github/workflows/deploy-production.yml`. It verifies `/api/health`, `/api/version` against Render's `RENDER_GIT_COMMIT`, and disabled registration before building and deploying with the existing OpenNext/Wrangler approach. See the activation and failure procedure in [operations.md](operations.md). Do not run a local production deploy outside that reviewed process.
3. In Cloudflare Workers set the Worker name to `pocketbuddy`. The checked-in `wrangler.jsonc` enables `nodejs_compat`, serves `.open-next/assets` from the Worker, and enables the `workers.dev` route. The intended production origin is `https://pocketbuddy.ramaastra.workers.dev`.
4. The build-time variable `API_ORIGIN` must be the Render service origin. It is a public address, not a secret. Do not provide a `NEXT_PUBLIC_API_URL` value. The workflow embeds the release commit in frontend metadata for the post-deploy smoke test. Set `XDG_CONFIG_HOME=/tmp` in restricted CI/dev environments where Wrangler cannot write its normal user config directory.
5. Confirm the generated Worker URL is `https://pocketbuddy.ramaastra.workers.dev`, set Render `WEB_ORIGIN` to that exact origin, then redeploy Render. Verify the Worker URL stays on the same host through sign-in, logout, verification, and password reset.
6. Disable preview deployments or ensure each preview has a separately configured API origin and is not connected to production data. Do not expose production credentials to preview builds.

### Cloudflare Pages evaluation

Cloudflare Pages can host a static Next.js export at a free `*.pages.dev` address, connect to GitHub for automatic deployments, and run Pages Functions on selected paths. A Pages Function could proxy `/api/*` to Render while preserving the browser's same-origin requests, forwarded cookies, and CSRF headers; the function must be scoped to `/api/*` in `_routes.json` so static requests remain outside the Functions invocation quota. ([Cloudflare Pages Next.js static deployment](https://developers.cloudflare.com/pages/framework-guides/nextjs/deploy-a-static-nextjs-site/), [Pages Function routing](https://developers.cloudflare.com/pages/functions/routing/))

The current frontend cannot use that static-export path without a routing refactor. `apps/web/app/[[...slug]]/page.tsx` is an optional dynamic catch-all with no `generateStaticParams`; the application uses runtime IDs in transaction, budget, recurring-schedule, and category detail URLs, and navigates with Next's App Router. Next static export does not support dynamic routes without `generateStaticParams`, and it does not support Next rewrites. Pages Functions do not change those Next build-time constraints. A generic static-host fallback may make direct HTML requests appear to work, but it cannot be relied on to return the route-specific Next App Router payloads needed for client navigation. That would risk breaking direct detail links and in-app navigation as account data changes. ([Next.js static export limitations](https://nextjs.org/docs/app/guides/static-exports#unsupported-features))

OpenNext on Cloudflare Workers remains the selected runtime and the Pages alternative is not enabled. The existing Worker handles the unbounded Next routes and the `/api/*` rewrite on one origin. Cloudflare's current OpenNext guide lists App Router and SSR support, while recommending vinext for new applications; the checked-in and validated OpenNext setup is retained as the deployment fallback. ([Cloudflare OpenNext adapter](https://developers.cloudflare.com/workers/framework-guides/web-apps/opennext/))

Production release sequencing, owner activation, smoke tests, manual recovery and backup limitations are documented in [operations.md](operations.md). Master deployment is enabled and requires `PRODUCTION_RELEASE_BRANCH=master`, `ENABLE_PRODUCTION_DEPLOYMENT=true`, and `ENABLE_RENDER_DEPLOY_HOOK=true`; the workflow stops before deployment if master authorization is missing or invalid.

## Environment variable reference

| Variable | Required | Purpose |
| --- | --- | --- |
| `APP_ENV` | Production | Set `production` to enforce secure deployment checks. |
| `PORT` | Render | HTTP listen port; Render supplies this. |
| `DATABASE_URL` | Yes | Neon PostgreSQL URL, TLS required. API only. |
| `WEB_ORIGIN` | Yes | Set to `https://pocketbuddy.ramaastra.workers.dev`; used for strict origin validation and email links. |
| `COOKIE_SECURE` | Yes | Must be literal `true` in production. |
| `PUBLIC_REGISTRATION_ENABLED` | Yes | Set `false` for the pilot. Only `true` (case-insensitive) enables new public registration. Login, verification, reset, and demo availability remain independent. |
| `MAIL_PROVIDER` | Yes | `brevo` (Blueprint default) or `gmail_api` in production; `mailpit` locally. |
| `BREVO_API_KEY` | Brevo | Backend-only Brevo v3 API key. |
| `BREVO_SENDER_EMAIL` | Brevo | Registered and verified Brevo sender email. |
| `BREVO_SENDER_NAME` | Brevo | Visible sender name; defaults to `Pocket Buddy`. |
| `GMAIL_SENDER_EMAIL` | Email enabled | Authorized sender Gmail address. |
| `GMAIL_CLIENT_ID` | Email enabled | OAuth client ID. Secret-store value. |
| `GMAIL_CLIENT_SECRET` | Email enabled | OAuth client secret. Secret-store value. |
| `GMAIL_REFRESH_TOKEN` | Email enabled | OAuth refresh token. Secret-store value. |
| `DEMO_ENABLED` | Yes | `false` by default; only set `true` after all release and recovery prerequisites pass. |
| `DEMO_INACTIVITY_TIMEOUT`, `DEMO_MAX_LIFETIME`, `DEMO_ACTIVITY_PERSIST_INTERVAL`, `DEMO_CLEANUP_INTERVAL` | Optional | Defaults are `30m`, `24h`, `1m`, and `60m`; positive Go duration values may be lowered but cannot exceed approved security ceilings. |
| `LEGACY_SHARED_DEMO_RETIREMENT` | Production prerequisite | Explicit `required` or owner-attested `not_present`. |
| `LEGACY_SHARED_DEMO_USER_ID` | Conditional production prerequisite | Exact privately verified UUID when mode is `required`; leave empty for `not_present`. |
| `LEGACY_SHARED_DEMO_EXPECTED_EMAIL` | Conditional production prerequisite | Separately verified identity marker paired with the UUID; never used to select an account. |
| `DEMO_MAX_*` | Optional | Positive-integer limits for active, daily, retained, and per-account resources; defaults are documented in [full-stack demo](full-stack-demo.md). |
| `GEMINI_API_KEY` | Optional | Server-only Gemini key; omit to disable extraction. |
| `GEMINI_MODEL` | Optional | Available Gemini model ID; current app fallback is `gemini-3.5-flash-lite`, verify availability before use. |
| `API_ORIGIN` | Cloudflare build | Render URL used by Next rewrite. Public, build-time only. |
| `NEXT_PUBLIC_API_URL` | No | Do not set in production; browser uses same-origin `/api`. |
| `MAILPIT_HOST`, `MAILPIT_PORT` | Local only | Mailpit SMTP location; must resolve to loopback/private host. |

Never put server variables in `NEXT_PUBLIC_*`, commit real values, or print secrets in logs. `.env` is user-owned and excluded from Git; `.env.example` contains placeholders/default local-only values.

## Build and start commands

- Web checks: `npm ci`; `npm --workspace apps/web test`; `npm --workspace apps/web run build`.
- Cloudflare build: `cd apps/web && API_ORIGIN=https://<render-service>.onrender.com npm run cf:build`.
- Cloudflare preview: `npm run cf:preview` from `apps/web`. Production deploys use the gated GitHub workflow in [operations.md](operations.md); do not run a separate production deploy from a workstation.
- API: Docker image build is defined in `services/api/Dockerfile`; Render starts `/api` automatically.
- Local dev remains `docker compose up --build` and uses Mailpit.

## Ordered deployment checklist

1. Create free accounts/projects in Neon, Render, Cloudflare, and Google Cloud. Do not add a paid plan, billing method, custom domain, or unrelated database. Choose a new empty Neon database and copy its pooled TLS URL.
2. Activate Brevo transactional email, register/verify the sender, create its API key, and confirm free-tier allowance. Keep `PUBLIC_REGISTRATION_ENABLED=false` during the pilot. Enable it only after the owner validates real verification and password-reset email links using a controlled account. If delivery fails, leave registration disabled. Gmail OAuth can be used instead if its production requirements are met.
3. In Cloudflare, use the `ramaastra` `workers.dev` subdomain. The configured Worker name is `pocketbuddy` and the intended origin is `https://pocketbuddy.ramaastra.workers.dev`. In Render, create a Blueprint from `render.yaml`; enter the Neon URL, set `WEB_ORIGIN` to that exact Worker origin, and add the Brevo API key and verified sender email. Keep `DEMO_ENABLED=false`. Before API release, privately verify and configure the exact legacy demo account UUID. Keep the optional Gemini key empty unless its privacy and terms have been reviewed. Deploy and verify the API health path.
4. Do not set `NEXT_PUBLIC_API_URL`. For the current production URL, review the gated release and owner activation procedure in [operations.md](operations.md). The workflow builds the Worker from the approved release SHA and verifies its same-origin API proxy after deployment.
5. Before public registration, the owner must perform the controlled live-email checks below using a mailbox they control and synthetic data. Verify mail links use the Worker origin, cookies are secure, account isolation holds, and demo lifecycle/authorization holds. Verify usage limits and provider alerts where available. Local Mailpit checks do not validate Brevo delivery.
6. Announce availability only as a limited pilot with cold starts and no SLA. Keep demo disabled until owner approval; demo receipt extraction is backend-disabled. Export and verify a recovery copy before relying on user data.

## Migration and rollback

The API applies embedded forward migrations at startup using `golang-migrate`. A fresh Neon database is expected to be empty. An existing database with tables and no migration history fails closed; follow `docs/database-adoption.md`. Never drop tables, stamp schema history, or point the initial deployment at unrelated data. For rollback, deploy the previous application image only if its code supports the current schema. Do not automatically run down migrations in production. Take a database backup/export before any migration with material data impact.

## Smoke tests

1. Open `https://pocketbuddy.ramaastra.workers.dev/api/health`; confirm status `ok` and a no-store response. `/api/live` checks only process liveness.
2. Confirm `/api/auth/config` reports registration disabled and a direct registration request is rejected. Enable registration only after owner-approved live mail verification, then test a controlled email and Worker-origin link.
3. Complete verification, sign in, reload, and check the session remains active. In browser devtools confirm session cookie is `Secure`, `HttpOnly`, `SameSite=Strict`, host-only; CSRF cookie is `Secure`, non-HttpOnly, and same-site.
4. Create, edit, and delete a synthetic transaction; confirm another account cannot access it. Export a CSV and verify totals.
5. Request password reset, use it once, verify old sessions are revoked, then verify a repeated token fails.
6. Only after the owner-controlled demo activation checklist is complete, verify a fresh isolated demo account, reset, expiry handling, quotas, and registered-account isolation with synthetic data. Never use production user financial data.
7. If Gemini is enabled, use a synthetic receipt only. Check editable drafts, no image retention, and successful manual entry with Gemini unavailable.
8. Wait for free services to sleep, then repeat health and sign-in checks after wake-up.

## Troubleshooting

- **Render exits during boot:** inspect non-secret startup error. Confirm Neon TLS URL, `WEB_ORIGIN`, secure-cookie flag, Gmail config, and whether the database is old/unversioned.
- **Browser reports origin/CSRF errors:** ensure Render `WEB_ORIGIN` exactly matches the public Worker scheme and host, without a trailing slash; rebuild/redeploy frontend and API.
- **API requests go to localhost:** remove `NEXT_PUBLIC_API_URL`, set `API_ORIGIN` during Cloudflare build, rebuild Worker.
- **Mail isn't delivered:** OAuth refresh token may be expired/revoked, app may remain in Testing, Gmail API may be disabled, sender may mismatch, or delivery may be spam-filtered. Check status without logging tokens; rotate/revoke exposed grants.
- **Gemini unavailable:** model access, free quota, region eligibility, or key permissions can change. Remove the key to disable scanning; manual entry continues.
- **Slow first request:** expected after Render/Neon idle suspension on free plans. Do not add a paid keep-alive service.
- **Migration failure:** stop deployment and inspect database state. Restore only from a tested backup; do not delete schema history as a shortcut.

## Security and privacy limitations

Password hashing is Argon2id; sessions and CSRF tokens are random, server-side hashed, and rotated. Production enforces HTTPS origin, CSRF, strict cookies, and Neon TLS. API rate limiting is process-local and therefore not a distributed abuse defense; trusted proxies are disabled so untrusted forwarding headers do not determine client IP. Render/Cloudflare/Google/Neon are external processors subject to their terms. Free plans offer no SLA, and free AI requests may have different data handling than paid API use. Do not use the demo for private data, do not scan real financial receipts on a free Gemini tier, and do not launch public registration without stable verified mail.
