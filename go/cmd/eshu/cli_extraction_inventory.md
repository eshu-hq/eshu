# CLI extraction inventory (`#8874`, `#9671`)

Source: `go/cmd/eshu/` (package main; `root.go`, `main.go`, `basic.go`,
`client.go`, `contract.go`, `output.go` plus retained family files), updated
after in-tree removal (`#9671`). Destination: `eshu-hq/eshu-cli` (populated:
Tier-1 `#23`, Tier-2 repoint `#25`, Tier-3 `#26`; releases `v0.1.0`/`v0.1.1`;
parity pin `960206d657`). Cutover serving proof: `drive/8874-cutover-proof`
lane (satellite `v0.1.1` against QA `eshu:sha-0772ee6913`, byte-identical
Tier-1 reads).
Plan: `docs/internal/design/eshu-ecosystem-repository-migration.md`.

Classes: **EXTRACT** (user-facing command or supported API/MCP client moved to
`eshu-cli` and removed from `go/cmd/eshu` in `#9671`) · **RETAIN** (core-only
bootstrap, repair, local supervisor, or extension-host utility retained in
`eshu`) · **RUNTIME** (server launcher retained in `eshu` for local/runtime
delegation) · **STUB** (removed-contract guidance moved to `eshu-cli` and
removed from `go/cmd/eshu` in `#9671`).

## Post-removal survivor surface in `go/cmd/eshu`

Surviving visible top-level commands in `go/cmd/eshu`:
`admin`, `api`, `component`, `graph`, `help`, `index`, `install`, `local`,
`mcp` (`mcp start` only), `serve`, `version`, `w`, `watch` (plus Cobra
built-in `completion` and hidden `local-host`).

## Command classification

| Command | Class | Status | Destination / note |
| --- | --- | --- | --- |
| `add-package` | STUB | REMOVED | Removed stub; package indexing is Go bootstrap runtime owned. |
| `admin` | RETAIN | RETAINED | Whole family (`collector-failure`, `facts`, `initial-credential`, `nvd-baseline`, `reindex`, `reopen-setup`, `repository`, `reset-initial-credential`, `scope`, `tuning-report`) opens core Postgres/schema state directly (`admin.go` imports `storage/postgres`). Core-only repair. |
| `analyze` | EXTRACT | REMOVED | Read-only graph analysis client moved to `eshu-cli`. |
| `answer-quality-scorecard` | EXTRACT | REMOVED | Offline evidence scorer moved to `eshu-cli`. |
| `api` | RUNTIME | RETAINED | `start` launches the HTTP runtime delegate (`eshu-api`). |
| `assistant` | EXTRACT | REMOVED | Project-scoped guidance and preflight hook moved to `eshu-cli`. |
| `change` | EXTRACT | REMOVED | Read-only impact/plan client moved to `eshu-cli`. |
| `clean` | STUB | REMOVED | Removed stub pointing at admin cleanup flows (which stay). |
| `competitive-parity` | EXTRACT | REMOVED | Shipped-surface validator moved to `eshu-cli`. |
| `completion` | EXTRACT | RETAINED | Cobra-generated shell completion; mechanical root plumbing. |
| `component` | RETAIN | RETAINED | Local extension-host and core admission/grant/conformance tooling (`init`, `inspect`, `verify`, `install`, `list`, `enable`, `disable`, `uninstall`, `conform`, `index`, `grant`, `revoke-grant`, `grants`, `extraction-readiness`, `schema-versions`, `inventory`, `diagnostics`); `#8909` grant-gated conformance stays tested in-tree. |
| `config` | EXTRACT | REMOVED | Local config UX moved to `eshu-cli`; `go/internal/cli/config` package stays for `client.go` config resolution. |
| `delete` / `rm` | STUB | REMOVED | Removed stubs pointing at admin deletion flows (which stay). |
| `demo` | EXTRACT | REMOVED | Split per the arbiter ruling: command moved to `eshu-cli`; Compose assets and compatibility matrix moved to `eshu-deploy` under #8871. `ESHU_DEMO_COMPOSE_FILE` stays the cross-repo seam. |
| `demo-benchmark` | EXTRACT | REMOVED | Offline envelope scorer moved to `eshu-cli`. |
| `docs` | EXTRACT | REMOVED | `docs verify` CLI command moved to `eshu-cli`; `go/internal/cli/docs` stays in-tree while `go/cmd/golden-corpus-gate` imports it. |
| `doctor` | EXTRACT | REMOVED | Diagnostics reporter moved to `eshu-cli`. |
| `ecosystem` | EXTRACT | REMOVED | Ecosystem overview client and stubs moved to `eshu-cli`. |
| `evidence` | EXTRACT | REMOVED | Portable bundle export/validate client moved to `eshu-cli`. |
| `evidence-packet-dogfood` | EXTRACT | REMOVED | Offline benchmark scorer moved to `eshu-cli`. |
| `find` | EXTRACT | REMOVED | Read-only search client moved to `eshu-cli`. |
| `first-run` | EXTRACT | REMOVED | Guided onboarding flow moved to `eshu-cli`. |
| `first-run-benchmark` | EXTRACT | REMOVED | Offline envelope scorer moved to `eshu-cli`. |
| `finalize` | STUB | REMOVED | Deprecated removed stub; recovery is Go ingester owned. |
| `freshness` | EXTRACT | REMOVED | Read-only generation-lifecycle client moved to `eshu-cli`. |
| `graph` | RETAIN | RETAINED | Local backend sidecar lifecycle (`logs`, `start`, `status`, `stop`, `upgrade`). RUNTIME launcher retained in core with `local-host`/`localsupervisor` per the arbiter ruling. |
| `help` | EXTRACT | RETAINED | Cobra help; mechanical root plumbing. |
| `hosted-onboard` | EXTRACT | REMOVED | Team onboarding client moved to `eshu-cli`. |
| `hosted-setup` | EXTRACT | REMOVED | First-connection flow client moved to `eshu-cli`. |
| `i` | EXTRACT | REMOVED | Shortcut for `index` moved to `eshu-cli`. |
| `index` | RETAIN | RETAINED | Core bootstrap-index launcher (`runIndex` execs `eshu-bootstrap-index` with `ESHU_DISCOVERY_REPORT`). |
| `index-status` | EXTRACT | REMOVED | Read-only checkpoint status client moved to `eshu-cli`. |
| `install` | EXTRACT | RETAINED | Local backend tooling install (`nornicdb`) with `graphinstall` retained alongside `graph upgrade` and pinned install-seam/fail-closed source policy tests (`--sha256` required for remote sources, `--full` reserved, non-nil `VersionReader` required). |
| `investigation` | EXTRACT | REMOVED | Evidence-packet export client moved to `eshu-cli`. |
| `list` / `ls` | EXTRACT | REMOVED | Read-only repository listing clients moved to `eshu-cli`. |
| `local` | RETAIN | RETAINED | Zero-Docker embedded SQLite code-graph mode (`index`, `mcp`, `hooks install`, `hooks snippet`) retained in core `eshu` per the arbiter ruling (C2.6). |
| `local-host` | RUNTIME | RETAINED | Hidden re-exec target (`watch`, `mcp-stdio`) and `local-host/v1` protocol (`handshake`, `session`, `bootstrap-index`); internal plumbing, follows the supervisor. Never user-typed. |
| `m` | EXTRACT | REMOVED | Shortcut for `mcp setup` moved to `eshu-cli`. |
| `map` | EXTRACT | REMOVED | Bounded neighborhood client moved to `eshu-cli`. |
| `mcp` | EXTRACT / RUNTIME | RETAINED (`start` only) | `setup` and `tools` removed (moved to `eshu-cli`). `start` stays as the local MCP runtime launcher (`local-host mcp-stdio`, attached HTTP session, or `eshu-mcp-server`). |
| `n` | EXTRACT | REMOVED | Shortcut for `neo4j setup` moved to `eshu-cli`. |
| `neo4j` | EXTRACT | REMOVED | Connection-guidance text moved to `eshu-cli` alongside `config`. |
| `playbooks` | EXTRACT | REMOVED | Deterministic playbook list/resolve client moved to `eshu-cli`. |
| `query` | EXTRACT | REMOVED | Core read-path client moved to `eshu-cli`. |
| `report` | EXTRACT | REMOVED | Offline operator-digest renderer moved to `eshu-cli`. |
| `scan` | EXTRACT | REMOVED | Index-and-wait client moved to `eshu-cli`. |
| `serve` | RUNTIME | RETAINED | `start` launches the combined runtime delegate (`eshu-api`). |
| `service-report` | EXTRACT | REMOVED | Offline composer moved to `eshu-cli`. |
| `stats` | EXTRACT | REMOVED | Read-only indexing statistics client moved to `eshu-cli`. |
| `trace` | EXTRACT | REMOVED | Code-to-runtime evidence client moved to `eshu-cli`. Shared `traceExitCode` and `traceErrorCodeFromTransport` stay in `contract.go` for `component_api.go`. |
| `unwatch` | STUB | REMOVED | Removed stub; watcher lifecycle is ingester-runtime owned. |
| `version` | EXTRACT | RETAINED | Prints `buildinfo.AppVersion()`; mechanical root plumbing. |
| `vuln-scan` | EXTRACT | REMOVED | Vulnerability evidence client moved to `eshu-cli`. |
| `w` | RETAIN | RETAINED | Shortcut for `watch`; same treatment as `graph` until the versioned `local-host` entrypoint exists. |
| `watch` | RETAIN | RETAINED | Same treatment as `graph` per the arbiter ruling: re-execs `local-host watch` exactly like `graph start`. |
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
- Shared remote flags (`addRemoteFlags` in `basic.go`, read by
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
`ESHU_NORNICDB_RUNTIME`, `ESHU_AUTH_SETUP_REOPEN`.

## Output and exit contract

- Output (`output.go`): `printJSON` (indented, HTML-unescaped) for JSON output;
  `printError` (`Error: ` on stderr).
- Exit codes (`contract.go`): `0` success; `1` generic or uncoded failure
  (`commandExitError` with code 0 normalizes to 1; `main.go` exits 1 for
  uncoded errors); `2` invalid argument / not found / usage
  (`invalid_argument`, `not_found`, `scope_not_found`); `3` ambiguous;
  `4` `index_building` / stale; `5` `capability_degraded` / partial;
  `6` `unsupported_capability`. `traceExitCode` and `traceErrorCodeFromTransport`
  live in `contract.go` for `component_api.go` and the `#8874` wire-parity contract.

## Decided questions (arbiter verdict recorded)

The three open questions were decided by the arbiter verdict recorded in
(#8874):

- Version pairs and credentials: one tested pair at the first independent
  release, recorded in the `eshu-deploy` compatibility matrix; exact
  original-path SDK pins with no `replace` and no `go.work`; the
  `~/.eshu/.env` (0600) filesystem contract moves with `eshu-cli`.
- Demo distribution: the question manifest embeds in `eshu-cli`
  (`//go:embed`, on-disk file wins, CI byte-diff against the core spec at the
  paired tag); the Compose overlay stays in `eshu-deploy` (#8871).
- `local-host`: `eshu local-host` stays in the core `eshu` binary, with
  `graph`/`watch`/`w` retained until a versioned cross-repo `local-host/v1`
  entrypoint ships.
