# parserkit

Implementation of the `ci-gates parser-relationship-kit` static contract gate
([#13374](https://github.com/eshu-hq/eshu/issues/13374)). See `doc.go` for the
full package contract; this file covers ownership, dependencies, and
operational context.

## Ownership

This package owns the parser, language-query, dead-code maturity, and
relationship contribution-kit verification logic (migrated to Go in #13374).
The parent `go/internal/devcmd/ci-gates` command dispatches the
`parser-relationship-kit` subcommand directly to `parserkit.Run`.

## Dependencies

- Go standard library (`go/ast`, `go/parser`, `go/scanner`, `go/token`,
  `regexp`, `os/exec` for `git` queries).
- `gopkg.in/yaml.v3` for parsing `specs/parser-backing-ledger.v1.yaml` and
  `specs/language-feature-parity-ledger.v1.yaml`.
- No network access except `git fetch origin` when `GITHUB_BASE_REF` is set in
  CI and `origin/$GITHUB_BASE_REF` is missing locally.

## Telemetry

Not applicable: this is a short-lived local/CI verification subcommand with no
long-running runtime, metrics, or tracing pipeline.

## Operational notes

Invoke locally from `go/`:

```bash
cd go && go run ./internal/devcmd/ci-gates parser-relationship-kit --repo-root ..
```

CI invokes the same command in `.github/workflows/static-contract-gates.yml`
(`Product Contract Gates`).

## Tests

```bash
cd go && go test -race -count=1 ./internal/devcmd/ci-gates/parserkit/...
```
