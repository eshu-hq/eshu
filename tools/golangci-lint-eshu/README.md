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
| `eshuclock` | No direct `time.Now()` in non-test `go/internal/reducer/` or `go/internal/projector/`; the diagnostic names the injected `internal/clock.Clock` seam replay drives. A dot-import of `"time"` in scope is itself reported (it hides `Now` from the selector scan). | `baseline_clock.txt`: per-call-site identities (519 call sites in 174 files when introduced). |
| `eshunolint` | Every `//nolint` directive cites a `#<issue>` reference, so a suppression carries its retirement path. `nolintlint` already demands named linters and an explanation. | `baseline_nolint.txt`: per-directive identities (350 directives in 176 files after the same change retired 40 stale unused directives for `nolintlint.allow-unused: false`). |
| `eshuexhaustive` | Switches over the closed domain enums in `exhaustive.go` (`facts.FactKindTruthProfile`, `queue.WorkItemStatus`, `semanticqueue.Status`/`ProviderState`, typed `searchbench` enums incl. `FailureClass`) must case every declared member; `default:` does not excuse a missing one. The repo-wide `exhaustive` linter keeps `default-signifies-exhaustive: true` for open string switches. | `baseline_exhaustive.txt`: per-file counts — 9 pre-existing partial switches in 6 files when introduced (weaker count ratchet; see below). |

`queue.FailureRecord.FailureClass` is an untyped `string`, so it has
no closed member set to check; if it becomes a named type, add it to
`closedEnums`.

## Ratchet semantics

`eshuclock` and `eshunolint` baselines are keyed by call-site
identity, one line per excused violation
(`<go/-relative file> <identity>`). A clock identity is the
enclosing function plus a hash of the full normalized source span
of the enclosing statement (the innermost non-block statement
containing the call, callee line included; a package-level
initializer uses its declaration spec). A nolint identity is the
enclosing function of the suppressed code, the directive's linter
list, and a hash of the suppressed statement's full normalized
span (a directive on a declaration uses the declaration header).
In both, function literals are suffixed with their ordinal within
the enclosing declaration (`Outer/func#2`), and exact repeats of
an identity in one file are ordinal-suffixed (`#2`, ...). The
statement span matters, not just the carrying line:
`WorkloadMaterializationHandler.Handle` alone held ten
byte-identical `time.Now().UTC(),` argument lines, and a
line-only hash let a brand-new one inherit a deleted twin's
entry. Line numbers never enter an identity, so unrelated edits
that shift lines keep entries valid. The analyzer reports every
violation whose identity is absent from its file's set: existing
code stays green, a new file starts empty, and a brand-new
violation in a baselined file fails even when another violation
leaves in the same change (net-zero churn) — a new statement with
an identical carrying line, a directive moved across functions,
and a violation moved from one closure to a sibling all report.
One residual is irreducible for any position-free content
identity: moving an identical standalone statement between
branches of one function keeps its identity. Renames of the
enclosing func require a baseline line update, because
identities name the enclosing function — update those lines in
the same commit as the rename. Editing the enclosing statement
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
