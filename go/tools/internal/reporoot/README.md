# reporoot

Resolves the eshu repository checkout root for packages in the nested
`go/tools` module.

Tools and gates must use `reporoot.Root` (or `reporoot.Join`) instead of
hardcoded `../../..` escapes or `runtime.Caller` depth arithmetic relative
to their own package directory. The nested module adds one path level, so
depth literals silently break when packages move.

Resolution order:

1. `ESHU_REPO_ROOT` environment variable (validated as a checkout root).
2. Walk up from the current working directory.

A checkout root is a directory containing `go/go.mod` and `go/tools/go.mod`
next to a `specs/` directory or a `.git` entry. The parent module counterpart
lives at `go/internal/testutil/reporoot`, and `parity_test.go` verifies both
implementations agree across positive and negative fixture layouts.
