# eshu-conformance

`eshu-conformance` is Eshu's Go-native conformance verification CLI covering
offline schema/replay checks, declarative correlation-pack/v1 admission,
multi-worker graph and dead-letter determinism, fault-recovery injection, and
scale-lab load contracts.

## Subcommands

### `replay`

Runs offline, Docker-free verification:
- Validates every registered fact kind's embedded JSON schema and valid/invalid
  example payloads dynamically from `fixturepack.Kinds()`.
- Runs typed `factschema` encode/decode round-trip checks on synthetic demo-org
  GCP envelopes and catalog scenarios.
- Runs the offline starter cassette conformance replay (`conformance.Run`).
- Runs the bundled Docker-free `correlation-dsl` six-cell suite.

```bash
cd go/tools && go run ./cmd/eshu-conformance replay
```

### `correlation-dsl`

Runs six Docker-free cells over the bundled fixture corpus, or over `-pack
<path>` plus companion fixtures: `schema-validation`, `positive-admission`,
`negative-suppression`, `ambiguous-abstention`, `determinism`, and
`retraction-lifecycle`. `-fixtures` requires `-pack`. `-pack` resolves the
pack and fixtures from the given paths and does not need a repository
checkout. Use `-list-cells`, `-json`, and `-shard k/n` the same way as
`fault-injection`.

```bash
cd go/tools && go run ./cmd/eshu-conformance correlation-dsl -list-cells
cd go/tools && go run ./cmd/eshu-conformance correlation-dsl -pack ./my-pack.yaml -fixtures ./my-pack.fixtures.yaml
```

### `determinism`

Runs the multi-worker (`-workers 1,2,4`) determinism matrix against freshly
provisioned isolated Postgres and Neo4j containers, asserting byte-identical
canonical Neo4j graph digests and identical durable dead-letter sets.
`-no-docker` is restricted to single-cell runs (`-workers N -dead-letters=false`)
because an externally managed database is not wiped between cells.

```bash
cd go/tools && go run ./cmd/eshu-conformance determinism -workers 1,2,4 -projects 4 -resources 16
```

### `fault-injection`

Runs eight fault-recovery verification cells (`baseline`,
`worker-kill-mid-claim`, `forced-lease-expiry`, `transient-graph-write-failure`,
`backend-restart-mid-drain`, `completed-unit-redelivery`, `delta-retraction`,
`permit-pool-saturation`) in full or partitioned with `-shard k/n`. Use
`-list-cells` to inspect the execution order hermetically without Docker.

```bash
cd go/tools && go run ./cmd/eshu-conformance fault-injection -list-cells
cd go/tools && go run ./cmd/eshu-conformance fault-injection -shard 1/4
```

### `load`

Verifies published performance-contract thresholds, `smoke` fact-kind schema
compilation, `small` committed work-count equality across `N=1` and `N=4`, and
permit-pool saturation bounds.

```bash
cd go/tools && go run ./cmd/eshu-conformance load -slots smoke,small
```

## Telemetry

This binary is a verification CLI; it emits human-readable or `-json` structured
conformance reports to stdout and progress diagnostics to stderr.

## Testing

```bash
cd go/tools && go test -race ./cmd/eshu-conformance/... -count=1
```
