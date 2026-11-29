# Query store audit (package audit)

## Purpose

Every capability in `specs/capability-matrix.v1.yaml` declares the stores that
answer its reads (`answering_stores`). Declaration completeness is checked by
`cmd/capability-inventory -mode verify`. This package checks that the
declarations are honest: it fails when a read uses a store the capability did
not declare. It is the layer-2 audit of the #10880 design record.

## How it works

- `Recorder` implements `db.ReadStore` and returns empty results. A probe in
  `probes_test.go` builds a production store on it and drives one branch, then
  reads back the SQL and arguments the store actually issued.
- `GraphRecorder` records graph reads. Its `Run` and `RunSingle` have the
  signatures of `querycontract.GraphQuery`, the graph read port that
  production graph stores take, so it satisfies that port structurally and this
  package does not import `querycontract`. It also satisfies narrower `Run`-only
  ports such as `admin.DeltaUnionGraphRunner`. It returns no rows unless its `Rows` hook supplies
  some. `ClassifyGraph` attributes each read to `graph`.
- Content-store reads go through the existing `Recorder`. The only production
  `querycontract.ContentStore` is `query.ContentReader`, which reads Postgres
  through a `db.ReadStore`. `newContentRecorder` in `content_recorder_test.go`
  builds it on a `Recorder`, so `Classify` sees the real statements. A
  `content_*` or `eshu_search_*` table reports `content_search`. A port method
  that reads only `ingestion_scopes`, such as `ListRepositories`, reports
  nothing. Tagging each port call `content_search` would charge that store to
  capabilities that never read it. The adapter is test code because the port's
  methods name `querycontract` types.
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
  applies only to unscoped probes. Every route runs once with the recorders
  returning no rows and once with the graph answering one wide row
  (`probes_handler_hit_test.go`), so the reads behind a found entity, such as
  the content metadata hydration a transitive caller lookup does, are audited. A route that needs a request
  shape or a row the generic hit row cannot supply has its own probe there:
  the changed-paths change surface, the pre-change and developer-change-plan
  routes, a found workload for the environment compare, and a single entity for
  complexity. A probe that reads nothing fails, so a request that stops at a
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
  files: every Postgres port goes on the SQL recorder and every graph port on
  the graph recorder. A port a probe leaves unset records nothing, so the audit
  would pass a declaration that omits the stores behind it (the package
  registry collector readiness and the semantic search vector watermark went
  undeclared that way). `TestHandlerProbesWireEveryProductionPort` (in
  `probes_handler_ports_test.go`) guards against it. It parses the
  `serve_*.go` composition-root files for the fields each handler literal sets,
  the fields set later through a handler parameter (`InfraHandler.SearchKey`),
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
  `Recorder`, with its bind arguments unconverted, and answer it with no rows.
  `wiredRepositoryHandler` wires `ManifestDependencies` with it, and
  `wiredStatusHandler` and `wiredManifestDependenciesHandler`
  (`probes_handler_wiring_status_test.go`) mirror `serve_router.go`: the status
  handler's `DB` and governance audit store share one handle, as production
  shares the writer. A ping is not a statement and records nothing. A
  `Recorder.Rows` hook that answers a `recordingDB` statement with a row
  panics once the statement is recorded: the row cannot reach database/sql,
  and answering empty would hide the branch it drives.
  `TestRecordingDBStatementsAreClassified` is the seeded pair.
- `Union` merges the results of `Classify` and `ClassifyGraph`, so one probe
  compares one used set to a declaration that names several stores.
- `Classify` turns statements into store tokens (`fact_records_reducer`,
  `fact_records_collector`, `read_table:<table>`, `content_search`). `scrub`
  blanks comments and masks string literals, so `--` inside a literal stays a
  literal, and unquotes quoted identifiers. The classifier resolves fact kinds
  from literals, `IN` lists, and bind arguments; reads every item of a
  comma-separated `FROM` list; ignores CTE names, lifecycle joins, and
  PostgreSQL system catalogs (`pg_*`, `information_schema`, schema
  introspection, not a store); and treats the winners freshness watermark as the
  winners store. A CTE name, with or without a column list
  (`WITH keys(relative_path, ...) AS`), binds only an unqualified name, and
  only inside the parenthesized span that holds its `WITH` list, or the whole
  statement for a top-level `WITH`. Without `RECURSIVE` it binds from the end
  of its own body, so its own body and an earlier sibling read the real
  relation. With `RECURSIVE` it binds across its whole list, its own body
  included. `RECURSIVE` belongs to one `WITH` list, not to the statement. A
  schema-qualified name (`public.keys`) and a same-named relation read outside
  the span are real reads. `deadSpans` drops a branch only when a boolean
  constant really closes it, with SQL precedence (`AND` over `OR`).
- It fails closed. It reports as unresolved a `fact_records` read with no
  resolvable kind, a kind bind of a type it cannot read, a CTE that shadows a
  store name, a `FROM` item it cannot parse, unbalanced parentheses, and an
  unterminated literal or comment. A CTE shadows the content store only when
  its name is a content table the schema creates (`contentStoreRelations`), so
  `content_pool` is a local binding. A read with no kind has one exit: a pinned
  kind-free read (`kindFreeReads`, `kind_free.go`, shipped empty) that names no
  read kind and keeps every `fact_kind` in a projection attributes both
  `fact_records` tokens, marked `[no fact_kind restriction: every kind]`; an
  unpinned one stays unresolved. `shapes_test.go` holds one seeded RED/GREEN
  case per shape; a shape the classifier misreads without knowing it is the
  residual risk those cases are there to shrink.
- `ClassifyGraph` fails closed too. It reports as unresolved a graph read with
  no Cypher text, an unterminated string literal, quoted identifier, or block
  comment, and a write clause (`CREATE`, `MERGE`, `SET`, `DELETE`, `REMOVE`,
  `FOREACH`, `LOAD CSV`) outside literals and comments, because the graph port
  is read-only. A write word used as a property, parameter, label, or map key is
  not a clause. `graph_recorder_test.go` holds the seeded cases.
- `Undeclared` returns the tokens a declaration does not name.
- `Census` classifies the SQL string literals of every non-test Go file per
  package. It needs the set of tables the schema creates (`KnownRelations`) so a
  CTE alias or a word in prose never reads as a table. It is a package-union
  floor: it compares a package to the union of the stores its capabilities
  declare, so it cannot say which capability a literal serves, and a package
  serving capabilities with different declarations passes on the union. The
  per-capability claim comes from the probes only.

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
honesty audit but do not count as coverage. Today that is:

- `platform_impact.context_overview`: its repository, service, workload, entity
  inventory, bundle, and intelligence report routes read undeclared stores, and
  several of its tool routes have no wired handler in the replay.
- `relationship_evidence.drilldown`: its `get_repo_context` tool dispatches the
  repository context route, which reads content and the `ManifestDependencies`
  port, and no probe of this capability drives that route yet.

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
and reads the impact aggregate store. The entry's reason joins the exemptions in
`routeCoverageAllowances`, so the route guard reports a stale or missing entry.
Four guards hold the class to its shape:

- A section-source probe in `probes()` drives
  `serviceintelhttp.DurableSupplyChainEvidenceSource` over
  `impact.PostgresAggregateStore`, built as `cmd/core-api/main_wiring.go`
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
stale entry and a missing entry each fail. Limits: `cmd/core-api/main_wiring.go`
is outside the port guard's `serve_*.go` parse, so a store added behind
`ReportHandler.SupplyChain` at the composition root is not caught. The workload
id that scopes the section read comes from `context_overview`'s service
resolution, which stays unaudited while that capability is partial.
`incident.context.read` has the same shape (`serviceintelhttp/incident_source.go`)
and stays waived.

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
The replay still leaves out the capabilities only a store probe covers
(`probes()`), listed in its log with `storeProbedReplayGap`: the admission
decision, operator, audit, drift, replatforming, reachability, code flow,
documentation, freshness, Kubernetes, observability and work item reads. No
handler probe drives their routes, so their handler-side reads stay unaudited.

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

## Waivers

`testdata/probe-waivers.txt` lists capabilities with no probe yet, and
`testdata/census-waivers.txt` lists query packages with no census owner yet.
Both may only shrink. `CheckWaivers` (`coverage.go`) is the ratchet as a pure
function: `probeWaiverCeiling` and `censusWaiverCeiling` in `audit_test.go` pin
the lengths, and a stale, duplicate, or growing entry fails. Raising a ceiling
constant is a code edit that only review catches. Regenerate the lists with
`ESHU_UPDATE_STOREAUDIT_WAIVERS=1 go test ./internal/query/store/audit`, which
records what is unprobed or unowned today.

## Limits the classifier states

- Fact kinds are attributed per statement, not per relation: a statement that
  reads `fact_records` and another table with its own `fact_kind` comparison gets
  the union of the kinds. The classifier recognizes a kind predicate as `=` a
  literal or a bind, `IN (literals and binds)`, `= ANY($n)`, and a row-restricting
  `LIKE` or `NOT LIKE` literal whose prefix decides the `reducer_` side of every
  kind it selects in the closed registry (`fact_kind NOT LIKE 'reducer\_%'`
  reads the collector kinds). A `fact_kind` in a projection (a SELECT list,
  `ORDER BY`, `GROUP BY`, an aggregate `FILTER`, a `CASE` there) selects no rows:
  it is not a failure, and in a recorded statement it names no read kind
  (`kind_position.go`). A subquery's own `WHERE`, also in
  `ARRAY(SELECT ...)`, stays a row predicate. These fail closed: in a row
  predicate `ILIKE`, `SIMILAR TO`, `<>`, `!=`, `~`, a `LIKE` the registry cannot
  resolve or that is an `OR` arm, a `NOT` operand or a bind, `fact_kind` as a
  bare function argument, and a `NOT IN` naming a kind the statement does not
  also read by name.
  These are not classified and the classifier does not see them, so each can hide
  a reducer-kind read beside a sibling kind literal: casts (`::text`, `CAST`),
  `COLLATE`, `||`, `position()`, `^@`, range comparisons, `= ANY(ARRAY[..])`,
  `IN (SELECT ..)`, `NOT (fact_kind = ..)`, `IS DISTINCT FROM`, a row compare,
  a parenthesized column, and a `NOT IN` on one alias whose kinds another alias
  reads positively.
- The kind canary (`canary_test.go`) closes that class for every probed
  statement: after the same scrub and dead-branch blanking, each live
  `fact_records` alias must carry a recognized positive kind predicate of its
  own, or be one of three pinned `fact_id` join-backs (the impact list's page
  re-read `source` and operator `override`, and the readiness statement's
  package-manifest `fact` re-read, each re-reading rows already selected by a
  statement that filters kind elsewhere), or a pinned kind-free read's alias; an
  unexercised pin fails. "Of its own" is enforced two ways. The predicate is
  searched in the ref's own scope, the innermost subquery that holds it (a join
  tree is skipped) cut to its `UNION`, `INTERSECT`, or `EXCEPT` arm, without the
  nested subqueries that bind the alias again, so a reused alias name or another
  arm's predicate satisfies nothing. And it must restrict, as far as the canary reads: a depth-zero `AND`
  conjunct of the `WHERE` or `ON` clause that holds the match, climbing out of
  boolean groups that are themselves conjuncts. A predicate that is an `OR` arm,
  under `NOT`, inside a function or `CASE`, directly in the select list, or
  tested with `IS`, `<>`, a cast, or a concatenation does not count. A new probed
  statement with an alias that lacks one goes red. Known limits, all latent (no
  probed statement uses them): a correlated predicate inside a nested subquery
  (`NOT EXISTS`, `OR EXISTS`, a select-list scalar subquery, `LEFT JOIN LATERAL`)
  counts as the ref's own predicate although it does not restrict the ref's rows,
  and an `ON` predicate counts when the ref is the preserved side of a `LEFT` or
  `FULL` join, where `ON` does not filter it; and a reused alias the canary does
  not read as a rebinding (a derived-table alias `(SELECT ...) fr`, a CTE read as
  `FROM fr`, an inner `fact_records AS fact_records` under an unaliased outer
  ref) lends its predicate to the outer ref. A correlated `EXISTS` conjunct is
  a real restriction and stays accepted. The canary reads only recorded
  statements, so it does not cover the waived capabilities (their full
  statements are never recorded) or the census, which sees fragments; that gap and
  the burn-down of these limits belong to #11212.
- A subquery whose `WHERE` is always false (a literal `AND FALSE` conjunct with
  no `OR` to rescue it) returns no rows, so the tables it names are not counted.
  A compound subquery is read arm by arm (`UNION` when every arm is empty,
  `EXCEPT` when the first is, `INTERSECT` when any is); one that mixes set
  operators is never dropped. The impact readiness predicate closes its scanner
  receipt chain that way.
- A quoted identifier named `true` or `false` fails closed, because unquoting
  would read it as the boolean literal.

## What the audit claims

For the capabilities and variants the probes list, every statement a probe drives
reads a subset of the stores the capability declares. The readiness block of the
impact list and explain responses is probed too (repository, CVE, image
reference, and package anchors), so the readiness tables are declared. The
remaining capabilities are waived. A handler-probed capability counts as
probed only when its probes drive every route that serves it (see "Route
coverage" above), and the request shapes its MCP tools send read only declared
stores (see "Tool replay" above). The claim covers only the request shapes and
rows the probes drive and the reads the limits above do not exclude, so it is a
partial check of #10880 acceptance criterion 1, not proof that it is met.

## Not covered

A probe sees only the branches it drives, and the census cannot tell which
capability a literal serves. A waived capability is not covered, whatever it
declares. A partial capability's probes check only the routes they drive, and
a store-probed capability's handler-side reads are not replayed. `ClassifyGraph`
does not inspect procedure calls, so a `CALL` to a writing procedure reads as a
graph read. The census reads SQL literals only, not Cypher.
