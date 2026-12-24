# doc-comment-lint

`doc-comment-lint` fails a branch that adds or changes an exported Go
declaration whose doc comment is a placeholder: empty, only the identifier,
`// TODO`, or `// Foo ...`. It pairs with revive's `exported` rule, which fails
a missing comment but accepts those. Issue
[#12129](https://github.com/eshu-hq/eshu/issues/12129) tracks both.

```bash
go -C go run ./internal/devcmd/doc-comment-lint -root "$PWD" -base origin/main
```

- `-base` (required) is the git revision to diff against. Only lines added since
  it are checked, so existing placeholders stay out of the way until someone
  touches them. A value starting with `-` is refused (exit 2), because git
  would read it as an option.
- `-root` is the repository top-level directory (default `.`).
- Exit 0 means clean, 1 means findings (printed as `file:line: message`), 2
  means a usage or git error.

File names are read with fixed `a/` and `b/` diff prefixes and unquoted paths,
and untracked files come from `git ls-files -z` through `os.OpenRoot`, so a
path with a space or non-ASCII byte is linted and a path outside `-root` is
refused.

Files are `check.go` (the AST walk), `placeholder.go` (what counts as a
placeholder), `diff.go` (added-line parsing), `generated.go`, and `main.go`. `paths_test.go`
holds the unusual-path and `diff.*` config cases.
Run it through `scripts/verify-exported-doc-comments.sh`, which resolves the
base the same way the other diff-scoped gates do. The seeded RED/GREEN proof is
`scripts/test-exported-doc-comments.sh`.
