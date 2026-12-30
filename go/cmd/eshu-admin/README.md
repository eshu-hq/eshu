# eshu-admin

## Purpose

`eshu-admin` is the core Eshu administrative, repair, and component
extension-host utility.

User-facing query, discovery, onboarding, analysis, vulnerability-scan, and
report commands live in `eshu-hq/eshu-cli`. The local runtime surface
(embedded SQLite code graph, embedded Postgres, local-host supervisor, and
its service launchers) was removed in the pure-Go core excision; run
`eshu-api`, `eshu-mcp-server`, and `eshu-bootstrap-index` directly instead.

## Ownership boundary

This binary owns the Cobra command tree and flag parsing for the retained
core administrative commands. It launches no services and supervises no
local runtime.

Reusable command logic lives under `go/internal/cli/*` (`admin`, `apierr`,
`component`, `config`) because this directory is `package main`
and cannot be imported.

## Entry points

- `main` in `go/cmd/eshu-admin/main.go` (delegates to `rootCmd.Execute`)
- root command in `go/cmd/eshu-admin/root.go` (`version`, `help`, plus Cobra `completion`)
- subcommands:
  - operator workflows at the top level (`admin.go`, `admin_facts.go`,
    `admin_collector_failure.go`, `admin_nvd_baseline.go`,
    `admin_reopen_setup.go`, `admin_scope_retire.go`, wrapping
    `internal/cli/admin`): `collector-failure` (`list`, `acknowledge`),
    `facts` (`list`, `decisions`, `replay`, `dead-letter`, `skip`, `backfill`,
    `replay-events`), `initial-credential`, `nvd-baseline` (`pause`, `resume`,
    `status`), `reindex`, `reopen-setup`, `repository` (`retire`),
    `reset-initial-credential`, `scope` (`retire`, `retire-status`),
    `tuning-report`. The same tree is also registered under a hidden `admin`
    alias command, so older `eshu-admin admin <subcommand>` invocations from
    scripts and runbooks keep working
  - `status [--format text|json]` (`status.go`): renders the shared status
    report straight from Postgres, through the same `status.LoadReport` path
    the runtime `/admin/status` surface uses. This replaces the retired
    standalone `eshu-admin-status` binary (`go/cmd/admin-status`)
  - `component` (`component.go`, `component_api.go`, `component_grants.go`,
    `component_trust.go`, wrapping `internal/cli/component`): `init collector`,
    `inspect`, `verify`, `install`, `list`, `enable`, `disable`, `uninstall`,
    `conform`, `index verify`, `grant`, `revoke-grant`, `grants`, `inventory`,
    `diagnostics`, `extraction-readiness`, `schema-versions`. Trust policy
    reads the same `ESHU_COMPONENT_*` variables the services do, including
    `ESHU_COMPONENT_CORE_VERSION` (or `--core-version`), and
    `inspect`/`verify`/`conform` honor recorded producer grants in
    `--component-home`

## Configuration

Persistent flag in `root.go`: `--database` sets `ESHU_RUNTIME_DB_TYPE` for
the process. Root flags `--version` and `-v`, plus the `eshu-admin version`
command, print the build-time application version from `internal/contract/build`.
Retained API clients (the operator workflows, `component inventory|diagnostics`) share
`--service-url`, `--api-key`, and `--profile` via `client.go` and
`internal/cli/config`.

## Telemetry

The Cobra dispatcher does no OTEL bootstrap. Errors print to `os.Stderr`;
the binary exits with `commandExitError.ExitCode()` when coded or 1 on any
other Cobra error.

`component extraction-readiness [collector-family]` is a local, offline reader
over the static `internal/correlation/extraction` policy catalog. It calls no API and opens
no datastore.

## Gotchas / invariants

Two invariants belong to the root command rather than to any subcommand:

- `SilenceUsage` and `SilenceErrors` are set on the root command
- `--database` mutates the process environment via `os.Setenv`

## Related docs

- [Service runtimes](../../../docs/public/deployment/service-runtimes.md)
