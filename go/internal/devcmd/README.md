# Internal Developer Commands

Internal Go CLI helpers used by repository gates, pre-commit hooks, CI
workflows, and contributor tooling. These binaries are not shipped as Eshu
runtime services or public CLIs; user-facing and runtime service entrypoints
live under `go/cmd/`.

This directory is a navigation root, not a Go package. Each child subdirectory
is a `package main` command with its own `doc.go` and `README.md`.

## Commands

| Command | Purpose |
| --- | --- |
| `ci-gates/` | CI gate registry selector, local runner, validator, PR planner, review-attestation hook, and required-gates awaiter |
| `dirgate/` | Derived-ratchet per-directory Go file cap and sibling-subpackage naming gate |
| `doc-comment-lint/` | Rejects placeholder doc comments on added or changed exported Go declarations |
| `heredoc-budget/` | Scans shell scripts for heredoc bodies over the macOS bash 5.1+ pipe-buffer budget |
| `naming-glue-gate/` | Flags newly introduced glued-compound Go package directory names |
| `pr-watch/` | Read-only GitHub pull-request watcher for session-owned PRs |

## Dependencies

This directory has no Go source of its own. Each child command documents its
own dependencies, inputs, and operational invariants in its `README.md` and
`doc.go`.

## Telemetry

None at this container level. These are one-shot developer and CI helpers; each
child documents its own operator output and exit-code contract.

## Related docs

- `go/cmd/README.md`
- `go/internal/README.md`
- `docs/public/reference/local-testing.md`
- `docs/public/reference/ci-gates.md`
