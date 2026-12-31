# golangci-lint Configuration

This document records the Eshu Go data plane's committed `golangci-lint`
configuration (issue eshu-hq/eshu#3761, parent Epic O eshu-hq/eshu#3733).
It is the tracked evidence file for the gate
`scripts/verify/performance-evidence.sh`; the marker headings below are
parsed by the gate and must remain present.

## Version pin

The config is pinned to golangci-lint v2.13.0 — the exact version
`.github/workflows/test.yml` installs via
`scripts/ci/go-install-retry.sh github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.13.0`
(a `go install` that retries transient Go proxy failures).
The custom Go plugins in `tools/golangci-lint-filelength/` and
`tools/golangci-lint-eshu/` are pinned to `golang.org/x/tools v0.49.0`
(the revision v2.13.0 vendors) for the same reason: a Go plugin loaded
via `plugin.Open` must be built against the same `golang.org/x/tools`
revision the host binary uses. The v2.12.2 → v2.13.0 bump was forced by
CVE-2026-56864/CVE-2026-56865 in `golang.org/x/mod` (fixed in v0.40.0,
which requires `x/tools` v0.49.0 via MVS).

## Linter set

The config enables: `govet`, `staticcheck` (umbrella that pulls in
`ineffassign`, `unused`, `gosimple`), `gocritic`, `errcheck`,
`exhaustive`, `wrapcheck`, the custom `filelength` 800-line production Go
file cap (`_test.go` files are exempt),
and `funlen` (a 150-line function cap complementing the file cap, issue
eshu-hq/eshu#3789). `gofumpt` is enabled under `formatters`
in v2's split model. Each linter's per-package settings and the
boundary-package exclusions (cmd/*, AWS SDK adapters, scanner
workers, OCI/package-registry sources, git selection filesystem,
webhook normalizers, recovery replay, scoped token identity, OIDC
login, ask wiring, search backends, exports registry, graph
adapters, MCP server, projector service, etc.) are documented
inline in `go/.golangci.yml`.

The 800-line production Go file cap (`_test.go` files are exempt) is delivered
as a gocritic companion plugin
loaded via `linters.settings.custom.filelength`. The plugin is a
normal Go package, testable with `go test ./...`, and ships with
unit tests for its `skip` predicate and `countLines` helper.

Issue #12384 adds the companion plugin in `tools/golangci-lint-eshu/`
(one `.so`, three linter entries selected by `settings.analyzer`):
`eshuclock` bans direct `time.Now()` in non-test `internal/reducer/`
and `internal/projector/` in favour of the injected
`internal/clock.Clock`; `eshunolint` requires every `//nolint`
directive to cite a `#<issue>` reference; `eshuexhaustive` requires
switches over the closed domain enums (facts truth profiles, queue
statuses and searchbench enums) to case every member
even when a `default:` is present, while the repo-wide `exhaustive`
keeps `default-signifies-exhaustive: true` for open switches.
`eshuclock` (which also reports a dot-import of `"time"` in scope)
and `eshunolint` ratchet pre-existing violations by per-call-site
identity baselines. A new call site whose identity (enclosing func plus innermost-statement hash) is absent from its file's baseline fails even at net-zero count; an edit preserving the file's identity multiset — e.g. recreating a deleted violation's innermost statement textually unchanged in the same func — passes by construction. See tools/golangci-lint-eshu/README.md, 'Ratchet semantics'. A clock identity is the enclosing function plus a hash of the enclosing statement's full normalized source span; a nolint identity is the enclosing function of the suppressed code, the directive's linter list, and a hash of the suppressed statement's full normalized span. Both suffix function literals with their ordinal within the enclosing declaration, and neither contains line numbers, so line shifts stay green while a new statement whose text differs from every baselined one in that function, a cross-function move, or, while the surrounding literals are unchanged, a closure-to-closure move still reports. `eshuexhaustive`
instead keeps a per-file count baseline (the weaker count
ratchet); all three baselines live in the plugin directory. The same change flipped
`nolintlint.allow-unused` to `false` (40 stale directives retired)
and made `scripts/dev/precommit-go.sh` build and cache both plugin
`.so` files, so local lint runs the same analyzers as CI.
`scripts/tests/test-golangci-eshu-analyzers.sh` is the seeded RED/GREEN
proof through the real binary.

## Verification

- `golangci-lint run ./...` exits 0 with the new config.
- `go test ./internal/queue ./internal/runtime ./internal/telemetry
  ./internal/recovery ./internal/reducer -count=1` green.
- `go test ./tools/golangci-lint-filelength/...` green (plugin unit
  tests for `skip` / `countLines` / `New`).
- `go build ./...` clean.
- `git diff --check` clean.
- The 800-line production Go cap is enforced: a synthetic 801-line file under
  `internal/collector/` fails the run; `//nolint:filelength` on the
  package line suppresses it; a `_test.go` file or a vendored file is
  skipped by the plugin's own `skip` predicate.

## Cross-references

- `go/.golangci.yml` — the committed config
- `tools/golangci-lint-filelength/` — the custom 800-line-cap plugin
  (Makefile, README, source, tests)
- `tools/golangci-lint-eshu/` — the #12384 clock/nolint/exhaustiveness
  analyzers (Makefile, README, baselines, analysistest fixtures)
- `.github/workflows/test.yml` — the CI step that builds the plugin
  and runs `golangci-lint run ./...`
- [Performance Evidence Gate](../testing/performance-evidence-gate.md) —
  the evidence markers required on hot-path changes
