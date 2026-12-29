# go/internal/contract/oci/identity

Dependency-neutral container image identity contracts shared between
`go/internal/storage/postgres` and `go/internal/reducer/containerimage`.

## Exports

- `SupportChangedSignal` — result sub-signal key for support-set changes.
- `ContainerImageIdentityTransaction` — narrow atomic transaction interface.
- `ContainerImageIdentitySupportPublishResult` — support-set publish verdict.
- `ContainerImageIdentityPriorSupport` — carried-forward prior support row.
- `ShouldEmitIdentityCompletion` — completion emission gate.
