# `go/internal/reducer/correlation` Agent Guidance

- Follow root `AGENTS.md`.
- Keep this package strictly acyclic: never import `go/internal/reducer` or
  `go/internal/reducer/registry`.
- Keep non-test `.go` files at or below 500 lines and avoid repeating
  `correlation` in filenames.
- Update `fact_bindings.go` and regenerate `specs/fact-kind-registry.v1.yaml`
  when Kubernetes live fact-kind consumption changes.
