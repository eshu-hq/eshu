# E2E Assertion Evaluator

`go/tools/internal/e2e/evaluate` evaluates live end-to-end pipeline outputs
against `testdata/e2e/expected-snapshot.json` by reusing
`go/tools/internal/goldengate`.

## Ownership

- Postgres queue drain polling and populated-then-drained verification (`drains.go`).
- Live Neo4j Bolt node, edge, correlation, property, and self-loop queries (`graph.go`).
- Authenticated HTTP API query-shape verification (`http.go`).
- Live MCP JSON-RPC `tools/list` and `tools/call` verification (`mcp.go`).
- Live `eshu-cli` execution, JSON shape verification, and HTTP/CLI read parity (`cli.go`).
- Structured JSON and human-readable report rendering (`report.go`).

## Dependencies

- `github.com/eshu-hq/eshu/go/tools/internal/goldengate` for snapshot loading
  and pure assertion evaluation.
- `github.com/jackc/pgx/v5/stdlib` for atomic Postgres drain reads.
- `github.com/neo4j/neo4j-go-driver/v5/neo4j` for live Bolt graph reads.
- `github.com/eshu-hq/eshu-sdk/wirecontract/httpwire` for envelope media types.

## Operations and Failure Modes

- Drain polling enforces a populated-then-drained guard so an unreduced
  database cannot pass vacuously at 0/0.
- Graph queries validate every label, relationship, and property name against
  an identifier allowlist before interpolating into Cypher.
- MCP verification requires both a non-empty `tools/list` response and valid
  `tools/call` payloads for every configured shape.
- CLI verification runs each command against the live API, checks JSON shape
  requirements, validates parity metadata, and verifies live count parity with
  HTTP peer shapes.
