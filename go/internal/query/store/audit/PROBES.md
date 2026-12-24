# Handler probes (package audit)

This file holds the handler-probe detail of the store audit: how a handler
probe drives a production route, how it is wired, which routes a capability
must cover, how MCP tool requests are replayed, and the no-store probe kind.
[README.md](README.md) holds the purpose, the classifier, the waivers and the
limits.

## Handler probe rules

- A handler probe (`probes_handler_*_test.go`) drives a production HTTP handler
  through one route with a `Recorder` behind its content store and a
  `GraphRecorder` as its graph port, sends the request with no auth context (an
  unscoped caller), and compares the union of both reads to the capability's
  declaration. Every probe, including the hit and name-selector variants, also
  runs under each grant in `scopedGrants` (`probes_handler_scoped_test.go`): a
  scoped token naming `repository:r` and `scope:r`, a scoped token naming
  `scope:r` only, and a browser session with the first grant's bounds. A grant
  can add a read: the package registry packages, versions and dependencies
  routes anchor the package on its reducer consumption correlation facts
  (`scoped_gates.go`) only for a scoped caller, and the unscoped audit missed it.
  A scoped variant may be refused before any read, so the no-read rule below
  applies only to unscoped probes. Every route runs with the recorders as an
  empty database (`OneRowClass`, plus `Found`) and with the graph answering one
  wide row (`probes_handler_hit_test.go`), so the reads behind a found entity, such as
  the content metadata hydration a transitive caller lookup does, are audited. A route that needs a request
  shape or a row the generic hit row cannot supply has its own probe there:
  the changed-paths change surface, the pre-change and developer-change-plan
  routes, a found workload for the environment compare, and a single entity for
  complexity. The `service context`, `service context, environment`, `workload
  context` and `workload story` probes select the hit row's own workload (its
  id and name), because those lookups reject a row that is not the selected
  workload; the incident context probe seeds one anchor row
  (`incidentAnchorAnswer`). `probes_handler_l6_found_test.go` pins that each
  reaches its found path. A probe that reads nothing fails, so a request that stops at a
  400 proves nothing. The exception is a capability that declares exactly
  `[status_fixed]`: its probe must read nothing (see "No-store probes"). Variants split the routes that choose a store by request:
  a repository-selected code search reads the graph, a global one reads content.
  Every probe that sends the canonical `repository:r` also runs with a
  repository name (`withNameSelector`), so the graph lookup behind a name
  selector is audited, as an unscoped caller and under every scoped grant.
  Limits: a probe sees only the production profile (some routes pass
  `ProfileLocalAuthoritative` because the production profile rejects them), so
  a read another profile adds is not audited. The grants are fixed: a grant
  with `PermissionCatalogEnforced`, permission features or data classes, a
  grant that names a different repository than the probe sends, and an
  all-scope scoped token (which reads as unscoped) are not driven. A SQL or
  graph read behind a row no probe supplies stays unaudited. The probes pin the
  Neo4j graph backend and the shared API key's all-scope caller is not a
  separate state (a review drove both and found no undeclared read). A query
  parameter only the HTTP API accepts and no probe sends can hide a read, and
  a goroutine a handler starts after it answers is not awaited, so its reads
  are not recorded.
- A handler probe builds its handler with the `wired*` and no-store `*Build`
  builders in the `probes_handler_wiring*_test.go` files (`supplyChainBuild`
  is in `probes_handler_nostore_test.go`), which mirror the
  handler literals in the `go/internal/query/serve_*.go` composition-root
  files and `go/coreserve/service_intelligence.go`: every Postgres port goes on the SQL recorder and every graph port on
  the graph recorder. A port a probe leaves unset records nothing, so the audit
  would pass a declaration that omits the stores behind it (the package
  registry collector readiness and the semantic search vector watermark went
  undeclared that way). `TestHandlerProbesWireEveryProductionPort` (in
  `probes_handler_ports_test.go`) guards against it. It parses the
  `serve_*.go` files and `go/coreserve/service_intelligence.go` (the intelligence
  report's composition root) for the fields each handler literal sets,
  the fields set later through a handler parameter (`InfraHandler.SearchKey`,
  `EntityHandler.InfraSearchKey`),
  and those set on an `APIRouter` handler field (`routerFieldLiteral`).
  It fails when a served handler leaves one of them zero without a reason in
  `probedHandlerPorts`. It also fails when a handler struct gains an exported
  field nobody classified, and when a probe serves a handler type the table does
  not cover. `TestPortGuardCatchesAnUnderWiredProbe` is its seeded pair.
  Intentionally unset ports, per handler:
  - every handler: `Profile` (empty is the production profile), `Logger` and
    `Instruments` (telemetry, no store).
  - `SemanticSearchHandler.LocalHybrid`: nil under the default (disabled)
    semantic embedding config. When enabled, it reads the `eshu_search_vector`
    metadata and value tables, and those reads are not audited.
  - `SupplyChainHandler.SuppressionMutations`: the write port of the
    suppression mutation route, which no read capability serves or calls.

  Wired ports are not always reached. The impact handler wires the Kubernetes
  pod template and ECS task stores, but only the trace deployment chain route
  reads them, for a found service with an ECS anchor and a Kubernetes
  Deployment (`foundServiceProbes`). Some read-model routes answer a readiness
  check before they reach their table path. Those routes have canned-row
  variants in `probes_handler_readmodel_test.go`: the infra read model marker
  for the IaC inventory and infra aggregate routes, and an active scope for
  semantic search.
  The classifier attributes every `content_*` table to `content_search`, so the
  `read_table:content_file_secret_lines` declaration for the secrets route is
  proven only by `TestHandlerSecretsProbeReachesTheSideTable`, which pins that
  the ready probe issues the side-table statement.
- A port whose production constructor takes a `*sql.DB` gets `recordingDB`
  (`sqldb_recorder_test.go`): a `*sql.DB` over a `driver.Connector` whose
  connections send every statement (a query, a single-row query, an exec, a
  prepared statement, a statement inside a transaction) through the probe's
  `Recorder` (`RecordAnswered`: no class answer), unconverted, with no rows.
  `wiredRepositoryHandler` wires `ManifestDependencies` with it, and
  `wiredStatusHandler` and `wiredManifestDependenciesHandler`
  (`probes_handler_wiring_status_test.go`) mirror `serve_router.go`: the status
  handler's `DB` and governance audit store share one handle, as production
  shares the writer. A ping is not a statement and records nothing. A
  `Recorder.Rows` hook that answers a `recordingDB` statement with a row
  panics once the statement is recorded: the row cannot reach database/sql,
  and answering empty would hide the branch it drives.
  `TestRecordingDBStatementsAreClassified` is the seeded pair.
  `recordingDBAnswering` seeds driver rows for a query instead, so a
  `*sql.DB`-only store is walked past a read that needs rows: the manifest
  dependency delta overlay, on the manifest route
  (`TestManifestProbeReachesEveryRead`) and as the repository context section
  (`wiredRepositoryHandlerAnswering`,
  `TestRepositoryContextProbeReachesTheManifestOverlay`), and the
  delta-union completeness check, which reads through `pgstatus.SQLDB` on the
  admin writer as production builds it (`wiredAdminHandlerAnswering`,
  `TestDeltaUnionProbeReachesEveryRead`). An exec still affects no rows.
- `serve` and the replay keep each response status: a 500 fails unless the
  shrink-only `probe500Routes` (`probes_status_test.go`) tags its route with a
  cause and the state it fails in (route and state only: a new cause on a
  listed route passes). G2 misses an undecided `QueryContext` read of one row
  (not a `recordingDB` QueryRowContext); supply probes add `winnersReadyState`.
- The admin reindex and repository retirement routes
  (`probes_handler_admin_test.go`, `wiredAdminReindexHandler` and
  `wiredAdminRetirementHandler`) record writes. A recorded write is
  unresolved unless `mutationWrites` pins it (README "How it works"), and a
  keyed request sends its `Idempotency-Key` header through `withProbeHeaders`,
  which `serve` applies, so the keyed lookup read is audited too.

## Route coverage

A capability can serve many routes: the matrix lists several MCP tools for one
capability, and a handler package gates several routes on the same capability
id. A probe of one route says nothing about the others, so
`TestHandlerProbesCoverEveryCapabilityRoute` (`probes_route_coverage_test.go`)
requires a handler-probed capability's probes to drive every route that serves
it. The routes come from two sources, neither kept by hand:

- The source (`routes_source_test.go`). `loadSourceRoutes` type-checks
  `internal/query/...` and `internal/serviceintelhttp` with `go/packages`. It
  finds every `HandleFunc` or `Handle` call on an `*http.ServeMux` with a
  constant pattern and walks the handler's static calls and function values
  within those packages. Every constant string on that walk that equals a matrix
  capability id attributes the route to the capability: a
  `CapabilityUnsupported` gate, a truth envelope, a read-failure envelope, or a
  helper argument. Calls through an interface (the store ports) are not followed.
- The tools. Each matrix tool of the capability is dispatched through the
  production MCP router (`mcp.RunReadOnlyTool` with the router's own
  `RouteProbeArguments`) against a capturing handler. A route the source
  attributes to no capability is required of the tool's capability. So is a
  route the source credits only to capabilities whose probes do not count (a
  waived or partial capability): it is required of the tool's own capability,
  which must probe it or stay waived. A route a credited capability's counted
  probes drive is judged under that one for coverage, and the tool replay below
  audits its reads against the tool's capability. A tool request that lands on
  no loaded route pattern fails, so a handler package outside the loaded set
  shows up as a failure.

`serve` reads the route pattern each probe request matched from the mux itself.
The guard fails on a required route no probe drives, on a probe request that
matched no route, on a probe filed under a capability its route does not
serve, and on a stale exemption. A probe of capability X on route R is filed
correctly when R is required of X or when one of X's own matrix MCP tools
dispatches to R through the production router (`toolServedRoutes`, the same
requests the tool leg above sends, passed to `routeCoverageProblems` as an
input). The symbol graph capabilities need this: their tools reach the language
query and code relationship routes, which the source credits to other
capabilities. The requirement does not change, so a probe of a tool route
never stands in for a required route it does not drive. Such a probe must also
read within the declaration of every capability the source credits with R
whose probes count, each checked on its own (`crossDeclarationProblems`). A
failure there is fixed by resolving which capability answers R, never by
weakening the check. `TestRouteGuardAcceptsAProbeOnItsOwnToolRoute`,
`TestCrossDeclarationCatchesACreditedCapabilityThatOmitsTheRead` and
`TestToolServedRoutesDeriveFromTheProductionRouter` are the seeded pairs. A capability with
a route or a request shape that cannot be probed honestly stays waived and is
listed in `partialHandlerCapabilities` with the reason. Its probes still run the
honesty audit but do not count as coverage. Today the list is empty.

A route that reads nothing for every request shape goes in
`routeCoverageExemptions` instead. Today that is the static vulnerability
scanner contract (`GET /api/v0/supply-chain/vulnerability-scanner/contract`),
which names five supply chain capabilities as `TruthCapability` fields and
answers from constants. `TestExemptRoutesReadNothing` runs
`exemptRouteProblems`, which drives each branch of an exempt route
(`exemptRouteTargets`: the handler builder, plus the whole contract, one
route's slice, and the 400 for an unknown route) in every state a no-store
probe runs (`noReadVariants`), and fails when it reads a store.
`TestExemptRouteGuardCatchesAReadingRoute` is its seeded pair: an exemption
planted on the impact findings count route fails on its reads.

A route that serves a capability only as one section of another capability's
response goes in `sectionRoutes` (`probes_route_section_test.go`). Today that is
the service intelligence report
(`GET /api/v0/services/{service_name}/intelligence-report`). Its route, gate and
top-level truth belong to `platform_impact.context_overview`. Its
`supply_chain` section carries `supply_chain.impact_findings.aggregate` truth
and reads the impact aggregate store; its `incidents_support` section carries
`incident.context.read` truth (holder `serviceintelhttp.incidentTruth`). The
entry's reason joins the exemptions in
`routeCoverageAllowances`, so the route guard reports a stale or missing entry.
Four guards hold the class to its shape:

- A section-source probe in `probes()` drives
  `serviceintelhttp.DurableSupplyChainEvidenceSource` over
  `impact.PostgresAggregateStore`, built as `go/coreserve/service_intelligence.go`
  builds it, with the winners read gate off and on.
- A holder pin: `reachedCapabilities` records the declared function that holds
  each capability constant (`sourceRoutes.holders`). The guard fails when the
  holders on the route differ from the entry's pinned list
  (`serviceintelhttp.supplyChainTruth`). A second holder means the capability
  serves the route beyond the section, so the capability is waived instead.
  The walk follows function identifiers only: a constant reached through a
  package-level variable's initializer or an interface call has no holder, so
  the pin does not see it.
- An owner pin: the route must be required of the owner, and no handler probe
  of the section capability may drive it.
- A probe link: the entry fails without a store probe of its variant prefix in
  both gate states.

`TestSectionRouteGuardsCatchEachPlantedFailure` is the seeded pair: a second
holder, a removed section probe, a wrong owner, a handler probe of the route, a
stale entry and a missing entry each fail
(`TestIncidentSectionRouteGuardsCatchEachPlantedFailure` for the incident
entry). The owner's handler probe drives the whole route, sections included,
so `context_overview` declares the section stores too.

A partial entry whose routes are all probed is stale unless its tool replay
still fails (`shapeBlockedCapabilities`), so a shape-waived entry goes stale
once its shape passes, judged over all of a capability's replays together.
`TestSourceRouteDerivationAttributesSeededGates`,
`TestRouteCoverageGuardCatchesAnUnprobedRoute`,
`TestRouteGuardRequiresAToolRouteCreditedOnlyToAWaivedCapability`, and
`TestReplayBlockJudgesEachCapabilityAsAWhole` are the seeded pairs.

Limits: a route whose handler reaches its capability only through an interface
call, and that no matrix tool dispatches to, is not attributed. Matrix tools of
kind `api` (an HTTP route name or a logical surface name) add no tool-leg
routes. Eight of them, predating #11212, are neither MCP tools nor registered
routes: `list_iac_resources`, `list_package_registry_dependency_chains`,
`list_cloud_resources`, `list_container_images`, `entity_map`,
`get_relationship_edges`, `get_relationships_catalog`, and
`get_metrics_time_series`.

## Tool replay

The route guard checks which routes a capability's probes drive. It does not
check what each route reads for the request shapes the MCP tools actually send.
`TestHandlerProbedCapabilitiesReadOnlyDeclaredStores` closes that gap
(`probes_tool_replay_test.go`). For every capability whose handler probes count
as coverage, including one whose probes drive only its tool-served routes (the
symbol graph capabilities, `TestToolReplayAuditsTheSymbolGraphDeclarations`),
it dispatches each MCP tool through the production router. The arguments are the router's `RouteProbeArguments` (the example map, the
stand-in map whose `repo_id` is the name selector `"<repo_id>"`, and the
empty map), plus each schema enum value and boolean, and a later page offset
(`replayOffset`, on a tool with an integer `offset`), set on, and each property
dropped from, the example and stand-in maps. Each captured request (method,
URI, body) is then sent again through the wired handler that mounts it, as an
unscoped caller and under each grant in `scopedGrants`, with the graph empty
and answering `hitRow`, and with the code handler under both the production and
the local authoritative profile. The handler probes of any
capability that drive the same route run again too, so the router's stand-in
values (an unsupported language, an unknown verb) do not leave a route undriven.

A replayed read the tool's capability does not declare fails, as does a read the
classifier cannot attribute. So does a request no wired handler serves, and a
tool route whose every replayed shape reads nothing unless
`toolReplayExemptions` lists it with a reason. That table is empty today. A
capability that declares exactly `[status_fixed]` is the reverse: any replayed
read fails, even one that classifies to no store, its routes need no exemption,
and an exemption on it fails. `TestToolReplayCatchesAnUndeclaredRead` and
`TestToolReplayRuleCatchesEachPlantedFailure` are the seeded pairs.
`TestToolReplaySendsALaterPage` fails when no replayed request carries
`replayOffset`. Other paging values are not varied: a `cursor` property gets
only the router's `"<cursor>"` placeholder (or its schema default), so a branch
that only a real cursor takes is not replayed.

The scoped replay found the package registry anchor gate: under a scoped grant
the packages, versions and dependencies routes read reducer consumption
correlation facts to decide whether the caller may see the package, so all three
declare `fact_records_reducer` (`TestScopedGrantStateCatchesTheRegistryAnchorRead`).

The replay found the repository name selector class. A name misses the content
catalog, so `selector.ResolveExactForAccess` falls back to a graph lookup.
`code_inventory.structural`, `code_search.symbol_lookup`,
`code_quality.dead_code`, `security.hardcoded_secrets` and
`code_search.topic_investigation` now declare `graph`. Every handler probe that
sends the canonical `repository:r` also runs as a name-selector variant
(`withNameSelector`), so each declaration is proven by a hand-written probe too
(`TestAuditCatchesTheNameSelectorDeclarations`,
`TestAuditCatchesTheTopicNameSelectorDeclaration`).

The supply chain, CI/CD, IaC management, and secrets and IAM capabilities were
audited only through their stores until #11807. They now have handler probes
(`probes_handler_supply_test.go`) on `wiredSupplyChainHandler`,
`wiredCICDHandler`, `wiredSecretsIAMHandler` (`probes_handler_wiring_supply_test.go`)
and `wiredIaCHandler`, so the port guard, the route guard and the replay cover
them. Each supply chain probe and replayed request runs with the impact winners
read gate off and on: the replay's second wiring state turns it on with the
code handler's local authoritative profile. Running the handlers found four
undeclared reads, now declared (`TestAuditCatchesTheStoreProbedHandlerDeclarations`):
`graph` on ten supply chain capabilities (a repository name falls back to
`selector.ResolveExact`) and on `secrets_iam.posture_summary.read` (the
`GrantPosture` port reads `GRANTS_ACCESS_TO` edges),
`read_table:collector_instances` on both security alert reconciliation
capabilities, and `content_search` on `ci_cd.run_correlations.list`.

The #11212 graph-lane declaration fixes are listed in `graphLaneCorrections`.
No store-probed capabilities remain in the replay gap: every former
store-probed family (the admission decision, audit, drift, replatforming,
code flow, documentation, freshness, Kubernetes, observability and work item
reads) now has handler probes and tool replay (`replayGapCeiling` is 0 and
`replayGapCapabilities` is empty), so their handler-side reads are audited.

## No-store probes

`status_fixed` declares that a read touches no Eshu store: static policy, a
generated artifact, a caller-supplied derivation, or an external backend.
`Classify` never emits it, so it can never excuse a read. A route that reads a
status table or the graph declares that store (`read_table:<table>`,
`graph`), never `status_fixed`.

A capability that declares exactly `[status_fixed]` is probed with a no-store
probe (`noStoreProbe`, `probes_handler_nostore_test.go`). A family adds one
line to `noStoreProbeFamilies`. Each probe names a target, a body, the status
the route answers, and a `build` function that wires the handler like
production with a flag for its second wiring state. The probe joins
`handlerProbes()` in both wiring states, so it gets the name-selector,
graph-hit and scoped-grant variants, and the route coverage guard, the port
guard and the tool replay all apply. The replay serves its routes through
`noStoreReplayBuilders`, so it needs no second builder list. The rules
(`handlerProbeProblems`):

- Any SQL statement or graph read in any variant fails. The count is raw, so
  a structural or system-catalog read that classifies to no store fails too.
- A no-store probe filed under a capability that declares a store fails, and
  a `[status_fixed]` capability probed only by ordinary probes fails.
- `noStoreAnswerProblems` fails a probe whose unscoped, graph-empty request
  does not answer its expected status (any 2xx unless `status` names a
  refusal), and a route whose every probe of a capability names a refusal,
  because a refused request reads nothing on any path.
- `noStoreBuilderProblems` fails two probes that build one handler type with
  different builders, since the replay keeps one handler per type.

A `[delegated]` capability (the Ask route) reads no store itself and answers
through other capabilities' tools. Its probes join this kind through
`BuildAskHandler` with a scripted provider, and each answer probe must send the
router's own request for every scripted call to a registered route. Probes,
allow-list and pins: `probes_handler_delegated_test.go` and `_guards_test.go`.

A declaration that names `status_fixed` beside a store is audited like any
other. `TestNoStoreRuleCatchesEachPlantedRead`,
`TestNoStoreRuleRejectsAMismatchedKind`, `TestNoStoreProbesMustDriveTheirAnswer`
and `TestToolReplayHoldsStatusFixedToZeroReads` are the seeded pairs. They
plant a route that reads only after a graph hit, only under a scoped grant, or
only in the second wiring state, and each fails in exactly those variants.
StatusHandler routes read the status snapshot, so they declare its tables and
take ordinary probes (`probes_handler_l2_status_test.go`).
