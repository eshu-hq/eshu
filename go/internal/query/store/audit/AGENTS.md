# Agent instructions: audit

Read `doc.go` and `README.md` first, and `PROBES.md` before touching a
handler probe, the port or route guard, the tool replay, or a no-store probe.

## Invariants

- This package imports no handler or store package outside tests. The tests
  import the production handlers and stores they probe (the root `query`
  package, its handler subpackages, and the Postgres stores `serve_router.go`
  wires, and `serviceintelhttp` for the report's section source),
  `querycontract`, `capabilitycatalog`, the MCP root and router (the
  route coverage guard dispatches matrix tools), `askwiring`, `query/ask` and
  `semanticprofile` (the delegated Ask probes), and `golang.org/x/tools/go/packages`
  (it type-checks the handler source); the non-test code imports
  only `facts`, `storage/postgres/array`, and `storage/postgres/db`.
- A new classifier rule needs a seeded RED/GREEN pair in `classify_test.go` or
  in a sibling test file named for the rule (`cte_shadow_test.go`,
  `kind_like_test.go`, `kind_projection_test.go`, `kind_review_test.go`,
  `kind_free_test.go`, `structural_test.go`, `mutation_writes_test.go`):
  a statement that fails under a declaration that omits the store, and passes
  under one that names it.
- A waiver list may only shrink. Adding a probe or an owner and deleting the
  waiver line is the normal change; raising a ceiling constant needs a stated
  reason in the PR. The probe ceiling is zero: a new capability lands with its
  probe, and a capability that cannot be probed honestly needs an arbiter
  ruling before any waiver line returns.
- The structural-table allow-list (`structuralTables`, `structural.go`) names
  tables that scope or authorize a read. Each entry states why. A structural
  read lands in `Used.Structural` with no store token. Whether such a table
  answers is a property of the capability: a `structuralAnswers` entry (with a
  reason) promotes it to `read_table:<table>` for that one capability, through
  `PromoteStructural`. Compare every matrix declaration with `UndeclaredFor`,
  never with `Undeclared`; `TestEveryDeclarationComparisonPromotesStructuralAnswers`
  fails on any `audit.Undeclared(...)` selector call whose declaration is not `nil` or a literal
  written at the call; it does not see an aliased import, a method value or an unqualified call (a classifier case passes `UndeclaredFor` the empty
  capability). The guards in `structural_guards_test.go` fail a probed
  capability whose probes name no store after promotion (G1), a stale entry
  (G2), and a structural token declared without an entry or an entry without
  its token (G3). Do not add a table or an entry to hide a read that should be
  declared, and never map such a read to `status_fixed`.
- A recorded write statement (INSERT, UPDATE, DELETE, MERGE, TRUNCATE, also
  after a `WITH` list or as a data-modifying CTE) is unresolved unless
  `mutationWrites` (`mutation_writes.go`) pins it with its statement fragment,
  its target and a reason. A pin exempts only the target: every other relation
  in the statement is still a read. `TestEveryMutationWritePinIsExercised`
  fails on a pin no probe exercises. Never pin a read.
- A fact_records read the classifier cannot attribute to a kind is a failure,
  not a skip. The one exception is a pinned kind-free read (`kindFreeReads` in
  `kind_free.go`): a recorded read that restricts no kind on purpose reads
  every kind and attributes both fact_records tokens. Each pin needs a reason;
  the kind canary fails on a pin no probe exercises. Do not turn "no kind
  predicate" into "every kind" anywhere else. A kind predicate ORed with a
  stable-key re-read (the delta overlay inputs) is a key-back, not a
  kind-free read: pin it in `kindKeyBacks` with where its keys come from. A
  canary-only exception, an alias whose restriction is a bare `fact_kind`
  column the canary does not credit, goes in `kindBareColumnPins`
  (`canary_test.go`) with the reason the column resolves to that alias; it
  fails as stale like a join-back. `canaryPins` joins all three lists.
- A seeded RED/GREEN case lands with every classifier rule that can drop a read:
  dead-branch removal, system catalogs, the watermark alias, structural tables,
  and each parseable shape in `shapes_test.go`.
- A readiness-style read that reaches a response is declared, never listed as
  "supporting". The supporting list holds only tables no probe reaches live.
- `GraphRecorder` satisfies `querycontract.GraphQuery` structurally. Keep its
  method signatures in step with that port; the compile-time assertion in
  `graph_recorder_test.go` fails when they drift. Do not import
  `querycontract` into non-test code to fix a drift.
- Record content-store reads with the production `query.ContentReader` on a
  `Recorder` (`newContentRecorder`), never with a fake that tags every port
  call `content_search`. A port method can read only structural tables.
- A test store that answers a statement for the `Recorder`
  (`rowAnsweringStore`) records through the same `Recorder` and answers only
  a row a real database can return, one that changes no store attribution
  (the content reference index `SELECT EXISTS`).
- A store behind a found row gets a seeded probe that supplies the row, and
  a test that pins the probe reaches it (`probes_handler_l6_found_test.go`
  for the incident, service and workload context and repository context
  manifest overlay routes). Only the trace deployment chain
  route reaches the ECS task and live pod template stores
  (`foundServiceProbes`, `TestFoundServiceProbeReachesTheLiveStores`).
- A `FactStore` port that production builds over `pgstatus.SQLDB` on the
  writer stays on that wiring in the probe; when the audited branch needs rows,
  seed them with `recordingDBAnswering` (the delta-union completeness probe,
  `wiredAdminHandlerAnswering`) and pin the reads it reaches
  (`TestDeltaUnionProbeReachesEveryRead`). Never swap in a pass-through
  `db.ExecQueryer` on the `Recorder`.
- `productionPorts` counts a port set on an `APIRouter` handler field
  (`router.Admin.Recovery = ...`) only for a handler type in
  `probedHandlerPorts` (`routerFieldLiteral`); add the type's entry before
  relying on it.
- A graph read `ClassifyGraph` cannot attribute is unresolved, never skipped. A
  new `ClassifyGraph` rule lands with a seeded RED/GREEN case in
  `graph_recorder_test.go`.
- A probe that drives graph or content reads compares one used set:
  `Union(Classify(...), ClassifyGraph(...))` against the declaration.
- A capability that declares exactly `[status_fixed]` is probed with a
  no-store probe (`noStoreProbeFamilies`), which must read nothing in every
  variant, with at least one probe per route that drives its 2xx answer. Do
  not use `status_fixed` for a route that reads a status table or the graph,
  and do not exempt a reading route.
- A capability that declares exactly `[delegated]` must be in the one-entry
  `delegatedCapabilities` allow-list (a second entry needs a new arbiter
  ruling) and is probed in `delegatedProbeFamilies`. Its handler is built only
  through `askwiring.BuildAskHandler` with a fake getenv, a scripted
  `httptest` provider and the capturing `delegatedInner` handler; never
  hand-build an Asker in a real probe. An answer probe must dispatch at least
  one inner request (none means `status_fixed`), each on a registered route
  and equal to the router's request for its scripted call, and its own routes
  read nothing. The nil-Asker 503 is a named refusal probe. `TestDelegatedPortPin`
  replaces the `serve_*.go` port guard for `ask.Handler`: widen its fields or
  `BuildAskHandler`'s signature only with the probes. `delegateToolsWithoutCapability`
  lists the read-only tools no capability owns and may only shrink.
- Every other handler probe sends its request with no auth context and must
  read at least one store. `handlerProbes` derives a variant per grant in
  `scopedGrants` for every probe, and the tool replay sends every request in each auth state; do
  not add a probe that bypasses `serve` or a replay path that drops the auth
  states, or a grant-only read goes unaudited. Name the route's variants (global versus repository-selected,
  ready versus legacy) in `probes_handler_*_test.go`; a handler that answers 400
  before any read is a probe that drives nothing.
- Build a probed handler with its builder in a
  `probes_handler_wiring*_test.go` file (the `wired*` builders and most
  no-store `*Build` builders; `supplyChainBuild` sits beside `noStoreProbe`),
  never with a hand-picked subset of ports. The port guard parses the
  `serve_*.go` files and `cmd/core-api/main_wiring.go` (the report handler's
  composition root). A
  port the probe leaves unset records nothing, so its stores go undeclared.
  `TestHandlerProbesWireEveryProductionPort` fails on an unset production port
  with no reason in `probedHandlerPorts`. A new handler type needs an entry
  there. A reason says why the probed routes cannot read through that port;
  "the probe does not need it" is not a reason.
- Wire a port whose production constructor takes a `*sql.DB` with
  `recordingDB` (`sqldb_recorder_test.go`) on the probe's `Recorder`. Never
  leave it unset as unprobeable, and never give it a database of its own: its
  statements must land on the probe's record. It answers every statement
  empty and panics when a `Recorder.Rows` hook answers one with a row. To
  walk a `*sql.DB`-only store past a read that needs rows (the manifest
  dependency delta overlay), seed driver values with `recordingDBAnswering`
  and pin in a test that each seeded statement fires
  (`TestManifestProbeReachesEveryRead`).
- The `Recorder` answers every `QueryRowContext` with `sql.ErrNoRows`, which a
  single-row read never returns in production. `existsAnswering`
  (`probes_handler_wiring_l6_test.go`) answers a `SELECT EXISTS` with one row so
  the service story, context and report routes reach the reads after it; it
  still records every statement. Do not widen it to answer other statements:
  a probe that needs a row answers it through `Recorder.Rows`.
- A handler-probed capability counts as probed only when its probes drive
  every route that serves it. `TestHandlerProbesCoverEveryCapabilityRoute`
  derives those routes from the source and the matrix tools; do not keep a
  hand list of them. A capability with a route that cannot be probed honestly
  (an unresolved or misread statement) goes in `partialHandlerCapabilities`
  with the route and the reason, which leaves it unprobed and so fails the
  zero probe ceiling until it is fixed (empty today). Do not add a
  `routeCoverageExemptions` entry for a route that reads a store. A route that
  serves the capability only as a section of another capability's response
  goes in `sectionRoutes` with its owner, its holder functions and a probe of
  the section's production source.
- Every request a covered capability's MCP tools send is replayed through the
  wired handlers (`probes_tool_replay_test.go`) and audited against that
  capability. A tool route whose every replayed shape reads nothing needs a
  `toolReplayExemptions` entry with a reason; do not add one for a route that
  reads a store. A request shape the classifier misreads keeps the capability
  in `partialHandlerCapabilities`; it never gets an exemption.
- A tool route the source credits only to a waived or partial capability is
  required of the tool's own capability. Probe it there or keep that
  capability waived.
- A probe may sit on a route its capability's own matrix tool dispatches to
  (`toolServedRoutes`) although the source credits that route to another
  capability. Its reads must then fit every credited capability whose probes
  count (`crossDeclarationProblems`). Fix a failure by resolving which
  capability answers the route; never weaken the check or pass a tool-served
  set with the empty pattern.
- Read registered probes from one measurement. `handlerProbes` returns a copy
  of a set built once per test binary, and `registeredProbeRuns`
  (`probes_handler_runs_test.go`) drives each registered probe once and keeps
  its statements, graph reads, matched routes, handler and used set. A guard
  or seeded pair over registered probes reads those runs; it never drives
  `handlerProbes()` again with `handlerUsed` or `p.run`. A pair over one
  capability reads `registeredRunsOf`; a pair over one family reads
  `registeredRunsFor`, which matches each named probe to its registered run
  by capability and variant and fails when it is not registered exactly
  once. A planted probe goes
  through `runProbes` or `handlerUsed`, so it is always driven live. Classify
  recorded statements with `classifyStatements` (`classify_memo_test.go`),
  which caches `audit.Classify` per SQL text and `ClassifierArgsView`. The
  view keeps only the kind binds `factKinds` resolves, found by running
  `factKinds` itself; if `classifyOne` ever reads an argument outside
  `factKinds`, extend the view. The write rule (`mutationWrites`), the
  kind-free pins (`kindFreeReads`) and the structural tables match the SQL
  text alone, so they need no view entry. TestMain fails the run when a live Classify
  disagrees with a cached result. One uncached pass over the set took about
  80 s under `-race` on a 16-core host, and the repeated passes pushed the
  package past the 900 s CI race timeout.
