# NornicDB Query-Shape Pitfalls: Predicates, Paths, and Multi-Clause Reads

Part of [NornicDB Query-Shape Pitfalls](query-pitfalls.md). Covers predicate collapse, variable-length path anchors, node-identity inequality, label-predicate clause position, and multi-clause read/aggregation corruption.

## Pitfall: An Empty-String-Guarded `OR` Disjunct Collapses The Whole Predicate

### Observed shape

Measured against the pinned NornicDB backend (`eshu-nornicdb-pr261`, v1.1.11
base) while fixing the resource-investigation impact reads (#5287). A predicate
that guards an optional-parameter disjunct with an empty-string test returns
**zero rows** even when the primary disjunct matches, when the guarded parameter
is empty:

```cypher
-- BROKEN when $resource_arn = '':
MATCH (instance:WorkloadInstance)-[rel:USES]->(resource)
WHERE coalesce(resource.id, resource.uid, resource.resource_id, resource.name) = $resource_id
   OR ($resource_arn <> '' AND resource.arn = $resource_arn)
RETURN ...
-- => 0 rows, even though the coalesce(...) = $resource_id disjunct is true.
```

Isolated on a live seed: `coalesce(...) = $resource_id` alone returns the row;
adding `OR ($resource_arn <> '' AND resource.arn = $resource_arn)` with
`$resource_arn = ''` drops it to zero rows; `coalesce(...) = $resource_id OR
resource.arn = $resource_arn` (no `<> ''` guard, with a non-matching arn) returns
the row. The `'' <> ''` guard sub-expression mis-evaluates and poisons the
enclosing `OR`.

### Eshu implications

Do not gate an optional disjunct with `$param <> '' AND ...` on this backend.
Build the predicate conditionally in Go: emit only the primary disjunct when the
optional value is empty, and append ` OR n.prop = $param` (without the guard)
only when the value is present, binding `$param` in lockstep. The
resource-investigation anchor (`resourceInvestigationResourceAnchor` /
`resourceInvestigationAnchorParams` in `eshu-api`
go/internal/query/impact/resource_investigation.go) follows this shape.

### Validation

Reproduced live via the Bolt driver on an isolated pinned NornicDB. `go test
./internal/query -run TestResourceInvestigationResourceAnchorOmitsEmptyArnGuard
-count=1` guards that the anchor never reintroduces the `<> ''` guard, and
`eshu-api`'s TestLiveResourceInvestigationReadsAreNornicDBSafe
(`ESHU_INFRA_AGG_PROVE_LIVE=1`) is the backend-required live proof.

## Pitfall: A Variable-Length Path With A Fresh Far End Needs A Labelled Start

### Observed shape

Measured against the pinned NornicDB backend (`eshu-nornicdb-pr261`, v1.1.11
base) while fixing the route-to-caller reads (#5287). A single-clause
variable-length path whose anchored endpoint is unlabelled and whose far end is a
fresh variable returns zero rows:

```cypher
-- BROKEN: unlabelled anchored end, fresh far end -> 0 rows
MATCH path = (caller)-[:CALLS*1..5]->(handler) WHERE handler.id = $hid
RETURN nodes(path) AS chain
-- BROKEN: unlabelled anchored start -> 0 rows
MATCH path = (handler)<-[:CALLS*1..5]-(caller) WHERE coalesce(handler.id, handler.uid) = $hid
RETURN nodes(path) AS chain

-- WORKS: the anchored node carries a label
MATCH path = (handler:Function)-[:CALLS*1..5]->(callee) WHERE handler.id = $hid
RETURN nodes(path) AS chain
```

A path whose BOTH endpoints are pre-bound in their own `MATCH` clauses was
recorded here as working without a label on the path pattern. That was measured
on v1.1.11 and did NOT hold on the later v1.2.3 pin, where the shape failed to parse:
see [NornicDB Path-Predicate Pitfalls](path-predicate-pitfalls.md) for
the error, the shape that does work, and why nothing in production hits it.

### Eshu implications

When traversing from a known node to discover unknown neighbours over a
variable-length relationship, anchor the known node with a label. If the label is
not known statically, resolve it first (`RETURN head(labels(n))`) and interpolate
it — gated against a whitelist so the label is never attacker-influenced. The
route-to-caller relationship reads (`routeToCallerHandlerLabel` +
`routeToCallerDirectionRows` in `eshu-api` go/internal/query/code_route_to_caller_graph.go)
resolve the handler label, then anchor `(handler:<Label>)` as the path start and
project raw `nodes(path)`.

## Pitfall: Node-Identity Inequality `a <> b` Returns Zero Rows

### Observed shape

Measured on the pinned NornicDB backend (#5287). Comparing two whole nodes with
`<>` in a WHERE clause drops all rows:

```cypher
-- BROKEN: node-identity inequality -> 0 rows
MATCH path = (handler:Function)-[:CALLS*1..5]->(callee) WHERE handler.id = $hid AND callee <> handler
RETURN nodes(path) AS chain

-- WORKS: compare identity properties instead
MATCH path = (handler:Function)-[:CALLS*1..5]->(callee)
WHERE handler.id = $hid AND coalesce(callee.id, callee.uid) <> coalesce(handler.id, handler.uid)
RETURN nodes(path) AS chain
```

### Eshu implications

Never express "these two nodes are different" as `a <> b` on this backend.
Compare stable identity properties: `coalesce(a.id, a.uid) <> coalesce(b.id,
b.uid)`. The route-to-caller directional reads use this form to exclude the
handler itself from its own caller/callee set.

## Pitfall: A Label Predicate's Clause Position Decides Whether It Is Evaluated

### Observed shape on v1.3.3

On `timothyswt/nornicdb-cpu-bge:v1.3.3` a label predicate is evaluated or
ignored depending on the clause it is attached to, and never errors:

```cypher
-- IGNORED: label test in the WHERE of a MATCH with a relationship pattern
MATCH (s)-[:DEPENDS_ON]->(t) WHERE s:Repository AND t:Repository RETURN s.id, t.id
-- Neo4j 2 rows, NornicDB 6 (every DEPENDS_ON edge); same with labelled
-- pattern nodes, OR, AND with <> or IN, two-hop and variable-length patterns
MATCH (s)-[:DEPENDS_ON]->(t) WHERE NOT t:Workload RETURN t.id      -- Neo4j 3, NornicDB 0
MATCH (s)-[:DEPENDS_ON]->(t) WHERE any(l IN labels(t) WHERE l IN $ls) RETURN t.id
-- ignored; a list comprehension over labels(t) is ignored too

-- WORKS in that position: IN labels()
MATCH (s)-[:DEPENDS_ON]->(t) WHERE 'Repository' IN labels(s) AND $type IN labels(t) RETURN s.id

-- After WITH it is the other way round
MATCH (s)-[:DEPENDS_ON]->(t) WITH s, t WHERE t:Repository RETURN t.id          -- works
MATCH (n) WITH n WHERE 'Workload' IN labels(n) RETURN count(*)                  -- ignored
MATCH (s)-[:DEPENDS_ON]->(t) WITH s, t WHERE NOT t:Workload RETURN t.id         -- ignored

-- Single-node MATCH: label tests work, quantifiers over labels() return 0 rows
MATCH (n) WHERE n:Function OR n:Class RETURN n.id                               -- works
MATCH (n) WHERE any(l IN labels(n) WHERE l IN ['Repository']) RETURN n.id       -- 0 rows
```

A property equality `AND`ed with the label test (`WHERE s:R AND s.id = 'r1'`)
happened to evaluate correctly; do not rely on it. The full probe matrix,
rows per backend, and the production exposure audit are in
(#6786).

The probes must read in auto-commit mode (`session.Run`), as production does:
in a managed transaction v1.3.3 rejects every `CALL { … }` subquery with
`unknown procedure: CALL {`, which makes CALL-based reads look broken when
they are not. The label verdicts above are the same in both modes.

### Older builds: a WHERE attached to WITH was not a filter

On `eshu-nornicdb-pr290:3722b483c02c`, `v1.1.11` and NornicDB `main` at
`8abc2269` the WITH position was the broken one: `MATCH (n) WITH n WHERE
n:Workload RETURN count(*)` returned 4 against Neo4j's 1, `WITH a WHERE a.v
STARTS WITH 'al'` over-returned, and a function call on a bound variable
(`toUpper(a.v) = 'ALPHA'`, `size(a.v) = 5`, `coalesce(a.v,'X') = 'alpha'`)
returned zero rows. A bare property compared to a literal worked.

### Eshu implications

Filter labels only in a position the pinned build evaluates, and keep the
filter server-side so `LIMIT` runs over the rows the caller should see:

- After a relationship `MATCH`, write `'Label' IN labels(x)` (an OR-chain for
  several labels), never `x:Label`, `NOT x:Label`, or a quantifier over
  `labels()`.
- After a `WITH`, a positive `x:Label` test works on v1.3.3; `IN labels(x)`
  and `NOT x:Label` do not.
- `(x:A|B)` in the pattern is not an alternative: it matches zero rows (see
  the label-disjunction pitfall above).
- A function call on a bound variable or `STARTS WITH` in a WHERE attached
  to `WITH` is unverified on v1.3.3 (wrong on the older builds). Put it
  before the `WITH`, or hoist the expression into the projection.
- A `WITH` added for a label filter makes the read multi-clause, so the next
  pitfall's projection contract applies: verify every projected column and
  the row order live, as the infrastructure read's live test does.

`testutil/graph`'s `AssertCypherHasNoIgnoredLabelPredicate` rejects the ignored
shapes in a rendered statement, and `eshu-api`'s
TestProductionCypherHasNoIgnoredLabelPredicate scans every production Cypher
literal under `go/internal` and `go/cmd`.

Three reads were fixed this way. The repository infrastructure read moved its
20-label test into a WHERE attached to `WITH f, infra`, the fastest correct
shape on both backends. The unscoped change-surface traversal and the
OVERRIDES story read use `IN labels()` OR-chains, keeping the single-clause
contract #5287 requires of the traversal. Before the fix, a repository with
more than 5,000 code entities returned no infrastructure, and `File` rows
crowded real change-surface impacts out of the page.

Keep the Go-side whitelist wherever one exists, such as
`changeSurfaceImpactedLabels` or `isRepositoryInfrastructureType`. No single
clause arrangement has been correct across every build. A Go filter cannot
recover rows that `LIMIT` already discarded, so compute the truncation signal
from the raw row count before filtering. A short page then reads as
truncated, not complete.

## Pitfall: Multi-Clause Read Queries Silently Corrupt The Projection

### Observed shape

On the pinned build a read query that places any clause (`WITH`, a second
`MATCH`, or `OPTIONAL MATCH`) between the anchoring `MATCH` and the final
`RETURN` routes into a string-slicing interpreter that cannot faithfully
evaluate the projection. Measured directly over Bolt-HTTP against a seeded
`Repository`/`DEPENDS_ON` graph:

```cypher
-- RETURN DISTINCT <expr> AS alias after a preceding clause -> LITERAL TEXT:
MATCH (s:Repository) WHERE s.name CONTAINS $t
OPTIONAL MATCH path=(s)<-[:DEPENDS_ON*1..5]-(a:Repository)
RETURN DISTINCT a.name AS repo          -- value comes back as "DISTINCT a.name"

-- length(path) once another clause follows the path-declaring clause -> 0 / literal:
MATCH (s:Repository) WHERE s.name CONTAINS $t
OPTIONAL MATCH path=(s)<-[:DEPENDS_ON*1..5]-(a:Repository)
RETURN a.name AS repo, length(path) AS hops   -- hops = 0

-- min()/max()/aggregate in a multi-clause projection -> literal "min(length(path))"
-- WITH ... (aggregating or bare) then OPTIONAL MATCH -> zero rows (row-drop)
-- a MAP-valued comprehension with rel-property access -> mangled:
RETURN [rel IN relationships(path) | {c: rel.confidence}]  -- value leaks "map[…].confidence"
-- a trailing OPTIONAL MATCH after CALL {} -> 500 "unsupported clause after CALL {}"
```

Untyped variable-length `[*1..N] WHERE all(rel IN rels WHERE type(rel)='X')`
separately matches zero rows; typed `[:X*1..N]` works. Zero-length `*0..N`
projects literal text for the hop-0 row.

### Eshu implications

`impact/blast-radius` served literal alias strings (`"DISTINCT affected.name"`)
and `affected_count:1` for a 19-repo blast radius, and its `sql_table` branch
hard-errored — issue #5279. The safe contract is a **single anchoring clause**:
one `MATCH … WHERE … RETURN` with the aggregate (`min(length(path))`) and
`ORDER BY`/`LIMIT` in that same clause, typed var-length traversal, plain value
or SCALAR-comprehension projection (`[rel IN relationships(path) | type(rel)]`,
`[n IN nodes(path) | n.id]` evaluate correctly; map-valued comprehensions with
relationship-property access do not), `CALL{…UNION…}` with a plain outer
`RETURN` for multi-branch reads, and any secondary join (tier lookup) run as a
SEPARATE single-clause query merged in Go. See `eshu-api`
go/internal/query/impact/blast_radius.go and the guard test
TestBlastRadiusQueriesAreNornicDBSafe. These shapes are also strictly more
correct on Neo4j (`RETURN DISTINCT repo, hops` double-counts diamond-reachable
repos and inflates `LIMIT`).

This corruption compounds with the node-label-disjunction pitfall above: an
impact read that anchors on `MATCH (n:A|B|C) WHERE n.id = $id` (e.g.
`trace-resource-to-code`, `explain-dependency-path` via
`impactAnchorLabelDisjunction`) is broken by BOTH bugs and returns zero rows;
the safe fix is a per-label inline-property anchor (one `MATCH (n:Label {id:$id})`
per label) plus the single-clause projection contract.

Both by-id impact reads were fixed this way (#5286, in `eshu-api`
go/internal/query/impact/deployment/impact_anchor_resolve.go, go/internal/query/impact/handler.go, guard test
TestImpactAnchorResolveCypherIsPerLabelUnion, live proof
(#5286)):
`trace-resource-to-code` folds the label resolution into the traversal as a
`CALL{UNION}` of per-label inline-property anchors (one round-trip), and
`explain-dependency-path` resolves both endpoints' labels in one `CALL{UNION}`
then runs `shortestPath` with single-label inline-property anchors on both ends.
Hop provenance is unwound from the raw `relationships(path)`/`nodes(path)` lists
in Go (the map-valued rel-property comprehension mangles). `nodes(path)`
deserializes as `neo4j.Node` on both backends; `relationships(path)` as
`neo4j.Relationship` on Neo4j and a `map[string]any` on NornicDB.

The property-join variant was fixed the same way for the `trace-deployment-chain`
OCI registry-truth reads (#5287): the old two-MATCH digest read returned a null
`coalesce(image.id, image.descriptor_id)` and the old three-MATCH tag read
dropped every row, both replaced with single-clause per-label reads joined in Go
(`eshu-api` go/internal/query/impact/trace_deployment_oci.go, guard test
TestOCIRegistryTruthQueriesAreNornicDBSafe, live proof
(#5287)).

The change-surface variable-length impact traversals (`/change-surface`,
`/change-surface/investigate`) were fixed the same way (#5287): the investigate
read (two MATCH + `RETURN DISTINCT` + `length(path)`) returned zero rows and the
legacy read (`OPTIONAL MATCH` + `UNWIND relationships(path)` + `WITH` + `RETURN
DISTINCT`) returned a single all-null row. Both collapse to a single
`MATCH path = (start:Label {id:$id})-[*1..N]->(impacted)` clause that folds the
anchor into the path pattern, with `min(length(path))` for the investigate read
and a raw `relationships(path)` projection unwound per-edge in Go for the legacy
read (`eshu-api` go/internal/query/impact/change_surface_response.go,
go/internal/query/impact/change_surface_legacy.go, guard test
TestChangeSurfaceTraversalQueriesAreNornicDBSafe, live proof
(#5287)). Two supporting
findings from that proof:

- A **bare untyped** variable-length traversal `(start)-[*1..N]->(impacted)`
  DOES traverse correctly in a single clause (unlike the untyped `[*1..N] WHERE
  all(type(rel)=…)` retract shape above, which matches zero rows). Only the
  surrounding multi-clause shape corrupted the old reads.
- A `WHERE` predicate of the form `($param = '' OR coalesce(n.prop, '') = '' OR
  n.prop = $param)` silently drops **every** row when combined with a
  `relationships(path)` projection on the pinned build — the `$param = ''`
  parameter-comparison disjunct is the offender. The narrower node-only form
  `(n.prop = $param OR coalesce(n.prop, '') = '')` is safe with the same
  projection (drop the empty-parameter disjunct and only add the predicate when
  the parameter is set).

### Validation

`go test ./internal/query -run 'TestBlastRadius|TestFindBlastRadius|TestMergeBlastRadius' -count=1`
(the query-shape guard fails on the pre-#5279 multi-clause shapes) plus the live
Bolt-HTTP before/after in (#5279).

### Upstream fix (pinned until merged into NornicDB main)

A fail-loud guard for these shapes is proposed upstream at
[orneryd/NornicDB#263](https://github.com/orneryd/NornicDB/pull/263) (branch
`fix/fail-loud-multiclause`, base commit `1492458852588c884c32f70d27ea2ee07086769c`):
the executor errors instead of returning corrupt rows. It is **not yet in the
pinned image** and does not change Eshu correctness on its own (reads are being
rewritten single-clause-safe regardless — #5279, #5287); do not image-pin that
branch before the Eshu sweep completes. Pinned to that PR/branch until it lands
in NornicDB `main`.

## Pitfall: A Two-Clause Aggregation Drops Every Row On A Computed Projection

### Observed shape

Measured on the then-pinned `timothyswt/nornicdb-cpu-bge:v1.2.3@sha256:4dfa887d…`
(self-reports `1.2.2`), against a graph seeded the way the
canonical projector writes repositories, directories and files. A read with
**two `MATCH` clauses** followed by a `WITH … count(…)` aggregation returns
**zero rows** as soon as the `RETURN` projects anything richer than a plain
property reference or a literal. A function call does it and so does a list
construction:

```cypher
-- the two-clause prefix under test:
MATCH (d:Directory)<-[:CONTAINS]-(r:Repository)
MATCH (d)-[:CONTAINS]->(f:File)
WITH d, r, count(f) AS c
RETURN <projection>

RETURN d.name AS name, r.id AS rid, c                    -- 4 rows  (plain properties)
RETURN d.name AS name, d.id AS entity_id, c              -- 4 rows  (property that is null)
RETURN d.name AS name, 'Directory' AS labels, c          -- 4 rows  (string literal)
RETURN d.name AS name, labels(d) AS labels, c            -- 0 rows  (function call)
RETURN d.name AS name, coalesce(d.id, d.path) AS x, c    -- 0 rows  (function call)
RETURN d.name AS name, ['Directory'] AS labels, c        -- 0 rows  (list literal)
RETURN d.name AS name, [d.name] AS labels, c             -- 0 rows  (list from a property)
```

Collapse the two clauses into one linear pattern and every one of them
answers:

```cypher
MATCH (f:File)<-[:CONTAINS]-(d:Directory)<-[:CONTAINS]-(r:Repository)
WITH d, r, count(f) AS c
RETURN d.name AS name, labels(d) AS labels, c            -- 4 rows  (function call)
RETURN d.name AS name, ['Directory'] AS labels, c        -- 4 rows  (list literal)
```

It is a row drop, not an error: the statement succeeds and the caller sees an
empty result. This is the aggregating member of the multi-clause-projection
family above — there the projection comes back corrupted, here every row
disappears.

### The rewrite has a direction, and only one of them is correct

Collapsing to one clause is necessary but not sufficient. Running the same join
forward from `Repository` returns rows and **miscounts them**:

```cypher
-- WRONG on the pinned build: a nested directory's file is folded into its
-- parent's count and the nested directory vanishes from the answer.
MATCH (r:Repository)-[:REPO_CONTAINS|CONTAINS*]->(d:Directory)-[:CONTAINS]->(f:File)
```

Anchor at `File` instead, so the final `CONTAINS` hop stays outside the
variable-length chain and `d` binds to the directory that directly holds each
file:

```cypher
MATCH (f:File)<-[:CONTAINS]-(d:Directory)<-[:REPO_CONTAINS|CONTAINS*]-(r:Repository)
```

A comma-separated pattern (`MATCH a, b`) behaves like two clauses here and is
**not** a fix.

### Eshu implications

`buildLanguageCypherWithSemanticFilter`'s `Directory` branch
(`eshu-api` go/internal/query/language/cypher.go) emitted the broken shape, so
`entity_type: "directory"` on `POST /api/v0/code/language-query` answered an
empty `results` list on NornicDB for every caller, silently. **Fixed** in the
#5167 batch 2a change; #6541 then replaced that shape too, so the builder now
UNWINDs the grant and seeks `(d:Directory {repo_id: rid})`, binding no Repository.

Do not "fix" a future instance by dropping the computed projection: the
response contract carries `labels`, and a string literal that happens to work
today would hard-code a label the pattern is supposed to read.

### Validation

In `eshu-api`, TestLiveNornicDBLanguageQueryDirectoryTwoClauseShapeReturnsNothing
(go/internal/query/language_query_grant_nornicdb_live_backend_test.go, build
tag `live_nornicdb_language_imports_grant`) pins the shipped builder answering,
the per-directory counts that catch the wrong rewrite direction, and all nine
probes above. It fails the day either the backend or the builder changes. Run
it against the pinned digest before trusting any of these results.
