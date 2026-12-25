# AGENTS.md -- `go/internal/apicontract/docstruth`

Scoped contributor instructions for the `docstruth` contract package. Root
`AGENTS.md` rules apply first.

## Package invariants

- Keep dependencies restricted to the Go standard library,
  `go/internal/apicontract/openapispec`, and `github.com/spf13/cobra`. Never
  import `go/internal/doctruth`, Postgres drivers, or runtime/server packages.
- Preserve deterministic byte output from `MarshalCanonical` (2-space indent,
  trailing newline, sorted commands and endpoints, empty JSON arrays rather
  than `null`).
- Any schema-breaking change requires a new version string rather than mutating
  `docs-truth-surface.v1` in place.

## Verification after edits

1. Regenerate `specs/docs-truth-surface.v1.json` with
   `bash scripts/generate-docs-truth-surface.sh` and confirm a second run
   produces no diff.
2. Run `cd go && go vet ./internal/apicontract/docstruth/... ./cmd/eshu/...`
   and `cd go && go test -race -count=1 ./internal/apicontract/docstruth/... ./cmd/eshu/...`.
3. Run `bash scripts/verify-package-docs.sh` and `bash scripts/verify-dirgate.sh --pre-push`.
