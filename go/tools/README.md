# go/tools

`go/tools` is a nested Go module, `github.com/eshu-hq/eshu/go/tools` (see
`go.mod`). It holds the Go programs that gate, generate, verify, and mock Eshu
in CI and local development. None of it ships as part of the runtime services.

This directory is a navigation root, not a Go package. Each command under
`cmd/` and `internal/devcmd/` has its own `doc.go` and `README.md`.

## Why it is a separate module

The runtime module in `go/` builds the service binaries. `go/tools` isolates
the non-runtime Go tooling from it, so a gate's or a mock's dependencies do
not enter the runtime module. For example, `aws-sdk-go-v2` is required by
`go/tools/go.mod` but not by `go/go.mod`.

The direction of the dependency is fixed:

- `go/tools/go.mod` requires `github.com/eshu-hq/eshu/go` and resolves it to
  the parent directory with `replace github.com/eshu-hq/eshu/go => ../`, so
  tools can reuse runtime packages and always test against the checked-out
  code.
- The `go` module never imports `go/tools`.
  `TestParentModuleNeverImportsToolsModule` in `go/internal/invariants` fails
  if any package outside `go/tools/` does.

Because it is a separate module, `go test ./...` run from `go/` does not see
it. Run its tests from this directory:

```bash
cd go/tools && go test ./...
```

## Layout

| Path | Contents |
| --- | --- |
| `cmd/` | Gate, generator, verifier, and mock binaries (table below) |
| `internal/devcmd/` | Contributor and CI helper commands: `ci-gates`, `dirgate`, `doc-comment-lint`, `heredoc-budget`, `naming-glue-gate`, `pr-watch`. See [internal/devcmd/README.md](internal/devcmd/README.md) |
| `internal/` | Packages shared by those commands, such as `cigates` (the CI gate registry), `goldengate`, `latencygate`, `payloadusage`, `replaycoverage`, `doctruth`, and `reporoot` |

### `cmd/` binaries

| Binary | Purpose |
| --- | --- |
| `capability-inventory` | Generate and verify the reconciled capability catalog artifact |
| `docs-cli-env-refs` | Verify `ESHU_*` variables and CLI flags in public docs against source |
| `fact-envelope-adapter` | Generate and verify the shared fact-envelope adapter |
| `fact-kind-registry` | Generate and verify the core fact-kind registry from Go contract declarations |
| `factschema-diff` | Diff generated fact JSON Schemas against a baseline ref for compatibility |
| `golden-corpus-gate` | Typed assertion runner for the golden end-to-end corpus gate |
| `ifa` | Run Ifá conformance Odù contract checks |
| `payload-usage-manifest` | Generate and verify the payload-usage manifest |
| `read-api-latency-gate` | Backend-backed p95 latency gate for no-arg GET read routes |
| `replay-coverage-gate` | Replay coverage manifest and lockstep gate |
| `tagged-vet-cache` | Stdlib-only `-vettool` cache wrapper for `scripts/verify/tagged-builds.sh` |
| `token-diff` | Token-level Go equivalence checker for parser and relationship kit exemptions |
| `mock-openai-compatible` | Credential-free OpenAI-compatible provider for Ask Eshu gate runs |
| `mock-prometheus-mimir` | Deterministic Prometheus `query_range` stand-in for golden-corpus runs |

## How it differs from `tools/` and `scripts/`

| Path | What it is | Use it for |
| --- | --- | --- |
| `go/tools/` | One nested Go module that depends on Eshu's own packages | New gates, generators, and verifiers written in Go, with tests |
| `tools/` (repository root) | Four standalone modules (`codemod`, `go-mutate`, `golangci-lint-eshu`, `golangci-lint-filelength`) that do not import Eshu packages | AST rewrite and mutation utilities and the custom `golangci-lint` plugins |
| `scripts/` | Shell and Python | Installers, hooks, Compose and image helpers, and thin wrappers that call the binaries above |

Many `scripts/` entries are wrappers around a command here. For example,
`scripts/generate/fact-kind-registry.sh` runs `fact-kind-registry` from this
module. New static-analysis gates belong in `internal/devcmd/` as Go commands
with tests, not as multi-file shell scripts. See
[scripts/README.md](../../scripts/README.md) for that policy.

## Related docs

- [`go/cmd/README.md`](../cmd/README.md): the shipped runtime binaries
- [`go/internal/README.md`](../internal/README.md): the runtime package map
- [CONTRIBUTING.md](../../CONTRIBUTING.md) and
  [DEVELOPING.md](../../DEVELOPING.md): how and when to run the gates
