<!-- docs-catalog
title: First-Run Setup, Setup Seal, And Branded SSO
description: Operator reference for the 4-step setup wizard, the permanent setup seal and break-glass reopen, branded SSO login on the default tenant, SSO super-user roles, and declarative provider reconciliation.
type: operate
audience: operator
entrypoint: false
landing: false
-->

# First-run setup, setup seal, and branded SSO

This page explains how an Eshu deployment goes from an empty database to a
signed-in super-user, how that first-run path is sealed afterward, and how SSO
providers appear on the login page. It complements the
[User Management Runbook](user-management-runbook.md), which covers identity
modes, tokens, sessions, and audit, and the step-by-step
[Console First Five Minutes](../getting-started/console-first-five-minutes.md)
walkthrough.

Hostnames, organization names, and ids here are placeholders such as
`eshu.example.com`, `idp.example.com`, and `example-org`. Keep real secrets,
recovery codes, and setup tokens out of tickets, logs, and proof summaries.

## The 4-step setup wizard

On a fresh deployment `GET /api/v0/auth/setup-state` returns
`needs_setup: true`, and the Console shows a four-step wizard instead of a login
form.

| Step | Title | What you do |
| --- | --- | --- |
| 1 | Claim | Prove you own the deployment with the generated one-time bootstrap credential or with a pre-shared setup token. |
| 2 | Super-user | Choose the super-user username (editable, not fixed) and a password of at least 12 characters. |
| 3 | Secure | Entering this step generates 10 one-time recovery codes and shows them once (**Copy all** or **Download .txt**); the owner session is issued with `defer_seal: true`. You can also scan a TOTP QR code with an authenticator app and enter a code to activate it, but that part is optional. A confirmation checkbox enables **Continue**. |
| 4 | Sign-in | Pick **Local users only**, **Connect GitHub OAuth**, or **Connect Okta**, then click **Finish setup**, which calls `POST /api/v0/auth/setup/complete`. |

The setup-state response also reports `claim_mode`, which tells the Console
which Step 1 form to show:

| `claim_mode` | Meaning |
| --- | --- |
| `generated_credential` | Claim with the one-time username and password from the startup log banner or `eshu admin initial-credential`. |
| `setup_token` | A setup token is configured; claim with it. |
| `sealed` | Setup is permanently complete; see [the seal](#the-permanent-setup-seal). |

Step 3 generates the recovery codes and consumes the bootstrap credential, but
it does not seal setup. Steps 1 to 3 then return `409 Conflict`, while
`setup-state` keeps reporting `needs_setup: true` until Step 4 completes. Once
Step 4 seals setup (`setup_completed_at` is recorded), those routes return
`410 Gone`. If you reload the Console after
Step 3 while still signed in as the new super-user, it resumes at Step 4.

### Claim with a setup token

Orchestrators that cannot hand an operator a log banner (Helm, ECS, Nomad) can
pre-share a token instead. Set it in the environment of the API container; the
variable must actually reach that process, so a Docker Compose stack needs it
added to the `eshu` service's `environment:` block (the stock Compose files
do not forward it):

```bash
export ESHU_SETUP_TOKEN="<32-or-more-character-random-string>"
# or, for a secrets manager mount:
export ESHU_SETUP_TOKEN_FILE=/run/secrets/eshu_setup_token
```

- The token must be at least 32 characters after trimming. Empty,
  whitespace-only, short, or unreadable values fail closed.
- `ESHU_SETUP_TOKEN_FILE` takes precedence when both are set.
- The token is compared in constant time and works only while the first-run
  steps are open. It has no effect once Step 3 consumes the bootstrap credential
  or setup is sealed.
- With a token configured, `claim_mode` is `setup_token` and Step 1 asks for
  **Setup token** instead of the one-time credential.

The variables are listed in the
[environment variable reference](../reference/env-registry/api-and-auth.md).

## The permanent setup seal

Completing Step 4 stamps `setup_completed_at` on the bootstrap credential row.
That stamp is a permanent seal:

- `GET /api/v0/auth/setup-state` reports `needs_setup: false` and
  `claim_mode: sealed`.
- The setup routes (`/api/v0/auth/setup/claim`, `/admin`, and `/mfa`) return
  `410 Gone`, with or without a setup token.
- `eshu admin reset-initial-credential --username <name>` rotates the
  break-glass password and recovery code, but it does not clear
  `setup_completed_at`. After a reset, setup-state still says
  `needs_setup: false` and the routes still return 410. Use the printed
  credential to sign in at `/login`, not to re-run the wizard.
- `POST /api/v0/auth/setup/complete` needs an owner (all-scope) session. It
  returns 401 or 403 for other callers, 409 on a concurrent completion race, and
  410 once sealed.

The pre-auth endpoints `GET /api/v0/auth/setup-state` and
`GET /api/v0/auth/providers` return only an allowlisted set of fields.

### Break-glass: reopen setup

Reopening setup is a deliberate, audited recovery step. It needs an environment
guard and an explicit flag, and the CLI reads the guard from its own process
environment:

```bash
ESHU_AUTH_SETUP_REOPEN=true eshu admin reopen-setup --confirm
```

- Without `ESHU_AUTH_SETUP_REOPEN=true`, or without `--confirm`, the command
  refuses. When `ESHU_POSTGRES_DSN` is set, a refusal records a
  `setup_reopen_denied` governance audit event.
- With both, it clears `setup_completed_at` and records a `setup_reopened`
  audit event.
- If no setup token is configured, run
  `eshu admin reset-initial-credential --username <current-username>` next to
  issue a fresh bootstrap credential, then finish in the `/setup` wizard. Do not
  sign in at `/login` with that credential first: `/login` consumes and
  re-seals it.
- Unset `ESHU_AUTH_SETUP_REOPEN` afterward. It guards one operation and is not
  a standing setting.

## Branded SSO login on `/`

Visitors no longer need `?tenant_id=...` to see SSO buttons. The login page on
`/` calls `GET /api/v0/auth/providers` for the default tenant, set by
`ESHU_DEFAULT_TENANT_ID` (default `default`). An explicit `tenant_id` still
scopes the request for multi-tenant deployments.

Each provider in the response carries `provider_config_id`, `display_label`,
`provider_kind`, and `icon_hint` (`oidc`, `saml`, `github`, or `okta`). The
Console renders one button per provider, such as **Continue with GitHub** or
**Continue with Okta**, with the matching brand icon.

Set branding per provider in **Admin -> Identity & Access -> Providers**
(**Display label** and **Brand preset**) or in the declarative file:

| Field | Rule |
| --- | --- |
| `display_label` | At most 64 characters, no angle brackets or control characters. |
| `brand_preset` | `github` (GitHub providers only), `okta` (OIDC or SAML), `oidc` (OIDC only), `saml` (SAML only). |

An OIDC or SAML provider with no branding uses the generic label
`Single sign-on (OIDC)` or `Single sign-on (SAML)`. The pre-auth response never
includes secrets, metadata URLs, IdP hostnames, or organization names.

When a tenant enables `require_sso`, the local username/password form is hidden
on `/` (`local_login_offered: false`) and the branded buttons stay. Break-glass
local sign-in remains reachable at `/?local=1`.

### DB-only SAML

Static SAML provider JSON is not required. To run SAML from admin-registered,
DB-backed provider configs alone, set:

```bash
export ESHU_AUTH_SAML_ENABLED=true
```

DB-backed providers also need `ESHU_AUTH_SECRET_ENC_KEY` so sealed secrets can
be resolved. `ESHU_AUTH_SAML_ENABLED=false` disables SAML even when static SAML
JSON is present. GitHub providers separately need `ESHU_AUTH_GITHUB_ENABLED=true`
to mount the GitHub OAuth route.

## SSO super-user through DB-backed role mappings

Eshu seeds these built-in roles: `owner`, `tenant_admin`, `developer`,
`operator`, `auditor`, `security_analyst`, and `sensitive_data_reader`. A DB-backed mapping from a GitHub
team (`example-org/platform-team`) or an OIDC group (`Eshu Admins`) to the
`owner` role gives the signed-in session `AllScopes: true`. That user sees the
**Admin** navigation, and the admin APIs return 200. A mapping to a non-owner
role such as `developer` grants no admin access: that role's catalog grants are
`ask.search.run`, `docs.semantic.read`, `repository.content.read`, and
`service.runtime.read`, so admin routes show access denied and the admin API
returns 403.

Treat an `owner` mapping as a super-user grant. Scope the IdP group tightly and
review its membership like any other privileged group. Only a matching mapping
grants a role; an IdP login with no matching group gets no admin rights.

## Declarative provider file and local fallback

For GitOps, set `ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE` to a JSON or YAML
document. Both API binaries reconcile it into active DB-backed provider configs
at startup, so branded buttons and `owner` mappings exist on a fresh cluster
without anyone opening the Admin UI. Supported kinds, field names, and the full
operator rules are in
[Declarative provider provisioning](user-management-runbook.md#declarative-provider-provisioning-gitops).

A two-provider example:

```json
{
  "providers": [
    {
      "provider_config_id": "pc_declared_github",
      "provider_kind": "github",
      "display_label": "GitHub",
      "brand_preset": "github",
      "allowed_orgs": ["example-org"],
      "client_id": "Iv1.example",
      "client_secret_file": "/run/secrets/github_client_secret",
      "group_role_mappings": [
        { "external_group": "example-org/platform-team", "role_id": "owner" }
      ]
    },
    {
      "provider_config_id": "pc_declared_okta",
      "provider_kind": "oidc",
      "display_label": "Okta",
      "brand_preset": "okta",
      "issuer": "https://idp.example.com/oauth2/default",
      "client_id": "<client-id>",
      "client_secret_file": "/run/secrets/okta_client_secret",
      "group_claim": "groups",
      "group_role_mappings": [
        { "external_group": "Eshu Admins", "role_id": "owner" }
      ]
    }
  ]
}
```

Secrets are only `*_file` references. Inline secrets, unknown fields, and
mappings to a role that is not active in the tenant fail startup closed.

To cut a provider off during an incident, set `enabled: false` on its entry and
restart. An active provider moves to draft at that boot, which stops sign-in
through it, and the change is recorded as a `declarative_provider_disabled`
governance audit event. The entry needs only `provider_config_id` and
`provider_kind`, so you can also unmount its secret files in the same change.
A repeat boot with the same file writes nothing. Setting `enabled: true` again
re-enables the provider and re-applies its branding and mappings.

Local-only fallback: if `ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE` is unset, or the
document has no enabled providers and nothing active to disable, reconciliation
is a clean no-op. The deployment keeps running in local-user mode with the setup wizard, the
super-user you created, and the invitation flow unchanged. No provider buttons
appear on `/` until an admin adds one. Reconciliation writes only the declared
provider configs and their group mappings, and it never touches providers the
file does not declare.

## Browser auth E2E gate

`npm run console:e2e:auth` (driven by `scripts/run-auth-e2e.sh`) exercises these
flows against a live stack: the wizard, the seal surviving
`reset-initial-credential`, the refused and accepted `reopen-setup` paths,
branded buttons on `/`, owner mappings giving a super-user session, declarative
reconciliation or the local fallback, and allowlisted pre-auth responses. The
setup-token and declarative-file proofs depend on how the stack was started;
the header of `scripts/run-auth-e2e.sh` lists the optional switches.

## Related docs

- [User Management Runbook](user-management-runbook.md)
- [MCP Client Authentication](mcp-client-auth.md)
- [Dashboard browser sessions](../reference/http-api/dashboard-sessions.md)
- [Environment Variable Reference](../reference/env-registry/api-and-auth.md)
