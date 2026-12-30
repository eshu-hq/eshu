# `go/internal/reducer/registry`

## Ownership

Owns `Registry`, `NewRegistry`, `DefaultDomainDefinitions`, `DefaultHandlers`,
`NewDefaultRegistry`, additive domain registration helpers, the semantic-entity
repair queue adapter, and `GraphServiceRuntimeInstanceLoader`.

See `doc.go` for the package contract.

## Dependencies

- Composes domain handlers from `cloud`, `code/dependency`, `workload`, `correlation`,
  and existing leaf reducer domain subpackages.
- Never imports `go/internal/reducer`.
- Runtime assembly (`NewDefaultRuntime`) stays in
  `go/internal/reducer/engine/runtime.go` to avoid an import cycle with `Runtime`.

## Telemetry & Operations

- Threads tracer, telemetry instruments, generation freshness checks, and
  readiness gates from `DefaultHandlers` into each registered domain handler.
