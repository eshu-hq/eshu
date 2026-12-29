# `go/internal/reducer/codedep` Agent Guidance

- Follow root `AGENTS.md`.
- Keep this package strictly acyclic: never import `go/internal/reducer`,
  `go/internal/reducer/cloud`, `go/internal/reducer/workload`,
  `go/internal/reducer/correlation`, or `go/internal/reducer/registry`.
- Keep non-test `.go` files at or below 500 lines and never add
  `//nolint:dirgate` markers.
- Update `fact_bindings.go` and regenerate `specs/fact-kind-registry.v1.yaml`
  when fact-kind consumption changes.
