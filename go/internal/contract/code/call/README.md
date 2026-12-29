# go/internal/contract/code/call

Dependency-neutral code-call partition key contract shared between
`go/internal/storage/postgres` and `go/internal/reducer/code/call`.

## Exports

- `PartitionKeyVersion` — version prefix for code-call refresh partition keys.
- `FilePartitionKeyPrefix()` — durable prefix for file-scoped code-call
  projection partition keys.
