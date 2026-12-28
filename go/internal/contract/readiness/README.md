# readiness

Layer 0 failure-class vocabulary for reducer readiness-gate deferrals.

`failure.go` holds one non-counting retryable failure-class constant per
deferring reducer family (DNS records, cloud ownership, EC2 identity,
IAM can-assume/perform, Kubernetes topology/correlation, and peers).
Reducer families re-export each constant under its historical name, and
storage adapters read the classes here instead of importing the families.

## Dependencies

Layer 0 only: standard library only; no imports into `storage/`,
`reducer/`, `projector/`, `collector/`, `coordinator/`, or `runtime/`.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`
- `go/internal/storage/postgres/README.md`
