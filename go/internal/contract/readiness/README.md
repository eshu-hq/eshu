# readiness

Layer 0 failure-class vocabulary for reducer readiness-gate deferrals.

`failure.go` holds one non-counting retryable failure-class constant per
deferring Tier-3 reducer family (DNS records, cloud ownership, EC2 internet
exposure, IAM escalation/can-perform, Kubernetes topology/correlation,
observability coverage, security-group reachability, workload-cloud instances)
plus the shared `RulePackNodesNotReadyFailureClass` used by every declarative
rule-pack domain. Reducer families re-export each constant under its historical
name, and storage adapters read the classes here instead of importing the
families.

## Dependencies

Layer 0 only: standard library only; no imports into `storage/`,
`reducer/`, `projector/`, `collector/`, `coordinator/`, or `runtime/`.

## Telemetry

Emits no metrics or spans; callers own instrumentation.

## Related docs

- `go/internal/contract/README.md`
- `go/internal/storage/postgres/README.md`
