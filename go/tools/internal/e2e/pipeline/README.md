# E2E Pipeline Orchestrator

`go/tools/internal/e2e/pipeline` builds or locates required binaries, wires the
runtime environment, drives ingestion and queue drains, and manages live query
services for `eshu-e2e`.

## Ownership

- Core and pinned satellite binary resolution and building (`binaries.go`).
- Runtime environment construction for core and satellite processes (`env.go`).
- Stage orchestration, direct `concurrentreplay.Driver` ingestion, managed
  background process lifecycle, and failure log tailing (`run.go`).

## Dependencies

- `go/tools/internal/e2e/corpus` for verified repository trees and generations.
- `go/tools/internal/e2e/stack` for ephemeral port allocation and readiness waits.
- `go/tools/internal/e2e/evaluate` for Postgres drain polling.
- `go/tools/internal/replay/concurrent` and
  `go/internal/storage/postgres/ingestion` for direct fact ingestion.

## Operations and Failure Modes

- Core binaries (`bootstrap-index`, `ingester`, `reducer`) build with
  `CGO_ENABLED=1` and `CGO_CFLAGS="-O2 -g -std=gnu17"`.
- Satellite binaries (`eshu-collector-git-satellite`, `eshu-api`, `eshu-mcp`,
  `eshu-cli`) resolve from explicit flags, environment overrides, optional
  local sibling checkouts, or pinned upstream refs/images.
- Managed background processes (`ingester`, `reducer`, `eshu-api`, `eshu-mcp`)
  log to `<workDir>/logs/*.log`, are stopped cleanly in `Close`, and have their
  log tails dumped before container teardown on failure.
