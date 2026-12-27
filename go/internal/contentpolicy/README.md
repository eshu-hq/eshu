# contentpolicy

## Purpose

`go/internal/contentpolicy` holds the pure-Go generated constant
`DefaultContentStorePathPattern` (and its SHA-256 digest
`DefaultContentStorePathPatternDigest`) consumed by `go/cmd/reducer` to run
the `eshu_dp_content_policy_raw_rows` gauge (#8833) without importing
`go/internal/parser` or linking tree-sitter/CGO grammars.

## Ownership and Drift Contract

`eshu-parser` owns the registry definitions and tree-sitter/CGO grammars out of tree.
`pattern_generated.go` stores the generated regex and its hex SHA-256 digest so
pure-Go core binaries stay free of parser dependencies.

Drift between the external `eshu-collector-git` satellite's
`content_policy_digest` and `DefaultContentStorePathPatternDigest` fails closed
during `gitsatellite.Client.VerifyReadiness` (`version --json`) and in the
committed contract fixtures under `go/internal/content/shape/testdata/` and
`go/internal/reducer/code/owners/testdata/`.

## Exported Surface

- `DefaultContentStorePathPattern`: Postgres ARE / Go RE2 case-insensitive
  regex matching repository-relative paths governed by a non-store
  content-store policy.
- `DefaultContentStorePathPatternDigest`: lowercase hex SHA-256 of
  `DefaultContentStorePathPattern`.

## Verification

```bash
cd go && CGO_ENABLED=0 go test -race -count=1 ./internal/contentpolicy ./internal/collector/gitsatellite
```
