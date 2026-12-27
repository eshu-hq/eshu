# Local Supervisor

## Purpose

`localsupervisor` is the local Eshu service. It takes ownership of a workspace,
starts embedded Postgres, supervises the ingester and reducer as child
processes (targeting Neo4j in `local_authoritative`), serves MCP sessions (a
loopback session `eshu-api` against Neo4j plus the satellite `eshu-mcp-server`
with a stdio-to-HTTP bridge, see `mcpbridge.go`), and tears all of it back down
on exit. It also owns the read side an operator sees through `eshu graph status`,
`eshu graph logs`, and `eshu graph stop`.

Three internal re-exec paths reach it (`eshu graph start` and `eshu watch`
re-exec into `eshu local-host watch`, and `eshu mcp start` stdio re-execs into
`eshu local-host mcp-stdio`), and external CLI hosts such as `eshu-cli` drive
the `local-host/v1` protocol through `eshu local-host handshake`,
`eshu local-host session`, and `eshu local-host bootstrap-index`.

## Ownership boundary

This package owns supervision: the owner lock and record, process lifecycle,
child environments, Neo4j graph health/schema wiring, and the two post-drain
finalizers. It does not own cobra wiring — flags, printing, and the exit-code
contract stay in `go/cmd/eshu` (`graph.go`, `local_host.go`, `service.go`),
because `go/cmd/eshu` is `package main` and nothing can import it.

Callers pass an `io.Writer` and get the schema-bootstrap lines and the
start-up warnings on it, so a test can capture what an operator would see.
`TestRunOwnedHostWithLayoutWritesOperatorLinesToInjectedWriter` is that test,
and it is the only one in the package that reads the writer back — the CLI
passes `os.Stderr`, so a call site left on `os.Stderr` would look identical in
a CLI parity check.

Other writes reach a process stream directly instead:

- Terminal log mode gives a child `exec.Cmd` `os.Stdout`/`os.Stderr` directly,
  because the point of that mode is for the child's own output to reach the
  operator's terminal.
- The local progress display writes to `localHostProgressWriter` in
  `progress.go`, which is `os.Stderr`. Both renderers use it, the plain one and
  the Bubble Tea TUI, and it is live on `eshu watch` and `eshu graph start`.
- `children.go` logs a `slog` record when a child exits cleanly and the service
  stays up, and `graph_bootstrap.go` passes `slog.Default()` to
  `graph.EnsureSchemaWithBackend`, which logs a record per schema statement to
  `os.Stderr` through Go's default `slog` handler.

Workspace layout, the owner lock, the owner record, and embedded Postgres
belong to `internal/eshulocal`.

## Exported surface

See `doc.go` for the godoc contract. The surface splits four ways:

- **Owner lifecycle** — `RunOwnedHost`, `RunOwnedHostWithLayout`,
  `RunAttachedMCPStdio`, `HostMode`/`ModeWatch`/`ModeMCPStdio`, `BuildLayout`.
- **`local-host/v1` protocol (`protocol.go`)** — `ProtocolV1`,
  `ProtocolV1Version`, `ValidateProtocol`, `HandshakeRecord`, `WriteHandshake`,
  `SessionDiscoveryRecord`, `SessionOptions`, `RunSession`,
  `BootstrapIndexOptions`, `RunBootstrapIndex`.
- **Graph subcommand logic** — `LayoutForWorkspaceRoot`, `StatusForLayout`,
  `StatusOutput`, `LogsForLayout`, `StopForLayout`, `ValidateProgressMode`,
  `ValidateLogMode`.
- **Attach-and-supervise helpers other commands share** — `RuntimeConfig`,
  `RuntimeConfigFromOwnerRecord`, `ManagedGraph`, `ManagedGraphFromRecord`,
  `StopManagedGraph`, `ChildEnv`, `ChildOverrides`, `Child`,
  `StartChildProcess`, `StopChildProcess`, `WaitManagedChildren`,
  `WaitOwnerChildren`, `MCPSession`, `StartMCPSession`, `RunMCPBridge`,
  `RunAttachedMCPHTTP`, `MCPHTTPAllowUnauthenticatedOverride`, and the
  health/record seams `ReadOwnerRecord`, `ProcessAlive`, `SocketHealthy`,
  `GraphHealthy`.

The parent-environment seam is not here: this package reads it through
`procexec.Environ` and layers child environments with
`procexec.MergeEnvironment`, shared with `go/cmd/eshu` via
`go/internal/cli/procexec`.

## Dependencies

`internal/eshulocal` (workspace layout, owner lock and record, embedded
Postgres), `internal/apicontract` (profile and graph-backend parsing),
`internal/fsrepodiscovery` (pure-stdlib filesystem repository discovery for
deferred content-search index projector counts), `internal/graph` and
`internal/graphschemacompat` (Neo4j graph schema bootstrap and its applied
marker), `internal/storage/postgres` (bootstrap definitions, content-search
indexes, IaC reachability materialization), `internal/status` (the progress
report), `internal/buildinfo`, and `internal/cpubudget`.

This package stays pure-Go under `CGO_ENABLED=0` and imports zero packages
under `internal/collector` or `internal/parser` (pinned by
`pure_go_boundary_test.go` and the `localsupervisor-no-collector` depguard
rule).

## Telemetry

This package emits no `eshu_dp_*` metrics and opens no spans. Its operator
signals are the bootstrap and warning lines written to the caller's
`io.Writer`, the progress display on `os.Stderr`, the `slog` records for a
clean child exit and for each graph schema statement, the child service logs
under the workspace log directory, the graph log at `<logs>/graph.log`, and the
owner record that `eshu graph status` reads back. The services it supervises
carry their own instrumentation.

## Gotchas / invariants

- **Neo4j is the only supported graph backend.** Non-Neo4j `ESHU_GRAPH_BACKEND`
  values and owner records fail closed. Eshu does not embed or spawn a managed
  graph binary; operators run Neo4j externally (for example via Docker Compose)
  or use `local_lightweight`.
- **One owner per workspace.** The owner lock is held for the whole run.
  Attach paths check `ProcessAlive` and `SocketHealthy` before trusting a
  record, and a stale record is reclaimed under the lock — never by signalling
  a pid, which may have been reused.
- **Teardown is by `defer`, in reverse order.** A failure part-way through
  startup unwinds everything already started. Adding a resource means adding
  its `defer` next to the code that started it, not at the end.
- **`local_authoritative` resets state before Postgres starts.** The Postgres
  data directory, runtime directory, and repo cache are removed on every
  authoritative start; that profile rebuilds from the workspace source tree.
- **Worker-count overrides never overwrite an operator's value.** The
  CPU-aware defaults apply only to the `local_authoritative` + Neo4j pair and
  only when the variable is unset.
- **`eshu local-host` is hidden on purpose.** It is an internal re-exec target.
  Changing its argv contract breaks `watch.go` and `graph.go`, which launch it
  through string arguments to `procexec.Exec` that no symbol search can see.

## Related docs

- `docs/public/deployment/service-runtimes.md`
- `docs/public/run-locally/index.md`
- `docs/public/reference/graph-backend-operations.md`
