# NornicDB Behavior and Pitfalls Reference

This page is the operational companion to
[NornicDB Tuning](nornicdb-tuning.md). It records NornicDB storage, schema,
constraint, and transaction behaviors that have affected Eshu integration and
proof work.

Cypher **query-shape** pitfalls — label disjunctions, bare top-level unions
that drop their second branch, label predicates whose clause position decides
if they run, outer aggregation over `CALL {}`, and multi-clause reads — live in
the companion [NornicDB Query-Shape Pitfalls](nornicdb-query-pitfalls.md). The
ten confirmed upstream defects `#400`–`#409` are indexed with safe shapes in
[NornicDB Upstream Defects](nornicdb-upstream-defects.md). Use these pages to avoid rediscovering
the same failure shape; still check the current NornicDB source before patching.

## Which Build "The Pinned Build" Means Here

The same scoping note applies: Neo4j is Eshu's supported canonical deployment
backend, and NornicDB is secondary (local embedded development only). Entries
below name `nornicdb-cpu-bge:v1.1.11` (`sha256:51b6174a…`) or a `NornicDB-New`
fork checkout. The secondary NornicDB image later moved to
`v1.3.3@sha256:81cedbf4…`; most historical behaviors below have not been
re-measured on it (v1.3.2 reported `NornicDB v1.3.1`; v1.3.3 reports `v1.3.3`).
Identify the build by digest and check what you run.

## How To Use This Page

1. Read the matching section before patching NornicDB or routing around a
   suspected NornicDB bug.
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
| This page | Constraints, concurrent `MERGE`, index backfills, store recovery |
| [Predicates and `OPTIONAL MATCH`](nornicdb-pitfalls-predicates-and-optional-match.md) | Relationship-existence predicates, `RETURN DISTINCT` after `OPTIONAL MATCH`, zero-match aggregate collapse, inline `MATCH` property drop, `EXISTS {}` subqueries |
| [`UNWIND` Writes and Projections](nornicdb-pitfalls-unwind-and-projection.md) | `UNWIND`-batched `SET` drop, bounded `ORDER BY ... LIMIT`, historical trailing `OPTIONAL MATCH` projection corruption |
| [Patching Policy and `DELETE` Cost](nornicdb-pitfalls-patching-and-deletes.md) | When to patch NornicDB, relationship properties in `MERGE` identity, zero-row relationship `DELETE` cost |

## Pitfall: Recreating Single-Property `UNIQUE` Constraints On A Live Store

### Observed shape

On a running NornicDB instance with existing nodes:

1. `DROP CONSTRAINT <name>` succeeds.
2. `CREATE CONSTRAINT <name> FOR (n:Label) REQUIRE n.prop IS UNIQUE` succeeds.
3. A later write that matches an existing node can fail commit with a uniqueness
   violation against the matched node itself.

The row remains readable. `MATCH (n {prop: value}) RETURN id(n)` still finds it.

### Hypothesis

The value-cache rebuild can register existing values with one node ID shape
while transactional validation compares another. The commit path then treats the
matched node as another node with the same unique value.

Verify this against the current `NornicDB-New` source before relying on the
hypothesis.

### Eshu implications

- Do not use drop/create constraint cycles as a live-stack debug experiment.
  Tear down the dedicated graph volume and start fresh.
- Do not change Eshu schema bootstrap to rerun `CREATE CONSTRAINT` after graph
  writes. Schema DDL belongs before writes.
- If a read/update of an existing node fails with a false `UNIQUE` violation,
  check this pitfall before changing writer logic.

### Validation

Use an isolated Compose project: run data-plane schema bootstrap, write one
node for a label with a uid-style unique constraint, drop and recreate that
constraint through the Bolt HTTP endpoint, then reissue a `MATCH ... SET`
against the same node. Tear the stack down after the experiment.

## Pitfall: Concurrent `MERGE` Can Lose At Commit-Time `UNIQUE`

### Observed shape

Two concurrent writers can run the same canonical `MERGE` for a uid. Both may
plan a create, one commits, and the other loses at commit with a uniqueness
violation such as:

```text
Neo4jError: Neo.ClientError.Transaction.TransactionCommitFailed
(commit failed: constraint violation:
 Constraint violation (UNIQUE on TerraformResource.[uid]):
 Node with uid=<X> already exists (nodeID: <Y>))
```

On the pinned backend, a retry-safe `MERGE` containing `ON CREATE SET` can
instead surface the same commit failure under
`Neo.ClientError.Statement.SyntaxError`. NornicDB's retry-safety analyzer
currently counts `CREATE` inside that modifier as an independent `CREATE`
clause, so the server does not promote the error to its transaction code even
though the statement itself remains an idempotent `MERGE`.

That is normal concurrent `MERGE` behavior. Re-executing the same MERGE after
the winning commit should match the existing node.

### Eshu status

Eshu handles this in `go/internal/storage/cypher/retrying_executor.go`, with
the group replay-safety predicates in `writer.go` beside the `Statement` type
they reason about.
`RetryingExecutor.Execute` retries commit-time unique conflicts for a
MERGE-shaped statement, and `ExecuteGroup` does the same only when every
statement in the group converges on re-execution (`allStatementsAreReplaySafe`).
It also retries NornicDB's
`UNWIND MERGE chain relationship update failed: not found` snapshot conflict
when the typed error code is `Neo.ClientError.Statement.SyntaxError`.

Two statement shapes converge. A MERGE-shaped statement does by definition. So
does a predicate-scoped retract — `OperationCanonicalRetract` on Cypher that
opens with `MATCH`, whose only write clauses are `DELETE` or `REMOVE`, and
whose predicates are bounded by the bound parameters rather than by their
complement — because deleting whatever currently matches a key space the
parameters enumerate removes the same set on a second run. Anything else keeps
the group terminal: re-executing a `CREATE` duplicates, an accumulating `SET`
double-applies, and a row-driven `UNWIND ... MATCH ... DELETE` is the shape
that can no-op inside a managed transaction. The #6634 RUNS_ON exception admits
only the exact atomic groups in #6634.

An open-ended predicate keeps the group terminal for a different reason. A
retract selecting the complement of a parameter — `n.generation_id <>
$generation_id`, `NOT (n.path IN $paths)` — or naming no parameter at all has
no fixed key space: rows a concurrent writer commits outside the parameter
values fall INTO range. Its match set therefore grows between a failed attempt
and its replay, and the replayed `DELETE` can remove rows the first attempt
never saw, which is exactly the "removes the same set" premise the retract
shape rests on. Those groups take dead-letter redrive instead. The check is
syntactic and fail-closed: it proves a predicate is bounded, it does not prove
an unbounded one is unsafe in a given deployment. A refused group loses a retry
it might not have needed and costs time; accepting a predicate whose match set
grows under concurrency costs graph truth.

This gate is repo-wide. `allStatementsAreReplaySafe` sits on the shared
`RetryingExecutor.ExecuteGroup` path, so it classifies every
`OperationCanonicalRetract` emitter, not only the semantic writer whose #6176
regrouping motivated it.

That retract shape was added for #6176. The semantic writer used to dispatch
its retract outside the group, so what reached the classifier was all-MERGE;
folding retract and upsert into one atomic transaction made the group mixed,
and a MERGE-only gate would have turned this very race into a dead-lettered
work item instead of a retried, converging write.

The retry classifier normally uses the typed Neo4j error code
`Neo.ClientError.Transaction.TransactionCommitFailed` or
`Neo.TransientError.Transaction.Outdated`, then validates the unique-conflict
body. For the pinned backend's compatibility shape, it accepts
`Neo.ClientError.Statement.SyntaxError` only when the message also contains
the observed `commit failed: constraint violation` prefix and the complete
UNIQUE-conflict body (`constraint violation`, `UNIQUE on`, and
`already exists`). The caller must prove a MERGE-shaped statement or the
exact RUNS_ON group above; syntax errors and divergent writes stay terminal.
Untyped or wrapped errors keep the historical fallback for
`failed to commit implicit transaction` and
`commit failed: constraint violation` shapes.

### Eshu implications

Do not serialize workers to hide this race, and do not add preflight `MATCH`
checks as the fix for canonical MERGE re-projection. Route canonical projection
through the retrying executor. If the error reappears, verify
`retryable_error_test.go` and `retrying_executor_test.go` before changing queue
or worker knobs.

For package-registry identity specifically, Eshu also coordinates package UID
writes with Postgres transaction-scoped advisory locks in the projector runtime.
That lock narrows cross-process overlap for `Package.uid` without reducing
global worker counts; the retrying executor still remains the backend safety
net for other MERGE-shaped races and changed NornicDB error wrapping.

When the in-loop retry budget is exhausted, or a transient
`*TransactionExecutionLimit`/`*ConnectivityError` escapes a canonical write,
`CanonicalNodeWriter.Write` wraps the error with `WrapRetryableNeo4jError` so the
projector queue classifies it `projection_retryable` and requeues it with
backpressure (`retryDelay`, then bounded by `maxAttempts`) instead of recording a
terminal `projection_failed` dead letter. A genuinely terminal error such as a
schema constraint violation is not wrapped and stays terminal. If canonical
projection still dead-letters on a transient NornicDB write conflict, verify that
the escaping error implements `Retryable()` before lowering worker or batch
knobs; serializing writers is not the fix.

## Pitfall: Composite `IS UNIQUE` Constraints Are Not The NornicDB Contract

### Observed shape

NornicDB rejects Neo4j's composite uniqueness syntax such as:

```cypher
CREATE CONSTRAINT function_unique IF NOT EXISTS
FOR (f:Function) REQUIRE (f.name, f.path, f.line_number) IS UNIQUE
```

Eshu's NornicDB schema dialect deliberately omits those statements and creates
`uid` uniqueness constraints plus lookup indexes for the same labels.

### Eshu implications

Do not assume NornicDB will reject duplicate `(name, path, line_number)` tuples
directly. The parity contract is app-layer identity derivation before graph
write: canonical source-local projection derives `uid` from repo, relative
path, entity type, entity name, and start line for labels such as `Function`
and `Class`, then the NornicDB `uid` constraint makes duplicates impossible.

Do not fix duplicate code identities with worker serialization or preflight
graph reads. If duplicates appear, first verify projector canonical UID
derivation and schema bootstrap `uid` constraints/indexes.

### Validation

Run the projector identity regression and graph schema dialect tests:

```bash
cd go
go test ./internal/projector -run TestBuildCanonicalMaterializationCanonicalizesDuplicateCodeEntityIdentity -count=1
go test ./internal/graph -run 'TestSchemaStatementsForBackend(CoversNornicDBCompositeIdentityWithUID|PreservesNeo4jCompositeUniqueness)' -count=1
```

## Pitfall: `CREATE INDEX IF NOT EXISTS` Rebackfills Existing Property Indexes

### Observed shape

In pinned NornicDB v1.1.11, `IF NOT EXISTS` is accepted syntax but is not proof
that reapplying property-index DDL is a no-op. The
[`executeCreateIndex`](https://github.com/orneryd/NornicDB/blob/v1.1.11/pkg/cypher/schema.go#L597-L646)
path calls the index backfill after `AddPropertyIndex` returns, including when
the property index already exists. The
[`PropertyIndexInsert`](https://github.com/orneryd/NornicDB/blob/v1.1.11/pkg/storage/schema.go#L1874-L1898)
path appends node IDs without an observable duplicate guard.

### Eshu implications

Do not repeat experimental index DDL against a retained evidence stack. Prove
the candidate on an isolated populated store first:

1. Measure the first create and record the index-backed result set.
2. Reissue the identical statement and compare duration plus index-backed
   result and index-entry cardinality where the backend exposes it.
3. Prove ordered query exactness and bidirectional result diff `0/0`.
4. Restart, rerun Eshu schema bootstrap, and verify the same query readback.
5. Prove rollback or cleanup, then destroy the isolated volume.

Eshu's Postgres graph-schema fingerprint normally skips an already-applied
schema application. That is defense in depth for the normal bootstrap path; it
does not prove the backend DDL itself is idempotent.

## Pitfall: Persisted Graph Store Fails To Reopen After Dictionary Corruption

### Observed shape

A NornicDB-backed Eshu graph store can fail before Bolt or HTTP readiness with:

```text
failed to load persisted schema: schema: rebuild unique values:
decode node: property key id <id> not in dictionary for namespace "nornic"
```

When this happens, API and MCP graph-backed reads cannot recover until the graph
backend opens or the graph volume is rebuilt.

### Eshu recovery contract

For Eshu, NornicDB graph data is rebuildable projection state. Source systems,
repository snapshots, collector facts, workflow state, content, and Postgres
queues are the durable inputs.

Supported response:

1. Preserve the broken graph volume or logs when forensic evidence matters.
2. Recreate only the NornicDB data directory or PVC.
3. Run data-plane schema bootstrap before graph writes resume.
4. Replay projection work from stored facts or recollect from source systems.
5. Verify API/MCP health and queue-zero with `GET /api/v0/index-status`.

Do not delete Postgres unless the accepted recovery plan is full source
recollection. Do not make Eshu silently delete graph data at startup.
