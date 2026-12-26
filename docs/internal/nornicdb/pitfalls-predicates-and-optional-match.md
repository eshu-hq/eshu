# NornicDB Behavior Pitfalls: Predicates and `OPTIONAL MATCH`

Part of [NornicDB Behavior and Pitfalls](pitfalls.md). Covers relationship-existence predicates, `OPTIONAL MATCH`, inline `MATCH` property patterns, and `EXISTS {}` subqueries.

## Pitfall: Every Relationship-Existence Predicate Is Mis-Evaluated

### Observed shape

On both NornicDB backends used for the recorded proof (v1.1.11 and the former
PR #261 Compose image), every Cypher shape that asks "does this node have any
relationship" without binding a concrete relationship variable is wrong:

- `NOT (n)--()` (intended: "n has no relationship") always evaluates false --
  it matches nothing, ever, even for a node with zero relationships.
- `(n)--()` (intended: "n has a relationship") always evaluates true -- it
  matches every node, even one with zero relationships.
- `COUNT { (n)--() } = 0` (intended: "n has no relationship") always
  evaluates true -- the subquery's count is always reported as 0, so the
  predicate matches every node regardless of actual relationship state.

Eshu's orphan sweep (`go/internal/storage/cypher/sweep/orphan/store.go`, #5147) was
built on the first shape and was a silent no-op: the mark and sweep writes
never matched a true orphan, and the `eshu_dp_graph_orphan_nodes` gauge
reported a constant 0 regardless of how many disconnected nodes existed. The
same class of bug affected the `ShellCommand` orphan cleanup in
`edge/writer/shell_exec.go` (#4367,
which originally and incorrectly claimed the `COUNT { (target)--() } = 0` form
"works" -- that claim proved only that the DELETE fired, never that it
preserved connected nodes and excluded true orphans; the same predicate class
now known to be a permanently-true tautology mis-classified it as a fix).

### Eshu implications

Do not write, review, or approve any Cypher shape in this repo that asks a
relationship-existence question without a concrete relationship variable. The
only proven-reliable primitive is a MATCH with a bound relationship variable
anchored on a specific node identity, for example:

```cypher
MATCH (n:Label {id: $id})-[r]-(m)
RETURN count(r) AS relationship_count
```

For a bounded batch of candidate nodes, anchor on their identity keys via
`UNWIND` rather than scanning the whole label:

```cypher
UNWIND $keys AS candidate_key
MATCH (n:Label {id: candidate_key})-[r]-(m)
RETURN DISTINCT n.id AS key
```

Then compute the anti-join (candidates minus connected) in application code,
not in Cypher. Eshu's orphan sweep now works this way; see
`go/internal/storage/cypher/README.md` ("OrphanSweepStore is the cleanup
seam...") and issue #5147 (orphan-sweep antijoin evidence) for the full design and
live proof.

### Pitfall within the pitfall: UNWIND variable shadowing the RETURN alias

While proving the anti-join replacement, reusing the `UNWIND` binding
variable's name as the `RETURN ... AS` alias silently broke the query on both
proof backends:

```cypher
-- BROKEN: returns zero rows on both proof backends, no error
UNWIND $keys AS key
MATCH (n:Label {id: key})-[r]-(m)
RETURN DISTINCT n.id AS key
```

```cypher
-- CORRECT: distinct variable name for the UNWIND binding
UNWIND $keys AS candidate_key
MATCH (n:Label {id: candidate_key})-[r]-(m)
RETURN DISTINCT n.id AS key
```

Real Neo4j Cypher generally rejects redeclaring a bound variable name with a
compile error; NornicDB instead silently returns an empty result set. Always
give the `UNWIND` binding variable and any `RETURN ... AS` alias distinct
names, and do not trust an empty result from a NornicDB query as proof of "no
matching rows" without checking for this shadowing shape first.

### Validation

`go test ./internal/storage/cypher -run
'TestBuildConnectedKeysQueryUsesConcreteRelationshipVariable|TestLiveOrphanAntiJoinReplacesBrokenNotDashDashPredicate'
-count=1` (the second env-gated on `ESHU_CYPHER_BOLT_DSN`) proves the
concrete-relationship-variable form and the UNWIND/alias distinction hold, and
that the anti-join correctly detects a true orphan that the old `NOT
(n)--()` predicate silently ignored, on the pinned v1.1.11 and former PR #261
Compose images used for that proof.

## Pitfall: `RETURN DISTINCT` After A Trailing `OPTIONAL MATCH` Is Not Parsed

### Observed shape

Measured on the then-pinned v1.2.3 replay image
(`timothyswt/nornicdb-cpu-bge@sha256:4dfa887d990bf0b536693830830e34351c036716b0fe6dc957e1a3680e9f3c74`,
self-reporting 1.2.2) through `neo4j-go-driver/v5`, while proving the #5167
dead-code incoming-edge probe.

When a primary `MATCH` binds a relationship pattern and a trailing
`OPTIONAL MATCH` follows it, `RETURN DISTINCT` is not recognised as a modifier.
The keyword is absorbed into the first projection's source text, and no
deduplication happens at all:

```cypher
-- BROKEN: incoming_entity_id comes back as "DISTINCT coalesce(e.uid, e.id)"
MATCH (e:Function {uid: $id})<-[rel:CALLS]-(source)
OPTIONAL MATCH (source)<-[:CONTAINS]-(:File)<-[:REPO_CONTAINS]-(source_repo:Repository)
RETURN DISTINCT coalesce(e.uid, e.id) AS incoming_entity_id,
       rel.resolution_method AS resolution_method,
       (source_repo IS NOT NULL AND source_repo.id IN $allowed) AS in_grant

-- CORRECT: same statement with count(*) supplying the grouping
MATCH (e:Function {uid: $id})<-[rel:CALLS]-(source)
OPTIONAL MATCH (source)<-[:CONTAINS]-(:File)<-[:REPO_CONTAINS]-(source_repo:Repository)
RETURN coalesce(e.uid, e.id) AS incoming_entity_id,
       rel.resolution_method AS resolution_method,
       (source_repo IS NOT NULL AND source_repo.id IN $allowed) AS in_grant,
       count(*) AS edge_count
```

It is `DISTINCT` alone, not the surrounding shape. On the same statement and the
same seeded graph:

| Variant | Result |
| --- | --- |
| `RETURN DISTINCT coalesce(e.uid, e.id) ...` | first column is the literal `"DISTINCT coalesce(e.uid, e.id)"`, rows not deduplicated |
| `RETURN DISTINCT e.uid ...` (a plain property) | first column is the literal `"DISTINCT e.uid"` |
| `RETURN coalesce(e.uid, e.id) ...` (no `DISTINCT`) | every column evaluated, including the boolean and the `OPTIONAL MATCH`'s own `source_repo.id` |
| `RETURN ..., count(*)` (no `DISTINCT`) | every column evaluated, rows grouped by the non-aggregated projections |
| `OPTIONAL MATCH ... WITH ... RETURN DISTINCT ...` | worse: first column is the literal, every other column `null` |

A pattern comprehension used to avoid the `OPTIONAL MATCH` entirely
(`size([(source)<-[:CONTAINS]-(:File)<-[:REPO_CONTAINS]-(r:Repository) WHERE ... | 1]) > 0`)
is also not evaluated per row: it returned `true` for every source, including
ones with no repository path at all.

### Eshu implications

`BuildDeadCodeScopedIncomingBatchProbeCypher`
(`eshu-api` go/internal/query/codequery/deadcode/entities.go) is exactly this shape:
it expands a dead-code candidate's incoming edges, optionally matches the source
repository, and projects the caller's grant per row. It groups with `count(*)`
rather than `RETURN DISTINCT` for this reason, and the `count(*)` column is
never read -- it is the grouping vehicle. Do not "simplify" it back to
`DISTINCT`, and do not put a `WITH` between the `OPTIONAL MATCH` and the
`RETURN`.

The unrestricted probe beside it, `buildDeadCodeIncomingBatchProbeCypher`, does
keep `RETURN DISTINCT`, and correctly: nothing follows its anchoring `MATCH`, so
it is not the affected shape.

### Validation

`go test ./internal/query -tags live_nornicdb_dead_code_incoming -run
TestLiveNornicDBDeadCodeIncoming -count=1` against the pinned image covers every
row of the table above, plus the shape the probe ships: correctly grouped rows
from the `count(*)` form, the collapse in the pair of statements it replaced,
both `DISTINCT` corruptions, the `WITH` variant's nulled columns, and the
pattern comprehension's wrong answer.

Run it by hand. No CI job builds that tag, so nothing tells you on its own when
this backend behaviour changes — run it against the pin before changing a query
of this shape, and again after moving the pin. If `eshu-api`'s
TestLiveNornicDBDeadCodeIncomingRejectsReturnDistinct fails, the executor
boundary has moved and the shapes above need re-measuring rather than a quick
edit. See (#5167) for the
before/after and the fan-in timing.

## Pitfall: `OPTIONAL MATCH` + Aggregate Collapses Every Zero-Match Group Into One Row

### Observed shape

Measured over `tx/commit` and `neo4j-go-driver/v5` on the `eshu-nornicdb-pr261`
pin and re-confirmed on the current compose pin for the direct `RETURN p.uid,
count(v)` form below; a `WITH p, count(v)` form does not collapse, see [#5167](aggregate-order-limit.md):

```cypher
CREATE (:Package {uid:"pkg:mini:1", ecosystem:"npm-mini", normalized_name:"a"});
CREATE (:Package {uid:"pkg:mini:2", ecosystem:"npm-mini", normalized_name:"b"});
MATCH (p:Package {ecosystem:"npm-mini"})
OPTIONAL MATCH (p)-[:HAS_VERSION]->(v:PackageVersion)
RETURN p.uid AS id, count(v) AS vc ORDER BY p.uid
-- expected 2 rows (both vc=0); ACTUAL 1 row
```

openCypher requires grouping by every non-aggregate `RETURN` key (here,
`p.uid`), so a correct implementation returns one row per matched `p`. On the
pinned NornicDB build the statement instead collapses to **at most one row
total** the instant any group's optional side is null — not just wrong counts,
a wrong row count. With mixed data (some packages with versions, some
without), only the row for the alphabetically-first `p.uid` survives, and it
can carry a count that belongs to a *different* package: seeding a third
package with 2 real `HAS_VERSION` edges produced a single output row
`{id: "no-versions-a", vc: 2}` — the id of the first zero-version package
paired with the version count that actually belongs to the third package.

### Eshu implications

Any handler composing `OPTIONAL MATCH` with an aggregate (`count()`, `sum()`,
`collect()`, etc.) over the anchor's non-aggregate columns silently drops
every zero-match row instead of returning it with a zero/empty aggregate.
`packageRegistryPackagesCypher` (`eshu-api` go/internal/query/package/registry/cypher.go,
issue #5167) served this exact shape for
`GET /api/v0/package-registry/packages`: a zero-version `Package` vanished
from every ecosystem-scoped list read, and an exact `package_id` lookup for a
zero-version package returned an empty page — indistinguishable from "package
does not exist."

The F-6/W5b tenant-scoped ecosystem-browse variant,
`packageRegistryPackagesScopedEcosystemCypher`, reused the identical
`OPTIONAL MATCH (p)-[:HAS_VERSION]->(v) ... count(v)` composition (with the
combined `WHERE p.ecosystem = $ecosystem AND p.visibility = 'public'`
predicate from the pitfall below) and was exposed to the same row-collapse:
a public, zero-version package would silently vanish from a scoped caller's
ecosystem browse. It was rewritten to the same anchor-only + `UNWIND`
version-count split before it shipped, confirmed live: the pre-fix scoped
shape collapsed a 2-public-package fixture (one zero-version, one
two-version) to a single row, with the two-version package's count leaking
onto the zero-version package's id — the same wrong-id/count pairing as the
unscoped shape's evidence above.

Two candidate single-statement replacements were tried and also rejected —
each looked correct in isolation but broke as soon as a non-zero-count row was
added to the fixture:

- `size([(p)-[:HAS_VERSION]->() | 1]) AS version_count` (pattern
  comprehension): correctly returned all packages with `vc=0` for the
  zero-version case, but always evaluates to `0` even for a package with real
  edges — a second, independent NornicDB defect (confirmed live: the
  comprehension undercounts even though a plain `MATCH` on the same node
  correctly returns both edges).
- `OPTIONAL MATCH (p)-[:HAS_VERSION]->(v) WITH p, collect(v) AS versions
  RETURN size(versions)`: the same "extra clause between the anchoring
  `MATCH`/`OPTIONAL MATCH` and the final `RETURN`" shape covered by the
  "Multi-Clause Read Queries Silently Corrupt The Projection" pitfall in
  [NornicDB Query-Shape Pitfalls](query-pitfalls.md); also always
  returns `0`.

The fix that measured correctly in every case (0-version, mixed 3-package,
and a 200-package/100-with-version corpus) is a separate single-clause `MATCH`
scoped to the resolved page and merged in Go with the anchor read (the "run as a
SEPARATE single-clause query merged in Go" pattern above). It counts
`PackageVersion` nodes through the `package_version_package_id` index. The
`UNWIND` + `HAS_VERSION` edge form first shipped was also correct but measured
about 260 ms at 51 ids and 1 s at 201 uncached (3,000 packages):

```cypher
MATCH (v:PackageVersion) WHERE v.package_id IN $package_ids
RETURN v.package_id AS package_id, count(v) AS version_count
```

Any package uid absent from this result has zero versions; the caller zero-fills
it (`registry.VersionCountsByPackageID`, `packageRegistryVersionCountsCypher`). On
NornicDB, filter the null group key after the aggregation; see [Empty-Group Phantom](empty-group-phantom.md).
Do not reintroduce `OPTIONAL MATCH` + aggregate over an anchor's own projected columns on this backend; do not "fix" it
with a pattern comprehension or a `WITH`+`collect` without proving it live first, both silently under-count in a
way that looks correct on a same-cardinality-only fixture.

### Validation

`go test ./internal/query -run
'TestLivePackageRegistry(ListPackagesReturnsZeroVersionPackages|ScopedEcosystemBrowseReturnsZeroVersionPackages)'
-count=1 -v` (env-gated on `ESHU_PKG_REGISTRY_PROVE_LIVE=1` and
`ESHU_NEO4J_URI`) is the backend-required live proof for both the unscoped
and scoped-ecosystem branches: each captures its OLD `OPTIONAL MATCH`+
`count(v)` shape's output for evidence, then asserts the shipped handler
returns every package (including zero-version ones with `version_count: 0`,
and, for the scoped variant, excluding the private package) and, for the
unscoped branch, resolves a zero-version package by exact `package_id`. See
(#5167) for
full before/after tables including the rejected candidates, the
200-package corpus timing, and the scoped-ecosystem before/after.

## Pitfall: Inline `MATCH` Property Pattern Silently Dropped By A Trailing `WHERE`

### Observed shape

On the former PR #261 Compose image, combining an inline
property pattern on a `MATCH` with a `WHERE` clause that filters a DIFFERENT
property silently drops the inline pattern's filter -- the query falls back to
an unfiltered label scan instead of erroring or returning an unfiltered-but-
still-labelled result:

```cypher
-- BROKEN: $ecosystem is silently ignored. Returns the SAME total for every
-- $ecosystem value (verified: a 120k-node "npm-shimb" partition and a
-- disjoint "npm-shima" partition both returned the count of ALL
-- visibility='public' Package nodes across BOTH partitions, not just the
-- $ecosystem-matching partition).
MATCH (p:Package {ecosystem: $ecosystem})
WHERE p.visibility = 'public'
RETURN count(p) AS c
```

```cypher
-- CORRECT: combine both predicates in one WHERE clause; do not mix an inline
-- MATCH property with a trailing WHERE on an unrelated property.
MATCH (p:Package)
WHERE p.ecosystem = $ecosystem AND p.visibility = 'public'
RETURN count(p) AS c
```

Reproduced identically via the HTTP tx/commit endpoint (`/db/nornic/tx/commit`)
AND the real Bolt protocol via `github.com/neo4j/neo4j-go-driver/v5` (the same
driver `eshu-api` go/internal/query/neo4j.go's `Neo4jReader.Run` uses in production) --
this is not an HTTP-transport artifact.

### Eshu implications

This is both a correctness bug (a cross-partition/cross-tenant leak: a query
meant to be anchored on one label-property value instead scans and returns
matches from every value of that property) and a latent performance
regression (the intended selective anchor is defeated, forcing a full label
scan). Found while proving the F-6/W5b (#5167) tenant-scoping theory for
`packageRegistryPackagesCypher`'s ecosystem-browse branch
(`eshu-api` go/internal/query/package/registry/cypher.go,
`packageRegistryPackagesScopedEcosystemCypher`), which was designed against
this exact composition and had to be rewritten to the WHERE-only combined form
before it could ship. Never append a `WHERE` clause referencing a different
property onto a `MATCH` that carries an inline pattern property; move ALL
selectivity predicates into one `WHERE` clause instead.

### Validation

`go test ./internal/query -run
'TestPackageRegistryPackagesScopedEcosystemBrowseUsesVisibilityFilteredCypher'
-count=1` asserts the shipped scoped-ecosystem-browse Cypher text uses the
combined-`WHERE` form and explicitly rejects the inline-pattern-plus-trailing-
`WHERE` shape.

## Pitfall: `EXISTS {}` Subquery Correctness Depends On Anchor Direction And Hop Count

### Observed shape

On the former PR #261 Compose image, `EXISTS { MATCH (pattern)
WHERE (filter on the far variable) }` evaluates correctly only for one specific
shape. Measured against representative and worst-case fixture data (500-1000
row fan-out) while redesigning the infra scoped-token authorization predicate
(#5384):

- **Correct:** a forward, single-hop `EXISTS` anchored on the bound node `n`,
  filtering the far variable with an `IN $array` comparison:
  `EXISTS { MATCH (n)-[:DEPLOYMENT_SOURCE]->(r:Repository) WHERE r.id IN $g }`.
  TRUE case matches, FALSE case does not -- this is the only `EXISTS` shape
  proven reliable on this backend.
- **Broken -- always TRUE (whole-graph leak):** an `n`-first `EXISTS` with the
  arrow pointing backward into `n`, filtering the far variable:
  `EXISTS { MATCH (n)<-[:USES]-(i:WorkloadInstance) WHERE i.repo_id IN $g }`.
  This matches every node regardless of whether the filter is satisfied,
  silently authorizing every row it is meant to gate.
- **Broken -- always FALSE (dead code / under-authorization):** an `n`-last
  multi-hop `EXISTS` bridge, filtering the near variable instead of `n`:
  `EXISTS { MATCH (r:Repository)-[:DEFINES]->(:Workload)<-[:INSTANCE_OF]-(:WorkloadInstance)-[:USES]->(n) WHERE r.id IN $g }`.
  This matches nothing, ever, even for genuinely in-grant nodes -- the
  predicate silently drops every row it should admit.

Both broken shapes were reproduced identically via the HTTP `tx/commit`
endpoint and the real Bolt protocol via `github.com/neo4j/neo4j-go-driver/v5`
(the production driver), so this is not an HTTP-transport artifact.

### Eshu implications

Do not use an `EXISTS {}` subquery to express "is `n` reachable from a granted
node" unless the shape is forward-anchored, single-hop, with the `IN $array`
filter on the far variable (the one correct shape above). For every other
reachability direction or hop count, use a pattern-predicate evaluated
directly as a boolean -- not wrapped in `EXISTS {}` -- with an inline-map
property term per candidate value, for example
`(n)<-[:USES]-(:WorkloadInstance {repo_id:$g})`. This form is correct on both
NornicDB and Neo4j and trades reliability for O(grant) fan-out (one term per
candidate value) instead of O(1).

The infra scoped-token authorization predicate
(`eshu-api` go/internal/query/infra_scope_grant.go, `infraResourceScopePredicate`) is
built this way: `scopeGrantInlineMapDisjunction` renders the inline-map
OR-chain for the CloudResource-via-USES and Workload-via-DEFINES admission
paths (both previously shipped as the always-FALSE `n`-last bridge shape
above, which silently under-authorized every scoped CloudResource and
name-collision Workload), while the WorkloadInstance-via-DEPLOYMENT_SOURCE
admission path keeps the one correct forward-anchored `EXISTS` shape.
`maxScopeGrantInlineTerms` caps the fan-out fail-closed: past the cap a token
still sees every resource it directly owns (flat `repo_id` / `id` disjuncts) and
loses only collision/bridge admission for the overflow, never a leak. Neo4j
plans this O(grant) form badly, so the infra search and relationships reads use
a list-EXISTS dialect on Neo4j only ([Scoped Grant Predicates](../gates/cypher-scoped-grant-predicates.md)).

### Validation

`go test ./internal/query -run
'TestInfraResourceScopePredicateRendersOnlyWhenScoped' -count=1` asserts the
shipped predicate text contains the inline-map disjuncts and the one correct
forward `EXISTS` disjunct, and explicitly rejects both broken `EXISTS` shapes
(the `n`-last `DEFINES`/`INSTANCE_OF` bridge and the `n`-first backward `USES`
form) from ever reappearing in the rendered Cypher.

