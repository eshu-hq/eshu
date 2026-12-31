<!-- docs-catalog
title: Console First Five Minutes
description: Takes an operator from docker compose up to a logged-in Console dashboard with an OIDC identity provider connected.
type: tutorial
audience: operator, new-user
time: 5 minutes
entrypoint: true
landing: false
-->

# Console First Five Minutes

This guide takes an operator from `docker compose up` to a logged-in Console
dashboard with a real identity provider connected. With the default pre-built
images it takes about 5 to 10 minutes after image pull (longer if you build
from source with `compose/docker-compose.neo4j.yml`). It is the Console/SSO
companion to
[First Successful Run](first-successful-run.md), which covers the CLI and MCP
indexing path instead.

By the end you will have:

1. The local Docker Compose stack running from `eshu-deploy`.
2. The Console dev server running and pointed at that stack.
3. The generated one-time bootstrap admin credential.
4. A completed first-run setup wizard (claim, choose a super-user, enroll TOTP
   and save recovery codes, pick a sign-in method).
5. A logged-in dashboard.
6. An OIDC identity provider added, tested, and enabled from
   **Admin -> Identity & Access**.

Once you are signed in, the Console opens in the Atlas workspace where anyone
can search across services, repositories, CVEs, and Kubernetes clusters and
inspect the provenance behind every edge. This capture uses the Console's
built-in 420-repository synthetic Fixtures demo data, not a real workspace:

![Eshu Console Atlas workspace in Fixtures demo mode showing the 420-repository synthetic fleet, the Blast Graph for checkout-api connecting repository, Kubernetes deployment, RDS database, downstream services, CVE, and on-call schedule, and the right-hand Inspector Drawer with a truth-labeled provenance chain](../assets/console-home.png)

!!! warning "Local development only"
    This guide uses the default local Compose stack (`compose/docker-compose.yaml`).
    It binds host ports to `127.0.0.1` by default, uses placeholder passwords,
    and ships a fixed, publicly known all-zero `ESHU_AUTH_SECRET_ENC_KEY`.
    Never use it in production. For a shared service, use the
    [Helm quickstart](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/kubernetes/helm-quickstart.md).

## Prerequisites

- Docker with Compose v2.
- A local checkout of [eshu-deploy](https://github.com/eshu-hq/eshu-deploy)
  (for the Compose files under `compose/`), plus a local checkout of
  [eshu-console](https://github.com/eshu-hq/eshu-console) for the Console
  (and optionally the CLI or building backend images from source with
  `compose/docker-compose.neo4j.yml` from an `eshu` checkout).
- Node.js and npm, at the version the `eshu-console` repository pins.
- Optionally, a Go toolchain matching `go/go.mod` if you want to retrieve the
  bootstrap credential with the CLI instead of reading it from the startup
  logs (see [Step 3](#step-3-retrieve-the-bootstrap-admin-credential)).

## Step 1: Start the stack

From your [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) checkout, point
Compose at the default pre-built stack file once, then start it:

```bash
export COMPOSE_FILE=compose/docker-compose.yaml   # lets the bare commands below find the stack
docker compose up
```

To build backend containers from your local `eshu` checkout instead, point
Compose at your `eshu` checkout per the
[eshu-deploy Compose guide](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md),
set `COMPOSE_FILE=compose/docker-compose.neo4j.yml`, and run
`docker compose up --build`.

Keep `COMPOSE_FILE` exported in every terminal where you run `docker compose`
for this guide.

This starts the local Compose stack described in
[Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md):
Postgres, Neo4j (the supported canonical graph backend, see
[Architecture](../architecture.md)), schema migration, workspace setup,
bootstrap indexing, the HTTP API on `http://localhost:8080`, the MCP service
on `http://localhost:8081`, the ingester, the reducer, and the projector. Leave
this terminal running.

## Step 2: Start the Console

In a second terminal, from your `eshu-console` repository root, install
dependencies and start the Console dev server following that repository's
README (`npm install`, then its documented dev command).

The Console dev server proxies `/eshu-api/` to `http://127.0.0.1:8080` by
default, which matches the API port Compose just published — no extra
configuration needed. Open the URL the dev server prints in the terminal
(its default is `http://localhost:5173`).

With nothing saved in browser storage yet, the Console defaults to private
mode pointed at `/eshu-api/` and immediately checks
`GET /api/v0/auth/setup-state`. On a fresh stack this reports
`needs_setup: true`, so the Console shows the first-run setup wizard instead of
a login form.

If you open the Console over plain HTTP from anywhere other than `localhost`,
`127.0.0.0/8`, or `::1`, the session cookie will not persist after login — see
[the insecure-origin note](#insecure-origin-cookie-note) below. `localhost` is
loopback, so the default flow in this guide is unaffected.

## Step 3: Retrieve the bootstrap admin credential

Compose's default and Neo4j-compatibility files ship a fixed, publicly-known,
all-zero `ESHU_AUTH_SECRET_ENC_KEY` placeholder so the stack boots without
extra setup. With `ESHU_AUTH_BOOTSTRAP_MODE` at its default (`generated`), the
`eshu` API service seals a freshly generated one-time
username/password/recovery-code bundle on first boot. Retrieve it one of two
ways.

### Option A: Read the startup log banner

The API process prints the credential to its own stderr exactly once, on the
boot where it generates it:

```bash
docker compose logs eshu | grep -A6 "BOOTSTRAP ADMIN CREDENTIAL"
```

You will see a block like:

```text
================ ESHU BOOTSTRAP ADMIN CREDENTIAL (one-time) ================
username:      admin
password:      <generated>
recovery code: <generated>
Retrieve this again with: eshu initial-credential
This banner will not be shown again. Save these values now.
==============================================================================
```

### Option B: Use the CLI

> **Note:** Core operator commands (`initial-credential`, `reset-initial-credential`, `reopen-setup`) are served by the `eshu-admin` binary (`go/cmd/eshu-admin`); unified CLI examples below write `eshu` as shorthand when referring to the installed operator binary.

If you would rather not scroll logs, or the banner already scrolled past, run
the CLI against the same Postgres the stack uses (host port `15432` by
default, per `compose/docker-compose.yaml`):

```bash
cd go
ESHU_POSTGRES_DSN="postgresql://eshu:change-me@localhost:15432/eshu" \
ESHU_AUTH_SECRET_ENC_KEY="AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" \
go run ./cmd/eshu-admin initial-credential
```

This prints the same `username` / `password` / `recovery code` triple. If your
`.env` overrides `ESHU_POSTGRES_PASSWORD`, use that value instead of
`change-me`. The credential rotates the moment it is successfully claimed in
the wizard below, so `eshu initial-credential` only ever returns a value
before that first claim. After that, `eshu reset-initial-credential`
generates a fresh break-glass credential, but it does not reopen setup (see
[the setup seal](#the-setup-seal-is-permanent)).

Save the credential from either option now — it is shown exactly once.

### Option C: Use a setup token instead

If you deploy with Helm, ECS, or another orchestrator where reading a log banner
is awkward, set a pre-shared token in the API container's environment before
first boot and skip the generated credential entirely:

```bash
ESHU_SETUP_TOKEN="<32-or-more-character-random-string>"
# or mount a file and set ESHU_SETUP_TOKEN_FILE=/run/secrets/eshu_setup_token
```

The stock Compose stack in this guide does not forward either variable to the
`eshu` service, so exporting it in your shell does nothing there. To use a token
with Compose, add it to the `eshu` service's `environment:` block (for example
in a Compose override file). The token must be at least 32 characters. With it
set, `GET /api/v0/auth/setup-state` reports `claim_mode: setup_token`, and Step 1
of the wizard asks for the **Setup token** instead of a username and password.

## Step 4: Run the first-run setup wizard

Back in the Console tab, the wizard has four steps:

1. **Claim** — prove you own this deployment with the `username` and one-time
   `password` from Step 3, or with your `ESHU_SETUP_TOKEN`. A wrong or expired
   credential returns an error naming both CLI recovery commands
   (`eshu initial-credential` / `eshu reset-initial-credential`).
2. **Super-user** — choose the super-user's username (it is editable; the
   generated `admin` is only a default) and a password of at least 12
   characters. This replaces the generated one-time password. A default tenant
   and workspace are auto-created and assigned to this account.
3. **Secure** — entering this step generates 10 one-time recovery codes and
   shows them once, with **Copy all** and **Download .txt** controls, and issues
   your owner session with `defer_seal: true`. Alongside them you can
   optionally scan the QR code with an authenticator app and enter a code to
   activate TOTP. Confirm you
   saved them (the checkbox enables **Continue**); losing them before your
   first login can lock you out.
4. **Sign-in** — choose **Local users only**, **Connect GitHub OAuth**, or
   **Connect Okta**, then click **Finish setup**. You can skip SSO here and add
   providers later in Admin ([Step 6](#step-6-connect-an-oidc-identity-provider)).

Step 3 consumes the bootstrap credential. Clicking **Finish setup** in Step 4
calls `POST /api/v0/auth/setup/complete`, which seals setup and lands you on the
dashboard with a browser session (`__Host-eshu_session` / `__Host-eshu_csrf`).

### The setup seal is permanent

Once Step 4 completes, `setup_completed_at` is stamped on the deployment. From
then on `setup-state` reports `needs_setup: false`, and the setup routes return
410. `eshu reset-initial-credential` does not clear the seal; it only
rotates the break-glass password and recovery code for sign-in at `/login`.

To deliberately run the wizard again, an operator needs both an environment
guard and an explicit flag:

```bash
ESHU_AUTH_SETUP_REOPEN=true eshu reopen-setup --confirm
```

Without both, the command refuses and records an audit event. See
[First-Run Setup, Setup Seal, And Branded SSO](../operate/first-run-setup-and-sso.md#break-glass-reopen-setup)
for the follow-up steps.

## Step 5: You're in

You should now be on the Console dashboard at `/`, signed in as the admin
account you just created.

## Step 6: Connect an OIDC identity provider

From the dashboard, open **Admin** in the sidebar, then the
**Identity & Access** panel's **Providers** tab.

1. Click **Add provider** to open the provider drawer.
2. Fill in the OIDC fields:
   - **Issuer** — your IdP's issuer URL (e.g. Okta).
   - **Client ID**
   - **Client secret** — write-only; it is never echoed back after save.
   - **Scopes** — comma-separated, typically `openid, profile, email`.
   - **Group claim** — typically `groups`.
   - Copy the displayed **Redirect URI** and register it as an allowed
     redirect URI in your IdP's app integration before testing.
3. Click **Run test sign-in**. This saves your fields as a draft provider
   config and calls `POST /api/v0/auth/admin/provider-configs/{id}/test-connection`,
   which validates OIDC discovery/JWKS reachability and that the stored
   secret decrypts to well-formed material. It does not perform a live
   OAuth2 authorization-code round trip — that still requires signing in
   through the redirect flow once.
4. Click **Save**. Save only enables the provider
   (`POST /api/v0/auth/admin/provider-configs/{id}/enable`) when the
   immediately-preceding test passed for the exact fields on screen; editing
   any field after a test invalidates that pass and Save leaves the provider
   as a draft instead.

To brand the sign-in button, also set **Display label** (for example `Okta`)
and **Brand preset** (`github`, `okta`, `oidc`, or `saml`).

The provider now appears in the Providers table with an **active** status
badge. Its branded button (for example **Continue with Okta**, with the brand
icon) appears on the login page at `/` for anyone visiting the default tenant,
with no `?tenant_id` needed. The default tenant comes from
`ESHU_DEFAULT_TENANT_ID` (default `default`), and the button list comes from
`GET /api/v0/auth/providers`. If you turn on `require_sso`, the local form is
hidden on `/` but still reachable at `/?local=1` for break-glass.

If you map an IdP group to the `owner` role, people in that group sign in as
super-users with full admin access. Map only a tightly scoped group; see
[SSO super-user](../operate/first-run-setup-and-sso.md#tokens-sessions-roles-and-grants).
Running SAML from admin-registered providers only (no static SAML JSON) needs
`ESHU_AUTH_SAML_ENABLED=true`.

### Declare providers in a file instead

For repeatable GitOps bring-up (Helm, ECS, or a Compose override that mounts
the file and forwards the variable), set `ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE`
to a JSON or YAML file of providers (secrets as `*_file` references only). The
API reconciles it at startup. The stock Compose stack does not set it. If it is unset, or declares no enabled providers, the
stack simply stays in local-user mode with the account you created in Step 4.
See
[Declarative provider file and local fallback](../operate/first-run-setup-and-sso.md#declarative-provider-provisioning-gitops).

## Alternative: seed a specific admin instead of generating one

If you would rather choose the bootstrap admin's username and password
yourself instead of claiming a generated one, set both before starting the
stack:

```bash
export ESHU_ADMIN_USERNAME="you"
export ESHU_ADMIN_PASSWORD="a-password-you-choose"
docker compose up
```

No data-encryption key is required for this path: the password is hashed, not
sealed, and only the one-time MFA recovery code prints to the startup banner.
The setup wizard in Step 4 still runs to enroll MFA and log you in, but its
claim step is skipped for you — you sign in directly instead
(`ESHU_ADMIN_USERNAME`/`ESHU_ADMIN_PASSWORD`-seeded deployments never see the
"claim" step because there is no separate one-time credential to claim). Set
`ESHU_AUTH_BOOTSTRAP_MODE=sso-only` or `ESHU_AUTH_BOOTSTRAP_MODE=disabled` to
skip local admin seeding entirely for a deployment that only ever signs in
through SSO.

See [Environment Variable Reference](../reference/env-registry/api-and-auth.md#auth) for
every bootstrap-related variable, its default, and its exact accepted values.

## Insecure-origin cookie note

Eshu auto-detects a plain-HTTP loopback origin (`localhost`, `127.0.0.0/8`,
`::1`) and relaxes the session cookie's `Secure` attribute only there, so
local development without TLS still keeps a persistent session. Any other
plain-HTTP origin still gets a `Secure` cookie, which the browser refuses to
store — the session will not persist, and the Console shows a diagnostic
banner rather than a confusing silent sign-out
(`ESHU_AUTH_COOKIE_SECURE`, default `auto`; see
[Environment Variable Reference](../reference/env-registry/api-and-auth.md#api)). If you
need to reach the Console from a non-loopback plain-HTTP address, put a
TLS-terminating tunnel or proxy in front of it, or serve it over HTTPS
directly.

## Troubleshooting

| Symptom | Cause | Fix |
| --- | --- | --- |
| Setup wizard never appears; you see a login form instead | An admin already exists, or `ESHU_AUTH_BOOTSTRAP_MODE` is `sso-only`/`disabled` | Sign in with existing credentials, or connect an OIDC provider from an existing admin session. |
| "That credential is wrong or expired" on the Claim step | The generated credential was already claimed, or `ESHU_AUTH_SECRET_ENC_KEY` changed since it was sealed | Run `eshu reset-initial-credential` (add `--username` if the prior credential cannot be recovered) and retry Step 3/4. |
| "Setup is no longer available" | Setup is sealed (`setup_completed_at` is set), or an identity already exists | Sign in instead. A sealed wizard reopens only with `ESHU_AUTH_SETUP_REOPEN=true eshu reopen-setup --confirm`; `reset-initial-credential` does not reopen it. |
| `reopen-setup` says it is refused | `ESHU_AUTH_SETUP_REOPEN` is not `true` in the CLI's environment, or `--confirm` is missing | Set both and rerun; with `ESHU_POSTGRES_DSN` set, the refusal is audited. |
| Setup token is rejected or ignored | Token shorter than 32 characters, unreadable `ESHU_SETUP_TOKEN_FILE`, or setup already sealed | Use a token of at least 32 characters; the token has no effect after Step 3. |
| Session does not stay signed in | Console reached over a non-loopback plain-HTTP origin | See [Insecure-origin cookie note](#insecure-origin-cookie-note) above. |
| "The provider cannot be enabled: connection test did not pass" | Save was clicked before Run test sign-in passed for the current fields | Click **Run test sign-in** again, confirm it passes, then Save without editing the fields in between. |
| Console shows "Providers unavailable from this source" | The Console is not connected to a live API (demo mode, or the API is unreachable) | Confirm `docker compose ps` shows the `eshu` service healthy and the Console's proxy target matches its published port. |
| GitHub provider shows **active**, but no GitHub button appears and `GET /api/v0/auth/github/login` 404s | An active DB provider alone does not mount the GitHub OAuth route | Set `ESHU_AUTH_GITHUB_ENABLED=true` and restart the API — see [Dashboard browser sessions](../reference/http-api/dashboard-sessions.md) and [Environment Variable Reference](../reference/env-registry/api-and-auth.md#api). |

## Related docs

- [Docker Compose](https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md) — full service table and
  bootstrap admin credential background.
- [Environment Variable Reference](../reference/env-registry.md) — every
  `ESHU_ADMIN_*` and `ESHU_AUTH_*` variable with its default.
- [User Management Runbook](../operate/first-run-setup-and-sso.md#current-boundary-and-public-safe-rules) — identity
  modes, tokens, roles, and audit beyond first-run setup.
- [HTTP API Reference](../reference/http-api.md) — the full `/api/v0/auth/*`
  route table.
- [Helm chart README](https://github.com/eshu-hq/eshu-deploy/blob/main/helm/eshu/README.md)
  — mounting `ESHU_AUTH_SECRET_ENC_KEY_FILE` and
  `ESHU_ADMIN_USERNAME`/`ESHU_ADMIN_PASSWORD_FILE` as Kubernetes Secrets for a
  production deployment.
