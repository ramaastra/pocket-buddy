# Production deployment guide

This guide describes a $0 public pilot path without a purchased domain. It uses a Cloudflare Worker for the Next.js application, Render Free for the Go API, Neon Free for PostgreSQL, Google Gmail API for transactional mail, and Gemini only when the owner enables receipt extraction. This is not a high availability or regulated-finance hosting plan: Render explicitly says its Free service is for hobby/testing, it sleeps after 15 minutes and takes about a minute to wake, has 750 shared monthly instance hours, and loses local files on restart. Cloudflare Workers Free currently allows 100,000 requests/day with 10 ms CPU per invocation. Keep usage within each provider's current limits and do not promise an SLA. Check current terms before launch. ([Render Free](https://render.com/docs/free), [Cloudflare Workers pricing](https://developers.cloudflare.com/workers/platform/pricing/))

## Readiness and limits

The app is designed for a free-tier launch, but public account registration is not ready until the owner has a Gmail API OAuth grant that is allowed to remain active in production. Gmail API sends over HTTPS, so it works around Render's blocked SMTP ports. A Google OAuth consent screen left in Testing issues refresh tokens that expire after seven days. Gmail API's `gmail.send` scope is sensitive and an external production app can require Google verification. Do not launch registration unless the OAuth app is published/approved and a real verification and reset email has been received. No email provider can provide reliable public delivery from a new unverified Gmail sender on demand. A verified custom domain and SPF/DKIM improve deliverability but are not in this $0 plan.

Render Free services sleep after 15 idle minutes, share 750 monthly instance hours, and use ephemeral local storage. First requests after idle take about a minute. Neon Free can suspend inactive compute. The database is the only persistent store. Rate limits and cleanup timers are in process and reset on restart; multiple instances, the free instance's restart behavior, or a cold start mean those limits are best effort rather than distributed enforcement. Render Free blocks outbound SMTP ports 25, 465, and 587; mail must use HTTPS. These limits make this suitable only as a small public pilot where users accept downtime and no service guarantee.

Gemini free-tier eligibility and model access depend on region, account, model, and current Google terms. Google may use data submitted to unpaid services to improve products. For financial privacy, keep extraction disabled until reviewed, tell users before upload (the UI does), and use only synthetic/redacted receipts during free-tier use. Manual transaction entry remains available. Never promise confidential handling for free-tier AI inputs.

## Architecture

```text
Browser
  └─ https://<worker>.workers.dev (Next.js via OpenNext)
       └─ /api/* rewrite over HTTPS
            └─ https://<render-service>.onrender.com (Go/Gin)
                 ├─ Neon PostgreSQL (TLS required)
                 ├─ Gmail API (optional registration/reset mail)
                 └─ Gemini API (optional receipt drafts)
```

The browser uses relative `/api` requests in production. Cloudflare rewrites those requests to Render, so the browser sees same-origin responses and host-only `Secure`, `HttpOnly`, `SameSite=Strict` session cookies. Set `WEB_ORIGIN` to the exact Worker URL, including scheme and without a trailing slash. Do not set `NEXT_PUBLIC_API_URL` in the production build. The Render URL remains directly reachable; origin and CSRF checks protect cookie-authenticated writes, while credentials and tokens remain server-side.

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
   - `WEB_ORIGIN=https://<worker-name>.<account-subdomain>.workers.dev`
   - `MAIL_PROVIDER=gmail_api`
   - `GMAIL_SENDER_EMAIL`, `GMAIL_CLIENT_ID`, `GMAIL_CLIENT_SECRET`, and `GMAIL_REFRESH_TOKEN` from the email setup below
   - `DEMO_ACCOUNT_EMAIL` and `DEMO_ACCOUNT_PASSWORD` (unique synthetic account credentials)
   - Optional `GEMINI_API_KEY` and `GEMINI_MODEL` only after deciding the privacy/terms trade-off
3. Generate a strong random demo password. The demo is shared and intentionally available to every visitor; its email/password are public in the sign-in UI. Use no personal or imported records. If the account already exists, startup does not reset its password or data.
4. Deploy and copy the `https://...onrender.com` URL. Confirm `/api/health` returns HTTP 200. Do not place credentials in the URL or repository.

The Docker image builds the API and runs it directly. Render's `PORT` is read by the server. Startup runs migrations and seeds only a previously absent demo account. Account/transaction purge loops run while the instance is awake and run once at startup; expired rows can therefore remain until the next start after a long sleep.

## 3. Set up transactional email (Gmail API)

Gmail API is a free HTTPS route for a personal Gmail mailbox and avoids SMTP egress restrictions. It is appropriate for a small initial volume, not a high-volume or deliverability-guaranteed sender.

1. In Google Cloud Console create a project, enable Gmail API, and configure the OAuth consent screen as an External app. Add the public app name, support email, privacy policy, and authorized domains/branding the form requires.
2. Create OAuth credentials for a Web application. For the one-time grant, add `https://developers.google.com/oauthplayground` as an authorized redirect URI. Restrict use to the one Gmail mailbox you intend to send from.
3. Open [Google OAuth 2.0 Playground](https://developers.google.com/oauthplayground), open its settings, select **Use your own OAuth credentials**, and enter that Web client ID and secret. In Step 1 request only `https://www.googleapis.com/auth/gmail.send`, authorize as the sender mailbox, then exchange the code in Step 2. Copy the refresh token directly into Render's secret field; never save it in the repository or paste it into chat. Keep the OAuth client ID/secret and refresh token in Render environment secrets.
4. Set `GMAIL_SENDER_EMAIL` to that exact mailbox address. The Go service refreshes the short-lived access token and submits plain-text verification/reset mail using Gmail's HTTPS API. It does not use SMTP.
5. Check Google's current verification requirements. `gmail.send` is a sensitive scope; public use may require OAuth verification. A consent screen left in Testing issues refresh tokens that expire after seven days, so that is not a production configuration. If verification/publishing is unavailable without a custom domain or other owner requirements, email is a launch blocker: keep registration/reset disabled or do not publicly launch. Do not silently use a temporary/testing token. ([Gmail send API scope](https://developers.google.com/workspace/gmail/api/reference/rest/v1/users.messages/send), [OAuth token lifetime](https://developers.google.com/identity/protocols/oauth2))
6. Test one real verification and reset message using an account you control. Check spam placement and link origin. Revoke the OAuth grant immediately if compromised.

Mailpit remains the local default (`MAIL_PROVIDER=mailpit`). The production service rejects startup unless `MAIL_PROVIDER=gmail_api`.

## 4. Configure Cloudflare

1. The exact OpenNext and Wrangler versions are recorded in `apps/web/package.json` and the root lockfile. From the repository root run `npm ci`.
2. From `apps/web`, build with `API_ORIGIN=https://<render-service>.onrender.com npm run cf:build`. Preview with `npm run cf:preview`; deploy with `npm run cf:deploy` after `npx wrangler login`.
3. In Cloudflare Workers set the Worker name to `pocket-buddy-web`. The checked-in `wrangler.jsonc` enables `nodejs_compat` and serves `.open-next/assets` from the Worker.
4. The build-time variable `API_ORIGIN` must be the Render service origin. It is a public address, not a secret. Do not provide a `NEXT_PUBLIC_API_URL` value. Set `XDG_CONFIG_HOME=/tmp` in restricted CI/dev environments where Wrangler cannot write its normal user config directory.
5. Copy the generated `workers.dev` URL, set Render `WEB_ORIGIN` to that exact origin, then redeploy Render. Verify the Worker URL stays on the same host through sign-in, logout, verification, and password reset.
6. Disable preview deployments or ensure each preview has a separately configured API origin and is not connected to production data. Do not expose production credentials to preview builds.

The frontend is not configured for static export: it uses a dynamic catch-all route and Next client navigation. OpenNext on Workers is the selected runtime. Cloudflare Pages static export would not safely support the app's unbounded detail routes and client navigation behavior.

## Environment variable reference

| Variable | Required | Purpose |
| --- | --- | --- |
| `APP_ENV` | Production | Set `production` to enforce secure deployment checks. |
| `PORT` | Render | HTTP listen port; Render supplies this. |
| `DATABASE_URL` | Yes | Neon PostgreSQL URL, TLS required. API only. |
| `WEB_ORIGIN` | Yes | Exact public Worker origin; used for strict origin validation and email links. |
| `COOKIE_SECURE` | Yes | Must be literal `true` in production. |
| `MAIL_PROVIDER` | Yes | `gmail_api` in production, `mailpit` locally. |
| `GMAIL_SENDER_EMAIL` | Email enabled | Authorized sender Gmail address. |
| `GMAIL_CLIENT_ID` | Email enabled | OAuth client ID. Secret-store value. |
| `GMAIL_CLIENT_SECRET` | Email enabled | OAuth client secret. Secret-store value. |
| `GMAIL_REFRESH_TOKEN` | Email enabled | OAuth refresh token. Secret-store value. |
| `DEMO_ACCOUNT_EMAIL` | Yes | Public shared demo identity; use synthetic data only. |
| `DEMO_ACCOUNT_PASSWORD` | Yes | Strong demo password, also delivered to public UI. |
| `GEMINI_API_KEY` | Optional | Server-only Gemini key; omit to disable extraction. |
| `GEMINI_MODEL` | Optional | Available Gemini model ID; current app fallback is `gemini-3.5-flash-lite`, verify availability before use. |
| `API_ORIGIN` | Cloudflare build | Render URL used by Next rewrite. Public, build-time only. |
| `NEXT_PUBLIC_API_URL` | No | Do not set in production; browser uses same-origin `/api`. |
| `MAILPIT_HOST`, `MAILPIT_PORT` | Local only | Mailpit SMTP location; must resolve to loopback/private host. |

Never put server variables in `NEXT_PUBLIC_*`, commit real values, or print secrets in logs. `.env` is user-owned and excluded from Git; `.env.example` contains placeholders/default local-only values.

## Build and start commands

- Web checks: `npm ci`; `npm --workspace apps/web test`; `npm --workspace apps/web run build`.
- Cloudflare build: `cd apps/web && API_ORIGIN=https://<render-service>.onrender.com npm run cf:build`.
- Cloudflare preview/deploy: `npm run cf:preview` / `npm run cf:deploy` from `apps/web`.
- API: Docker image build is defined in `services/api/Dockerfile`; Render starts `/api` automatically.
- Local dev remains `docker compose up --build` and uses Mailpit.

## Ordered deployment checklist

1. Create free accounts/projects in Neon, Render, Cloudflare, and Google Cloud. Do not add a paid plan, billing method, custom domain, or unrelated database. Choose a new empty Neon database and copy its pooled TLS URL.
2. Complete Gmail OAuth consent/publishing and a sender mailbox grant using the setup above. If Google has not approved production use, do not open the app to public registration: there is no registration-disable feature flag yet, and new users cannot finish verification without working mail.
3. In Cloudflare, enable the `workers.dev` subdomain and determine the Worker URL for the configured name `pocket-buddy-web`. In Render, create a Blueprint from `render.yaml`; enter the Neon URL, that exact Worker origin, Gmail values, and unique synthetic demo credentials. Keep the optional Gemini key empty unless its privacy and terms have been reviewed. Deploy and verify the API health path.
4. In the web project, run `API_ORIGIN=https://<actual-render-service>.onrender.com npm run cf:build`, then `npm run cf:deploy` after `npx wrangler login`. Do not set `NEXT_PUBLIC_API_URL`. Open the generated Worker URL and confirm its origin matches Render `WEB_ORIGIN`; if it differs, update Render and redeploy.
5. Run the smoke tests below using controlled accounts and synthetic data. Verify mail links use the Worker origin, cookies are secure, account isolation holds, and the shared demo stays read-only. Check usage limits and set provider usage alerts where available.
6. Announce availability only as a limited pilot with cold starts and no SLA. Do not invite real financial data into the shared demo or enable free-tier Gemini receipt uploads for real receipts. Export and verify a recovery copy before relying on user data.

## Migration and rollback

The API applies embedded forward migrations at startup using `golang-migrate`. A fresh Neon database is expected to be empty. An existing database with tables and no migration history fails closed; follow `docs/database-adoption.md`. Never drop tables, stamp schema history, or point the initial deployment at unrelated data. For rollback, deploy the previous application image only if its code supports the current schema. Do not automatically run down migrations in production. Take a database backup/export before any migration with material data impact.

## Smoke tests

1. Open `https://<worker>.workers.dev/api/health`; confirm JSON status `ok`.
2. Register a new controlled email; verify the request is generic and the message arrives with the correct Worker-origin link.
3. Complete verification, sign in, reload, and check the session remains active. In browser devtools confirm session cookie is `Secure`, `HttpOnly`, `SameSite=Strict`, host-only; CSRF cookie is `Secure`, non-HttpOnly, and same-site.
4. Create, edit, and delete a synthetic transaction; confirm another account cannot access it. Export a CSV and verify totals.
5. Request password reset, use it once, verify old sessions are revoked, then verify a repeated token fails.
6. Use the demo account and confirm it contains synthetic records. Do not test deletion or destructive changes on the shared demo.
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
