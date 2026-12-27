# NornicDB Behavior Pitfalls: `UNWIND` Writes and Projections

Part of [NornicDB Behavior and Pitfalls](pitfalls.md). Covers `UNWIND`-batched `SET`, bounded `ORDER BY ... LIMIT`, and historical trailing `OPTIONAL MATCH` projection corruption.

## Pitfall: `UNWIND`-Batched Bare-`MATCH` `SET` Silently Drops Its Write

### Observed shape

On `nornicdb-cpu-bge:v1.1.11` (the chart's pin when this was measured), an
`UNWIND`-batched statement whose anchor clause is a bare, property-keyed
`MATCH` — with no `MERGE` anywhere in the statement — silently drops its
`SET`:

```cypher
-- BROKEN: reports success, the property is never persisted.
UNWIND $rows AS row
MATCH (resource:CloudResource {uid: row.uid})
SET resource.some_property = row.value
```

The node matches (a separate read confirms it). The statement completes with
no error. Batched-write counters are not a reliable signal either way:
`PropertiesSet` and `ContainsUpdates` both report the "nothing happened"
shape (`0`/`false`) on this no-op, but they are equally unreliable in
general on this backend — do not trust them as proof of success OR failure.
The only reliable proof is a read-back of the property in a separate
transaction. The identical statement anchored with `MERGE` instead of `MATCH`
persists correctly:

```cypher
-- CORRECT: persists.
UNWIND $rows AS row
MERGE (resource:CloudResource {uid: row.uid})
SET resource.some_property = row.value
```

A single-property `UNIQUE` constraint on the anchored property does **not**
fix the no-op — this was tried and measured broken before the `MERGE` fix
was found.

### Eshu implications

`MATCH` is not a safe substitute for `MERGE` purely on correctness grounds
here, but `MERGE` is also not a safe *blind* substitute for a writer with a
never-create contract: `MERGE` unconditionally creates on a miss. Issue
#5652 found this broke all four AWS posture node writers
(`go/internal/storage/cypher/{ec2_internet_exposure,ec2_block_device_kms_posture,rds_posture,s3_internet_exposure}_node_writer.go`),
each of which must only update an already-materialized `CloudResource` node
and must never fabricate one for a uid that was never admitted.

The fix is a two-phase write: read which candidate identities already exist
via a separate query first (reads are not subject to this no-op), drop rows
whose identity is not confirmed, and only then run the `MERGE`-anchored
write against the confirmed subset — so `MERGE` always matches and never
creates. See `go/internal/storage/cypher/posture_node_existence.go`
(`PostureExistenceReader`, `filterRowsToExistingCloudResourceUIDs`) for the
shared implementation and
`go/internal/storage/cypher/unwind_bare_match_set_gate_test.go` for the
static class-gate that fails any future `UNWIND`-batched bare-`MATCH`-then-
`SET` statement with no `MERGE` safety net anywhere in it.

Two other `UNWIND` shapes in the canonical File/Directory writer were flagged
as suspect during the #5652 investigation but re-verified separately on a
fresh, uncontaminated container and found NOT to be production bugs (details in
(#5652)):

- A `WITH`-chained multi-clause File update (`UNWIND ... MATCH ... SET ... WITH
  ... MATCH ... MERGE`) appeared to drop its post-`WITH` edge MERGEs, but this
  did not reproduce in any production dispatch mode. **Root-caused in #5671: the
  variable is the transport, not the state of the stack.** Over the HTTP query
  endpoint `POST /db/<db>/tx/commit` the second post-`WITH` `MERGE` is dropped
  silently — `errors: []`, no edge — while the Bolt driver commits it, both
  measured on the same running v1.1.11 container. Splitting the same work into
  two single-`WITH` statements over that endpoint writes both edges, so the
  chained second `WITH` is the trigger.

  The earlier stack-contamination guess is **disproven**: the zero-edge result
  reproduces deterministically on a container started fresh with nothing else
  ever run on it. It was also a poor fit on symptoms — the constraint
  drop/recreate pitfall above fails **loudly** with a false `UNIQUE` violation,
  whereas this is a **silent** zero-row write.

  Practical rule: do not write a live graph probe against the HTTP query
  endpoint and read the result as production truth; it can manufacture a
  write-loss no production path exhibits. Use the Bolt driver, as the repo's
  live tests do. No fix ships and no rewrite is needed — production is Bolt.
  Evidence:
  (#5652).
- `UNWIND`-batched `MATCH ... DELETE` (the retract/refresh edge-cleanup
  statements) no-ops only under the atomic `ExecuteGroup` managed-transaction
  path. Production routes these with `OperationCanonicalRetract` through
  `PhaseGroupExecutor.executeSequentialRetractPhase`, which always uses
  sequential auto-commit `Execute`, never `ExecuteGroup` — so the shape is
  production-unreachable there. If you ever route a retract through
  `ExecuteGroup`, rewrite the batch shape from `UNWIND` to `WHERE ... IN`
  (`MATCH (f:File) WHERE f.path IN $file_paths MATCH (f)-[r:IMPORTS]->(:Module)
  DELETE r`), which was proven to delete correctly. The underlying backend
  shapes are tracked upstream as #4902 and #5323. One retract does route
  through `ExecuteGroup`: the semantic entity retract, since #6176 removed the
  sequential split it carried while v1.1.11 was supported. That is safe for two
  independent reasons — its Cypher is already the `WHERE ... IN` shape rather
  than the `UNWIND`-batched one, and the grouped `DETACH DELETE` under-apply it
  used to work around is a v1.1.11 defect that does not reproduce on 1.2.1 or
  1.2.2 (#6176).

### Validation

`go test ./internal/storage/cypher -run
'TestLivePostureNodeWritersPersistAndNeverCreate'
-count=1` (env-gated on `ESHU_CYPHER_BOLT_DSN`) drives all four posture node
writers' real production Cypher against a live NornicDB and proves, by
read-back in a separate transaction, that the write persists for a
confirmed-existing uid and that a never-confirmed uid creates no phantom
node. `go test ./internal/storage/cypher -run
'TestNoUnwindBareMatchThenSetCyphersInPackage' -count=1` is the static
class-gate.

## Not A Pitfall: Bounded `ORDER BY ... LIMIT` Selects A Deterministic Top-N

Eshu's bounded reads pair a total-order `ORDER BY` with a sentinel `LIMIT`
(`ORDER BY <total-order-tuple> LIMIT $sentinel`) and then re-sort and truncate
the returned rows in Go. That in-memory truncation is only sound if the backend
`LIMIT` **selects** a deterministic candidate subset containing the true
lexicographic top-N. An `ORDER BY` that merely ordered *delivery* of an
arbitrary subset would let the survivor set vary between identical calls once
the distinct candidate count exceeded the sentinel — a silent accuracy bug that
in-memory tests cannot catch, because they shuffle a fixed, already-selected row
set.

### Validation

Verified on NornicDB v1.1.11 for both plan shapes Eshu relies on, each driven
through its real production function at its real sentinel:

- Plain `MATCH ... ORDER BY ... LIMIT`: 120 distinct rows against a 51-row
  sentinel, 25 repeated calls.
- Aggregating `WITH ... collect() ... ORDER BY ... LIMIT`: 2,550 distinct rows
  against a 2,501-row sentinel, 5 repeated calls.

Rows are inserted in **reverse** lexicographic order, so a backend returning
scan order would produce a demonstrably wrong survivor set rather than an
accidentally-passing one. Each run asserts the survivors are both stable across
calls and exactly equal to a lexicographic top-N computed independently from
every seeded row — not from the subset the backend returned.

```bash
ESHU_SERVICE_STORY_DETERMINISM_NORNICDB_LIVE=1 \
ESHU_NEO4J_URI=bolt://localhost:37687 \
go test ./internal/query -run TestServiceStoryTruncationSelectionIsDeterministicLiveNornicDB -count=1 -v
```

Keep the Go-level sort regardless: it is defense in depth against delivery-order
variance *within* the returned subset (the #5644 symptom), and it is what makes
the truncation independent of any future backend planner change. Re-run the
proof above when the pinned NornicDB version changes.

## Historical Pitfall: Trailing `OPTIONAL MATCH` Corrupted Function-Call Projections

### Observed shape

On both older NornicDB backends used for the recorded proof (v1.1.11 and the former
PR #261 Compose image), a read query whose primary `MATCH` binds a relationship
pattern, followed by one or more trailing `OPTIONAL MATCH` clauses with no
`WITH` in between, returns
every function-call expression in the `RETURN` as its **literal source text**
instead of the evaluated value. Reproduced identically via the HTTP
`/db/nornic/tx/commit` endpoint and the real Bolt driver
(`github.com/neo4j/neo4j-go-driver/v5`, the production driver):

```cypher
-- CORRECT (no OPTIONAL MATCH): type="INHERITS", source_id="cls:ServiceDog"
MATCH (e:Class {uid:$id})-[rel:INHERITS]->(target)
RETURN type(rel) AS type, coalesce(e.id, e.uid) AS source_id, target.name AS target_name

-- BROKEN (trailing OPTIONAL MATCH): type="type(rel)", source_id="coalesce(e.id, e.uid)"
MATCH (e:Class {uid:$id})-[rel:INHERITS]->(target)
OPTIONAL MATCH (e)<-[:CONTAINS]-(f:File)
RETURN type(rel) AS type, coalesce(e.id, e.uid) AS source_id, target.name AS target_name
```

Precise corruption boundary, measured on the affected older images:

- **Corrupt (returns the expression's literal text):** every function call —
  `type(rel)`, `coalesce(...)`, `head(labels(...))`, `labels(...)`, and
  aggregates like `count(...)`; the relationship variable itself (bare `rel`
  and `rel.prop` both return `"rel"` / `"rel.prop"`); and any property on a
  chained second-level `OPTIONAL MATCH` binding (`targetRepo.id` →
  `"targetRepo.id"`).
- **Survives (correct value):** plain properties on the primary `MATCH` node
  (`target.name`) and on a first-level `OPTIONAL MATCH` binding
  (`targetFile.relative_path`).

Chaining is not required — a single trailing `OPTIONAL MATCH` triggers it.
Putting a `WITH e, rel, target` between the `MATCH` and the `OPTIONAL MATCH`
does not rescue it; it swaps in a different silent corruption (the function
columns come back `nil` and rows duplicate). A node-only primary `MATCH` (no
relationship pattern) + `OPTIONAL MATCH` evaluates functions correctly, because
that shape routes to a different executor branch.

### Root cause

In the affected NornicDB source, a `MATCH ... OPTIONAL MATCH` with no leading
`WITH` routes to `executeCompoundMatchOptionalMatch`
(upstream NornicDB pkg/cypher/clauses.go). When the primary `MATCH` contains a relationship
pattern it takes the traversal branch, which resolves `RETURN` items with
`resolveReturnExprFromVarMap` — a resolver that understands only `var.prop` and
bare variables and falls back to returning the raw expression source text for
everything else — instead of the real evaluator `evaluateExpressionWithContext`
that the non-traversal branch (`buildJoinedResult`) uses. The same branch also
never binds the relationship variable, never routes aggregates to aggregation,
and only parses the first `OPTIONAL MATCH` clause. The `fail-loud` multi-clause
guard did not fire for this shape, so it corrupted silently.

### Fixed status

NornicDB PR #265 fixed the traversal/relationship-seeded function-projection
case and the relationship-seeded chained second-hop property case. The
implementation began at upstream commit
`883065cd744b835237f0a26bce0fd41883cd2b64` and was completed by
`e4b84afef25282ee8747c66c8fddb8fdff836d28`; both are ancestors of NornicDB
v1.2.3 commit `d9b76ae82334e6b23b847156eb81931781546b85`. Eshu's replay tier now pins
the published v1.3.3 multi-architecture image by digest and requires evaluated
`type(rel)`, `coalesce(...)`, and relationship-seeded chained second-hop
property results.

The node-only compound path is fixed in the v1.3.3 artifact: when a primary node `MATCH`
is followed by two chained `OPTIONAL MATCH` clauses, the second-hop property
now evaluates (`sourceRepo.id` → `"repo-1"` on the probe graph). The v1.3.2
artifact returned the literal expression; the replay tier now asserts the
evaluated value on v1.3.3. No production Eshu query uses that node-only probe.

### Eshu implications

On the affected older images, a handler that bound a relationship variable and
then added an `OPTIONAL MATCH` for enrichment silently lost `type(rel)` and
every `coalesce()`/`head()` identity column.
`nornicDBOneHopRelationshipsCypher`
(`eshu-api` go/internal/query/code_relationships_nornicdb.go, issue #5681) formerly
served exactly this shape for `POST /api/v0/code/relationships` name/entity
lookups (IMPORTS, INHERITS, OVERRIDES, and CALLS direct callers/callees). The
corrupt `type` column never equalled the requested relationship type, so
`filterRelationships` dropped every edge and the route returned empty
`outgoing`/`incoming` even when the graph held correct edges — a silent false
negative, the worst failure class for this repo.

Eshu keeps the established split-and-merge pattern: the relationship core read
carries **no** `OPTIONAL MATCH`, so `type(rel)`, `coalesce(...)`, and
`head(labels(...))` all evaluate; file/repository/language enrichment is fetched
by two separate, `OPTIONAL-MATCH`-free, index-anchored single-path reads
(`eshu-api` code_relationships_nornicdb_enrich.go) whose plain-property results are
joined to the core rows by endpoint uid in Go. Endpoints with no `File` simply
do not appear in the enrichment read (a left-join in Go), replacing the OPTIONAL
semantics without the OPTIONAL clause. The split also preserves bounded reads
and File metadata when a Repository edge is absent. Consolidating it is a
separate hot-query change that needs behavior and performance proof.

### Validation

`go test ./internal/query -run
'TestNornicDBIncomingOneHopCypherSeedsExactTarget|TestNornicDBOneHopRelationshipsCypherProjectsRelatedSymbolSourceMetadata'
-count=1` asserts the shipped core read contains no `OPTIONAL MATCH` and that the
enrichment reads carry the file/repo projection. `go test ./internal/query
-tags live_nornicdb_relationships_proof -run
'TestLiveNornicDBRelationshipsSurviveOptionalMatchProjection' -count=1` (against
the pinned image) is the backend-required live proof: it seeds a Class
inheritance graph and asserts the route returns three `INHERITS` edges with an
evaluated `type` and enriched file/repo metadata, where the pre-split shape
returned zero. See
(#5681)
for the historical before/after and the isolated executor characterization.

The former replay-tier tests
TestNornicDBFunctionProjectionEvaluatesAfterOptionalMatch and
TestNornicDBChainedOptionalMatchEvaluatesSecondHop (retired with NornicDB) exercised the
measured boundary directly against v1.3.3. They require evaluated values for
both the relationship-seeded shapes and the node-only compound path; the
literal-placeholder negative control now belongs to pre-v1.3.3 backends only.

### The boundary is wider than "function-call projection"

Measured against the former PR #261 build while proving issue #5694:

| Historical shape | Column read | Old result |
| --- | --- | --- |
| no `OPTIONAL MATCH` | `type(rel)`, `coalesce(...)` | correct |
| one `OPTIONAL MATCH`, read its own variable | `f.relative_path` | correct |
| two chained, read the FIRST one's variable | `f.relative_path` | correct |
| two chained, read the SECOND one's variable | `r.id` — a plain property read | **`"r.id"`** |
| two chained, no relationship bound anywhere | `r.id` | **`"r.id"`** |

The v1.3.3 replay closes that executor boundary: relationship-seeded traversal
evaluates both the function projections and the second chained property,
and the node-only compound path now evaluates the second chained property too.
The function-call symptom above was therefore the narrower historical case;
plain property reads remain affected only on the measured node-only path.

In `eshu-api`, go/internal/query/code_relationship_story_nornicdb.go still pairs every
second-hop column with its historical literal placeholder through
`nornicDBStoryProjection`. Its production relationship-seeded query sees
evaluated values on v1.3.3, so the guard is a no-op there; older or custom
backends still fail closed instead of serving expression text. Removing that
compatibility guard belongs with any measured query-shape consolidation, not
with the backend-proof update.

