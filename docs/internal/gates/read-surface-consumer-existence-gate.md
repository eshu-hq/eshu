# Read-Surface Consumer-Existence Gate

Blocking, credential-free, Docker-free CI gate that targets a
dominant defect class: a ledger row or a query claiming a capability with no
real consumer behind it — a typo'd label, a renamed tool, or a UNION branch
naming a relationship type nobody ever writes. After the read-surface
extraction, core runs the ledger checks under `go/tools/internal/replaycoverage`
while the HTTP/MCP route and consumer-existence checks live in the standalone
`eshu-api` and `eshu-mcp` repositories.

## GATE 1 — read-surface consumer existence

Two ledgers claim read surfaces. Historically both only checked
non-emptiness, not that the claim resolves to something real.

### Language-parity ledger

`specs/language-feature-parity-ledger.v1.yaml` `read_surfaces` lists abstract
labels (`execute_language_query`, `entity_context`, `content_relationships`,
`find_dead_code`, `get_code_relationship_story`, `list_relationship_edges`,
`trace_deployment_chain`, `trace_resource_to_code`, `trace_route_callers`).
`go/tools/internal/replaycoverage/languageledger.go`'s `LoadLanguageLedger` parses
the field into `LanguageLedgerEntry.ReadSurfaces`.

The MCP read-surface consumer-existence backing map in `eshu-mcp`
(`languageParityReadSurfaceBacking`) maps each label to a live artifact:

- **`mcp_tool`** — the label (or its alias) must be a registered `tool.Name` in
  the read-only tool catalog. Seven of the nine labels equal their tool name
  directly, so the ref equals the label (`execute_language_query`,
  `trace_route_callers`, `find_dead_code`, `trace_deployment_chain`,
  `trace_resource_to_code`, `get_code_relationship_story`, and
  `list_relationship_edges`), routed through the MCP dispatch family handlers.
  `entity_context` aliases to the `get_entity_context` tool.
- **`go_symbol`** — `content_relationships` aliases to the API content-relationship
  builder symbol in `eshu-api`, held by a direct compile-time reference so a
  rename or removal fails `go build` package-wide, not just a test.
- **`api_route`** — reserved for a future label; no language-parity label
  uses it today.

In `eshu-mcp`, TestLanguageParityReadSurfacesResolveToRealConsumers fails for any label
not in the map, and for any label whose ref does not resolve. It also checks
the reverse direction: a backing-map entry no ledger row's `read_surfaces`
uses anymore is stale and fails
(`assertLanguageParityBackingNotStale`) — scoped to the nine-label backing
map, not the full universe of `ReadOnlyTools()`/served routes.

### Fact-kind registry

`specs/fact-kind-registry.v1.yaml` `read_surface` (family-level field only —
`read_surface_overrides` is out of scope for v1) names 17 distinct literal
`"METHOD /path"` routes. In `eshu-api`, TestFactKindRegistryReadSurfacesResolveToLiveRoutes
matches each against the live route inventory
(`capabilitycatalog.LoadSurfaceInventory`, category `api_route`, readiness
`implemented`) with positional `{param}` wildcard matching: method, segment
count, and every literal segment must match; a `{param}` segment on either
side matches positionally regardless of its name (so
`GET /api/v0/incidents/{id}/context` and
`GET /api/v0/incidents/{incident_id}/context` are the same route).

### Mounted-route parity (fact-kind registry)

TestFactKindRegistryReadSurfacesResolveToLiveRoutes (above) only proves a
fact-kind read_surface literal is *documented* — it matches
`capabilitycatalog.LoadSurfaceInventory`, the OpenAPI-derived inventory
generated from the served spec (`go/internal/runtime/apicontract/openapispec` and
`eshu-api`'s OpenAPI builder). `eshu-api`'s verify-openapi.sh keeps that spec in parity
with declared OpenAPI path fragments, not with what production wiring actually
mounts on the API router's `*http.ServeMux` — a route can be declared (and so
documented) while the handler that would serve it is never assigned onto the
API router, in which case a caller following the documented route gets a live
404.

`eshu-api`'s mounted-route gate (TestFactKindReadSurfacesAreActuallyMountedOnRealRouter)
closes this gap with a second, independent check: it builds the real production
router, mounts it onto a real `*http.ServeMux`, and for every fact-kind
read_surface literal asks the mux itself — via the stdlib's own
`(*http.ServeMux).Handler(req)` — whether a synthetic request for that route
resolves to a registered pattern. An empty returned pattern is conclusive: the
route is not being served, regardless of what the spec says.
TestFactKindMountedRouteGateCatchesDocumentedButUnmountedRoute is the
regression test that proves this check actually discriminates documented-but-unmounted
routes from genuinely live ones.

This test runs as part of `eshu-api`'s credential-free Go test suite.

**Residual scope limit:** The mounted-route check covers every route wired by
the main API router mount, excluding outer-mux routes mounted directly
(`POST /api/v0/ask`, service-intelligence report handler). No fact-kind
read_surface names either route today; a future read_surface pointed at one of
them would extend the router construction to mount them too.

### Grandfathering

The read-surface grandfather map mirrors `eshu-api`
go/internal/queryplan/grandfathered_non_hot.go's landing mechanism: a
closed map from `"<language>:<label>"` (or family name) to a digest of the
row's exact claim. Editing the row changes the digest and un-grandfathers it.
Both maps are empty — every claim in both ledgers resolves to a real
consumer today.

## GATE 2 — scoped edge-materialization gate

The `eshu-api` impact edge-materialization gate audits the
target_type-scoped blast-radius Cypher constants (the six queries feeding
`blastRadiusAffected`'s switch, plus the shared tier-lookup query).

For each, `extractRelationshipTypeTokens` tokenizes every relationship-type
name the Cypher's bracket patterns name: `-[:A]->`, `<-[:A]-`, `-[r:A]->`
(bound variable), `-[:A|B|C]->` (pipe union, split into `A`, `B`, `C`), and
`-[:A*1..3]->` (variable-length; the quantifier is outside the identifier
character class, so it never pollutes the captured type). Node labels
(`(n:Label)`, parenthesized) are out of scope for v1 — only relationship
types are extracted.

Each extracted token must be disclosed rather than silent:

1. present in that query's own coverage-edge-type list
   (`sqlTableBlastRadiusEdgeTypes`, `crossplaneXrdBlastRadiusEdgeTypes` —
   disclosed via the API response's `coverage`/`complete` fields either way),
2. or genuinely materialized per `EdgeMaterializationCoverage`,
3. or explicitly annotated in `unmaterializedAnnotatedImpactEdgeTypes`
   (empty today).

The invariant is **"no edge is traversed silently,"** not "every edge has a
writer" — an annotated, disclosed, unwritten edge (`MAPS_TO_TABLE` today)
passes. `DEPENDS_ON` and `REPO_CONTAINS`, traversed by queries with no
per-query coverage list at all (`repository`, `terraform_module`), are
registered in `EdgeMaterializationCoverage`'s registry
(`structuralEdgeTypes` in `eshu-api` edge_materialization_coverage.go) with citations
to their real writers, since there is no coverage/complete field to disclose
a gap for those target types.

Bidirectional: in `eshu-api`, TestImpactBlastRadiusCoverageEdgeTypesAreStillTraversed
fails a coverage-edge-type list entry that is neither traversed by any
audited query nor a registered relationship type
(`internal/graph/edgetype.IsRegistered`) — distinguishing the deliberate
`sql_table` honesty pattern (`MAPS_TO_TABLE` is listed as conceptually covered
even though no UNION branch queries it, so the response can disclose the gap)
from a genuinely stale or fake entry. `MIGRATES` left this list in #5346;
`REFERENCES_TABLE` left it in #5410. Both now have a UNION branch and writer.

Two anti-false-green mitigations:

- **Positive-extraction floor** — each query has a `MinDistinctEdgeTypes`
  seeded from its current known token count (repository: 1,
  terraform-source-repos: 2, dependents-by-id: 1, crossplane: 3, sql_table:
  9, tier-lookup: 1), so a tokenizer regression that silently drops tokens
  fails the floor instead of vacuously passing.
- **Literal-only discipline** — in `eshu-api`, TestImpactBlastRadiusGateQueriesAreLiteralConstants
  AST-parses impact/blast_radius.go and requires every audited query to be
  declared as a single string-literal `const` (Go's own const semantics
  already forbid a non-constant expression like `fmt.Sprintf` there). A
  tracked name missing from a literal const decl fails with "restructure or
  extend the gate" instead of silently tokenizing stale or composed Cypher.

### Scope limits

- Only the blast-radius Cypher constants in `eshu-api`'s impact package that
  feed `blastRadiusAffected`'s switch are audited — not every "impact"-named
  query in the package (dependency-path explainer, exposure-path queries, and
  similar are out of v1 scope).
- Node labels are not extracted or checked, only relationship types.

## Related gates

- [C-1/C-8/C-9/C-10 replay coverage manifest](../../public/reference/local-testing.md) — checks the
  same two ledgers for non-emptiness and replay-scenario coverage; this gate
  is the consumer-existence check the replay-coverage gate does not perform.
- [Cypher Performance](cypher-performance.md) — hot-path Cypher discipline.
- `eshu-api` go/internal/queryplan/grandfathered_non_hot.go — the grandfather landing
  mechanism this gate mirrors.

## GATE 3 — route-serves-data consistency

The route-serves-data consistency gate closes the #5480 defect class: a
registry family's `read_surface` route can be live and mounted (so the #5359
gate stays green) while serving data from an entirely different reducer domain
— the `kubernetes_live` → `cloud/resources` mis-mapping is the canonical
example.

### Backing map

`routeServesDataBackingMap` is a closed, hand-maintained map from each
distinct `read_surface` route literal to the `reducer_domain` values whose
data that route surfaces. Unlike `grandfatheredUnconsumedKinds` (GATE 4
below), this map is NOT digest-pinned — there is no SHA-256 hash guarding an
entry against silent drift; the gate's protection here is purely the
forward/reverse staleness check
(TestRouteServesDataBackingMapStaleness in `eshu-api`). It covers all 17 distinct route
literals the registry uses today. A route missing from the map fails closed.

Entry discipline:
- **Add an entry** for every distinct `read_surface` the registry uses.
- **ServedDomains** lists every `reducer_domain` whose produced data is
  surfaced through that route. The relationship is many-to-many, not one
  route per domain: when a new family shares an EXISTING route with another
  domain, add its `reducer_domain` to that route's `ServedDomains`
  (`GET /api/v0/cloud/inventory` already lists three domains this way). The
  reverse also happens — one domain's data can be surfaced through more than
  one route (`incident_repository_correlation` appears under both
  `GET /api/v0/incidents/{incident_id}/context` and
  `GET /api/v0/work-items/evidence`) — so a domain is never assumed to have
  exactly one route.
- **read_surface_overrides** (per-kind route substitutions) are excluded from
  v1 scope. A family that uses overrides passes as long as its family-level
  route is consistent.

### Consistency rule

For each family in `specs/fact-kind-registry.v1.yaml`, the gate asserts:

> The family's `reducer_domain` must be in the route's `ServedDomains`.

A failure names BOTH fix paths:

1. Fix `specs/fact-kind-registry.v1.yaml`'s `read_surface` (point the family
   at the correct route).
2. Fix `routeServesDataBackingMap` (add the missing `reducer_domain` to the
   route's `ServedDomains`).

### BITES proof

In `eshu-api`, TestRouteServesDataBITES_KubernetesLiveCloudResourcesMismatch reproduces the
#5480 defect class on purpose:

1. **Baseline-green:** `kubernetes_live`'s real route
   (`GET /api/v0/kubernetes/correlations`, serves `kubernetes_correlation`)
   passes.
2. **Seeded-RED:** Re-point `kubernetes_live` at `GET /api/v0/cloud/resources`
   — a live, mounted route that serves `CloudResource` nodes — and assert the
   gate goes RED with a message naming both fix paths.
3. **Production stays GREEN:** The backing map's actual entry for
   `kubernetes/correlations` still includes `kubernetes_correlation`.

Follows the baseline-green-then-break pattern from the #5359 BITES precedent.

### Mount

Runs as part of the credential-free Go test suite for the owning satellite
repository (`eshu-api` / `eshu-mcp`). No separate workflow.

### Self-certification caveat

`routeServesDataBackingMap` is hand-maintained, not derived from the real
handler wiring, for all 17 routes — nothing here cross-checks a `ServedDomains`
claim against the Go handler actually registered for that route. So the
documented "add the domain to `ServedDomains`" remediation could, if misapplied,
paper over a real #5480-class misrouting instead of fixing it.
In `eshu-api`, TestRouteServesData_CloudResourcesStructurallyExcludesKubernetesCorrelation
(route_serves_data_structural_test.go) closes this gap for the ONE
`cloud/resources` ↔ `kubernetes_correlation` pair by AST-checking the real
handlers (map-independent): it asserts `InfraHandler`/`listCloudResources` never
reference the Kubernetes correlation store while `KubernetesHandler`/
`listCorrelations` does. Generalizing that handler-derived check to all 17
routes is tracked in issue #5584; until it lands, every route other than that
one pair remains self-certifying by design-for-now.

## GATE 4 — per-kind consumer existence

The per-kind consumer-existence gate walks every fact kind in the generated
registry (`facts.FactKindRegistry()`) and asserts each kind either has a
detectable consumer or an explicit disclosure entry.

### Consumer taxonomy (v3)

v1 of this gate treated `PayloadSchema` non-empty (a checked-in JSON Schema
file *path*) and a fully-populated `ReducerDomain`/`ProjectionHook`/
`AdmissionHook` triple ("pipeline consumer") as evidence of consumption. Both
are registry METADATA, populated identically whether or not any code
actually reads the kind: `terraform_state_candidate` carries a non-empty
`PayloadSchema` and a full pipeline triple despite
`go/internal/projector/canonical/terraform_state.go` (`terraformStateSnapshot`) documenting it as
intentionally unhandled, so v1 passed it (and every kind sharing that shape)
for the wrong reason. The v3 real-consumer signals replace both with source-code
evidence. A kind passes if it has at least one of these:

1. **Decode seam** — a local `decode<Kind>` wrapper (payloadusage's own
   derivation, reused via `payloadusage.ParseDecodeSeamsGlob` across the
   reducer, projector, query, storage/postgres, relationships, and replay
   directories) or a direct call to factschema's exported
   `Decode<Kind>(...)` from one of those directories. `go/tools/internal/ifa` is
   deliberately excluded even though `roundtrip.go` (#4804) calls real
   `factschema.Decode<Kind>(...)` functions for several GCP kinds
   (`gcp_collection_warning`, `gcp_dns_record`,
   `gcp_iam_policy_observation`): it is a schema round-trip fidelity harness
   that decodes a fixture payload and immediately re-encodes it, not a
   read-surface consumer.
2. **AdmissionExempt** — legacy code kinds (`file`, `repository`) are
   deliberately outside the versioned-admission regime but still consumed.
3. **Query-layer raw SQL / identifier evidence** — a literal
   `fact_kind = '<kind>'` / `fact_kind IN (...)` SQL predicate, or a
   `facts.<Kind>` constant reference, in the `eshu-api` read-surface serving
   layer only (a `storage/postgres` filter, such as `eshu-api`
   tfstate_backend_queries.go's backend-path-resolution join on
   `terraform_state_candidate`, does NOT count; that precedent comes from
   `package_registry.vulnerability_hint`, which stayed disclosed while its
   only touch was a `storage/postgres` join key and counted as consumed only
   once the package-registry query read model read it in #12729).
4. **Reducer dispatch** — a `case facts.<Kind>:`, `== facts.<Kind>`, or
   `!= facts.<Kind>` (round 2: the `!=`/"skip-unless-this-kind" idiom,
   `if envelope.FactKind != facts.<Kind>FactKind { continue }`, is extremely
   common — ~50 occurrences in `go/internal/reducer` alone — and was missing
   from round 1's `token.EQL`-only match; it is what
   `extractPackageSourceHints` in `go/internal/reducer/packages/correlation/source.go`
   uses to consume `package_registry.source_hint`) dispatch on the raw envelope kind, scoped
   to `go/internal/reducer` only (never the projector — see
   `factsDispatchedKinds`'s doc comment for why
   `go/internal/projector/runtime/phase.go`'s readiness-phase-tracking
   dispatch on `terraform_state_warning` must not count as consumption).
5. **Named per-kind store constant** — a `go/internal/storage/postgres` or
   `go/tools/internal/replay/schedule` file that declares its own top-level
   exported string constant equal to the kind and also references
   `fact_kind`/`FactKind` elsewhere in that file (the parameterized-query
   sibling of signal 3, for kinds like `reducer_multi_cloud_runtime_drift_finding`
   whose Store binds `fact.fact_kind = $1` to a locally named constant
   instead of a literal).
6. **storage/postgres raw-JSON payload reader** (round 2,
   `postgresPayloadReaderKinds`) — a function in `go/internal/storage/postgres`
   whose body BOTH compares a fact kind against `facts.<Kind>FactKind`
   (`==` or `!=`, no locally-declared const) AND reads a payload field in
   that same function (`json.Unmarshal`, or an index expression on an
   identifier/selector named like `payload`/`decoded`). The payload-read
   requirement is what distinguishes this from the projector's readiness
   bookkeeping (signal 4's exclusion): a bare kind comparison with no field
   extraction does not count. `azure_identity_observation` and
   `azure_resource_change` (`go/internal/storage/postgres/cloud/evidence/identity_policy.go`,
   `go/internal/storage/postgres/cloud/evidence/resource_change.go`) are the concrete round-2 cases.
7. **`array.Of`-bound fact-kind slice** (round 2, `arrayBoundSliceFactKinds`) —
   a package-level `<name> = []string{"a", "b", ...}` declaration in the
   `eshu-api` query layer that is passed as `array.Of(<name>)` into a live
   query — the parameterized sibling of signal 3's literal
   `fact_kind = '<kind>'` match, for a `fact_kind = ANY($N::text[])` bind.
   `vulnerability.source_snapshot`
   (`eshu-api` readiness_postgres_query.go:179, feeding
   `payload->>'source'` and similar reads into the readiness API response)
   is the concrete round-2 case. Requiring the `array.Of` call site (not mere
   declaration) keeps a future dead `*FactKinds` slice from silently
   counting as a consumer.
8. **Disclosure ledger** — the kind is pinned in
   `grandfatheredUnconsumedKinds` with a code-anchor citation, AND none of
   signals 1–7 fire for it (see "Disclosures are load-bearing" below).

### Disclosures are load-bearing

v1's disclosure ledger and consumer signals were independent: a kind that
was BOTH disclosed and (wrongly) judged consumed still passed, so the gate's
result never depended on whether a disclosure was accurate.
`resolveKindConsumer` (via the pure `classifyKindConsumer`) now fails a kind
that is disclosed AND has a real consumer — the disclosure is stale and must
be removed. Symmetrically, removing an entry from `grandfatheredUnconsumedKinds`
for a kind that still has no real consumer flips that kind's gate result to
RED (the ordinary fail-closed path). Either direction of drift is caught.

### Disclosure ledger

In `eshu-api`, kind_disclosure_ledger.go mirrors read_surface_grandfather.go: a closed
map from exact fact kind to a SHA-256 digest of `family:kind:reason`. Changing
the kind, family, or disclosure reason changes the digest and un-grandfathers
the entry, forcing re-evaluation.

Seed entries (from #5475):
- `terraform_state_candidate`, `_provider_binding`, `_warning` — intentionally
  not consumed by the reducer decode seam
  (`go/internal/projector/canonical/terraform_state.go`).
- `package_registry.vulnerability_hint` — removed in #12729 once the
  package-registry packages route gained a query read-model consumer.
- Five `service_catalog` kinds (`api_link`, `dependency`, `scorecard_definition`,
  `scorecard_result`, `warning`) — no decode-side consumer today.
- Three `ci_cd_run` kinds (`ci.job`, `ci.pipeline_definition`, `ci.warning`) —
  emitted by collector, no reducer decode call (Wave 4d deferred).

Backfill entries (from the #5474 signal rebuild): 21 additional kinds the v1
gate passed only via the retired `PayloadSchema`/pipeline-consumer signals.
Round 1 disclosed 25 kinds here under one shared, unfalsifiable reason
(`noRealConsumerFound2026Q3`); a round-2 review found the detector at that
time had blind spots (only `==`, never `!=`; no storage/postgres raw-JSON
reader signal; no `array.Of`-bound parameterized-query signal) and named 3
wrongly-disclosed kinds, and re-verification found a 4th
(`vulnerability.source_snapshot`). All four —
`package_registry.source_hint`, `azure_identity_observation`,
`azure_resource_change`, `vulnerability.source_snapshot` — are removed from
this ledger; they pass via the new signals 6 and 7 above. Every remaining
entry now carries its own falsifiable reason instead of the shared one: the
exact `rg` commands run against every real-consumer-signal directory for
both the kind's `facts.<Kind>FactKind` identifier and its wire-string
literal, with the confirmed-empty result — matching the #5475 seed entries'
auditability standard. See
#5474 (agent-internal,
not part of this published site) for the tracked backfill plan; these 21
kinds still need either a real consumer wired up or a per-kind owner
decision to remove them from the registry.

### Fail-closed enumeration

In `eshu-api`, TestEveryRegistryKindHasConsumerOrDisclosure walks all 176 fact kinds in the
generated registry. A NEW kind with no consumer and no disclosure entry fails
the gate — this is the point. The RED message names the kind, the family
(`reducer_domain`), and the three legal exits:

1. Add a consumer (typed decode seam, reducer handler, or query read model).
2. Add the kind to `grandfatheredUnconsumedKinds` with code-anchor evidence.
3. Remove the kind from `specs/fact-kind-registry.v1.yaml`.

### BITES proof

In `eshu-api`, TestKindConsumerExistenceBITES_TeethProof seeds every case from the
PRODUCTION fact-kind registry (`facts.FactKindRegistryEntryFor`), never a
hand-rolled struct, and proves two RED cases the v1 signal missed:

1. **Disclosures are load-bearing** — the real, disclosed
   `terraform_state_candidate` entry, with a real consumer simulated via
   `classifyKindConsumer`'s explicit boolean parameters, goes RED (a stale
   disclosure must be removed); with the disclosure removed instead, the
   same simulated consumer passes.
2. **The v1 false-green is closed** — `terraform_state_candidate`'s real
   `PayloadSchema` is confirmed non-empty (the v1 false-green precondition),
   but `realConsumerEvidence.hasRealConsumer` correctly reports no consumer;
   without its disclosure that classification goes RED, naming all three
   legal exits; with its real, production disclosure restored, it passes.

A third subtest confirms a genuinely consumed production kind (`aws_resource`,
via its reducer decode seam) passes without any disclosure.

TestKindConsumerExistenceBITES_RoundTwoBlindSpots is the round-2 companion:
it seeds the four kinds round 1 wrongly disclosed
(`package_registry.source_hint`, `azure_identity_observation`,
`azure_resource_change`, `vulnerability.source_snapshot`) from the
PRODUCTION registry and proves each is now detected as consumed via its
specific round-2 signal (the `!=` dispatch, the storage/postgres payload
reader, or the `array.Of` slice signal), is no longer in the disclosure
ledger, and — via `classifyKindConsumer`'s explicit parameters — would go RED
under the contradiction check if it were still (wrongly) disclosed. Manually
reverting the round-2 detector code and re-running this test reproduces the
round-1 RED state: all four subtests, plus
TestEveryRegistryKindHasConsumerOrDisclosure, fail.

### Mount

Runs as part of the credential-free Go test suite in the owning satellite
repository (`eshu-mcp` / `eshu-api`; go/internal/mcp was retired from core).
No separate workflow.

## Related gates

- [C-1/C-8/C-9/C-10 replay coverage manifest](../../public/reference/local-testing.md) — checks the
  same two ledgers for non-emptiness and replay-scenario coverage; this gate
  is the consumer-existence check the replay-coverage gate does not perform.
- [Cypher Performance](cypher-performance.md) — hot-path Cypher discipline.
- `eshu-api` go/internal/queryplan/grandfathered_non_hot.go — the grandfather landing
  mechanism this gate mirrors.
