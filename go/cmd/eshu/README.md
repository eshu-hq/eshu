# eshu

## Purpose

`eshu` is the core Eshu administrative, repair, component extension-host,
local-host/graph supervisor, bootstrap-indexing, and runtime-launcher utility.

User-facing query, discovery, onboarding, analysis, vulnerability-scan, and
report commands live in `eshu-hq/eshu-cli` (retired from this tree in `#9671`).

## Ownership boundary

This binary owns the Cobra command tree, flag parsing, and local Eshu service
orchestration for retained core commands. It does not own service runtime
internals: `eshu api start` and `eshu serve start` exec `eshu-api`,
`eshu index` execs `eshu-bootstrap-index`, and standalone `eshu mcp start`
execs `eshu-mcp-server`. `eshu graph start` owns the local-authoritative
supervisor and discovers `eshu-reducer` and `eshu-ingester` via `PATH`.

Reusable command logic lives under `go/internal/cli/*` (`admin`, `apierr`,
`component`, `config`, `docs`, `localsupervisor`, `procexec`)
because this directory is `package main` and cannot be imported. Service launch
detail: `eshu mcp start` stdio and standalone HTTP exec into
`local-host mcp-stdio` and `eshu-mcp-server` (`-addr`/`-core-base-url`); the
`--workspace-root` HTTP path delegates in-process to
`localsupervisor.RunAttachedMCPHTTP`, which supervises a session `eshu-api`
plus the satellite. The satellite address travels on flags, never on
`ESHU_MCP_ADDR` (retired).

## Entry points

- `main` in `go/cmd/eshu/main.go` (delegates to `rootCmd.Execute`)
- root command in `go/cmd/eshu/root.go` (`version`, `help`, plus Cobra `completion`)
- subcommand groups:
  - `admin` (`admin.go`, `admin_collector_failure.go`, `admin_nvd_baseline.go`,
    `admin_reopen_setup.go`, `admin_scope_retire.go`, wrapping
    `internal/cli/admin`): `collector-failure` (`list`, `acknowledge`),
    `facts` (`list`, `decisions`, `replay`, `dead-letter`, `skip`, `backfill`,
    `replay-events`), `initial-credential`, `nvd-baseline` (`pause`, `resume`,
    `status`), `reindex`, `reopen-setup`, `repository` (`retire`),
    `reset-initial-credential`, `scope` (`retire`, `retire-status`),
    `tuning-report`
  - `component` (`component.go`, `component_api.go`, `component_grants.go`,
    `component_trust.go`, wrapping `internal/cli/component`): `init collector`,
    `inspect`, `verify`, `install`, `list`, `enable`, `disable`, `uninstall`,
    `conform`, `index verify`, `grant`, `revoke-grant`, `grants`, `inventory`,
    `diagnostics`, `extraction-readiness`, `schema-versions`. Trust policy
    reads the same `ESHU_COMPONENT_*` variables the services do, including
    `ESHU_COMPONENT_CORE_VERSION` (or `--core-version`, `#9090`), and
    `inspect`/`verify`/`conform` honor recorded producer grants in
    `--component-home` (`#8909`)
  - `graph` (`graph.go`, wrapping `internal/cli/localsupervisor`):
    `graph logs|start|status|stop`
  - `watch` and `w` (`watch.go`): re-exec `local-host watch` for a workspace
  - `local` (`local.go`, `local_runtime.go`, wrapping `internal/storage/localgraph`
    and `internal/localhooks`): zero-Docker embedded SQLite code-graph mode
    (`index` with opt-in `--go-typecheck` compiler-exact Go analysis and
    optional `--scip` ingestion, `dead-code` per-scope exact dead-code
    evaluation with canonical truth output (auto-indexes when empty;
    `--go-typecheck` indexes and analyzes first), `mcp` delegating stdio
    serving to `eshu-mcp --transport stdio --local-sqlite`, `hooks install`
    (generated hooks pin `--go-typecheck=false`), `hooks snippet`)
  - `local-host` (hidden, `local_host.go`): internal re-exec target (`watch`,
    `mcp-stdio`) and `local-host/v1` protocol (`handshake`, `session`,
    `bootstrap-index`) with signal handling over `internal/cli/localsupervisor`
  - `index` (`basic.go`): launches `eshu-bootstrap-index` with optional
    `--force` and `--discovery-report` (`ESHU_DISCOVERY_REPORT`)
  - `mcp start`, `api start`, `serve start` (`service.go`): local/runtime
    service delegates

## Configuration

Persistent flags in `root.go`: `--database` sets `ESHU_RUNTIME_DB_TYPE`
for the process; `-V`, `--visual` toggles interactive graph visualization.
Root flags `--version` and `-v`, plus the `eshu version` command, print the
build-time application version from `internal/buildinfo`. Retained API clients
(`admin`, `component inventory|diagnostics`) share `--service-url`, `--api-key`,
and `--profile` via `client.go` and `internal/cli/config`. Service launch reads
the runtime env contract (`ESHU_API_ADDR`, `ESHU_MCP_TRANSPORT`,
`ESHU_POSTGRES_DSN`, `ESHU_GRAPH_BACKEND`, `NEO4J_*`).

## Telemetry

The Cobra dispatcher does no OTEL bootstrap. Telemetry runs inside each
launched runtime via the shared `telemetry` package. Errors print to
`os.Stderr`; the binary exits with `commandExitError.ExitCode()` when coded or
1 on any other Cobra error.

`component extraction-readiness [collector-family]` is a local, offline reader
over the static `internal/extraction` policy catalog. It calls no API and opens
no datastore.

## Gotchas / invariants

Local-host, owner lock, worker sizing, progress panel, and `mcp start` attach
invariants live in
[`gotchas-local-runtime-and-graph.md`](gotchas-local-runtime-and-graph.md).

Two invariants belong to the root command rather than to any subcommand:

- `SilenceUsage` and `SilenceErrors` are set on the root command
- `--database` mutates the process environment via `os.Setenv`

## Related docs

- [Service runtimes](../../../docs/public/deployment/service-runtimes.md)
- [CLI extraction inventory](cli_extraction_inventory.md)
- [eshu-cli extraction contract](testdata/8874-eshu-cli-contract.md) —
  version pairs, credential handling, demo asset split, and local-host boundary
  (`#8874`, `#9671`)
