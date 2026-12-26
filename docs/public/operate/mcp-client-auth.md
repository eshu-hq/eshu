# MCP Client Authentication and OAuth 2.1 Discovery

`eshu mcp setup` is posture-aware: it detects whether your deployment's MCP endpoint uses per-user bearer tokens or OAuth 2.1 SSO via [RFC 9728](https://www.rfc-editor.org/rfc/rfc9728.html) Protected Resource Metadata, and emits a matching secret-free client snippet.

## Auth Posture Model

- **`token` (default everywhere):** Per-user bearer tokens (`${ESHU_MCP_TOKEN}`), always available regardless of SSO configuration.
- **`sso`:** OAuth 2.1 via `/.well-known/oauth-protected-resource` when an OIDC bearer provider and valid `ESHU_AUTH_RESOURCE_URI` are configured.
- **`shared-key`:** Legacy admin/dev `ESHU_API_KEY`; never emitted by default — requires explicit `--auth shared-key` or `--shared-key`.

`eshu mcp setup --hosted` sends one short-timeout unauthenticated `GET {service-url}/.well-known/oauth-protected-resource`. Only `200` with a non-empty `authorization_servers` list selects `sso`; `404`, network error, timeout, or malformed responses safely fall back to `token` (printing a warning naming `--auth sso`). Override via `--auth auto|sso|token|shared-key`. Local `stdio` never probes. Enabling an IdP never breaks existing token snippets; removing an IdP breaks emitted SSO snippets until re-generated.

## Client Matrix

No posture prints a raw secret. Every hosted snippet targets the fixed MCP endpoint path `/mcp/message` (Claude Code and Codex append `?shape=structured`, or `ESHU_MCP_RESULT_SHAPE=structured` for stdio):

| Client | Token posture | SSO posture | Shared key |
| --- | --- | --- | --- |
| Claude Code | `headers: { Authorization: Bearer ${ESHU_MCP_TOKEN} }` | OAuth via `/mcp` (RFC 9728 discovery, no `headers`) | `headers` with `${ESHU_API_KEY}`, admin/dev only |
| claude.ai connector | unsupported (OAuth-only) | OAuth (DCR broker or registered claude.ai callback) | unsupported |
| VS Code / Cursor / generic | `headers` with env-var reference | header-less entry (follows 401 challenge) | `headers` with `${ESHU_API_KEY}` |
| Codex CLI | `bearer_token_env_var = "ESHU_MCP_TOKEN"` | URL only (`--auth token` fallback if no OAuth) | `bearer_token_env_var = "ESHU_API_KEY"` |
| stdio local | no credential | no credential | n/a |

## RFC 9728 OAuth 2.1 Discovery

Discovery is derived automatically from bearer-validation config (no separate toggle):
1. Set `ESHU_AUTH_RESOURCE_URI` to an `https://` URL (or loopback `http://` for local dev) with no query string or fragment (e.g., `https://eshu.example.com/mcp`). Access token `aud` must match verbatim.
2. Configure at least one active OIDC bearer provider (`ESHU_AUTH_OIDC_CONFIG_FILE` or DB-backed provider).

`eshu-mcp-server` serves unauthenticated metadata at `/.well-known/oauth-protected-resource` (and path-suffixed `/.well-known/oauth-protected-resource/mcp` when the URI has a path) reporting `resource`, live `authorization_servers`, `bearer_methods_supported: ["header"]`, `scopes_supported: ["openid", "profile", "email", "groups"]` (`groups` is load-bearing; tokens without group-derived grants are denied), `resource_name: "Eshu MCP Server"`, optional `resource_documentation` (`ESHU_AUTH_RESOURCE_DOCUMENTATION`), and optional `eshu_preregistered_client_id` (`ESHU_AUTH_PREREGISTERED_CLIENT_ID`). Uncredentialed `401` responses add `WWW-Authenticate: Bearer resource_metadata="...", scope="..."` (expired/bad-aud/bad-sig tokens get bare `Bearer`).

### Non-Loopback HTTP Cannot Serve Discovery

Plain `http://` passes validation only for loopback (`localhost`, `127.0.0.1`, `::1`). Any non-loopback `http://` URI silently disables discovery (permanent `404` on `/.well-known/oauth-protected-resource`, `401` drops `resource_metadata`, and one startup warning is logged: `oauth discovery disabled: ESHU_AUTH_RESOURCE_URI is not a valid https (or loopback-http) URL without query/fragment; bearer aud validation still enforced`) while bearer `aud` checks remain active. Terminate TLS in front of MCP and use an `https://` resource URI.

## Deployment Walkthroughs

- **Token-only org:** Start stack (Compose serves MCP on `http://localhost:8081`), complete [Console First Five Minutes](../getting-started/console-first-five-minutes.md), create a personal token at `/profile -> API tokens`, `export ESHU_MCP_TOKEN=...`, and run `eshu mcp setup --hosted --platform claude`.
- **Okta SSO org:** Okta custom auth servers lack anonymous DCR/CIMD — pre-register a native/public PKCE app (no client secret) with redirect URIs `http://localhost:<port>/callback` and `https://claude.ai/api/mcp/auth_callback`, scopes `openid profile email groups`, audience == `ESHU_AUTH_RESOURCE_URI`, and set `ESHU_AUTH_PREREGISTERED_CLIENT_ID` (or front with a DCR broker). `require_sso` hides local password login only; personal tokens, service principals, and break-glass keys keep working.
- **GitHub org:** GitHub sign-in is plain OAuth2, not an MCP authorization server. Browser login uses GitHub (`allowed_orgs` in `ESHU_AUTH_GITHUB_CONFIG_FILE`), while MCP always uses personal tokens (`/.well-known/oauth-protected-resource` returns `404` by design).

## Personal Tokens for SSO Users

GitHub, OIDC, and SAML users can mint/rotate/revoke personal tokens at `/profile -> API tokens` without a local password account. On create/rotate from a GitHub or OIDC session, Eshu records a passwordless durable user (never counted as local, never bypasses `require_sso`) and syncs active tenant roles (failing `403` if no active tenant role matches; admin-assigned/revoked roles are preserved; disabled/tombstoned users return `403`). A personal token for an `owner` resolves `AllScopes` (service-principal tokens never do). Note: IdP role removals reach tokens on next create/rotate or admin revocation (deactivating at the IdP does not revoke existing tokens — disable the user or revoke tokens in Eshu); static-grant-file-only deployments without DB roles cannot mint SSO personal tokens. Self-service is strictly limited to one's own tokens (`403` otherwise).

## Shared Key Warning

Only `--auth shared-key` or `--shared-key` emits the legacy shared key, always with:

```text
WARNING: the shared ESHU_API_KEY is an admin/dev credential: full AllScopes
access with no user attribution. Use it for bootstrap and break-glass only.
Per-user tokens (the default) or SSO are the supported paths for engineers.
```

## Troubleshooting

If `--hosted` falls back to `token` when `sso` was expected, verify: (1) ingress/reverse proxy routes `/.well-known/*` (not only `/mcp/*`) to `eshu-mcp-server`, (2) the bearer-resolver issuer snapshot finished initial startup refresh, and (3) `ESHU_AUTH_RESOURCE_URI` uses `https://` (or loopback `http://`) without query/fragment.
