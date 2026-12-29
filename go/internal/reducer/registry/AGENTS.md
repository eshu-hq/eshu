# `go/internal/reducer/registry` Agent Guidance

- Follow root `AGENTS.md`.
- Keep this package strictly acyclic: never import `go/internal/reducer`.
- Do not add `NewDefaultRuntime` here; runtime assembly lives in
  `go/internal/reducer/runtime.go` to avoid a cycle with `Runtime`.
- Avoid repeating `registry` in filenames (other than `registry.go`).
