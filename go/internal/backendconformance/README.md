# Backend Conformance

`backendconformance` owns the reusable graph-backend proof harness for matrix
validation, deterministic Neo4j read/write corpora, and statement coverage
analysis.

## Conformance flow

```mermaid
flowchart LR
    Matrix["specs/backend-conformance.v1.yaml"]
    Parser["ParseMatrix + Matrix.Validate"]
    DefaultTests["default Go tests"]
    Corpora["DefaultReadCorpus + DefaultWriteCorpus"]
    LiveScript["scripts/verify_backend_conformance_live.sh"]
    Bolt["Neo4j Bolt backend"]
    Report["case results"]

    Matrix --> Parser
    Parser --> DefaultTests
    Corpora --> DefaultTests
    DefaultTests --> Report
    Matrix --> LiveScript
    Corpora --> LiveScript
    LiveScript --> Bolt
    Bolt --> Report
```

The default test path validates contracts without a live database. The live
script opts into the same corpora against Neo4j. Read cases assert a minimum
row count or, with `WantRows`, the exact rows; the exact-row cases pin the
reducer's value-flow cloud sink statements (#6690), answer-truth aggregation
and optional-match shapes (#6689), and semantic `:Module` write outcomes
(#6965).

The package keeps two contracts together:

- the machine-readable backend matrix in `specs/backend-conformance.v1.yaml`
- the read and write corpora used to exercise `GraphQuery` and Cypher executor
  adapters, including atomic grouped writes and transaction-visibility cases
- statement recording (`DifferentialRecorder`, `WrapGraphQuery`, `WrapExecutor`)
  and coverage analysis (`ComputeStatementCoverage`) joined against the
  checked-in `statementmanifest` builder inventory for the Neo4j
  statement-coverage (#6783) and writer-coverage (#7212) gates

Default Go tests validate the matrix and harness without starting Neo4j.
`scripts/verify_backend_conformance_live.sh` turns on the opt-in live test and
runs the corpora against a real Neo4j Bolt endpoint.

The live write corpus includes the source-local shape that matters for canonical
projection parity: repository, directory, file, function, and
`File-[:CONTAINS]->Function`. The live test runs the write corpus twice before
readback to prove the relationship stays idempotent.

## Semantic Module write path (issue #6965, phase 4)

`WriteCorpusFor(BackendNeo4j)` appends the semantic `:Module` cases to
`DefaultWriteCorpus`. `corpus_semantic_module.go` builds them by running the
production `SemanticEntityWriter` wired for Neo4j through a recording executor,
so the live corpus runs the exact production statements. The reads in
`DefaultReadCorpus` pin the expected outcomes: a Module row whose File is
absent creates no Module; a present File yields one contained, uid-bearing
Module; and a later canonical import upsert
(`MERGE (m:Module {import_key})`, #8168) creates a uid-NULL node read back on
its `import_key`. `go/cmd/reducer` pins the mirrored writer choice to the
reducer's own wiring.
