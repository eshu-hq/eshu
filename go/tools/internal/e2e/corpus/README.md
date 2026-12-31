# E2E Corpus Builder

`go/tools/internal/e2e/corpus` builds, stages, and digest-verifies the curated
inputs consumed by `eshu-e2e`.

## Ownership

- Curated repository fixture definitions and hermetic local Git staging
  (`stage.go`).
- Producer-verified SDK `fixturepack` fact generation (`pack.go`).
- Seeded synthetic GCP fact generation and fail-closed SHA-256 manifest
  verification (`manifest.go`).

## Dependencies

- `github.com/eshu-hq/eshu-sdk/factschema/fixturepack` for canonical
  producer-contract payloads.
- `github.com/eshu-hq/eshu/go/tools/internal/synth/gcp` for deterministic
  synthetic GCP cloud scopes.
- `github.com/eshu-hq/eshu/go/internal/replay/cassette` and
  `github.com/eshu-hq/eshu/go/internal/collector` to wrap verified facts into
  `collector.CollectedGeneration` values.

## Operations and Failure Modes

- Every normal verification run fails closed with `ErrDigestMismatch` if any
  staged repository tree, SDK fixturepack payload, synthetic GCP output, SDK
  factschema version, or generator seed differs from `testdata/e2e/fixture-manifest.json`.
- Git commands run with global and system Git configuration disabled and
  `GIT_TRACE2_EVENT=0` so staged commit hashes are deterministic across hosts.
- Pass `UpdateManifest: true` only during controlled manifest maintenance.
