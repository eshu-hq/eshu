# eshu-e2e

`eshu-e2e` is the self-contained Go end-to-end integration runner for Eshu.

## Ownership

- CLI flag parsing, signal-safe lifecycle coordination, and exit-code handling
  (`main.go`).
- Delegates corpus verification, backing-service lifecycle, pipeline execution,
  and snapshot evaluation to `go/tools/internal/e2e/{corpus,stack,pipeline,evaluate}`.

## Usage

Run the full isolated Docker stack from the repository root:

```bash
(cd go/tools && go run ./cmd/eshu-e2e)
```

Run against local sibling satellite checkouts (`../eshu-{api,mcp,cli,collector-git}`):

```bash
(cd go/tools && go run ./cmd/eshu-e2e -local-satellites)
```

Run against CI-managed disposable Postgres and Neo4j service containers
(`-no-docker` mutates Postgres schema and roles, including creating
`eshu_api_read` and revoking public `CREATE`, so `-allow-external-db-mutation`
is required and the target database must be disposable):

```bash
(cd go/tools && go run ./cmd/eshu-e2e \
  -no-docker \
  -allow-external-db-mutation \
  -postgres-dsn "$ESHU_POSTGRES_DSN" \
  -neo4j-uri "$NEO4J_URI" \
  -neo4j-user neo4j \
  -neo4j-password "$NEO4J_PASSWORD")
```

Regenerate `testdata/e2e/fixture-manifest.json` during controlled fixture maintenance:

```bash
(cd go/tools && go run ./cmd/eshu-e2e -update-manifest -verify-corpus-only)
```

## Operations and Failure Modes

- Fails closed before launching Docker if the fixture manifest digest mismatches
  or the expected snapshot file is missing or malformed.
- Dumps the tail of every service log (`bootstrap-index`, `projector`, `reducer`,
  `api`, `mcp`) on any failure before tearing down containers.
- Removes all managed Docker containers on normal exit, failure, or `SIGINT`/`SIGTERM`
  unless `-keep` is explicitly set.
