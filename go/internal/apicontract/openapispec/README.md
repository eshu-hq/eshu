# OpenAPI Snapshot

## Purpose

Provides an embedded read-only snapshot of the Eshu API OpenAPI document for
offline `eshu docs verify` HTTP route truth checks and offline
`capability-inventory` stub-satellite runs.

## Ownership boundary

Owns the embedded gzip-compressed OpenAPI JSON snapshot and `Spec()` accessor.
Canonical OpenAPI generation and route assembly live in `eshu-api`.

## Exported surface

- `Spec() string` — returns the decompressed OpenAPI 3.0 JSON document

See `doc.go` for the full godoc contract.

## Dependencies

- Standard library only (`bytes`, `compress/gzip`, `embed`, `io`, `sync`).

## Telemetry

None.

## Gotchas / invariants

- `openapi.generated.json.gz` is compressed with `gzip -9 -n` (no embedded mtime) for byte determinism.

## Related docs

- `docs/public/reference/source-layout.md`
