# contentpolicy

## Purpose

`go/internal/contentpolicy` holds the pure-Go generated constant
`DefaultContentStorePathPattern` (and its SHA-256 digest
`DefaultContentStorePathPatternDigest`) consumed by `go/cmd/reducer` to run
the `eshu_dp_content_policy_raw_rows` gauge (#8833) without importing
`go/internal/parser` or linking tree-sitter/CGO grammars.

## Ownership and Drift Contract

`go/internal/parser` (and later `eshu-parser`) owns the registry definitions
and `Registry.ContentStorePathPattern()`. `pattern_generated.go` stores the
generated regex and its hex SHA-256 digest so pure-Go core binaries stay free
of parser dependencies.

Drift between `parser.DefaultRegistry().ContentStorePathPattern()` and
`DefaultContentStorePathPattern` is caught by
`TestDefaultContentStorePathPatternMatchesGenerated` in
`go/internal/parser/registry_content_store_paths_test.go`.

## Exported Surface

- `DefaultContentStorePathPattern`: Postgres ARE / Go RE2 case-insensitive
  regex matching repository-relative paths governed by a non-store
  content-store policy.
- `DefaultContentStorePathPatternDigest`: lowercase hex SHA-256 of
  `DefaultContentStorePathPattern`.

## Verification

```bash
cd go && go test -race -count=1 ./internal/contentpolicy ./internal/parser
```
