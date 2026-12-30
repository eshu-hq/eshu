# Docs Truth Surface Contract

## Purpose

Defines the versioned `docs-truth-surface.v1` JSON contract exported by Eshu
core so downstream tools (such as `eshu-cli` documentation verification) can
check documentation claims against core CLI commands and HTTP endpoints without
importing core runtime or Postgres packages.

## Ownership boundary

Owns the `docs-truth-surface.v1` DTO types, Cobra command-tree extraction,
OpenAPI plus runtime HTTP endpoint extraction, deterministic JSON marshaling,
and strict schema parsing. Does not own claim extraction, markdown scanning, or
persistence; those live in `go/tools/internal/doctruth` and `eshu-cli`.

## Exported surface

- `SchemaVersion` — `"docs-truth-surface.v1"` contract identifier
- `Surface`, `CommandTruth`, `HTTPEndpointTruth` — versioned wire structs
- `CommandsFromCobra`, `HTTPEndpointsFromOpenAPI`, `Build` — surface builders
- `MarshalCanonical`, `Parse` — canonical JSON serialization and validation
- `ErrInvalidSchemaVersion`, `ErrEmptyCoreCommands`, `ErrEmptyHTTPEndpoints`, `ErrInvalidEntry` — validation sentinels

See `doc.go` for the full godoc contract.

## Dependencies

- `go/internal/runtime/apicontract/openapispec` — embedded read-only OpenAPI 3.0 snapshot
- `github.com/spf13/cobra` — command tree inspection
- Standard library only otherwise; zero Postgres or `go/tools/internal/doctruth` imports

## Telemetry

None.

## Gotchas / invariants

- `CommandsFromCobra` excludes hidden commands plus `help` and `completion` (and their subtrees) and sorts by joined command path.
- `HTTPEndpointsFromOpenAPI` merges the embedded OpenAPI routes with mounted non-OpenAPI runtime routes, deduplicates by `(method, path)`, and sorts by `(path, method)`.
- `specs/docs-truth-surface.v1.json` is kept in lockstep by `TestDocsTruthSurfaceMatchesCommittedSpec` in `go/cmd/eshu-admin/docs_truth_surface_test.go` and regenerated via `bash scripts/generate-docs-truth-surface.sh`.

## Related docs

- `go/internal/runtime/apicontract/openapispec/README.md`
- `go/cmd/eshu-admin/README.md`
