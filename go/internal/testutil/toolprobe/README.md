# testutil/toolprobe

## Purpose

Schema-valid example tool calls for tests that drive the read-only tool
catalog without a real caller. Moved out of `internal/query/toolcatalog`
when the in-tree MCP transport retired (#13258): its only callers were
tests in two packages, so it belongs with the shared test helpers under
`internal/testutil`, where the deadcode gate's testutil pass can see it.
See `doc.go` for the godoc contract.

## Ownership boundary

Test helpers only, no production behavior. No production file may import
this package. A helper used by one package only belongs in that package's
own `_test.go` files.

## Exported surface

- `Arguments(schema)` — in order, the argument maps a caller can try when
  it needs a schema-valid example call: the required-only example, then a
  placeholder for every property (some routes need one of several
  optional selectors), then no arguments. The maps are ordered so a probe
  can use the first one the dispatcher accepts.

## Telemetry

None. Test helpers emit no signals.
