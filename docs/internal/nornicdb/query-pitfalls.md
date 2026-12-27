# NornicDB Query-Shape Pitfalls Reference

This page is the query-shape companion to
[NornicDB Behavior and Pitfalls](pitfalls.md) (which covers
storage, schema, constraint, and transaction behavior). It records Cypher
**shapes** that the pinned NornicDB planner/interpreter mishandles — label
disjunctions, bare unions, arrow-head anchors, outer aggregation over `CALL {}`,
a `WHERE` attached to a `WITH`, and multi-clause reads — so a read or retract
that looks correct does not silently return wrong rows.

Use it to avoid rediscovering the same failure shape. Still check the current
NornicDB source before patching.

## Which Build "The Pinned Build" Means Here

Almost every entry below was measured on `nornicdb-cpu-bge:v1.1.11`
(`sha256:51b6174a…`) or on a `NornicDB-New` fork checkout, back when v1.1.11 was
shipped in the Helm chart (now in `eshu-deploy` at helm/eshu/values.yaml). The secondary NornicDB
image moved to `v1.3.3@sha256:81cedbf4…` (deployments now default to Neo4j); v1.3.3 corrects the stale embedded `VERSION` file that made v1.3.2 report `NornicDB v1.3.1`, so identify it by immutable digest.

Read every "on the pinned build" sentence below as naming the build in that
entry, not the build you are deploying today. Most of these shapes have not
been re-measured on the current pin `sha256:81cedbf4…` (v1.3.3), so an entry
is a reason to check, not evidence that the behaviour is still there — or that
it is gone. Re-run the reproduction against the digest you actually run before
relying on either answer (spot v1.3.3 re-measurement: grant-join and no-WHERE aggregates correct; UNWIND+WHERE literal projection and multi-clause row loss persist).

## How To Use This Page

1. Read the matching section before writing or changing a Cypher read/retract
   shape that anchors on a label disjunction, filters on a label, aggregates over
   a `CALL {}` subquery, attaches a `WHERE` to a `WITH`, or places any clause
   between the anchor `MATCH` and the final `RETURN`.
2. Validate the behavior against the current `NornicDB-New` checkout that built
   the image under test.
3. Check upstream docs and release notes for the pinned `NORNICDB_IMAGE`.
4. If the current reproduction differs, update this page with the reproduction,
   observed shape, and either the root cause or open question.

NornicDB changes quickly. A documented behavior may already be fixed in the
binary you are testing.


## Companion Parts

| Part | Topics covered |
| --- | --- |
| This page | Label disjunctions, bare `UNION`, arrow-head anchors, `CALL {}` outer aggregation, `n:Label` in `CASE`/projection |
| [Predicates, Paths, and Multi-Clause Reads](query-pitfalls-predicates-and-clauses.md) | Empty-string `OR` disjuncts, variable-length path anchors, `a <> b` inequality, label-predicate clause position, multi-clause projection corruption, two-clause computed aggregation |

## Pitfall: Node-Label Disjunction In A `MATCH` Matches Zero Rows

### Observed shape

Two related matching quirks make an all-source-labels retract unreliable.
Measured on the canonical `timothyswt/nornicdb-cpu-bge:v1.1.11` (and, for the
disjunction, `v1.1.9`):

```cypher
-- 1. Node-label disjunction matches zero rows (v1.1.9 and v1.1.11):
MATCH (s:Function)-[r:CALLS]->() RETURN count(r)         // 1
MATCH (s:Function|Class)-[r:CALLS]->() RETURN count(r)   // 0  (broken)
MATCH (s:Function|Class {uid: $u}) RETURN count(s)       // 0  (broken, even with a property key)

-- 2. Unlabeled source scan is unreliable on v1.1.11 (regression from v1.1.9):
MATCH (s)-[r:CALLS|REFERENCES|INSTANTIATES]->() WHERE s.repo_id IN $ids RETURN count(r)
--   drops some source labels (e.g. a File-sourced REFERENCES), inconsistently
--   by internal label-iteration state. On v1.1.9 the same query is complete.
```

Relationship-type disjunction (`-[r:CALLS|REFERENCES]->`) works on both. Only the
source **node** anchor is affected. A third quirk compounds it: on v1.1.11
multiple `DELETE` statements sharing a single managed Bolt transaction do not all
apply — a grouped per-label retract leaves some edges behind, while the same
statements run as separate auto-commit transactions delete every edge.

### Eshu implications

A retract that anchors its source on a label disjunction, or on an unlabeled
`(source)` scan, silently under-deletes on NornicDB. Issue #5116 was exactly
this: the code-call edge retract matched
`(source:Function|Class|Struct|Interface|TypeAlias|File)`, so it deleted zero
edges and stale `CALLS`/`REFERENCES`/`INSTANTIATES` edges survived every
reprojection.

The only shape that reliably retracts every source on both historically
measured versions is a **single label per statement**, so the fix fans the
retract out to one statement per source label
(`MATCH (source:Function)-[rel:CALLS|REFERENCES|INSTANTIATES]->()
WHERE source.repo_id IN $repo_ids AND rel.evidence_source = $evidence_source
DELETE rel`, repeated for `Class`/`Struct`/`Interface`/`TypeAlias`/`File`). The
statements run **sequentially** (each in its own transaction), not grouped,
because of the managed-transaction quirk above. Each statement is independently
scoped and idempotent, so sequential execution is safe. See
`buildCodeCallRetractStatements` and `executeCodeCallRetractStatements` in
`go/internal/storage/cypher`.

Do not resolve this by dropping the label to an unlabeled `(source)` scan (it
passes on v1.1.9 but silently under-deletes on v1.1.11), and do not group the
per-label statements into one transaction. A sibling instance of the same
anti-pattern was also recorded in #5116: the write-path fallback templates
(`batchCanonicalCodeCallUpsertCypher` and friends) silently write nothing for
unresolved-label endpoints. The inheritance retract carried the same node-label
disjunction and was fixed the same way in #4367
(`buildInheritanceRetractStatements`). The SQL-relationship retract carried
both remaining shapes: its per-label statements ran grouped through one
managed transaction (measured on v1.1.11: the first DELETE never applied,
deterministically across runs — sequenced in #5128, live proof
`TestReducerSQLRelationshipRetractGraphTruth`), and its non-GroupExecutor
fallback was an unlabeled `(source)` scan, removed in #4367 when the retract
moved to one statement per write-capable source label
(`buildSQLRelationshipRetractStatements`). The rationale EXPLAINS delta
retract carried the disjunction on its TARGET node
(`...->(target:Function|Class|...|File) WHERE target.path IN ...`) — probed on
v1.1.11: it deletes nothing — and was fixed the same way in #4367
(`BuildRetractRationaleEdgeStatementsByFilePath`, one statement per target
label, sequential, live proof `TestReducerRationaleEdgeRetractGraphTruth`).
Each remaining instance needs the same per-label + sequential rework with its
own live proof.

Further managed-transaction refinement (probed while fixing the
TAINT_FLOWS_TO retract): even a SINGLE `DELETE` statement dispatched through a
managed transaction (`ExecuteGroup`) can fail to apply on v1.1.11 — the same
statement auto-committed deletes the edge. Treat every retract `DELETE` as
auto-commit-only. Grouped dispatch also silently drops the SQL relationship
writer's `UNWIND`/`MATCH`/`MERGE` statement on v1.1.11, even with a one-statement
group; the identical auto-commit statement persists the edge. Treat grouped
execution as shape-specific and require live persistence proof before enabling
it, rather than assuming MERGE makes a managed transaction safe.

Two orphan-cleanup shapes are also broken on v1.1.11 (probed while fixing the
shell-exec cleanup): a negated pattern predicate (`WHERE NOT (n)--()`) matches
nothing, so cleanups guarded by it silently keep every orphan; and an
`OPTIONAL MATCH (n)-[link]-() WITH n, link WHERE link IS NULL DELETE n`
pipeline returns the filtered row but does not apply the trailing `DELETE`
when the node previously had (since-deleted) relationships. A
`COUNT { (n)--() } = 0` predicate deletes the orphan correctly on both
v1.1.11 and the pinned Neo4j lane. The orphan-sweep subsystem still carries
the negated-pattern shape and is tracked separately.

Scope refinement (probed on v1.1.11 while fixing the rationale retract): the
zero-row behavior applies to a bare `MATCH` whose disjunction-labeled node is
filtered by a `WHERE` predicate, on either end of the pattern. A row-driven
`UNWIND $rows AS row MATCH (n:A|B|C {prop: row.value})` with an inline property
anchor DOES match and write correctly (the rationale EXPLAINS write template is
exactly this shape and creates every edge). Do not "fix" working UNWIND
inline-anchor writes; do fix every bare-MATCH disjunction retract or read.

Scope refinement (probed while backfilling the C-14 #4367 cloud-correlation
retracts): the managed-transaction-DELETE under-application is not limited to
multiple grouped statements. A **single** retract `DELETE` dispatched through
`ExecuteGroup` also under-applies on v1.1.11 — the same failure shape, just
with a group size of one. `KubernetesCorrelationEdgeWriter`,
`S3LogsToEdgeWriter`, `S3ExternalPrincipalGrantWriter`, and
`IAMInstanceProfileRoleEdgeWriter` each routed their single retract statement
through a shared `dispatch()` helper that used `ExecuteGroup` whenever the
executor implemented `GroupExecutor` — the shape `cmd/reducer` wires
unconditionally for every graph backend including NornicDB
(`reducerNeo4jExecutor.ExecuteGroup`). Fixed the same way as the per-label
retracts: each writer gained (or, for `SecurityGroupReachabilityWriter`,
reused) a `dispatchRetract` helper that always runs `Execute` sequentially,
never `ExecuteGroup` (#4367). Do not
assume a single-statement group is safe from this class; the safe rule is
"retract DELETEs run through `Execute`, never `ExecuteGroup`," independent of
statement count.

That same backfill also resolved an open question about
`retractSecurityGroupSGRuleEdgesCypher`'s untyped relationship expansion
(`MATCH (sg:CloudResource)-[rel]->(rule:SecurityGroupRule) WHERE ... DELETE
rel`, anchoring on an unbound `[rel]` rather than a typed or disjunction
relationship pattern): probed directly over the HTTP `tx/commit` auto-commit
endpoint against a lean v1.1.11 container, seeding one
`CloudResource-[:ALLOWS_INGRESS]->SecurityGroupRule` edge and running the
exact retract statement as a single auto-commit statement deleted it (count 1
-> 0). The untyped-expansion shape itself was sound on that historical v1.1.11
build; it was never the anchor pattern at fault, only the `ExecuteGroup`
dispatch above.

### Validation

Run the static shape guard (no backend) and the backend-required retract proof
against the replay tier's immutable v1.3.3 pin:

```bash
cd go
go test ./internal/storage/cypher -run TestCodeCallRetractStatementsUseSingleSourceLabel -count=1
ESHU_REPLAY_TIER_LIVE=1 bash ../scripts/verify-replay-tier.sh   # TestReducerCodeCallEdgeRetractGraphTruth, v1.3.3
```

### Dispatch-Ordering Refinement: A Hoisted Retract Can Run Before Its Own Dependency

Probed while fixing #5680: the retired nornicdb.PhaseGroupExecutor mixed-phase
dispatcher (executeGroupedChunksWithDrain, formerly
go/internal/storage/nornicdb/phase_group_executor_retract.go) was a
**Go-level dispatch-ordering bug**, distinct from the NornicDB query-shape
pitfalls this page otherwise documents. Before the fix, every Drain-marked
statement in a mixed phase (structural_edges, terraform_state) ran FIRST, as a
standalone autocommit statement, regardless of its position in the emitted
statement list; every remaining statement (Drain or not) then ran as one
`ge.ExecuteGroup` call, in its original relative order.

That hoisting silently broke the tfstate MATCHES_STATE edge retract
(`TerraformStateMatchesConfigEdgeRetractCypher`,
`go/internal/storage/cypher/canonical/terraform/state_match_retract.go`), which is Drain-marked and requires
`s.generation_id = $generation_id` — a property only refreshed by the resource
upsert statement `buildTerraformStateStatements` emits BEFORE it. Hoisted
ahead of that upsert, the retract's predicate matched zero rows every cycle: a
stale edge silently survived. Live-proven by
`TestTfstateMatchesStateEdgeRetractDispatchLive`
(`go/internal/replay/offlinetier/tfstate_dispatch_order_live_test.go`), which
fails against the pre-#5680 dispatcher and passes after the fix.

The fix makes `executeGroupedChunksWithDrain` order-preserving: it walks
statements in emitted order, flushing the pending non-retract group through
`ge.ExecuteGroup` immediately before every `OperationCanonicalRetract`
statement (Drain or not) and running that retract autocommit in its exact
position, mirroring `executeEntityPhaseGroup`'s own flush-then-autocommit
structure. This also means a retract is now NEVER dispatched through
`ge.ExecuteGroup` in this path (historically covered by the retired phase_group_executor_retract_dispatch_test.go
TestExecuteGroupedChunksWithDrainNeverDispatchesRetractViaExecuteGroup),
matching this section's own "retract DELETEs run through `Execute`, never
`ExecuteGroup`" rule defensively for mixed-phase retracts, not only for the
dedicated per-writer `dispatchRetract` helpers this page otherwise describes.

Honest scope note: a live reproduction of "a non-Drain
`OperationCanonicalRetract` silently under-applies because it was bundled
into `ge.ExecuteGroup`" for the terraform_state resource-sweep DETACH DELETE
(`canonicalTerraformStateResourceRetractCurrentLabelCypher`) did NOT reproduce
in isolation against the pinned `timothyswt/nornicdb-cpu-bge:v1.1.11` image —
the old dispatcher already preserved relative order between non-Drain
statements (they were all appended to one "remaining" slice in emitted
order), so the resource-sweep retract still ran after its dependency upsert
committed within the same `ExecuteGroup` transaction, and the DELETE applied
correctly (`TestTfstateResourceRetractDispatchLive` passes on both the
pre-fix and post-fix dispatcher). The Drain-hoisting reorder above is the only
independently, live-confirmed root cause of #5680; the "never through
`ExecuteGroup`" change for non-Drain retracts is retained as a defensive
application of this page's established rule, not because a second live
failure mode was reproduced for this specific writer.

## Pitfall: A Bare Top-Level UNION Runs Only Its First Branch

### Observed shape

First measured on the v1.1.11 build (`eshu-nornicdb-pr261`, Bolt HTTP
`tx/commit` and the Go driver) as "an empty first branch empties the union":

```cypher
-- CloudResource has 0 matching nodes, TerraformVariable has 10:
MATCH (n:CloudResource) WHERE n.name CONTAINS 'cluster' RETURN n.id, n.name
UNION
MATCH (n:TerraformVariable) WHERE n.name CONTAINS 'cluster' RETURN n.id, n.name
-- returns 0 rows; the second branch alone returns 10. Swapping the order
-- returns the correct 10 rows.
```

That symptom is one face of a wider defect: branch 2 does not contribute rows.
#6634 measured zero rows on `nornicdb-cpu-bge:v1.3.2` for an empty first
branch (#6634).
#6794 measured a NON-empty first branch on
`ghcr.io/eshu-hq/nornicdb-amd64-cpu:v1.3.3`: the related-repository read
returned only its one outgoing row and dropped the three incoming rows
(#6794). `UNION ALL` was
not measured on v1.3.3. Wrapping the union in `CALL {...} RETURN ...`
returned every branch on auto-commit reads in every case tried.

### Eshu implications

A top-level `UNION`/`UNION ALL` chain can return a plausible, partial result
with no error: a small fixture whose first branch has rows passes while every
later branch is dead. Do not ship one against this backend. Use either
`CALL {...} RETURN ...` (the #5271 `InfraHandler.searchResources` fix in `eshu-api`
go/internal/query/infra.go and the #6634 reducer lookup), or separate
single-branch reads merged in Go. `QueryRelatedRepositoryArtifactSources`
(`eshu-api` go/internal/query/repositoryartifacts) is the #6794-measured instance of
this pitfall and is still a bare `UNION` today -- splitting it into two
anchored reads turns on unmeasured per-source fan-out, so that rewrite needs
its own performance proof before it lands (tracked in #6812). Prove any union
with a live test whose later branch is the only one with rows; a recording
fake cannot see it.

### Validation

`go test ./internal/query -run TestSearchInfraResourcesWrapsUnionInCallSubquery
-count=1` guards the fixed shape. The `QueryRelatedRepositoryArtifactSources`
defect is unfixed and has no committed live test on `main`; the live
observation is recorded in the #6794 evidence note and the fix, with its test,
is tracked in #6812.

## Pitfall: A Pattern Anchored At The Arrow Head Scans Its Tail Label

### Observed shape

On the v1.3.3 image, `(source:Repository)-[rel:T1|T2]->(r:Repository {id: $repo_id})`
costs far more than its row count explains, even for a bound node with no
edges. The mirrored `(r:Repository {id: $repo_id})<-[rel:T1|T2]-(source:Repository)`
returns the same rows in milliseconds. The engine source was not read, so the
plan is inferred from timing only. #6794 measured both on one seeded graph
(#6794); on a
production-scale instance the right-anchored reads ran past the 10s API
deadline and repository context rendered no incoming rows.

### Eshu implications

Write an incoming read from the bound node with `<-[...]-`, keeping `RETURN`
and `ORDER BY` unchanged. In `eshu-api`, TestRepositoryContextIncomingReadsAnchorOnTheBoundRepository
(go/internal/query/repository) guards the context and deployment-evidence reads (#6794, #6811).

## Pitfall: Outer Aggregation Over A `CALL { ... }` Subquery Collapses The Group Key

### Observed shape

Measured directly against the pinned NornicDB backend (`eshu-nornicdb-pr261`,
v1.1.11 base) while fixing the infra resource aggregate reads (#5281). When a
per-label union is wrapped in a `CALL { ... }` subquery (the fix for the bare
top-level UNION pitfall above) and the OUTER query re-aggregates the
subquery result, the non-aggregated group key evaluates to `null` and every row
collapses into a single bogus bucket:

```cypher
-- Per-label node collection, then group OUTSIDE the CALL: BROKEN
CALL {
  MATCH (n:CloudResource) RETURN n
  UNION ALL
  MATCH (n:TerraformResource) RETURN n
}
RETURN head(labels(n)) AS bucket, count(n) AS c   -- returns [(null, <grand total>)]

-- Per-branch group key returned as a column, re-aggregated OUTSIDE: also BROKEN
CALL {
  MATCH (n:CloudResource) RETURN head(labels(n)) AS bucket, count(n) AS c
  UNION ALL
  MATCH (n:TerraformResource) RETURN head(labels(n)) AS bucket, count(n) AS c
}
RETURN bucket, sum(c) AS c                          -- returns [(null, <grand total>)]
```

A scalar aggregation with no grouping key works (`CALL { ... } RETURN sum(c)`
returns the correct total), and a NON-aggregating outer passthrough of the
subquery columns works (`CALL { ... RETURN gexpr AS bucket, count(n) AS c }
RETURN bucket, c` returns the correct per-branch rows). Only outer aggregation
WITH a group key over the CALL result collapses.

### Eshu implications

Do not group or re-aggregate over a `CALL { ... }` subquery result on this
backend. Group inside each branch, pass the `(bucket, count)` rows through the
outer RETURN unchanged, and merge/sum the buckets application-side. The infra
resource aggregate reads (`eshu-api` go/internal/query/infra_resource_aggregates.go,
infra_resource_aggregates_cypher.go) follow this shape: each per-label branch
returns its own grouped `(bucket, count)` rows, and Go sums them into the final
bucket map, then sorts and paginates. A bucket value can appear once per
contributing label, so the application-side step must SUM, not overwrite.

### Validation

Reproduced via direct Bolt HTTP `tx/commit` calls on the 91k-node
`eshu-5279-81` corpus: the old whole-graph `MATCH (n) WHERE (n:A OR ...) RETURN
head(labels(n)), count(n)` returned 16 correct buckets, both CALL-wrapped
outer-aggregation shapes above returned `[(null, 5653)]`, and the per-branch
passthrough + Go merge returned the same 16 buckets as the whole-graph read.
`go test ./internal/query -run TestInfraResourceScopePredicateRendersOnlyWhenScoped
-count=1` guards that the aggregate query stays per-label CALL-anchored.

## Pitfall: A `n:Label` Test Inside A CASE / Projection Returns Literal Text

### Observed shape

Measured directly against the pinned NornicDB backend (`eshu-nornicdb-pr261`,
v1.1.11 base) while fixing the infra all-categories by-provider grouping
(#5283). A node-label test used as a boolean **inside a projection or CASE**
is not evaluated — it is echoed as the literal expression text:

```cypher
MATCH (n:CloudResource {id:$id})
RETURN (n:CloudResource) AS istest,            -- returns the STRING "n:CloudResource"
       ('CloudResource' IN labels(n)) AS ok    -- returns the boolean true
```

Because a non-null string is truthy, a `CASE WHEN n:Label THEN a ELSE b END`
does not simply pick a branch — combined with nesting it corrupts the whole
expression. A deeply nested `CASE WHEN ... THEN CASE WHEN n:CloudResource THEN
CASE WHEN ... END END ELSE ... END` group key collapsed every row (including
rows whose top-level branch never reached the label test) to a `null` bucket:

```cypher
-- BROKEN group key: nested CASE-in-CASE with a n:Label test
CASE WHEN n.provider IS NULL OR n.provider = ''
     THEN CASE WHEN n:CloudResource
               THEN CASE WHEN n.source_system IS NULL OR n.source_system = ''
                         THEN 'unknown' ELSE n.source_system END
               ELSE 'unknown' END
     ELSE n.provider END
-- => every provider-less node buckets to null; even n.provider='gcp' mis-buckets
```

A label test in a **WHERE clause** (`... WHERE n:Label AND ...`) IS evaluated as
a boolean and works correctly; only the projection/CASE position is defective.

### Eshu implications

Never gate on a label with a `n:Label` test inside a RETURN projection or CASE
on this backend. Use `'Label' IN labels(n)` — `labels(n)` is evaluated correctly
— and keep the CASE flat (single level of `WHEN` branches) rather than nesting
CASE inside CASE. The infra by-provider grouping
(`infraResourceProviderGroupExpression`, `eshu-api`
go/internal/query/infra_resource_aggregates.go) now emits a flat
`CASE WHEN coalesce(n.provider,'') <> '' THEN n.provider WHEN ('CloudResource'
IN labels(n)) AND coalesce(n.source_system,'') <> '' THEN n.source_system ELSE
'unknown' END`. WHERE-clause label tests in the same file
(`infraResourceAggregateFilterClauses`) are left as-is because the WHERE
position evaluates them correctly.

### Validation

Reproduced live via the Bolt driver on an isolated pinned NornicDB with a
4-node seed across `CloudResource` and `TerraformResource`: the old nested
label-test group key returned `{"":3, "unknown":1}` (null bucket, `gcp` lost);
the flat `IN labels(n)` form returned the intended `{aws:1, gcp:1, unknown:2}`.
`go test ./internal/query -run
TestInfraResourceInventoryGroupExpressionsAreNornicDBSafe -count=1` guards that
no inventory group expression reintroduces a `n:Label` test in a projection, and
`eshu-api`'s TestLiveInfraProviderInventoryBucketsNonNull
(`ESHU_INFRA_AGG_PROVE_LIVE=1`) is the backend-required live proof.
