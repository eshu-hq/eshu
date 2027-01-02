# sandbox

Shared isolation primitives for Eshu's out-of-process extension hosts. Both
`internal/collector/extensionhost` and `internal/reducer/extensionhost` launch
plugins through this package, so the isolation rules live in one place.

## What it provides

| Primitive | Purpose |
| --- | --- |
| `ProcessEnv`, `ScrubEnviron`, `KeepEnviron` | Build the child environment: drop scrubbed names, withhold OTLP auth headers, strip stale trace variables, inject the active `TRACEPARENT`/`TRACESTATE`, let explicit entries win. `KeepEnviron` is the allowlist form for hosts that must not inherit unknown variables. |
| `OCIEnvArgs`, `OCIRunArgs` | Build the `docker run` or `podman run` argv: digest-pinned image only, `--network none`, `--read-only`, non-root user, `--cap-drop ALL`, `--security-opt no-new-privileges`. Host variables are never forwarded wholesale. |
| `RunProcess`, `DefaultOCIExec` | Launch the process or container runtime with stdin bytes and bounded writers. A canceled context kills the child. |
| `LimitedBuffer`, `EffectiveLimit` | Keep at most N bytes and count every byte offered, so an oversize stream fails closed with its observed size. |

## Boundaries

- Imports only the standard library and `eshu-sdk/otel`. It never imports
  storage, workflow, collector, or reducer packages.
- Carries no Postgres, Neo4j, or queue handle.
- `ErrInvalidConfig` marks a missing command or an unpinned image. Hosts wrap
  it with their own typed sentinel.

## Tests

`go test -race -count=1 ./internal/runtime/sandbox/...`. The process tests
re-execute the test binary as the child, so no external tool is needed.

## Contributor notes

- Keep this package a leaf: standard library and `eshu-sdk/otel` only. Do not
  import collector, reducer, workflow, or storage packages.
- Isolation flags in `OCIRunArgs` are fixed, not configurable to weaker values.
  Any change needs a test that names the flag and a review of both hosts.
- A change to `ProcessEnv` precedence must keep the collector and reducer host
  tests green; both depend on it.
- Never add a helper that reads host credentials.
