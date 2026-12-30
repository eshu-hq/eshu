# fscopy

## Purpose

`go/internal/collector/githost/fscopy` owns the pure-Go filesystem-mode sync
helpers used by `go/internal/collector/githost`: per-repository stat-first
incremental diffing (`internal/collector/discovery/manifest`), FD-pinned incremental managed-copy
staging with dirty-marker crash recovery (`SyncRepositories`),
clean-git fast-path deltas under the 32-hop chain cap and 50% cumulative valve,
symlink-safe source opening, `.gitignore` and `.eshuignore` evaluation,
git-tracked file resolution, and clean-commit blob binding.

Pending repository manifests returned in `SyncSelection.PendingManifestByRepoPath`
are persisted by callers only after generation commit (`OnCommitted`), keeping
crash recovery fail-closed.

Dotfile preservation uses a pure-Go allowlist paired with
`internal/content/policy.DefaultContentStorePathPattern` so core binaries never
import `internal/parser` or link tree-sitter/CGO grammars.

## Telemetry

Emits no new metrics. Existing `scope.assign` spans,
`eshu_dp_scope_assign_duration_seconds`, and structured
`tracked file skipped by eshuignore` logs remain unchanged.

## Verification

```bash
cd go && CGO_ENABLED=0 go test -race -count=1 ./internal/collector/githost/fscopy
```
