# `go/internal/reducer/cloud` Agent Guidance

- Follow root `AGENTS.md` and `go/internal/reducer/AGENTS.md` (if present).
- Keep this package strictly acyclic: never import `go/internal/reducer`,
  `go/internal/reducer/workload`, `go/internal/reducer/correlation`, or
  `go/internal/reducer/registry`.
- Keep non-test `.go` files at or below 500 lines and avoid repeating `cloud`
  or sibling subdirectory names (`dns`, `ownership`, `tfstate`) in filenames.
- Update `fact_bindings.go` and regenerate `specs/fact-kind-registry.v1.yaml`
  when cloud fact-kind consumption changes.
