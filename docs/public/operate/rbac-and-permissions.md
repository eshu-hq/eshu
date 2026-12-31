<!-- docs-catalog
title: RBAC and Permission Model
description: Enterprise security reference covering Eshu's built-in roles, data classes, permission families, credential tiers, admin routes, and SSO/MFA boundaries.
type: operate
audience: evaluator, operator
entrypoint: true
landing: false
-->

# RBAC and Permission Model

Use this reference to review how Eshu separates tenant administration, security
investigation, read-only exploration, and automated API/MCP access. The
authorization catalog is source-controlled in `specs/authorization-catalog.v1.yaml`
and embedded into the live capability catalog (`GET /api/v0/capabilities?include_authorization=true`).

For first-run bootstrap, OIDC/SAML setup, and GitOps provider provisioning, see
[First-Run Setup, SSO, and Hosted Security](first-run-setup-and-sso.md). For
coding-assistant auth, see [MCP Client Authentication](mcp-client-auth.md).

## Built-In Roles

Eshu ships seven built-in roles. **Sensitive-data visibility is separated from
tenant administration by design**: granting `tenant_admin` does not confer
`sensitive_data_reader` or `owner`, and automated tests fail if that boundary
regresses.

| Role | Primary responsibility | Default sensitive-data access | Scope levels |
| --- | --- | --- | --- |
| `owner` | Bootstrap-capable owner with full admin and sensitive-data grants; delegable or removable after setup. | Yes (all data classes) | `tenant`, `workspace`, `repository`, `source_scope` |
| `tenant_admin` | Manages users, memberships, IdP settings, roles, grants, tokens, and workspaces; reads status/catalog metadata. | **No** (`admin_metadata`, `catalog_metadata`, `token_metadata`, `status_metadata` only) | `tenant`, `workspace` |
| `developer` | Reads granted repository source/code graphs, service runtime context, docs/semantic facts, and runs Ask/search. | Granted code, docs, and Ask reasoning only | `tenant`, `workspace`, `repository`, `source_scope` |
| `operator` | Reads runtime health, freshness, service topology, dead-letter triage, and runs recovery administration. | No (restricted runtime/status/admin metadata) | `tenant`, `workspace`, `repository`, `source_scope` |
| `security_analyst` | Reads sensitive cloud/IaC, secrets/IAM posture, supply-chain security, and audit/export evidence. | Yes (`cloud_iac`, `secret_iam_risk`, `supply_chain_security`, `audit_sensitive`) | `tenant`, `workspace`, `repository`, `source_scope` |
| `auditor` | Reads audit trails, governance summaries, admission decisions, and status metadata with zero write power. | Audit evidence only (`audit_sensitive`) | `tenant`, `workspace`, `repository`, `source_scope` |
| `sensitive_data_reader` | Delegated read access to sensitive data classes without tenant-administration rights. | Yes (all sensitive read classes) | `tenant`, `workspace`, `repository`, `source_scope` |

## Data Classes and Permission Families

Every capability in the embedded catalog binds to a permission family, action,
allowed scope levels (`tenant`, `workspace`, `repository`, `source_scope`),
default roles, and closed data classes:

- **Restricted metadata classes (6):** `admin_metadata`, `catalog_metadata`,
  `repository_metadata`, `service_runtime`, `status_metadata`, `token_metadata`.
- **Sensitive data classes (7):** `audit_sensitive`, `cloud_iac`,
  `documentation_semantic`, `secret_iam_risk`, `source_content`,
  `supply_chain_security`, `ask_reasoning`.

| Permission family | Action | Default roles |
| --- | --- | --- |
| `identity_admin` | `identity.user.manage` | `tenant_admin`, `owner` |
| `roles_grants` | `roles.grants.manage` | `tenant_admin`, `owner` |
| `tokens` | `tokens.manage` | `tenant_admin`, `owner` |
| `repository_content` | `repository.content.read` | `developer`, `owner` |
| `service_runtime` | `service.runtime.read` | `developer`, `operator`, `owner` |
| `cloud_iac` | `cloud.iac.read` | `security_analyst`, `owner` |
| `secrets_iam` | `secrets.iam.read` | `security_analyst`, `owner` |
| `supply_chain` | `supply.chain.read` | `security_analyst`, `owner` |
| `docs_semantic` | `docs.semantic.read` | `developer`, `owner` |
| `ask_search` | `ask.search.run` | `developer`, `owner` |
| `operations_status` | `operations.status.read` | `tenant_admin`, `operator`, `auditor`, `owner` |
| `operator_dead_letters` | `service.runtime.read` | `operator`, `owner` |
| `audit_export` | `audit.export.read` | `auditor`, `security_analyst`, `owner` |
| `admin_recovery` | `admin.recovery.manage` | `operator`, `owner` |

See [Capability Catalog — Authorization Catalog](../reference/capability-catalog.md#authorization-catalog)
for the complete family-to-capability mapping.

## Credential Tiers and Resolution Order

API (`eshu-api`) and MCP (`eshu-mcp`) enforce fail-closed authentication across
four credential types:

1. **Browser sessions (`__Host-eshu_session` + `X-Eshu-CSRF`):** Server-managed
   sessions minted via local login, OIDC, SAML, GitHub OAuth, or
   `POST /api/v0/auth/browser-session`. Only session and CSRF digests are stored
   in Postgres. Unsafe cookie requests require `X-Eshu-CSRF`. Browser cookies
   are accepted by `eshu-api` and are **not** accepted on MCP transport routes
   (`GET /sse`, `POST /mcp/message`).
2. **Generated personal and service-principal tokens (`identity_token_metadata`):**
   Resolved first for bearer tokens via SHA-256 hash lookup against active
   subjects, role assignments, and repo/source-scope grants. Raw bearer tokens
   are returned once on creation and never stored. Personal tokens cannot exceed
   the issuing user's effective grants; service-principal tokens represent
   independent automation identities with owners, grants, expiry, rotation, and
   last-used tracking.
3. **Operator-managed scoped token registry (`ESHU_SCOPED_TOKENS_FILE`):**
   Optional secret-mounted JSON file mapping lowercase hex `token_sha256`
   digests to `tenant_id`, `workspace_id`, `all_scopes`, `allowed_scope_ids`,
   and `allowed_repository_ids`. Checked after generated identity tokens.
   Malformed or unreadable files fail startup closed.
4. **Shared operator bearer key (`ESHU_API_KEY`):** Compatibility credential for
   local development, bootstrap, and single-tenant evaluation. It is **not** a
   team or tenant isolation boundary.

### Admin RBAC and Token Lifecycle Routes

Admin role routes require all-scopes admin authentication; personal token
lifecycle routes (`/api/v0/auth/local/api-tokens*`) also allow self-service
management for the caller's own `user_id` (cross-user and service-principal
operations require all-scopes admin). All routes operate strictly within the
caller's tenant/workspace, return metadata only (never hashes or secrets), and
emit durable audit events:

- `GET /api/v0/auth/admin/roles` — list tenant roles and their capability grants.
- `GET /api/v0/auth/admin/role-assignments` — list membership-role assignments
  (optional `user_id`, `limit`/`offset` paging).
- `POST /api/v0/auth/admin/role-assignments` — idempotently grant a built-in role
  to a user within the tenant/workspace.
- `POST /api/v0/auth/local/api-tokens` — mint a personal or service-principal
  token (raw value returned once).
- `POST /api/v0/auth/local/api-tokens/{token_id}/rotate` — atomically issue a
  replacement token and revoke the prior hash.
- `POST /api/v0/auth/local/api-tokens/{token_id}/revoke` — immediately revoke an
  active token.

## SSO, MFA, and Multi-Tenant Boundaries

- **Built-in SSO and MFA (MIT-licensed):** Local accounts with TOTP MFA and 10
  one-time recovery codes, generic OIDC (including Okta), SAML 2.0, and GitHub
  OAuth ship in the open-source distribution.
- **Role mapping:** External OIDC groups (`group_claim`) and GitHub `org/team`
  memberships map to built-in Eshu roles via DB-backed mappings or
  `ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE`. Mapping a group to `owner` grants
  `all_scopes` admin access; non-owner roles such as `developer` receive `403`
  on admin routes. Unmatched groups receive no admin rights. SAML resolves
  memberships through external subject links.
- **Grant-bound routes under multi-tenant mode:** When
  `ESHU_GOVERNANCE_MODE=hosted_multi_tenant` (or an unrecognized mode), an
  `all_scopes` bearer token is refused with `403 permission_denied`
  (`scoped_route_all_scope_grant_required`) on tenant-filtered data routes and
  on MCP transport (`GET /sse`, `POST /mcp/message`). Use a scoped credential
  carrying explicit repository or source-scope grants, or run
  `hosted_single_tenant` for single-tenant clusters.
- **Honest boundaries and roadmap:**
  - **Custom policy DSL:** Deferred in v1 (`custom_policy.status: deferred`).
    Roles and permission families use the closed built-in vocabulary.
  - **SCIM v2 provisioning:** Not yet shipped (planned roadmap item). Manage
    group-to-role mappings through OIDC claims, GitHub teams, or declarative
    provider config.
  - **Source-level ACL coverage:** Scoped-token isolation is enforced and proven
    end-to-end on grant-enabled API and MCP routes (unenabled routes fail closed
    with `403`, and out-of-grant selectors return `not_found` without leaking
    existence). Full per-source ACL coverage across every optional collector
    surface remains staged; see [Hosted Governance Posture](hosted-governance.md).

## Related Docs

- [First-Run Setup, SSO, and Hosted Security](first-run-setup-and-sso.md)
- [Audit Log Schema and SIEM Export](audit-log-schema.md)
- [Hosted Governance Posture](hosted-governance.md)
- [MCP Client Authentication](mcp-client-auth.md)
- [Security and Data Boundary](security-and-data-boundary.md)
