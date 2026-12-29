# `go/internal/reducer/workload` Agent Guidance

- Follow root `AGENTS.md`.
- Keep this package strictly acyclic: never import `go/internal/reducer`,
  `go/internal/reducer/correlation`, `go/internal/reducer/codedep`, or
  `go/internal/reducer/registry`.
- Keep non-test `.go` files at or below 500 lines and avoid repeating
  `workload` or sibling subdirectory names (`cloud`, `handle`, `legacy`,
  `retract`) in filenames.
- Update `fact_bindings.go` and regenerate `specs/fact-kind-registry.v1.yaml`
  when fact-kind consumption changes.
