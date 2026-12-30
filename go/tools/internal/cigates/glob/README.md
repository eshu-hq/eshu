# glob

Focused glob-matching utility split out of `go/tools/internal/cigates/`.
Imported directly by `cigates`, `evidencecontinuity`, and `devcmd/ci-gates`
for CI path-trigger matching; owns only glob matching logic and does not
import the parent `cigates` package.
