# Local Supervisor

## Purpose

`localsupervisor` is the local Eshu service. It takes ownership of a workspace,
starts embedded Postgres and (in `local_authoritative`) a NornicDB graph
backend, supervises the ingester and reducer as child processes, serves MCP
sessions (a loopback session `eshu-api` against Neo4j plus the satellite
`eshu-mcp-server` with a stdio-to-HTTP bridge, see `mcpbridge.go`), and tears
all of it back down on
exit. It also owns the read side an operator sees through
`eshu graph status`, `eshu graph logs`, `eshu graph stop`, and
`eshu graph upgrade`.

Three internal re-exec paths reach it (`eshu graph start` and `eshu watch`
re-exec into `eshu local-host watch`, and `eshu mcp start` stdio re-execs into
`eshu local-host mcp-stdio`), and external CLI hosts such as `eshu-cli` drive
the `local-host/v1` protocol through `eshu local-host handshake`,
`eshu local-host session`, and `eshu local-host bootstrap-index`.

## Ownership boundary

This package owns supervision: the owner lock and record, process lifecycle,
child environments, graph backend startup and shutdown, and the two
post-drain finalizers. It does not own cobra wiring — flags, printing, and the
exit-code contract stay in `go/cmd/eshu` (`graph.go`, `local_host.go`,
`service.go`), because `go/cmd/eshu` is `package main` and nothing can import
it.

Callers pass an `io.Writer` and get the schema-bootstrap lines and the
start-up warnings on it, so a test can capture what an operator would see.
`TestRunOwnedHostWithLayoutWritesOperatorLinesToInjectedWriter` is that test,
and it is the only one in the package that reads the writer back — the CLI
passes `os.Stderr`, so a call site left on `os.Stderr` would look identical in
a CLI parity check.

Other writes reach a process stream directly instead. Some of them carry no
message of this package's own:

- Terminal log mode gives a child `exec.Cmd` `os.Stdout`/`os.Stderr` directly,
  because the point of that mode is for the child's own output to reach the
  operator's terminal.
- The embedded graph runtime pipes the process-global streams into the graph
  log while NornicDB starts, then restores them once the backend answers.
- The same runtime points the standard `log` package at that graph log
  (`redirectEmbeddedNornicDBStandardLogger`) and leaves it there until the
  backend stops. Unlike the stream swap above, this one covers the whole run.

The last two are compiled only under the `nolocalllm` build tag; a plain build
gets the stub, which redirects nothing.

The rest is this package's own operator output, and a caller's `io.Writer`
redirects none of it:

- The local progress display writes to `localHostProgressWriter` in
  `progress.go`, which is `os.Stderr`. Both renderers use it, the plain one and
  the Bubble Tea TUI, and it is live on `eshu watch` and `eshu graph start`.
- `children.go` logs a `slog` record when a child exits cleanly and the service
  stays up, and `graph_bootstrap.go` passes `slog.Default()` to
  `graph.EnsureSchemaWithBackend`, which logs a record per schema statement.
  The `eshu` binary installs no `slog` handler, and Go's default one writes
  through the standard `log` package — so these two follow that package's
  writer. On a plain build, or with `ESHU_NORNICDB_RUNTIME=process`, that is
  `os.Stderr`. Under `nolocalllm` with the embedded runtime up, both fall
  inside the standard-logger redirect above and go to
  `<logs>/graph-nornicdb.log`: the graph starts before the schema bootstrap
  runs and before any child is supervised.

Workspace layout, the owner lock, the owner record, and embedded Postgres
belong to `internal/eshulocal`. Installing and verifying a NornicDB binary
belongs to `internal/cli/graphinstall`, which this package calls through
`ReadGraphVersion`.

## Exported surface

See `doc.go` for the godoc contract. The surface splits four ways:

- **Owner lifecycle** — `RunOwnedHost`, `RunOwnedHostWithLayout`,
  `RunAttachedMCPStdio`, `HostMode`/`ModeWatch`/`ModeMCPStdio`, `BuildLayout`.
- **`local-host/v1` protocol (`protocol.go`)** — `ProtocolV1`,
  `ProtocolV1Version`, `ValidateProtocol`, `HandshakeRecord`, `WriteHandshake`,
  `SessionDiscoveryRecord`, `SessionOptions`, `RunSession`,
  `BootstrapIndexOptions`, `RunBootstrapIndex`.
- **Graph subcommand logic** — `LayoutForWorkspaceRoot`, `StatusForLayout`,
  `StatusOutput`, `LogsForLayout`, `StopForLayout`, `UpgradeForLayout`,
  `ValidateProgressMode`, `ValidateLogMode`, `ReadGraphVersion`,
  `ResolveGraphBinary`.
- **Attach-and-supervise helpers other commands share** — `RuntimeConfig`,
  `RuntimeConfigFromOwnerRecord`, `ManagedGraph`, `ManagedGraphFromRecord`,
  `StartManagedNornicDB`, `StopManagedGraph`, `ChildEnv`, `ChildOverrides`,
  `Child`, `StartChildProcess`, `StopChildProcess`, `WaitManagedChildren`,
  `WaitOwnerChildren`, `MCPSession`, `StartMCPSession`, `RunMCPBridge`,
  `RunAttachedMCPHTTP`,
  `MCPHTTPAllowUnauthenticatedOverride`, and the health/record seams
  `ReadOwnerRecord`, `ProcessAlive`, `SocketHealthy`, `GraphHealthy`.

The surface is wide because `eshu vuln scan` reimplements attach-or-start
rather than calling one entry point. Giving that command a single
`AttachOrStart(layout)` would let roughly twenty of these names go back to
unexported; that is a vuln-scan refactor, not part of this package.

The parent-environment seam is not here: this package reads it through
`procexec.Environ` and layers child environments with
`procexec.MergeEnvironment`. `eshu watch`, `eshu scan`, and `eshu vuln scan`
build child environments that must agree with the ones built here, so both
sides share the one seam in `go/internal/cli/procexec` — two separate seams
would let a test stub one and silently miss the other.

## Dependencies

`internal/eshulocal` (workspace layout, owner lock and record, embedded
Postgres), `internal/fsrepodiscovery` (pure-stdlib filesystem repository
discovery for deferred content-search index projector counts),
`internal/cli/graphinstall` (binary install and the managed-binary
lookup), `internal/graph` and `internal/graphschemacompat` (graph schema
bootstrap and its applied marker), `internal/storage/postgres` (bootstrap
definitions, content-search indexes, IaC reachability materialization),
`internal/status` (the progress report), `internal/buildinfo`, and
`internal/cpubudget`.

This package stays pure-Go under `CGO_ENABLED=0` and imports zero packages
under `internal/collector` or `internal/parser` (pinned by
`pure_go_boundary_test.go` and the `localsupervisor-no-collector` depguard
rule).

Under the `nolocalllm` build tag it also imports
`github.com/orneryd/nornicdb/pkg/{auth,bolt,buildinfo,config,cypher,server,storage}`
for the in-process graph runtime.

## Telemetry

This package emits no `eshu_dp_*` metrics and opens no spans. Its operator
signals are the bootstrap and warning lines written to the caller's
`io.Writer`, the progress display on `os.Stderr`, the `slog` records for a
clean child exit and for each graph schema statement, the child service logs
under the workspace log directory, the graph backend log at
`<logs>/graph-nornicdb.log`, and the owner record that `eshu graph status`
reads back. The services it supervises carry their own instrumentation.

Where to read those two `slog` records depends on the build, and an operator
looking in the wrong place will not find them. They go through Go's default
handler, which writes through the standard `log` package. A plain build, or
`ESHU_NORNICDB_RUNTIME=process`, leaves that writer on `os.Stderr`. A
`nolocalllm` build running the embedded graph runtime redirects it for the
backend's whole life, so both records land in `<logs>/graph-nornicdb.log`
alongside NornicDB's own output.

## Gotchas / invariants

- **One owner per workspace.** The owner lock is held for the whole run.
  Attach paths check `ProcessAlive` and `SocketHealthy` before trusting a
  record, and a stale record is reclaimed under the lock — never by signalling
  a pid, which may have been reused.
- **Teardown is by `defer`, in reverse order.** A failure part-way through
  startup unwinds everything already started. Adding a resource means adding
  its `defer` next to the code that started it, not at the end.
- **`local_authoritative` resets state before Postgres starts.** The Postgres
  data directory, graph data directory, and repo cache are removed on every
  authoritative start; that profile rebuilds from the workspace source tree.
- **The embedded graph runtime is build-tagged.** `graph_embedded_nornicdb.go`
  (`nolocalllm`) and `graph_embedded_stub.go` (`!nolocalllm`) declare the same
  two names. A text search shows them referencing each other; only one is ever
  compiled. Build both configurations when changing either.
- **The embedded runtime swaps the process-global `os.Stdout`/`os.Stderr`**
  while NornicDB starts, to keep its startup chatter out of an MCP stdio
  session, and restores them after readiness. Do not run it concurrently with
  anything else writing to those streams.
- **Worker-count overrides never overwrite an operator's value.** The
  CPU-aware defaults apply only to the authoritative/NornicDB pair and only
  when the variable is unset.
- **`eshu local-host` is hidden on purpose.** It is an internal re-exec target.
  Changing its argv contract breaks `basic.go`, which launches it through a
  string argument to `syscall.Exec` that no symbol search can see.

## Related docs

- `docs/public/deployment/service-runtimes.md`
- `docs/public/run-locally/index.md`
- `docs/public/reference/graph-backend-operations.md`
- `docs/internal/nornicdb/tuning.md`
