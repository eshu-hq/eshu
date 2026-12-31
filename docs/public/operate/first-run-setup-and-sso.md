<!-- docs-catalog
title: First-Run Setup, Setup Seal, And Branded SSO
description: Operator reference for the 4-step setup wizard, the permanent setup seal and break-glass reopen, user management, branded SSO and GitOps providers, tokens, RBAC, SAML advisory notes, and hosted security posture.
type: operate
audience: operator
entrypoint: false
landing: false
-->

# First-Run Setup, User Management, Branded SSO, and Hosted Security Posture

Use this runbook when preparing or operating Eshu fresh-deployment bootstrap, user management, identity federation (Local, OIDC, SAML, GitHub, optional brokers), dashboard sessions, API/MCP tokens, roles and grants, SAML verifier hardening, hosted security posture, and auth audit/revocation proof. Complements [Console First Five Minutes](../getting-started/console-first-five-minutes.md) and [MCP Client Authentication](mcp-client-auth.md).

## Current Boundary and Public-Safe Rules

The implementation is intentionally staged. Do not describe unshipped lanes as enforcing until their runtime slices land.

| Surface | Current operator posture |
| --- | --- |
| Shared API/MCP bearer token | Available for local development, bootstrap, and compatibility; not a tenant boundary. Move teams to scoped or identity-backed tokens before claiming isolation ([MCP Client Auth](mcp-client-auth.md#shared-key-warning)). |
| Generated personal/service-principal tokens | API and MCP resolve hash-only `identity_token_metadata` rows via active subjects, role assignments, and repo/source-scope targets. All-scope admins create, revoke, and rotate tokens via the local identity admin API; raw bearer values return once, only SHA-256 hashes persist, and lookups update last-used metadata. |
| MCP client onboarding | `eshu mcp setup` is posture-aware: it detects per-user token vs. SSO and prints the matching client snippet, never a raw secret. |
| Scoped API/MCP tokens | `ESHU_SCOPED_TOKENS_FILE` maps bearer-token SHA-256 hashes to tenant, workspace, repository, and source-scope grants (hash-only, optional, checked after generated identity tokens). |
| Browser sessions | `POST /api/v0/auth/browser-session` exchanges an explicit API credential for `__Host-eshu_session`; unsafe cookie-authenticated requests require `X-Eshu-CSRF`. |
| Identity schema | Additive tables model users, provider configs, MFA handles, memberships, roles, grants, sessions, service principals, and token metadata using opaque IDs, hashes, and credential handles. |
| Roles, grants, and audit | The v1 authorization catalog defines roles, permission families, data classes, and bootstrap-owner posture; hosted governance audit stores validation-safe fields and exposes aggregate status plus an auth-audit/revocation proof gate. |

**Public-safe boundary:** Never put raw API tokens, session cookies, CSRF secrets, recovery codes, provider keys, client secrets, private keys, signed URLs, cloud credentials, private hostnames/tenant/workspace/repo names, local paths, raw OIDC tokens/claims/JWKS, SAML assertions/attributes, provider responses, prompts, personal identifiers, raw emails, or external subjects in docs, issues, PRs, committed values, onboarding artifacts, logs, metrics, status payloads, or proof summaries. Use placeholders (`https://eshu.example.com`, `https://idp.example.com`, `<issuer-url>`, `<client-id>`, `<metadata-url>`, `sha256:<digest>`), aggregate counts, reason codes, event families, role/grant/data-class names, and pass/fail outcomes.

## 4-Step Setup Wizard, Local Identity, and Permanent Seal

Treat Eshu local identity as a real Eshu-owned identity provider, not a demo fallback. On a fresh database, `GET /api/v0/auth/setup-state` returns `needs_setup: true` and `claim_mode` (`generated_credential`, `setup_token`, or `sealed`):

1. **Claim:** Use the one-time bootstrap credential (from the startup banner or `eshu initial-credential` on the `eshu-admin` binary), or a pre-shared `ESHU_SETUP_TOKEN` / `ESHU_SETUP_TOKEN_FILE` (>= 32 trimmed chars; file wins; fails closed if short/empty; must be forwarded into the API container). `ESHU_AUTH_BOOTSTRAP_MODE` controls seeding: default `generated` needs `ESHU_AUTH_SECRET_ENC_KEY`; `sso-only` and `disabled` skip local admin seeding; or seed via `ESHU_ADMIN_USERNAME`/`ESHU_ADMIN_PASSWORD`.
2. **Super-user:** Editable username + >= 12-char password.
3. **Secure:** Generates 10 one-time recovery codes (consumes bootstrap credential; steps 1–3 now return `409` while `needs_setup` stays `true`; enroll TOTP).
4. **Sign-in:** Choose Local users, GitHub OAuth, or Okta, then `POST /api/v0/auth/setup/complete` (owner session required).

Step 4 stamps `setup_completed_at` — a **permanent seal**: `setup-state` reports `needs_setup: false` / `claim_mode: sealed`, and `/api/v0/auth/setup/{claim,admin,mfa,complete}` return `410 Gone`. `eshu reset-initial-credential --username <name>` (on the `eshu-admin` binary) rotates the password and recovery-code factor for `/login` without unsealing or clearing a TOTP factor.

**Local identity rules:** Require MFA for admin accounts before activating protected tenants; keep non-admin MFA policy explicit; store credential hashes, MFA handles, and recovery-code hashes only; keep broad self-signup disabled for protected tenants; keep break-glass disabled by default, time-boxed, and audited.

### Break-Glass: Reopen Setup

Reopening a sealed setup wizard is break-glass (run on the `eshu-admin` binary) and audited as `setup_reopened` or `setup_reopen_denied`:

```bash
# Run via the eshu-admin binary (unified CLI examples use `eshu` shorthand):
ESHU_AUTH_SETUP_REOPEN=true eshu reopen-setup --confirm
# If no setup token is set, follow with reset-initial-credential and finish in /setup (do NOT sign in at /login first).
# Unset ESHU_AUTH_SETUP_REOPEN immediately afterward.
```

- **Bootstrap proof:** First-owner created once, admin MFA enforced, bootstrap owner received admin + sensitive-data grants, setup state sealed, zero raw credentials/recovery codes/sessions exported.
- **Break-glass proof:** Disabled by default, time-boxed and operator-authorized, audited with event family/actor class/scope class/decision/reason code/correlation id/timestamp, revocation restores normal access, zero raw identity/token/assertion/provider payloads in public artifacts.

## Branded SSO, DB-Only SAML, and GitOps Providers

- **Branded login on `/`:** Calls `GET /api/v0/auth/providers` for `ESHU_DEFAULT_TENANT_ID` (default `default`; explicit `tenant_id` supported), returning allowlisted fields (`provider_config_id`, `display_label` <= 64 chars without `<`/`>`/control chars, `provider_kind`, `icon_hint`: `oidc`/`saml`/`github`/`okta`; never secrets, URLs, or org names). With `require_sso`, local login hides on `/` (`local_login_offered: false`); break-glass stays at `/?local=1`.
- **DB-only SAML & GitHub:** Set `ESHU_AUTH_SAML_ENABLED=true` + `ESHU_AUTH_SECRET_ENC_KEY` to run DB-backed SAML without static SAML JSON (`false` disables SAML even with static JSON). GitHub requires `ESHU_AUTH_GITHUB_ENABLED=true`.
- **SSO super-user through DB-backed role mappings:** Mapping a GitHub team or OIDC group to built-in `owner` grants `AllScopes: true` (Admin nav + 200 admin APIs); non-owner roles like `developer` receive `403` on admin routes. Unmatched groups get no admin rights.
- **Live browser verification:** Run the auth end-to-end suite in [eshu-e2e](https://github.com/eshu-hq/eshu-e2e) (the former in-tree `console:e2e:auth` harness moved there with the Console extraction).

### Declarative Provider Provisioning (GitOps)

Set `ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE` to a JSON or YAML file so both API binaries reconcile active DB-backed providers at startup (after catalog and bootstrap admin seeding). Secrets are never inline; entries name `*_file` paths sealed under `ESHU_AUTH_SECRET_ENC_KEY`:

```yaml
providers:
  - provider_config_id: pc_okta_oidc
    provider_kind: oidc
    display_label: Okta
    brand_preset: okta
    issuer: https://idp.example.com/oauth2/default
    client_id: <client-id>
    client_secret_file: /run/secrets/okta_client_secret
    group_claim: groups
    group_role_mappings:
      - external_group: Eshu Admins
        role_id: owner
```

Supported kinds: `github` (`allowed_orgs` + `org/team` mapping handles inside `allowed_orgs`), `oidc` (including Okta OIDC), and `saml` (`entity_id`, `metadata_url` or `metadata_xml_file`, `service_provider_entity_id`, `service_provider_acs_url`, `sp_private_key_file`, `sp_certificate_file`). `group_role_mappings` applies to `github`/`oidc` only (SAML resolves via external subjects/memberships; SAML mappings fail startup). `tenant_id`/`workspace_id` default to `default` (align `ESHU_DEFAULT_TENANT_ID`).

`enabled: false` is the incident kill switch: at next boot an active row moves to draft, sign-in stops, and one `declarative_provider_disabled` audit event is written while stored revision, sealed secret, and mappings stay in place (missing/inactive rows are silent no-ops). Disable entries need only `provider_config_id` and `provider_kind` (no secret files or encryption key) and run before enabled entries are validated so a broken sibling cannot block the kill switch. Set `enabled: true` (or omit) to re-enable the revision and re-apply branding/mappings.

Operator rules:
1. Unchanged restarts write nothing (preserving mapping timestamps and expirations); field/secret changes activate a new revision while branding-only changes do not. Fresh DBs in `sso-only`/`disabled` modes seed tenant and roles first.
2. For declared providers the file is authoritative for group mappings (removed mappings drop at next boot). Undeclared providers are untouched; removing a provider from the file does not delete it (use `enabled: false` or Admin UI).
3. Unset file — or nothing enabled and nothing active to disable — is a no-op leaving local-user mode intact.
4. Startup fails closed on unreadable file/secret, missing `ESHU_AUTH_SECRET_ENC_KEY` with enabled providers, inactive target role, unknown fields, or conflicting provider kind/identity (errors name the field/role, never secret contents).
5. Boot-time enable runs no live IdP network probe; prove connectivity with a real sign-in after deploy.

## Generic OIDC, SAML SSO, Okta Proofs, and Optional Brokers

### Generic OIDC

Uses backend Authorization Code flow validating issuer metadata, redirect URI, state, nonce, signature, audience, expiry, and mapped claims (IdP groups map to Eshu roles; Eshu grants remain authorization truth). Safe record fields: `provider_kind: external_oidc`, `issuer: <issuer-url>`, `client_id: <client-id>`, `client_secret_source: kubernetes_secret`, `redirect_uri: https://eshu.example.com/auth/oidc/callback`, `scopes: [openid, profile, email]`, `group_claim: groups`, `role_mapping_revision: sha256:<digest>`.

Operator checks: (1) issuer discovery + JWKS reachable over intended egress, (2) exact redirect URI match, (3) state + nonce validation enabled, (4) group claims map to built-in Eshu roles (not raw route permissions), (5) revoking/removing a group refreshes within the security-reviewed bounded window.

### SAML SSO

Eshu acts as SP validating IdP metadata, issuer, audience, assertion signatures, certificate state, ACS URL, NameID, timestamps, replay protection, and mapped group attributes. Metadata/certificate refresh failure fails closed for new logins. Safe record fields: `provider_kind: external_saml`, `idp_metadata_source: secret_or_private_url`, `sp_entity_id: https://eshu.example.com/auth/saml/metadata`, `acs_url: https://eshu.example.com/auth/saml/acs`, `name_id_policy: persistent`, `group_attribute: groups`, `role_mapping_revision: sha256:<digest>`.

Operator checks: (1) SP entity ID and ACS URL match IdP app, (2) metadata and signing certs come from a private operator source, (3) signed assertions and replay protection enabled, (4) NameID and group attributes map to stable opaque links and Eshu roles, (5) rotating/expiring metadata fails closed for new logins while existing sessions follow revocation policy.

### Okta Live Proof Flows and Optional Brokers

Use a dedicated Okta test org with separate OIDC web and SAML 2.0 app integrations (keep org URL, app IDs, secrets, metadata XML, certs, groups, and users private). Verify: (1) OIDC redirect sign-in, role mapping, group revocation within bounded refresh window; (2) SAML sign-in, role mapping, metadata/cert rotation fail-closed; (3) MCP unauthenticated `401` discovery challenge, `eshu mcp setup --hosted` auto-detecting SSO, and OAuth completion to a tool call ([Okta org](mcp-client-auth.md#deployment-walkthroughs)). Convert private manifests into public-safe aggregate summaries in repo-ignored `.proof-artifacts/`:

```bash
mkdir -p .proof-artifacts
scripts/verify-okta-oidc-live-proof.sh \
  --input .proof-artifacts/okta-oidc-proof.json \
  --output-json .proof-artifacts/okta-oidc-proof.summary.json \
  --output-markdown .proof-artifacts/okta-oidc-proof.summary.md
scripts/verify-okta-saml-live-proof.sh \
  --input .proof-artifacts/okta-saml-proof.json \
  --output-json .proof-artifacts/okta-saml-proof.summary.json \
  --output-markdown .proof-artifacts/okta-saml-proof.summary.md
```

**Optional IdP brokers (Cognito, Auth0, etc.):** Optional, not required infrastructure. Eshu still owns tenant membership, active workspace context, roles, grants, token lifecycle, sessions, audit, and revocation. Record token/assertion protocol (OIDC vs SAML), stable subject/NameID class, group/role attribute class, credential-source class, callback/ACS/metadata path shape, and revocation/refresh window without exposing broker tenant URLs, upstream IdP names, or raw assertions/claims.

## Tokens, Sessions, Roles, and Grants

- **Credentials separation:** CLI, MCP, and automation use explicit API tokens (`eshu mcp setup` detects per-user token vs SSO; users mint personal tokens at `/profile` -> API tokens). Browser sessions use server-managed cookies (`__Host-eshu_session`) + `X-Eshu-CSRF`. Personal tokens cannot exceed the issuing user's effective grants; service-principal tokens are independent automation subjects with owners, grants, expiry, rotation, status, and last-used metadata.
- **Generated token lifecycle routes (all-scopes admin auth; emit `token_lifecycle` audit; never accept existing bearer values, return hashes, or expose display labels after creation; shared-operator callers without tenant/workspace context must pass `tenant_id` and `workspace_id` in the body):**
  - `POST /api/v0/auth/local/api-tokens` — creates personal/service-principal token for an active subject (returns `api_token` once; stores SHA-256 hash).
  - `POST /api/v0/auth/local/api-tokens/{token_id}/revoke` — immediately revokes active generated token in caller's tenant/workspace.
  - `POST /api/v0/auth/local/api-tokens/{token_id}/rotate` — atomically creates replacement hash and revokes prior token.
- **Scoped tokens (`ESHU_SCOPED_TOKENS_FILE`):** Hash-only registry for bootstrap, migration, and bounded team read access:

```json
{
  "version": 1,
  "tokens": [{
    "token_sha256": "<lowercase hex sha256>", "tenant_id": "<tenant-id>", "workspace_id": "<workspace-id>",
    "subject_class": "team_token", "subject_id_hash": "sha256:<digest>", "policy_revision_hash": "sha256:<digest>",
    "all_scopes": false, "allowed_scope_ids": ["<source-scope-id>"], "allowed_repository_ids": ["<repository-id>"]
  }]
}
```

- **Roles, grants, and data classes ([Authorization Catalog](../reference/capability-catalog.md#authorization-catalog)):** External IdP groups assign Eshu roles, never direct route permissions, and sensitive-data visibility stays separate from tenant administration. Minimum checks: (1) each IdP group maps to a built-in role or approved mapping, (2) `tenant_admin` does not imply sensitive-data reads, (3) bootstrap owner starts with admin + sensitive-data grants (delegable/removable) and DB-backed IdP `owner` mappings grant `AllScopes`, (4) every workflow API route and MCP tool maps to a permission family before exposing to scoped users, and (5) Ask, search, citations, and narration filter unauthorized evidence before retrieval, counts, truncation, citation building, or answer generation.

## SAML Library Advisory (GO-2026-6909)

Affects deployments with SAML enabled on older builds linking `crewjam/saml v0.5.1`. Fixed in builds linking upstream `github.com/crewjam/saml v0.5.2` (eliminating nil-pointer panics on assertions omitting `Subject`/`SubjectConfirmationData`/`Conditions` and foreign-namespace `NameID` spoofing; unsigned requests never reached these paths).

- **Defense in depth:** Eshu recovers any SAML verifier panic (`401`, `assertion_invalid` audit event, stack log, and `eshu_dp_query_saml_verifier_panics_total`; see [SAML Verifier Panics](../reference/telemetry/index.md#saml-verifier-panic-signal)), and CI `govulncheck` re-checks any `go.mod` `replace` directive against upstream regression tests (`TestVerifySAMLResponseGO20266909`).
- **Operator action:** Upgrade to the v0.5.2 build. Note v0.5.2 enforces stricter assertion validation (rejects missing `AudienceRestriction` in `Conditions` or missing bearer `SubjectConfirmation` with `401` / `assertion_invalid`), so verify IdP assertion shape before rollout and alert on non-zero panic counts or unexplained principal changes.

## Hosted Security Posture Gate

Run before exposing API/MCP endpoints, sharing onboarding artifacts, or enabling hosted collectors:

```bash
scripts/tests/test-verify-hosted-governance-proof.sh
scripts/verify-hosted-governance-proof.sh
"$ESHU_DEPLOY_CHECKOUT/scripts/test-verify-hosted-security-posture.sh"
"$ESHU_DEPLOY_CHECKOUT/scripts/verify-hosted-security-posture.sh" -f values.eshu.yaml
helm lint "$ESHU_DEPLOY_CHECKOUT/helm/eshu" -f values.eshu.yaml
```

`verify-hosted-security-posture.sh` fails closed on: (1) `ESHU_API_KEY` without Secret-backed `apiAuth.secretName`, or credential-shaped env vars (tokens, passwords, keys, DSNs) rendered as inline `value` instead of `secretKeyRef` (or empty `secretKeyRef` names/keys); (2) `ESHU_PPROF_ADDR` bound to a public listener (enable pprof only on the slow runtime via loopback/internal port-forward); and (3) public API docs enabled (default off) unless `--allow-public-docs` explicitly records the exposure decision. Store `apiAuth.secretName`, `contentStore.secretName`, `neo4j.auth.secretName`, and `repoSync.auth.githubApp.secretName` in Kubernetes Secrets.

### Proof Gates and Required Auth-Audit Families

| Change | Minimum proof |
| --- | --- |
| Docs/nav only | `uv run --with mkdocs --with mkdocs-material --with pymdown-extensions mkdocs build --strict --clean --config-file docs/mkdocs.yml` and `git diff --check`. |
| Hosted governance posture | `scripts/tests/test-verify-hosted-governance-proof.sh` and `scripts/verify-hosted-governance-proof.sh`. |
| Scoped-token team isolation | `scripts/tests/test-verify-two-team-governance-proof.sh` (live Compose: `scripts/run-two-team-governance-proof.sh`); K8s: `scripts/tests/test-verify-k8s-two-team-governance-proof.sh` (live: `$ESHU_DEPLOY_CHECKOUT/scripts/run-k8s-two-team-governance-proof.sh`). |
| Auth audit & revocation summaries | `scripts/tests/test-verify-hosted-auth-audit-proof.sh` and `scripts/verify-hosted-auth-audit-proof.sh --input auth-audit-proof.json --output-json auth-audit-proof.summary.json --output-markdown auth-audit-proof.summary.md`. |
| Negative leakage across public artifacts | `scripts/tests/test-verify-hosted-governance-negative-leakage-proof.sh` and `scripts/verify-hosted-governance-negative-leakage-proof.sh --manifest leakage-proof.json --output-json leakage-proof.summary.json --output-markdown leakage-proof.summary.md`. |
| OIDC / SAML / token / authz runtime changes | Focused unit/integration tests + Okta live proof script (for OIDC/SAML), fail-closed metadata/cert proof (SAML), immediate revocation & API/MCP parity proof (tokens/authz), unauthorized-evidence filtering proof (authz), auth-audit, negative-leakage, and strict docs build. |

Required auth-audit event families (operator-local manifest produces public-safe aggregate summary): `api_mcp_authentication`, `identity_authentication`, `mfa_lifecycle`, `session_lifecycle`, `token_lifecycle`, `idp_config_change`, `role_grant_change`, `read_authorization`, `tenant_switch`, `sensitive_data_access`, `ask_search_run`, `export`, `bootstrap`, `break_glass`, `audit_read`.

## Troubleshooting

- **Login fails:** Check process health/readiness, confirm provider mode is enabled for the tenant, inspect private logs/traces (OIDC: discovery, redirect URI, state, nonce, audience, expiry, JWKS refresh; SAML: ACS URL, entity ID, issuer, audience, signature, cert state, timestamp, replay cache). Put only provider kind, decision, reason code, correlation id, and time window in public tickets.
- **Access denied after login:** Confirm active tenant/workspace context and role/grant mapping; check `/api/v0/status/governance` or MCP `get_hosted_governance_status` for aggregate denied counts and reason classes; query private audit only by event type, actor/scope class, decision, reason code, correlation id, and narrow time window.
- **Group revocation looks stale:** Eshu-owned sessions and tokens revoke immediately; external IdP group changes follow the bounded refresh window. Capture only provider kind, refresh-window seconds, aggregate counts, and reason codes if exceeded.
- **Session or CSRF failure:** Confirm browser-session cookie (not API bearer token) and `X-Eshu-CSRF` on unsafe requests; session storage holds only session/CSRF digests and rejects expired, revoked, policy-stale, or CSRF-mismatched sessions.
- **Audit review:** Start with `/api/v0/status/governance` or `get_hosted_governance_status` (aggregate event, denied, unavailable, actor/scope-class, reason, and ACL-state counts); authorize before querying private audit storage and keep queries bounded without raw names, paths, URLs, titles, prompts, handles, or payloads.

## Related Docs and References

- [MCP Client Authentication and OAuth 2.1 Discovery](mcp-client-auth.md)
- [Hosted Governance Posture](hosted-governance.md)
- [Dashboard Browser Sessions](../reference/http-api/dashboard-sessions.md)
- [Environment Variable Reference](../reference/env-registry/api-and-auth.md)
- External specs: [OpenID Connect Core 1.0](https://openid.net/specs/openid-connect-core-1_0.html), [Okta OIDC redirect sign-in](https://developer.okta.com/docs/guides/sign-into-web-app-redirect/main/), [Okta SAML concepts](https://developer.okta.com/docs/concepts/saml/), [Amazon Cognito federation](https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-user-pools-identity-federation.html), [Auth0 OIDC](https://auth0.com/docs/authenticate/protocols/openid-connect-protocol), [Auth0 SAML](https://auth0.com/docs/authenticate/protocols/saml/saml-configuration), [OWASP Session Management](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html)
