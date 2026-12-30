# Dashboard Browser Sessions

Dashboard sessions are separate from explicit bearer tokens for CLI, MCP, and
automation clients. Programmatic clients should continue to send
`Authorization: Bearer ...`; they do not need CSRF headers.

The Console browser flow uses these `/api/v0` routes. Failed store, service, or
generator steps answer fixed messages rather than backend error text (see
[Auth and session route failures](#auth-and-session-route-failures) and
[Identity route failures](#identity-route-failures)).

| Route | Purpose |
| --- | --- |
| `GET /api/v0/auth/providers` | **Public pre-auth, tenant-scoped.** Derives tenant sign-in posture (`query.DeriveAuthPosture`, shared with MCP OAuth discovery): active OIDC/SAML/GitHub providers (`provider_kind`: `oidc`, `saml`, `github`), `local_login_offered` (false under `require_sso`), and `self_service_tokens_offered`. Reads default tenant (`ESHU_DEFAULT_TENANT_ID`, default `default`) when `tenant_id` is absent; never scans across tenants. Returns opaque `provider_config_id`, display label, and `icon_hint` (`oidc`, `saml`, `github`, `okta`). Defaults: `Single sign-on (OIDC)`, `Single sign-on (SAML)`, and built-in `"GitHub"` (`icon_hint: "github"`). Operator `display_label` (<=64 chars, no angle brackets/control chars) and `brand_preset` (`github` on GitHub, `saml` on SAML, `oidc` on OIDC, `okta` on OIDC/SAML) are the only branding returned; no secrets, metadata URLs, IdP hostnames, or org names. `Cache-Control: public, max-age=60`. |
| `GET /api/v0/auth/oidc/login` | Starts backend OIDC Authorization Code login and redirects to the configured provider. |
| `GET /api/v0/auth/oidc/callback` | Completes OIDC login (state/nonce/provider proof), maps external groups to Eshu roles/grants, and issues browser-session cookies. |
| `GET /api/v0/auth/github/login` | Starts backend GitHub OAuth2 login (plain OAuth2, no discovery/ID token/nonce) and redirects to GitHub or GitHub Enterprise Server. |
| `GET /api/v0/auth/github/callback` | Validates state, exchanges code for token, resolves verified primary email and org/team membership from GitHub REST API, denies (audited, no session) callers lacking verified email or active membership in `allowed_orgs`, maps `org/team-slug` via the shared group-to-role resolver, and issues browser-session cookies. |
| `POST /api/v0/auth/browser-session` | Exchanges an authenticated explicit API credential for a browser session. Existing browser sessions cannot mint another. |
| `GET /api/v0/auth/browser-session` | Reads the current browser-session auth context without exposing raw secrets. |
| `DELETE /api/v0/auth/browser-session` | Revokes the current session by hash and clears cookies. Requires `X-Eshu-CSRF`. |
| `PATCH /api/v0/auth/browser-session/context` | Switches active tenant/workspace for an all-scopes browser session. Requires `X-Eshu-CSRF`. |
| `POST /api/v0/auth/local/bootstrap` | Shared-operator setup route creating the first local owner/admin once. Requires admin MFA recovery material. |
| `GET /api/v0/auth/setup-state` | **Public pre-auth.** Reports `{needs_setup, bootstrap_mode}` reflecting whether the generated bootstrap credential (`ESHU_AUTH_BOOTSTRAP_MODE=generated`) remains unconsumed. |
| `POST /api/v0/auth/setup/claim` | **Public pre-auth.** Wizard step 1: verifies one-time bootstrap credential without mutating state (`401` wrong/expired; `410` once any identity exists). |
| `POST /api/v0/auth/setup/admin` | **Public pre-auth.** Wizard step 2: reproves bootstrap credential and sets operator password on the fixed bootstrap tenant/workspace (`410` once any identity exists). |
| `POST /api/v0/auth/setup/mfa` | **Public pre-auth.** Wizard step 3: reproves bootstrap credential, enrolls MFA recovery codes (returned once, never logged/stored cleartext), permanently consumes bootstrap credential (sealing setup routes with `410`), and issues a browser session. |
| `POST /api/v0/auth/local/login` | Public local login. Verifies bcrypt hash; admins require MFA (`totp_code` checked first, else `recovery_code`). Under `require_sso=true`, only admins receive a session (break-glass path). Accounts with `must_change_password=true` receive `must_change_password` status instead of a session until password rotation completes. |
| `GET /api/v0/auth/sign-in-policy` | **Public pre-auth, tenant-scoped.** Compatibility UX hint returning `require_sso` for required `tenant_id` (absent `tenant_id` or read failure defaults to `false`). |
| `POST /api/v0/auth/local/invitations` | All-scopes admin route creating an assignment invite (no open self-signup). |
| `POST /api/v0/auth/local/invitations/accept` | Public invite-acceptance route requiring a valid active invite code to create a non-bootstrap local user. |
| `POST /api/v0/auth/local/users/{user_id}/password` | All-scopes admin route resetting a local password, revoking old credentials, and clearing lockout. |
| `POST /api/v0/auth/local/password/rotate` | **Public pre-session.** Self-service password rotation: reproves `current_password` (plus MFA if active), stores new password, clears `must_change_password`. Required for `ESHU_ADMIN_USERNAME`/`ESHU_ADMIN_PASSWORD[_FILE]`-seeded admins. Returns login session shape (`202` `mfa_required`, `423` `locked`). |
| `POST /api/v0/auth/local/users/{user_id}/mfa-reset` | All-scopes admin route revoking active MFA factors and storing replacement recovery-code hashes. |
| `POST /api/v0/auth/local/users/{user_id}/disable` | All-scopes admin route disabling a user and revoking credentials, MFA factors, and sessions. |
| `POST /api/v0/auth/local/api-tokens` | Self-service `personal` token create bound to caller's own `user_id` (`403` for other users or `service_principal_id`); all-scope admins may create for other users or `service_principal`. Returns `api_token` once; persists hash and optional plaintext non-secret `display_label`. Shared-operator callers must pass `tenant_id` and `workspace_id`. |
| `GET /api/v0/auth/local/api-tokens` | Self-service list of caller's own tokens (`token_id`, `token_class`, `display_label`, timestamps; never hashes or other subjects). |
| `POST /api/v0/auth/local/api-tokens/{token_id}/revoke` | Self-service revoke of owned token (`404` if not owned, no existence leak); all-scope admins may revoke any in tenant/workspace. |
| `POST /api/v0/auth/local/api-tokens/{token_id}/rotate` | Self-service atomic rotate of owned token (carries `display_label` forward; `404` if not owned); all-scope admins may rotate any in tenant/workspace. |
| `POST /api/v0/auth/local/mfa/totp/begin` | Self-service TOTP enrollment: generates and seals shared secret in `pending` factor; returns `otpauth://` URI and base32 secret once. |
| `POST /api/v0/auth/local/mfa/totp/confirm` | Self-service TOTP confirmation: verifies first code against `factor_id` and activates it (wrong code leaves factor pending). |
| `GET /api/v0/auth/local/invitations` | All-scopes admin list of invitations in tenant/workspace (never returns invite code, invitee handle, or inviter identity). |
| `GET /api/v0/auth/admin/role-assignments` | All-scopes admin list of role assignments in tenant/workspace, optionally filtered by `user_id`. |
| `GET /api/v0/auth/admin/roles` | All-scopes admin list of tenant roles and capability grants (no role key or scope hashes). |
| `GET /api/v0/auth/admin/idp-providers` | All-scopes admin list of tenant identity providers (config id, kind, status only). |
| `GET /api/v0/auth/admin/provider-configs` | All-scopes admin list of merged DB and env/file provider configs (env authoritative; colliding DB rows set `shadowed_by_environment=true`). Never returns secrets (only `has_secret`, `secret_fingerprint`, `key_id`). |
| `GET /api/v0/auth/admin/provider-configs/{provider_config_id}` | All-scopes admin read of non-secret provider `configuration` (OIDC issuer/client_id/scopes/group_claim; SAML metadata_url/entity_id/group_attribute/service_provider_entity_id/service_provider_acs_url; GitHub client_id/base_url/api_base_url/scopes/allowed_orgs). |
| `GET /api/v0/auth/admin/provider-configs/{provider_config_id}/revisions` | All-scopes admin revision history, newest first (`has_secret` only). |
| `GET /api/v0/auth/admin/idp-group-mappings` | All-scopes admin paged list (up to 500 per page) in opaque `mapping_ref` order (`after_ref` from `next_after_ref` until `truncated=false`). Unnormalized cursor: non-64-hex `after_ref` or bad query returns `400`. Never returns external group hash. |
| `GET /api/v0/auth/admin/api-tokens` | All-scopes admin list of all generated API tokens in tenant/workspace (no token hashes). |
| `GET /api/v0/auth/admin/audit/events` | All-scopes admin list of governance audit events (`event_type`, `decision`, `reason_code`, `occurred_after`/`occurred_before`, `limit`). Own-tenant for tenant admin; all-tenant (plus unattributed global events) for shared operator. |
| `GET /api/v0/auth/admin/audit/summary` | All-scopes admin aggregate governance audit counts, scoped identically to `/audit/events`. |
| `POST /api/v0/auth/local/invitations/{invite_id}/revoke` | All-scopes admin idempotent soft-revoke of pending invitation (never echoes invite code; audited). |
| `POST /api/v0/auth/admin/role-assignments` | All-scopes admin idempotent upsert granting an active role to an active tenant member (`400` unknown role/non-member; audited). |
| `POST /api/v0/auth/admin/role-assignments/revoke` | All-scopes admin idempotent revoke of an active role assignment (audited). |
| `POST /api/v0/auth/admin/idp-group-mappings` | All-scopes admin idempotent upsert hashing `external_group` server-side (also serves GitHub `"org/team-slug"`). Returns opaque `mapping_ref` (audited). |
| `DELETE /api/v0/auth/admin/idp-group-mappings/{mapping_ref}` | All-scopes admin idempotent delete by 64-hex SHA-256 `mapping_ref` (legacy 32-hex MD5 ref returns `409`; refresh from list first; audited). |
| `POST /api/v0/auth/admin/provider-configs` | All-scopes admin create of DB provider config in `draft` with write-only sealed secret (`client_secret` for OIDC/GitHub, `sp_private_key`/`sp_certificate` for SAML; GitHub requires non-empty `allowed_orgs`; audited). |
| `POST /api/v0/auth/admin/provider-configs/{provider_config_id}` | All-scopes admin create of new active revision; full write-only secret must be resupplied (audited). |
| `POST /api/v0/auth/admin/provider-configs/{provider_config_id}/revert` | All-scopes admin idempotent revert to prior revision, restoring its sealed secret automatically (audited). |
| `POST /api/v0/auth/admin/provider-configs/{provider_config_id}/enable` | All-scopes admin enable: re-runs synchronous test-connection before activating; returns `400` if login-required fields are missing (`redirect_url` for OIDC/GitHub; `service_provider_entity_id`, `service_provider_acs_url`, or inline `metadata_xml` for SAML; audited). |
| `POST /api/v0/auth/admin/provider-configs/{provider_config_id}/disable` | All-scopes admin idempotent transition from `active` to `draft` (audited). |
| `POST /api/v0/auth/admin/provider-configs/{provider_config_id}/test-connection` | All-scopes admin validation of OIDC discovery/JWKS, SAML IdP metadata, or GitHub API reachability plus secret decryption (no interactive browser round trip; audited). |
| `GET /api/v0/auth/admin/sign-in-policy` | All-scopes admin read of full sign-in policy including `sso_admin_verified_at` and `sso_admin_verified_provider_config_id`. |
| `PATCH /api/v0/auth/admin/sign-in-policy` | All-scopes admin partial update; `require_sso=true` rejected with `400` unless an `active` provider config exists AND `sso_admin_verified_at` is set (break-glass local admin always stays reachable; audited). |
| `POST /api/v0/auth/local/break-glass` | Shared-operator route enabling one audited, time-boxed break-glass window (disabled by default). |
| `POST /api/v0/auth/local/break-glass/session` | Public recovery route issuing a browser session only for an active, unexpired break-glass code. |
| `GET /api/v0/auth/saml/providers/{provider_id}/metadata` | Public SAML service-provider metadata. |
| `GET /api/v0/auth/saml/providers/{provider_id}/login` | Starts SP-initiated SAML login (stores RelayState hash, redirects to IdP; optional same-origin `return_to`, discarding absolute/protocol-relative URLs). |
| `POST /api/v0/auth/saml/providers/{provider_id}/acs` | Completes SAML POST binding after RelayState, signature, replay, clock, NameID, and group-claim checks (`201` JSON session or `303` redirect to stored same-origin path). |

## Provider activation, cookies, and governance posture

- **GitHub DB providers:** require `ESHU_AUTH_GITHUB_ENABLED=true` at API startup (unless `ESHU_AUTH_GITHUB_CONFIG_FILE` is set); otherwise `GET /api/v0/auth/github/login` returns `404` even with an active DB provider.
- **OIDC login and refresh:** enabled via operator-managed OIDC config file. Callback verifies metadata/JWKS, state, nonce, redirect URI, and subject claims; missing/expired/revoked group mappings deny login. Stale sessions past `ESHU_AUTH_OIDC_SESSION_REFRESH_WINDOW` are revoked. When `ESHU_AUTH_OIDC_SESSION_REFRESH_ENABLED=true`, a background worker runs every `ESHU_AUTH_OIDC_SESSION_REFRESH_INTERVAL` scanning up to `ESHU_AUTH_OIDC_SESSION_REFRESH_BATCH_SIZE` stale OIDC sessions per pass, extending or revoking against the authorization snapshot (deferring on provider/store errors and emitting `eshu_auth_oidc_session_refresh_*` metrics). Sessions carry `role_ids` for UI/audit while filtering uses `allowed_scope_ids` and `allowed_repository_ids`.
- **SAML SSO:** enabled by `ESHU_SAML_PROVIDERS_JSON`, `ESHU_AUTH_SAML_ENABLED=true` (DB-backed providers; needs secret encryption key), or both; `ESHU_AUTH_SAML_ENABLED=false` disables SAML even when JSON is set, and unparsable values fail startup. Env entries shadow colliding DB `provider_config_id` rows (`shadowed_by_environment`). DB `external_saml` configs require `service_provider_entity_id`, `service_provider_acs_url`, and `metadata_xml`, decrypting `sp_private_key`/`sp_certificate` only in the `samlauth` path. Raw assertions, NameIDs, groups, and secrets are never persisted or exposed; only hashes are stored.
- **Session cookies and CSRF:**
  - `__Host-eshu_session`: raw session secret (`HttpOnly`, `Secure`, `SameSite=Strict`, `Path=/`); server stores only SHA-256 hash.
  - `__Host-eshu_csrf`: browser-readable CSRF secret (`Secure`, `SameSite=Strict`, `Path=/`); unsafe cookie-authenticated requests require `X-Eshu-CSRF` matching the session hash (`403` otherwise).
  - Sessions enforce idle (refreshed on use) and absolute expiry. Workspace switching requires an all-scopes browser session.
  - Local identity routes store only hashes/credential handles; bootstrap and break-glass enablement require the shared operator bearer token.
- **All-scope governance mode:** under `ESHU_GOVERNANCE_MODE` unset, `local_no_policy`, or `hosted_single_tenant`, tenant-and-workspace-bound all-scopes sessions/bearers are admitted on grant-filtered data/status/`POST /api/v0/ask` routes; `hosted_multi_tenant` and unrecognized modes fail closed with `403`. Identity/admin routes under `/api/v0/auth/` and static catalog/reshape routes skip this check. Bearers never widen past the scoped-route allowlist. On `mcp-server` (`GET /sse`, `POST /mcp/message`), the refusal lands on handshake for bearers only (no browser-session resolver is wired). See [Hosted Governance](../../operate/hosted-governance.md).

## Auth and session route failures

The SAML, OIDC, GitHub, browser-session, first-run setup, discovery, admin
sign-in policy, and profile routes answer failed store, service, or generator
steps with a fixed `500` message, never backend error text. The backend error
is recorded on the request span as an `exception` event with span status Error.
A client cancel (`context.Canceled` on a canceled request context) answers `499`
with the same fixed message, Unset span status, and `eshu.request.client_canceled`
(not documented in OpenAPI; see [Failed and canceled query reads](../telemetry/traces.md#failed-and-canceled-query-reads)).
Steps failing without an error (empty relay-state/session hash, SAML principal
missing tenant/workspace, empty redirect URL) and contextless generator/render
failures always answer `500`. These routes use the PostgreSQL writer (no
reader-fence `503`). Existing `400`/`401`/`403`/`404`/`409`/`410` and
unwired-store `503` answers stay unchanged; failed SAML assertions and
wrong/expired/consumed setup credentials keep uniform `401` responses. OIDC and
GitHub services classify state-store, code-exchange, identity, and grant errors
as `503`/`400`/`403`; unclassified errors answer `500`/`499`. Public
`GET /api/v0/auth/sign-in-policy` keeps its fail-open `200` (`require_sso=false`).

### SAML, SSO, and browser-session fixed messages

| Route and failed step | Fixed message |
| --- | --- |
| `GET /api/v0/auth/saml/providers/{provider_id}/metadata` — provider lookup | `failed to load saml provider` |
| `GET /api/v0/auth/saml/providers/{provider_id}/metadata` — metadata render | `failed to render saml metadata` |
| `GET /api/v0/auth/saml/providers/{provider_id}/login` — provider lookup | `failed to load saml provider` |
| `GET /api/v0/auth/saml/providers/{provider_id}/login` — relay state / empty hash | `failed to create saml request` |
| `GET /api/v0/auth/saml/providers/{provider_id}/login` — AuthnRequest build | `failed to build saml request` |
| `GET /api/v0/auth/saml/providers/{provider_id}/login` — request store write | `failed to persist saml request` |
| `POST /api/v0/auth/saml/providers/{provider_id}/acs` — provider lookup | `failed to load saml provider` |
| `POST /api/v0/auth/saml/providers/{provider_id}/acs` — request consume | `failed to consume saml request` |
| `POST /api/v0/auth/saml/providers/{provider_id}/acs` — replay key reserve | `failed to reserve saml replay key` |
| `POST /api/v0/auth/saml/providers/{provider_id}/acs` — principal resolve | `failed to resolve saml principal` |
| `POST /api/v0/auth/saml/providers/{provider_id}/acs` — principal missing tenant/workspace | `saml principal resolved without tenant or workspace` |
| `POST /api/v0/auth/saml/providers/{provider_id}/acs` — session secret/write | `failed to create browser session` |
| `POST /api/v0/auth/browser-session` — secret generation, empty hash, write | `failed to create browser session` |
| `DELETE /api/v0/auth/browser-session` — revoke | `failed to revoke browser session` |
| `PATCH /api/v0/auth/browser-session/context` — workspace switch | `failed to switch browser session workspace` |
| `GET /api/v0/auth/sessions` — session list | `failed to list browser sessions` |
| `GET /api/v0/auth/oidc/login` — login service error | `oidc login failed` |
| `GET /api/v0/auth/oidc/login` — no redirect URL | `oidc login did not return a redirect URL` |
| `GET /api/v0/auth/oidc/callback` — login service error | `oidc login failed` |
| `GET /api/v0/auth/oidc/callback` — session issuance | `failed to create browser session` |
| `GET /api/v0/auth/github/login` — login service error | `github login failed` |
| `GET /api/v0/auth/github/login` — no redirect URL | `github login did not return a redirect URL` |
| `GET /api/v0/auth/github/callback` — login service error | `github login failed` |
| `GET /api/v0/auth/github/callback` — session issuance | `failed to create browser session` |

### First-run setup, discovery, sign-in policy, and profile fixed messages

| Route and failed step | Fixed message |
| --- | --- |
| `GET /api/v0/auth/setup-state` — setup state read | `failed to determine setup state` |
| `POST /api/v0/auth/setup/claim`, `/admin`, `/mfa` — setup-open check | `failed to determine setup state` |
| `POST /api/v0/auth/setup/claim`, `/admin`, `/mfa` — bootstrap credential check (store or missing decryption key) | `failed to verify bootstrap credential` |
| `POST /api/v0/auth/setup/admin`, `/mfa` — owner resolve | `failed to resolve setup owner` |
| `POST /api/v0/auth/setup/admin` — credential id or password write | `failed to set administrator password` |
| `POST /api/v0/auth/setup/mfa` — recovery-code generation | `failed to generate recovery codes` |
| `POST /api/v0/auth/setup/mfa` — MFA factor id or completion (session issuance uses `failed to create local identity session`) | `failed to complete setup` |
| `GET /api/v0/auth/providers` — provider list | `failed to list login providers` |
| `GET /.well-known/oauth-protected-resource` (and path-suffixed) — provider list | `failed to derive auth posture` |
| `GET /api/v0/auth/admin/sign-in-policy` — policy read | `failed to read sign-in policy` |
| `PATCH /api/v0/auth/admin/sign-in-policy` — policy write | `failed to update sign-in policy` |
| `GET /api/v0/auth/profile` — MFA status read | `failed to fetch mfa status` |

### Mutation behavior and audit trail on `499`

A `499` means only that the client disconnected; a write in progress may still
have committed:

- **SAML login / logout / workspace switch / setup admin / sign-in policy update:** safe to retry (unused AuthnRequest expires in 5 min; logout retry returning `401` means already revoked; policy update is an idempotent upsert).
- **SAML ACS / OIDC & GitHub callbacks / browser-session:** one-time AuthnRequest or login state is spent before session write, so retries return `401`/`403` (restart login). A committed session whose secret never reached the client is unusable.
- **Setup MFA:** session cookie is issued before atomic recovery-code write and bootstrap consumption. A cancel during commit can seal setup (`410` on retry) without showing recovery codes; run `eshu reset-initial-credential` (on the `eshu-admin` binary; see [User management runbook](../../operate/first-run-setup-and-sso.md#current-boundary-and-public-safe-rules)).
- **Audit trail on `499`:** SAML ACS, SSO callbacks, setup credential/owner checks, and sign-in policy updates append governance audits on the request context; a canceled context rejects the append. Sign-in policy updates log `governance audit append failed` at ERROR; SAML, SSO callbacks, and setup audits discard append errors without logging.

## Identity route failures

The identity admin, provider-config, and local identity routes follow the same
fixed-message `500`/`499` contract (writer store, except `/admin/audit/events`
and `/admin/audit/summary`, which read through the guarded PostgreSQL reader
and map stale/timed-out readers to retryable `503` with `Retry-After` and
`audit.events.list` / `audit.summary.read`; see
[Admin audit reads](selector-and-read-failures.md#status-and-evidence-route-failures)).
Classified provider-config write errors keep `409` (duplicate/revision change),
`404` (unknown revision), `400` (kind mismatch / env-managed), and `503`
(encryption unconfigured).

| Route and failed step | Fixed message |
| --- | --- |
| `GET /api/v0/auth/local/invitations` — invitation read | `failed to list invitations` |
| `GET /api/v0/auth/admin/role-assignments` — assignment read | `failed to list role assignments` |
| `GET /api/v0/auth/admin/roles` — role read | `failed to list roles` |
| `GET /api/v0/auth/admin/idp-providers` — provider read | `failed to list idp providers` |
| `GET /api/v0/auth/admin/idp-group-mappings` — mapping read | `failed to list idp group mappings` |
| `GET /api/v0/auth/admin/api-tokens` — token read | `failed to list api tokens` |
| `GET /api/v0/auth/admin/audit/events` — audit read | `failed to list audit events` |
| `GET /api/v0/auth/admin/audit/summary` — audit summary | `failed to summarize audit events` |
| `POST /api/v0/auth/local/invitations/{invite_id}/revoke` — revoke | `failed to revoke invitation` |
| `POST /api/v0/auth/admin/role-assignments` — grant | `failed to grant role assignment` |
| `POST /api/v0/auth/admin/role-assignments/revoke` — revoke | `failed to revoke role assignment` |
| `POST /api/v0/auth/admin/idp-group-mappings` — create | `failed to create idp group mapping` |
| `DELETE /api/v0/auth/admin/idp-group-mappings/{mapping_ref}` — delete | `failed to delete idp group mapping` |
| `GET /api/v0/auth/admin/provider-configs` — list | `failed to list provider configs` |
| `GET /api/v0/auth/admin/provider-configs/{provider_config_id}` — single config read | `failed to read provider config` |
| `GET /api/v0/auth/admin/provider-configs/{provider_config_id}/revisions` — revision list | `failed to list provider config revisions` |
| `POST /api/v0/auth/admin/provider-configs` — id generation | `failed to generate provider config id` |
| Provider config create or update — revision id generation | `failed to generate provider config revision id` |
| Provider config create, update, revert, enable, or disable — store write | `failed to write provider config` |
| `POST /api/v0/auth/admin/provider-configs/{provider_config_id}/test-connection` — tester | `connection test failed to run` |
| `POST /api/v0/auth/local/bootstrap` — identifier generation | `failed to create local identity bootstrap` |
| `POST /api/v0/auth/local/invitations` — identifier generation | `failed to create local identity invitation` |
| `GET /api/v0/auth/local/api-tokens` — token read | `failed to list api tokens` |
| `POST /api/v0/auth/local/api-tokens` — user lookup / token generation | `failed to create local identity api token` |
| `POST /api/v0/auth/local/api-tokens/{token_id}/rotate` — token generation | `failed to rotate local identity api token` |
| `POST /api/v0/auth/local/mfa/totp/begin` — user lookup / secret / factor / URI | `failed to begin totp enrollment` |
| `POST /api/v0/auth/local/mfa/totp/confirm` — user lookup | `failed to confirm totp enrollment` |
| Local login, break-glass session, password rotation, setup wizard — session issuance | `failed to create local identity session` |

On a `499` for admin identity or provider-config writes, re-read the affected
list before retrying (grants, revokes, and mapping writes are idempotent).
Canceled writes reject the governance audit append (`governance audit append
failed` ERROR log) and leave no success audit if the write committed.
