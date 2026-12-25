# Graph Read Port

## Purpose

Defines the read-only Cypher query port interfaces (`GraphQuery`,
`GraphConfiguredReader`), configuration predicate (`GraphConfigured`), and
row-value decoder (`StringVal`) shared by core reducer, retirement, and capture
packages.

## Ownership boundary

Owns the narrow read-only Cypher execution port and row decoding helpers needed
by core pipeline stages. Does not own Neo4j drivers, Cypher builders, or HTTP
query handlers.

## Exported surface

- `GraphQuery` — concurrent-safe read-only Cypher query execution interface (`Run`, `RunSingle`)
- `GraphConfiguredReader` — optional interface for readers that report whether a live driver is configured
- `GraphConfigured` — reports whether a `GraphQuery` reader is non-nil and configured
- `StringVal` — extracts a string value from a Cypher result row map

See `doc.go` for the full godoc contract.

## Dependencies

- Standard library only (`context`, `fmt`).

## Telemetry

None.

## Gotchas / invariants

- `GraphQuery` implementations must permit concurrent `Run` and `RunSingle` calls; callers must never share a session across goroutines.
- `GraphConfigured` treats a non-nil reader that does not implement `GraphConfiguredReader` as configured so test fakes work without boilerplate.

## Related docs

- `docs/public/reference/source-layout.md`
