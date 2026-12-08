# golangci-lint-eshu

A [Go plugin](https://golangci-lint.run/docs/plugins/go-plugins) for
golangci-lint v2.12.2 carrying Eshu's project-specific analyzers
(issue #12384). It is a companion to
[tools/golangci-lint-filelength](../golangci-lint-filelength), kept
separate so the 500-line-cap plugin's parity contract with
`scripts/dev/precommit-go.sh filecap` stays untouched. One `.so`
serves three custom linter entries; each entry's
`settings.analyzer` selects its analyzer in `New`, so diagnostics
carry the right linter label.

## Analyzers

| Linter | Rule | Ratchet |
| ------ | ---- | ------- |
| `eshuclock` | No direct `time.Now()` in non-test `go/internal/reducer/` or `go/internal/projector/`; the diagnostic names the injected `internal/clock.Clock` seam replay drives. | `baseline_clock.txt`: per-file pre-existing counts (519 call sites in 174 files when introduced). |
| `eshunolint` | Every `//nolint` directive cites a `#<issue>` reference, so a suppression carries its retirement path. `nolintlint` already demands named linters and an explanation. | `baseline_nolint.txt`: per-file pre-existing counts (350 directives in 176 files after the same change retired 40 stale unused directives for `nolintlint.allow-unused: false`). |
| `eshuexhaustive` | Switches over the closed domain enums in `exhaustive.go` (`facts.FactKindTruthProfile`, `queue.WorkItemStatus`, `semanticqueue.Status`/`ProviderState`, typed `searchbench` enums incl. `FailureClass`) must case every declared member; `default:` does not excuse a missing one. The repo-wide `exhaustive` linter keeps `default-signifies-exhaustive: true` for open string switches. | `baseline_exhaustive.txt`: 9 pre-existing partial switches in 6 files when introduced. |

`queue.FailureRecord.FailureClass` is an untyped `string`, so it has
no closed member set to check; if it becomes a named type, add it to
`closedEnums`.

## Ratchet semantics

A baseline holds the pre-existing violation count per file. The
analyzer reports only occurrences past that count: existing code
stays green, a new file starts at zero, and one new violation in an
old file fails. Counts may only shrink — when a file drops below its
baseline, lower the number in the same commit. Regenerate a count by
walking `go/` with `go/parser` and counting AST `time.Now` selector
calls (clock) or `//nolint` comment directives without `#[0-9]+`
(nolint), exactly as the analyzers see them; a text grep overcounts
comments and prose mentions.

## Build and test

```bash
make build   # produces eshu.so
make test    # analysistest RED/GREEN fixtures under testdata/src
make clean
```

`scripts/test-golangci-eshu-analyzers.sh` proves the seeded RED/GREEN
behavior through the real golangci-lint binary with this plugin
loaded, and `scripts/dev/precommit-go.sh` builds and caches the
`.so` so local lint runs the same analyzers as CI.
