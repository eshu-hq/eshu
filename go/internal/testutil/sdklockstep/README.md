# testutil/sdklockstep

## Purpose

Exhaustive wire-constant parity and count lockstep verification for core
packages that alias `github.com/eshu-hq/eshu-sdk/runtimecontract/...`.
Mirrors the `go/internal/graph/edgetype/edgetype_test.go` guard across all
aliased packages so future SDK bumps cannot silently shift, drop, or add an
unpinned wire constant. See `doc.go` for the godoc contract.

## Ownership boundary

Test helpers only, no production behavior. No production file may import this
package. Shared across `sdk_alias_test.go` suites in `go/internal/...`.

## Exported surface

- `Pin` — holds the local alias constant, the pinned SDK constant, and the
  historic wire literal value for one exported constant.
- `Spec` — configures the local package path, SDK package path, pin table,
  optional `LocalDirectAliasesOnly` carve-out (restricts local inspection to
  direct aliases of `SDKPkg`, excluding non-SDK constants and indirect
  re-exports pinned in their owning packages), and optional `PeerPartitionPkgs`
  split-ownership peers (used when core packages such as `internal/telemetry`
  and `internal/telemetry/contract` partition one SDK package without gaps or
  overlaps).
- `Verify(t, spec)` — runs `Check(spec)` and fails `t` with every missing,
  extra, type-drifted, or value-drifted constant.
- `Check(spec)` — returns a deterministic slice of diagnostic messages (empty
  when lockstep holds).
- `MergePins(t, tables...)` — merges split pin tables across sibling test
  files and fails immediately on duplicate constant names.

## Telemetry

None. Test helpers emit no signals.
