# Coordinator

## Purpose

`internal/coordinator` is a documentation-only namespace. The in-tree
workflow-coordinator service (reconcile, scheduling, admission, and
expired-claim reap loops) moved to the eshu-workflow satellite under
#8875, and `go/cmd/workflow-coordinator` was removed. The child
packages that remain are the ones live core packages still import.

## Surviving child packages

| Package | Live callers |
| --- | --- |
| `aws/freshness` | `internal/webhook/intake`, `internal/storage/postgres/freshness/aws`, `internal/collector/extensionhost` |
| `gcp`, `gcp/freshness` | `internal/webhook/intake`, `internal/storage/postgres/freshness/gcp` |
| `schedule` | `internal/storage/postgres` collector-instance projection, scanner-target proof, owned-package resolver, workflow terminal-failure status |
| `component/activation` | `internal/storage/postgres` collector-instance projection |
| `cicd/run`, `egress`, `planner/contract`, `planner/component/extension`, `reachability`, `security/alert`, `vulnerability` | Pure planners and shared contracts exercised directly by `internal/storage/postgres` and collector tests; no in-tree service schedules them |

Each child package carries its own `doc.go` contract and `README.md`.
The planners produce workflow rows only and open no provider
connections.

## Telemetry

This namespace registers no instruments. Child packages that emit
signals document them in their own README files.

## Related docs

- `go/internal/workflow/README.md` for the claim-plane client and
  workflow types core services still use.
- The eshu-workflow satellite repository for the coordinator service
  that replaced the in-tree loops.
