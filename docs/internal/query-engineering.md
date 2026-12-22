# Prove production query contracts (#7881)

The query engineering pilot extends `internal/queryplan`'s existing manifest
and production binding. Its guarantee is correctness on declared fixtures and
measured workload budgets. Static checks cannot certify arbitrary semantics or
global optimality.

## Design before coding

Record the result contract and design rationale in the executable registry
before changing a covered family. Name the selected pattern, expected work,
indexes, alternatives, and justified exceptions. Define:

- Authorization boundaries, current versus historical data, null handling,
  duplicates, ordering, pagination, and truthful partial responses.
- Input and output cardinalities, selectivity, skew, traversal depth, fanout,
  payload bytes, number of queries, and workload budgets.
- Execution owner, backend and version, emitted variants, parameter cases,
  schema, migrations, indexes, dataset, independent oracle, and proof runner.

An exception needs its affected family, reason, measured cost and proof. A
sequential scan can be appropriate on small tables or low-selectivity reads.
Do not require one exact plan when several satisfy the contract and budget.
The pilot's `max_result_payload_bytes` bounds canonical JSON for the full
database row array returned by one measured statement execution. It does not
include an HTTP or MCP response envelope. The validator checks every captured
normal sample against this ceiling; the independent oracle separately checks
result identity. Changing the fixture or page shape requires new measurement
and a contract update. `selectivity` describes the declared fixture's filters
and output, not a production-wide estimate. Index-cost notes distinguish
measured read work from unchanged-schema incremental write/storage cost; they
do not claim an unmeasured absolute write or storage benefit. Any accepted
planner exception names its exact emitted variant, cost and evidence artifact.

## Pilot boundary

| Family | Production execution | Required coverage |
|---|---|---|
| Cloud-resource pages | `PostgresCloudResourceListStore.ListCloudResourceIdentities` | 64 emitted SQL variants, 96 parameter cases, both access classes, all filter/cursor masks |
| Import dependencies | `codequery/imports` row readers and handler | 488 valid request shapes, 280 emitted Cypher variants, 282 statement cases, both access classes |

The manifest independently declares pilot membership. Removing a contract or
required case must fail coverage. The generated `$artifact_dir/coverage.json` reports legacy
and excluded families separately; pilot success is not universal query coverage.
The executable schemas are `go/internal/queryplan/pilot_contract.go` and
`pilot_evidence.go`; manifest entries link YAML contracts under the queryplan package’s testdata directory.

| Manifest family | Backend | Variants | Parameter cases |
|---|---|---:|---:|
| `QP-CLOUD-RESOURCE-IDENTITY-PAGE` | PostgreSQL | 64 | 96 |
| `QP-CODE-IMPORT-CROSS-MODULE-CALLS` | Neo4j | 124 | 124 |
| `QP-CODE-IMPORT-CYCLE-EDGES` | Neo4j | 4 | 4 |
| `QP-CODE-IMPORT-PACKAGES` | Neo4j | 60 | 60 |
| `QP-CODE-IMPORT-ROWS-REPOSITORY` | Neo4j | 28 | 30 |
| `QP-CODE-IMPORT-SOURCE-MODULE-FILES` | Neo4j | 16 | 16 |
| `QP-CODE-IMPORT-SOURCE-MODULE-ROWS` | Neo4j | 32 | 32 |
| `QP-CODE-IMPORT-TARGET-MODULE-FILES` | Neo4j | 16 | 16 |

The initial matrix also reports 19 legacy handler families and 109 excluded
PostgreSQL candidate files. One PostgreSQL file has pilot execution-site proof;
its registered adapter and two other reads have explicit exclusions. These
counts describe the pilot boundary, not validated repository-wide semantics.

## PostgreSQL patterns

Use PostgreSQL 18 semantics. The engine version and image identity in each
artifact identify the actual implementation used. Read
[EXPLAIN](https://www.postgresql.org/docs/18/sql-explain.html) and
[Using EXPLAIN](https://www.postgresql.org/docs/18/using-explain.html) when
interpreting execution plans.

| Pattern | Good | Bad |
|---|---|---|
| Selective access | Typed bound parameters; matching expression or partial index | Concatenate user values into statement text |
| Current truth | Join source facts to the active generation; reject tombstones | Treat every owner-ledger row as current |
| Authorization | Require the allowed scope/repository before the page limit | Limit candidates before applying grants |
| Join and batching | Bound a key batch; declare multiplicity and total query count | Fetch one row per key without a query-count budget |
| Stable page | Order by `(resource_type, uid)` and seek after both keys | Offset an unordered result or omit the unique tie-breaker |
| Aggregate | Filter before grouping; distinguish null and empty values | Count multiplied join rows as distinct entities |
| Index | Match equality, range and ordering; measure the real index | Accept hypothetical cost estimates as execution proof |

For example, `WHERE tenant_id = $1 ORDER BY name, id LIMIT $2` places the
grant before a stable page. `WHERE tenant_id = $1 OR public = true` needs an
explicit public-access contract; it cannot satisfy a private tenant contract.
A matching index speeds reads but consumes storage and adds write work. Record
its size and representative insert/update cost when evaluating an index.

## Cypher patterns

Use the supported deployment pin from the Neo4j compose file in the eshu-deploy
checkout (docker-compose.neo4j.yml there, moved out of this tree in #9461) for runtime
queries. Record the actual engine and Cypher version. The legacy PROFILE runner
uses the `neo4j-queryplan` ledger image; paired methodology uses
`neo4j-community`. Treat measurements from these profiles as separate evidence.
Keep paired base/candidate measurements on the same pinned image. Read the
[Cypher 25 execution plan reference](https://neo4j.com/docs/cypher-manual/25/planning-and-tuning/execution-plans/)
for plan semantics; verify version-specific features on the selected binary.

| Pattern | Good | Bad |
|---|---|---|
| Selective anchor | Label plus indexed identity and request bounds | Start with an unlabeled whole-graph match |
| Expansion | Directed, bounded traversal from a selective anchor | `[:CALLS*]` with no upper bound |
| Two-endpoint read | Apply the caller grant to both repository aliases | Authorize the source but leak the target repository |
| Stable page | Order by all keys before `SKIP`/`LIMIT` | Apply a limit before an authorization predicate |
| Projection | Return required scalar fields and declared nulls | Return full paths when the response needs only identities |
| Deduplication | Declare entity identity and multiplicity before `DISTINCT` | Hide an accidental Cartesian product with `DISTINCT` |

`MATCH (r:Repository {id: $repo_id}) ... WHERE r.id IN $allowed_repo_ids`
binds the request and caller. A grant mentioned in a comment, projection, or
permissive disjunction does not constrain the read. The parser must consume
the whole accepted pilot grammar and preserve nesting and boolean precedence.
Unsupported covered syntax fails explicitly. Engine parsing is an additional
check; fixture results remain the semantic proof.

## Reproducible evidence

Execute profiles only on disposable databases: `EXPLAIN ANALYZE` and `PROFILE`
execute the statement. Time normal production queries separately from profiles.
PostgreSQL profiling adds overhead and does not measure network transfer.

Each JSON artifact records emitted bytes, safe fixture parameters and hashes;
source, base, candidate and harness commits; engine/configuration;
schema/migration/index identities; dataset version, seed and distribution;
independent expected and actual results; plans, work and repeated timings.

Required parameter cases include nulls, duplicates, empty grants and results,
inaccessible selectors, current/history mixes, tombstones, skewed scopes,
high-degree graphs, large payloads, cursor boundaries and expensive misses.
Check response shaping through HTTP and actual MCP operations. A capped cycle
enumeration can finish with `truncated: true` and `has_more: false`; that is a
partial answer, even though no further page is available.

Capture PostgreSQL query counts, rows, loops, buffers and spills from
`EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)`. Capture Neo4j operators, database
hits, expansion cardinality and memory where exposed. Record unavailable
metrics with an executable alternate proof. Never turn an unavailable metric
into a fabricated zero.

Pair base and candidate on the same workload, configuration, seed and storage
preparation. Identify each side's schema independently; a deliberate index
change may differ. Alternate repeated samples and retain raw timings. Define
cold preparation explicitly. A first pass after warmups is not a cold-cache
sample. Report warm distributions and noise separately from workload budgets.
Do not require exact equality of nondeterministic work counters.

The initial pilot verifies that base and candidate production query/schema
sources are unchanged, then alternates those same emitted statements on one
disposable fixture. This proves unchanged-query behavior and overhead, with no
speedup claim. A query rewrite needs independently built base and candidate
executables before this runner can supply comparative evidence for that change.
Until that paired-executable support lands, a rewrite PR follows the
author-side recalibration procedure instead: it declares the pinned reader
files it intentionally changes in a backend-specific declaration (issue +
reason + exact paths), and the pin requires the base-vs-candidate diff to equal
the declared set exactly — an undeclared differing file, a declared-but-
identical file, and a declared path outside the pinned set all fail closed.
Graph reader rewrites use `methodologyCommittedRewriteDeclaration` in
`go/internal/query/methodology_identity_test.go`. PostgreSQL reader rewrites
use `methodologyCommittedPostgresReaderRewriteDeclaration` in
`go/internal/query/methodology_postgres_rewrite_declaration_test.go`; its
migration pin remains strict. The run logs the declared files with their
base/candidate blob SHAs, and the artifact records the differing
base/candidate commits, so the paired sides are never mistaken for a same-code
comparison. The uncalibrated proof (request shapes, fixture oracle, statement
registry, query-count budgets) still runs in full and still binds the rewrite.
A PR that changes existing graph schema files on purpose follows the same
procedure with `methodologyCommittedSchemaDeclaration`
(`go/internal/query/methodology_schema_declaration_test.go`, issue + reason +
exact `go/internal/graph/schema*.go` paths). Only the graph schema tree pin
applies it. The migrations tree keeps the strict pin. The declared files must
be pinned schema files present at both revisions, the diff must equal the
declared set exactly, and the working tree must match the committed candidate.
A committed new schema file needs no declaration, because the additive
admission already covers it. Deleting a pinned schema file is out of scope:
the tree inventory check fails first (`inventory differs: base=true
candidate=false`), even when the deleted file is declared, so a deletion needs
its own change to the pin. A run in which both the schema declaration and the
reader declaration are active fails closed: one PR may change pinned schema or
pinned readers, not both. After merge the declared files agree with base and
the declaration goes inert, like the reader declaration.
`TestMethodologySchemaDeclarationGate` holds the seeded RED/GREEN arms.
PostgreSQL cold preparation discards plans; it does not evict operating-system
or shared-buffer caches. Neo4j records first-pass and warm samples separately.
The graph runner records actual calls for each of the 488 request shapes and
fails when a request exceeds three graph reads, including repeated identical
statements. Each emitted-statement artifact separately records its one read.

## Enforcement stages

| Stage | Required proof | Activation rule |
|---|---|---|
| Before commit | Deterministic contracts, complete parser, source binding, required cases | Seeded semantic and coverage violations must fail |
| Before push | Targeted disposable PostgreSQL/Neo4j fixture and plan proof | Calibrate runtime and noise, then select on covered query/schema changes |
| Pull request CI | Same targeted proof and archived machine-readable artifacts | Missing, stale or unexercised required evidence fails |
| Merge group CI (dormant: `main` has no merge queue) | Proof on the combined checkout | Demonstrate query-only, schema-only and combined selection |
| Dedicated run | Scale, concurrent HTTP/MCP reads and resource observations | Declare load, topology, budgets and independent result checks |

Neo4j is the canonical graph backend and Neo4j proof is mandatory for supported
graph correctness and performance; NornicDB is not supported for deployment and
its CI legs remain disabled under #7331. Each stage needs observed RED/GREEN
and coverage before becoming blocking.

`bash scripts/verify-query-methodology.sh --static` is the pre-commit registry
gate. Its live mode is selected through `query-plan-regression`, which runs
in `make pre-pr` and in the `verify-contracts` PR and merge-group job. Both backend
artifacts must validate as a complete set. `scripts/test-verify-query-methodology.sh`
plants absent output and failed producers and exercises the real selector with
query-only, each backend's schema-only, and combined-tree paths.

The static gate checks that worktree bytes match the staged index, then runs
deterministic source, manifest and variant checks. Its `$artifact_dir/coverage.json` is an
inventory snapshot; it does not claim a committed paired comparison.

The live runner requires a clean committed checkout and resolves `$artifact_dir/identity.json`
before either backend producer. It freezes the executed checkout (`candidate`), the captured target
branch commit (`target`), and the comparison commit (`base`). A local feature
run compares against the unique merge base with its captured target; PR and
merge-group runs use the event's exact base with the combined checkout as the
candidate. Main-branch manual and scheduled runs use the candidate's first
parent. Every source check, backend artifact, and final validator consumes
these frozen IDs. Missing history, changed source bytes or inventory, and
artifact IDs that disagree with the sidecar fail the proof. The archived
sidecar identifies the exact comparison used by the run.

The live-test ledger classifies the ten methodology files as `dedicated_ci`
under the closed `query-methodology` runner. Seven are helper-only files that
compile with the graph root; the other three own the PostgreSQL, Neo4j graph,
and MCP roots. The blocking `verify-contracts` route runs them with disposable
PostgreSQL and Neo4j containers. Its static contract verifies actual file tags,
packages, root names, invocation arguments, gate selection, and workflow call.
Each root must emit a Go JSON run and PASS event; zero matches, skips, and
failures stop the proof even when `go test` exits successfully. PostgreSQL has
an explicit DSN binding and no graph-backend claim. Graph and MCP files are
Neo4j-only because their fixture and PROFILE proof use that backend.

The dedicated `methodology scale (neo4j)` manual job runs the existing latency
fixture at its default scale with four concurrent workers, twenty requests per
operation and three sequential samples. It archives latency, concurrency,
PostgreSQL work and host/container resource observations. It complements the
blocking Neo4j query-methodology proof in `verify-contracts` (NornicDB CI legs
remain disabled under #7331). Selected parameterized GETs, POSTs and MCP tool
calls validate independent fixture results, including warmups; every
concurrent request contributes its status and result outcome.

## Regression discipline

Every escaped regression adds a missing rule, contract case, fixture or budget.
The #7335 traversal regression escaped because a forbidden operator named
`UnboundedExpand` does not exist in Neo4j. The existing executable checks read
the real expansion details and reject unbounded ranges. This standard extends
that lesson to parsed emitted text and seeded graph evidence.

The #6794 status regression showed that latency alone can miss a large work
increase. Preserve the existing PostgreSQL buffer budgets and their seeded
RED/GREEN tests. New HTTP and MCP operations must reach their seeded query,
validate the response envelope and record per-operation coverage; HTTP 200
does not prove a successful MCP tool result.

Run and retain the planted removed-scope-filter, physically missing index and
unbounded-traversal failures, then their clean passes. Also demonstrate missing
artifact, stale source/query identity and omitted required-case failures.
