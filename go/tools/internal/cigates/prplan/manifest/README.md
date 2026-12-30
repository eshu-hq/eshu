# prplan/manifest

PR-plan workflow manifest parsing and caller-stem validation split out of
`go/tools/internal/cigates/`. Imported directly by `cigates` and
`devcmd/ci-gates` for PR workflow plan validation; owns only manifest parsing
and validation and does not import the parent `cigates` package.
