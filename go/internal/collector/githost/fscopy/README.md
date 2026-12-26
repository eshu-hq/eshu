# fscopy

## Purpose

`go/internal/collector/githost/fscopy` owns the pure-Go filesystem-mode sync
helpers used by `go/internal/collector/githost`: whole-corpus fingerprinting,
managed-copy workspace staging, symlink-safe source opening, `.gitignore` and
`.eshuignore` evaluation, git-tracked file resolution, and clean-commit blob
binding.

Dotfile preservation uses a pure-Go allowlist paired with
`internal/contentpolicy.DefaultContentStorePathPattern` so core binaries never
import `internal/parser` or link tree-sitter/CGO grammars.

## Telemetry

Emits no new metrics. Existing `scope.assign` spans,
`eshu_dp_scope_assign_duration_seconds`, and structured
`tracked file skipped by eshuignore` logs remain unchanged.

## Verification

```bash
cd go && CGO_ENABLED=0 go test -race -count=1 ./internal/collector/githost/fscopy
```
