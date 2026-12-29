# `go/internal/reducer/workload`

## Ownership

Owns workload candidate extraction, API endpoint and environment signal
extraction, workload projection row construction, workload identity writing,
ECS service binding resolution, workload-to-cloud relationship materialization,
and canonical `WorkloadMaterializer` graph writes and instance retractions.

See `doc.go` for the package contract.

## Dependencies

- Depends on leaf reducer contracts (`contract`, `payloadcore`, `gpphase`,
  `sharedintent`, `factload`, `factdecode`, `schemadecode`, `workload/handle`,
  `workload/retract`, `workload/cloud/gcp`, `awscloud`) and
  `go/internal/reducer/cloud`.
- Never imports `go/internal/reducer`, `correlation`, `codedep`, or `registry`.
- Update `fact_bindings.go` and regenerate `specs/fact-kind-registry.v1.yaml`
  when fact-kind consumption changes.

## Telemetry & Operations

- Emits workload identity rejection counters, SAME_NAME pairing metrics,
  deployment-source guard deferral metrics, and structured logs via
  `internal/telemetry` and `pkg/log`.
- Publishes repo-workload and API-endpoint repo-path presence rows via
  `gpphase`.
