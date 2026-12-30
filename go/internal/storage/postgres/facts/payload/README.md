# Postgres fact payload JSON codec

## Purpose

This package owns the JSONB encode/decode for the fact payload column and
the small empty-string SQL-binding helpers that most `storage/postgres`
writers and readers share. It exists as its own leaf package so that
`facts/`, both queue families, `relationship/`, and the collector can all
call it without importing each other or the parent `postgres` package.

## Ownership boundary

This package owns payload JSON encoding/decoding and the empty-to-nil and
empty-to-default string helpers. It does not own any table, DDL, or SQL
statement text — those stay with the family that issues the query (facts,
queues, relationships, collector). It never imports the parent `postgres`
package or any other `storage/postgres` family package.

## Exported surface

- `MarshalPayload(payload map[string]any) ([]byte, error)` encodes a fact
  payload as Postgres-JSONB-safe JSON; an empty or nil payload marshals to
  `"{}"`.
- `UnmarshalPayload(raw []byte) (map[string]any, error)` decodes a JSONB
  column back into a payload map using standard `encoding/json` number
  semantics (`float64`) for queue intent and scope metadata contracts; empty
  input or an empty decoded object returns a nil map with no error.
- `UnmarshalFactPayload(raw []byte) (map[string]any, error)` decodes a fact
  JSONB payload column with `json.Decoder.UseNumber()` and recursively
  normalizes numbers across maps and slices:
  - Integral JSON numbers without `.` that fit in signed `int64` (including
    values above `2^53`, `math.MaxInt64`, `math.MinInt64`, `-0`, and
    exponent-integral forms like `7e0`, `1e18`, `1000e-3`) normalize to
    `int64`.
  - Any literal containing `.` (such as `1.0`, `0.85`, `1.5e2`), any
    fractional value (such as `1e-2`), and any integral value outside signed
    `int64` range (such as `9223372036854775808` or `1e30`) normalize to
    finite `float64`.
  - Empty input, JSON `null`, and `{}` return `(nil, nil)`, matching
    `UnmarshalPayload`.
  - Malformed JSON, trailing tokens, non-object JSON, and non-finite or
    out-of-float64-range numbers fail closed with bounded classified errors
    wrapping `ErrInvalidFactPayload` or `ErrFactPayloadNumberOutOfRange`
    without echoing raw payload bytes.
- `ErrInvalidFactPayload`, `ErrFactPayloadNumberOutOfRange` — bounded
  classified sentinel errors returned by `UnmarshalFactPayload`.
- `DecodeTypedFilePayload(raw []byte)` decodes raw file-fact payload bytes
  into the used fields only: clean shapes take the struct-driven fast path
  and hostile shapes fall back to the tolerant map conversion.
- `ProjectTypedFileEnvelope(typed, factID, scopeID, tombstone)` rebuilds the
  trimmed envelope the per-file bodies read, carrying only the used keys.
- `DecodeTypedFileEnvelope(raw, factID, scopeID, tombstone)` composes the
  two for the storage seam; storage calls it instead of importing the
  reducer tree, which the layering gate forbids.
- `EmptyToNil(value string) any` returns `nil` for an empty string so
  callers bind SQL `NULL` instead of `""`.
- `EmptyToDefault(value, fallback string) string` returns `fallback` when
  `value` is empty; the fact-write path uses it to stamp the
  version-less-fact sentinel `"0.0.0"` on `SchemaVersion`.

See `doc.go` for the godoc contract.

## Dependencies

None beyond the standard library (`bytes`, `encoding/json`, `errors`, `fmt`, `io`, `math`, `strconv`, `strings`).

## Telemetry

None. This package is a pure, allocation-bounded codec with no I/O; callers
that write or read through it own request-scoped telemetry.

## Gotchas / invariants

- `MarshalPayload` sanitizes control bytes and `\u0000` escapes because
  Postgres JSONB rejects them outright; it distinguishes a literal
  backslash-escaped `\u0000` source string (kept) from an actual null-byte
  escape (stripped) by counting preceding backslashes.
- `UnmarshalPayload` stays separate for queue intent and scope metadata
  contracts; fact payload readers must use `UnmarshalFactPayload` so signed
  `int64` values above `2^53` never lose precision to `float64` and no
  `json.Number` escapes into downstream consumers or Neo4j parameters.
- `UnmarshalPayload` and `UnmarshalFactPayload` both treat an empty decoded
  object (or JSON `null`) the same as empty input (nil map, no error) so
  callers do not have to special-case `{}`.
- `EmptyToDefault(SchemaVersion, "0.0.0")` is the sentinel every reducer
  decode path expects back from Postgres for a version-less fact — see the
  reducer-side comments in
  `go/internal/reducer/facts/schema/factschema_decode.go` that cite this
  package.
- Do not import the parent `postgres` package or any sibling
  `storage/postgres` family package: that is an import cycle this leaf
  exists to avoid.

## Related docs

- [Postgres storage](../../README.md)

## Verification

From `go/`, run `go test ./internal/storage/postgres/... -count=1` and
`go vet ./internal/storage/postgres/...`. From the repository root, run
`scripts/verify-package-docs.sh`.
