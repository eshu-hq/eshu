# prplan/manifest

Focused CI gate family split out of `go/tools/internal/cigates/`. The root
`cigates` package composes these checks through `DriftCheck` and the
registry selectors; this subpackage owns only its own family logic and does
not import the parent package.
