# golangci-lint-eshu

A [Go plugin](https://golangci-lint.run/docs/plugins/go-plugins) for
golangci-lint v2.13.0 carrying Eshu's project-specific analyzers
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
| `eshuclock` | No direct `time.Now()` in non-test `go/internal/reducer/` or `go/internal/projector/`; the diagnostic names the injected `internal/clock.Clock` seam replay drives. A dot-import of `"time"` in scope is itself reported (it hides `Now` from the selector scan). | `baseline_clock.txt`: per-call-site identities (519 call sites in 174 files when introduced). |
| `eshunolint` | Every `//nolint` directive cites a `#<issue>` reference, so a suppression carries its retirement path. `nolintlint` already demands named linters and an explanation. | `baseline_nolint.txt`: per-directive identities (350 directives in 176 files after the same change retired 40 stale unused directives for `nolintlint.allow-unused: false`). |
| `eshuexhaustive` | Switches in non-test files over the closed domain enums in `exhaustive.go` (`facts.FactKindTruthProfile`, `queue.WorkItemStatus`, `semanticqueue.Status`/`ProviderState`, typed `searchbench` enums incl. `FailureClass`) must case every declared member; `default:` does not excuse a missing one. `_test.go` files are exempt. The repo-wide `exhaustive` linter keeps `default-signifies-exhaustive: true` for open string switches. | `baseline_exhaustive.txt`: per-file counts — 9 pre-existing partial switches in 6 files when introduced (weaker count ratchet; see below). |

`queue.FailureRecord.FailureClass` is an untyped `string`, so it has
no closed member set to check; if it becomes a named type, add it to
`closedEnums`.

## Ratchet semantics

The ratchet guarantees non-growth of the excused identity multiset, nothing more. An identity-ratcheted violation reports if and only if its identity — enclosing function (function literals suffixed with their ordinal within the enclosing declaration; <file> at package scope), plus a hash of the innermost enclosing statement's full normalized source span (for eshunolint, also the directive's linter list), plus a repeat ordinal for exact repeats in one file — is absent from that file's baseline. Existing code stays green, a new file starts empty, and any net addition, any violation in a different function or, while the surrounding literals are unchanged, a different closure, and any violation whose innermost statement text differs from every baselined one in that function reports — even at net-zero total count. Line numbers never enter an identity, so line shifts keep entries valid. By construction, an edit that preserves a file's identity multiset passes, including: deleting a baselined violation and adding a new one in the same function whose innermost statement is textually identical to the deleted one's, at any placement the identity does not capture (elsewhere in straight-line code, inside a branch or loop body, or, for a clock call, as the identical init clause of a new if/for); and a violation in a function literal that is deleted and recreated at the same literal ordinal carrying a textually identical innermost statement. (For a clock call in an if/for CONDITION, the innermost statement is the whole compound statement, so that placement changes the identity.) No position-free content identity can distinguish such a recreated violation from one that stayed; the ratchet bounds the excused debt's size and statement-level shape per function, and PR review — which sees both the diff and any baseline change — is the control for deliberate churn.

The statement span matters, not just the carrying line:
`WorkloadMaterializationHandler.Handle` alone held ten
byte-identical `time.Now().UTC(),` argument lines, and a
line-only hash let a brand-new one inherit a deleted twin's
entry. Renames of an enclosing func require a baseline line update in the same commit: identities name the enclosing function, so a rename reports until the baseline lines are updated (fail-closed). Editing the enclosing statement
itself also changes its identity and reports — fix the call site
rather than re-baselining it. Deleting a violation leaves a stale
entry; delete that line in the same commit.

Regenerate both identity baselines with the analyzers' own
collectors (never a text grep):

```bash
ESHU_UPDATE_BASELINES=1 go test -run TestUpdateBaselines -count=1 .
```

`eshuexhaustive` still uses a per-file **count** baseline (a
switch has no single carrying line to hash): it reports only
occurrences past the baselined count, so its net-zero-churn
guarantee is the weaker count one. Its counts may only shrink.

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
