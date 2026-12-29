# CLI extraction inventory

Source: `go/cmd/eshu-admin/` (package main; `root.go`, `main.go`,
`client.go`, `contract.go`, `output.go` plus retained family files), updated
after the in-tree CLI removal and the pure-Go core excision, which renamed
`go/cmd/eshu` to `go/cmd/eshu-admin` and removed the local runtime launchers
with the embedded local graph. Destination: `eshu-hq/eshu-cli` (releases
`v0.1.0`/`v0.1.1`), serving the core with byte-identical Tier-1 reads.
Plan: `docs/internal/design/eshu-ecosystem-repository-migration.md`.

Classes: **EXTRACT** (user-facing command or supported API/MCP client moved to
`eshu-cli` and removed from the core binary) · **RETAIN** (core-only
bootstrap, repair, local supervisor, or extension-host utility retained in
`eshu`) · **RUNTIME** (server launcher retained in `eshu` for local/runtime
delegation) · **STUB** (removed-contract guidance moved to `eshu-cli` and
removed from the core binary).

## Post-removal survivor surface in `go/cmd/eshu-admin`

Surviving visible top-level commands in `go/cmd/eshu-admin`:
`admin`, `component`, `help`, `version` (plus Cobra built-in `completion`).
The pure-Go core excision removed `api`, `graph`, `index`, `local`,
`local-host`, `mcp`, `serve`, `w`, and `watch` with the embedded local graph,
embedded Postgres, and local supervisor they launched.

## Command classification

| Command | Class | Status | Destination / note |
| --- | --- | --- | --- |
| `add-package` | STUB | REMOVED | Removed stub; package indexing is Go bootstrap runtime owned. |
| `admin` | RETAIN | RETAINED | Whole family (`collector-failure`, `facts`, `initial-credential`, `nvd-baseline`, `reindex`, `reopen-setup`, `repository`, `reset-initial-credential`, `scope`, `tuning-report`) opens core Postgres/schema state directly (`admin.go` imports `storage/postgres`). Core-only repair. |
| `analyze` | EXTRACT | REMOVED | Read-only graph analysis client moved to `eshu-cli`. |
| `answer-quality-scorecard` | EXTRACT | REMOVED | Offline evidence scorer moved to `eshu-cli`. |
| `api` | RUNTIME | REMOVED | `start` launched the HTTP runtime delegate (`eshu-api`); removed in the pure-Go core excision. Run `eshu-api` directly. |
| `assistant` | EXTRACT | REMOVED | Project-scoped guidance and preflight hook moved to `eshu-cli`. |
| `change` | EXTRACT | REMOVED | Read-only impact/plan client moved to `eshu-cli`. |
| `clean` | STUB | REMOVED | Removed stub pointing at admin cleanup flows (which stay). |
| `competitive-parity` | EXTRACT | REMOVED | Shipped-surface validator moved to `eshu-cli`. |
| `completion` | EXTRACT | RETAINED | Cobra-generated shell completion; mechanical root plumbing. |
| `component` | RETAIN | RETAINED | Local extension-host and core admission/grant/conformance tooling (`init`, `inspect`, `verify`, `install`, `list`, `enable`, `disable`, `uninstall`, `conform`, `index`, `grant`, `revoke-grant`, `grants`, `extraction-readiness`, `schema-versions`, `inventory`, `diagnostics`); grant-gated conformance stays tested in-tree. |
| `config` | EXTRACT | REMOVED | Local config UX moved to `eshu-cli`; `go/internal/cli/config` package stays for `client.go` config resolution. |
| `delete` / `rm` | STUB | REMOVED | Removed stubs pointing at admin deletion flows (which stay). |
| `demo` | EXTRACT | REMOVED | Split across repositories: command moved to `eshu-cli`; Compose assets and compatibility matrix moved to `eshu-deploy`. `ESHU_DEMO_COMPOSE_FILE` stays the cross-repo seam. |
| `demo-benchmark` | EXTRACT | REMOVED | Offline envelope scorer moved to `eshu-cli`. |
| `docs` | EXTRACT | REMOVED | `docs verify` CLI command moved to `eshu-cli`; `go/internal/cli/docs` was removed after `go/cmd/golden-corpus-gate` was decoupled onto a frozen verifier fixture. |
| `doctor` | EXTRACT | REMOVED | Diagnostics reporter moved to `eshu-cli`. |
| `ecosystem` | EXTRACT | REMOVED | Ecosystem overview client and stubs moved to `eshu-cli`. |
| `evidence` | EXTRACT | REMOVED | Portable bundle export/validate client moved to `eshu-cli`. |
| `evidence-packet-dogfood` | EXTRACT | REMOVED | Offline benchmark scorer moved to `eshu-cli`. |
| `find` | EXTRACT | REMOVED | Read-only search client moved to `eshu-cli`. |
| `first-run` | EXTRACT | REMOVED | Guided onboarding flow moved to `eshu-cli`. |
| `first-run-benchmark` | EXTRACT | REMOVED | Offline envelope scorer moved to `eshu-cli`. |
| `finalize` | STUB | REMOVED | Deprecated removed stub; recovery is Go ingester owned. |
| `freshness` | EXTRACT | REMOVED | Read-only generation-lifecycle client moved to `eshu-cli`. |
| `graph` | RETAIN | REMOVED | Local backend sidecar lifecycle; removed in the pure-Go core excision with `localsupervisor` and the embedded local graph. |
| `help` | EXTRACT | RETAINED | Cobra help; mechanical root plumbing. |
| `hosted-onboard` | EXTRACT | REMOVED | Team onboarding client moved to `eshu-cli`. |
| `hosted-setup` | EXTRACT | REMOVED | First-connection flow client moved to `eshu-cli`. |
| `i` | EXTRACT | REMOVED | Shortcut for `index` moved to `eshu-cli`. |
| `index` | RETAIN | REMOVED | Core bootstrap-index launcher; removed in the pure-Go core excision. Run `eshu-bootstrap-index` directly. |
| `index-status` | EXTRACT | REMOVED | Read-only checkpoint status client moved to `eshu-cli`. |
| `install` | EXTRACT | REMOVED | Retired with local graph binary installation; Neo4j is the only supported graph backend. |
| `investigation` | EXTRACT | REMOVED | Evidence-packet export client moved to `eshu-cli`. |
| `list` / `ls` | EXTRACT | REMOVED | Read-only repository listing clients moved to `eshu-cli`. |
| `local` | RETAIN | REMOVED | Zero-Docker embedded SQLite code-graph mode; removed in the pure-Go core excision with `internal/storage/localgraph`. |
| `local-host` | RUNTIME | REMOVED | Hidden local-host re-exec target; removed in the pure-Go core excision with the local supervisor. |
| `m` | EXTRACT | REMOVED | Shortcut for `mcp setup` moved to `eshu-cli`. |
| `map` | EXTRACT | REMOVED | Bounded neighborhood client moved to `eshu-cli`. |
| `mcp` | EXTRACT / RUNTIME | REMOVED | `setup` and `tools` moved to `eshu-cli`; the retained `start` launcher was removed in the pure-Go core excision. Run `eshu-mcp-server` directly. |
| `n` | EXTRACT | REMOVED | Shortcut for `neo4j setup` moved to `eshu-cli`. |
| `neo4j` | EXTRACT | REMOVED | Connection-guidance text moved to `eshu-cli` alongside `config`. |
| `playbooks` | EXTRACT | REMOVED | Deterministic playbook list/resolve client moved to `eshu-cli`. |
| `query` | EXTRACT | REMOVED | Core read-path client moved to `eshu-cli`. |
| `report` | EXTRACT | REMOVED | Offline operator-digest renderer moved to `eshu-cli`. |
| `scan` | EXTRACT | REMOVED | Index-and-wait client moved to `eshu-cli`. |
| `serve` | RUNTIME | REMOVED | `start` launched the combined runtime delegate (`eshu-api`); removed in the pure-Go core excision. |
| `service-report` | EXTRACT | REMOVED | Offline composer moved to `eshu-cli`. |
| `stats` | EXTRACT | REMOVED | Read-only indexing statistics client moved to `eshu-cli`. |
| `trace` | EXTRACT | REMOVED | Code-to-runtime evidence client moved to `eshu-cli`. Shared `traceExitCode` and `traceErrorCodeFromTransport` stay in `contract.go` for `component_api.go`. |
| `unwatch` | STUB | REMOVED | Removed stub; watcher lifecycle is ingester-runtime owned. |
| `version` | EXTRACT | RETAINED | Prints `buildinfo.AppVersion()`; mechanical root plumbing. |
| `vuln-scan` | EXTRACT | REMOVED | Vulnerability evidence client moved to `eshu-cli`. |
| `w` | RETAIN | REMOVED | Shortcut for `watch`; removed with it in the pure-Go core excision. |
| `watch` | RETAIN | REMOVED | Local workspace watch via the local-host supervisor; removed in the pure-Go core excision. |
| `watching` | STUB | REMOVED | Removed stub; watcher lifecycle is ingester-runtime owned. |
| `workspace` | EXTRACT | REMOVED | Workspace clients and stubs moved to `eshu-cli`. |

## Supported client contract (retained for core admin/component clients)

- `APIClient` (`client.go`): `NewAPIClient(serviceURL, apiKey, profile)` with
  resolution order flags → profile (`cliconfig.ResolveValue`) → env →
  default `http://localhost:8080`; `Get`/`Post` plus `GetEnvelope`/`PostEnvelope`
  requesting `application/eshu.envelope+json` (`eshuEnvelopeMIMEType`).
  Timeout from `ESHU_REMOTE_TIMEOUT_SECONDS` (default 30s). Auth via
  `Authorization: Bearer` from `ESHU_API_KEY`. Transport errors surface as the
  unexported `apiHTTPError`, classified across packages through
  `go/internal/cli/apierr.HTTPStatusError` / `StatusCode`.
- Shared remote flags (`addRemoteFlags` in `client.go`, read by
  `apiClientFromCmd`): `--service-url`, `--api-key`, `--profile`. Global
  flags: `--database` (sets `ESHU_RUNTIME_DB_TYPE` for the process),
  `-V/--visual`, `-h/--help`, `-v/--version`.

## Environment contract (central registry in `go/internal/cli/config`)

`cliconfig.ResolveValue` order above. Key retained environment variables:
`ESHU_SERVICE_URL`, `ESHU_API_KEY`, `ESHU_REMOTE_TIMEOUT_SECONDS`,
`ESHU_RUNTIME_DB_TYPE`, `ESHU_HOME`, `ESHU_COMPONENT_HOME`,
`ESHU_COMPONENT_TRUST_MODE`, `ESHU_COMPONENT_ALLOW_IDS`,
`ESHU_COMPONENT_ALLOW_PUBLISHERS`, `ESHU_COMPONENT_REVOKE_IDS`,
`ESHU_COMPONENT_REVOKE_PUBLISHERS`, `ESHU_COMPONENT_CORE_VERSION`,
`ESHU_MCP_TRANSPORT`, `ESHU_GRAPH_BACKEND`, `ESHU_POSTGRES_DSN`,
`ESHU_QUERY_PROFILE`, `ESHU_DISCOVERY_REPORT`, `ESHU_API_ADDR`,
`ESHU_AUTH_SETUP_REOPEN`.

## Output and exit contract

- Output (`output.go`): `printJSON` (indented, HTML-unescaped) for JSON output.
- Exit codes (`contract.go`): `0` success; `1` generic or uncoded failure
  (`commandExitError` with code 0 normalizes to 1; `main.go` exits 1 for
  uncoded errors); `2` invalid argument / not found / usage
  (`invalid_argument`, `not_found`, `scope_not_found`); `3` ambiguous;
  `4` `index_building` / stale; `5` `capability_degraded` / partial;
  `6` `unsupported_capability`. `traceExitCode` and `traceErrorCodeFromTransport`
  live in `contract.go` for `component_api.go` and the wire-parity contract with `eshu-cli`.

## Decided questions

The three open questions were decided as follows:

- Version pairs and credentials: one tested pair at the first independent
  release, recorded in the `eshu-deploy` compatibility matrix; exact
  original-path SDK pins with no `replace` and no `go.work`; the
  `~/.eshu/.env` (0600) filesystem contract moves with `eshu-cli`.
- Demo distribution: the question manifest embeds in `eshu-cli`
  (`//go:embed`, on-disk file wins, CI byte-diff against the core spec at the
  paired tag); the Compose overlay stays in `eshu-deploy`.
- `local-host`: `eshu local-host` stays in the core `eshu` binary, with
  `graph`/`watch`/`w` retained until a versioned cross-repo `local-host/v1`
  entrypoint ships.
