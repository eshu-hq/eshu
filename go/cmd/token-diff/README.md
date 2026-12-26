# token-diff

A small CLI that decides whether two versions of a Go source file are
behavior-identical, originally built for `parser-relationship-kit`'s
comment-only-edit exemption (issue #6647) and its internal import rename
exemption (issue #6818). See `doc.go` for the full godoc contract; this file
covers ownership and operational context.

## Why this exists

`parser-relationship-kit`'s language-query-source rule requires a
`docs/public/reference/language-query-dsl.md` update whenever a file matching
`go/internal/query/language*.go` (and its siblings) changes. That is correct
for a real behavior change, but a pure doc-comment edit cannot change what
the DSL does, and the gate has no way to tell the two apart from a line-based
diff alone -- see `doc.go`'s "Why not a line-based diff" section for the
specific unsafe patterns (`//go:build`, a raw-string line starting with
`//`, and others) that ruled out a shell-only classifier.

## Ownership

`go/internal/devcmd/ci-gates/parserkit` now implements the same token-stream
exemption in-process for `ci-gates parser-relationship-kit` (#13374), while
this standalone CLI remains available for manual or script-driven inspection.
Callers own everything git-shaped (resolving `$base`, reading the base blob
with `git show`, and treating an added/deleted/renamed path as a real change
without invoking this tool). This package owns only the pure comparison: given
two files' bytes, are they token-identical under the comment-only exemption
rules.

## Operational notes

- Invoked with `env -u GOROOT go run ./cmd/token-diff -base <path> -head
  <path>` (or a built binary) from `go/`, matching this repo's other
  script-invoked Go helpers (see `go/cmd/heredoc-budget`).
- Flags are `-base`, `-head`, and the opt-in
  `-allow-internal-import-rename`, which the gate always passes. That flag
  also exempts a file whose only change is one package move under
  `github.com/eshu-hq/eshu/go/internal/`: the import path plus every
  `old.X` qualifier becoming `new.X`, and nothing else. The tool cannot see
  the tree, so the caller checks the verdict's two paths against git: the
  old package directory must disappear and the new one appear in the same
  diff, or the file is a real change. No config file, no state, no network
  access. Pure function of two file paths' contents.
- The rename verdict's stdout line
  (`token-diff: internal import rename only: <old> -> <new> (...)`) is parsed
  by the caller. Changing its shape breaks the gate; `rename_test.go` pins it.
- Exit codes are the contract: 0 exempt, 1 real change, 2 error. Every
  caller must treat 1 and 2 identically (fail closed) -- see `doc.go`.

## Testing

`go test ./cmd/token-diff -count=1` covers the cases enumerated in the
package doc comment, plus the fail-closed path on an unparseable file.
`rename_test.go` covers the import rename mode, including the refused
shapes. End-to-end gate tests for comment-only and internal-package-move
exemptions live in `go/internal/devcmd/ci-gates/parserkit/`
(`comment_only_test.go` and `import_rename_test.go`).
