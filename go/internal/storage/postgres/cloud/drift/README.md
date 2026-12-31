# storage/postgres/cloud/drift

`drift` owns the Postgres delta-aware Terraform drift overlay readers, the
config-state drift runtime/repository reopen trigger, the provider-neutral
multi-cloud runtime drift evidence loader, and the active drift-finding stores.

## Ownership boundary

- `overlay_tfstate.go`, `overlay_tfstate_reads.go` (`TerraformDriftOverlay`):
  delta-overlay backend canonical, state-key, discovery, and config readers
  executing over `facts/overlay` repeatable-read snapshots without importing
  root `storage/postgres`.
- `runtime_trigger.go` (`ConfigStateDriftRuntimeTrigger`): runtime
  `state_snapshot:*` activation enqueue and fingerprint-gated `repository`
  Terraform config reopen orchestration (`#5593`, `#12217`).
- `multi_cloud_runtime_evidence.go`, `multi_cloud_runtime_evidence_sql.go`,
  `multi_cloud_runtime_identity.go`
  (`PostgresMultiCloudRuntimeDriftEvidenceLoader`): canonical
  `cloud_resource_uid`-keyed join of observed AWS/GCP/Azure inventory, active
  Terraform state, and resolved Terraform config.
- `multi_cloud_runtime_findings.go`, `runtime_aggregate_findings.go`
  (`MultiCloudRuntimeDriftFindingStore`): bounded active-generation reads over
  `reducer_multi_cloud_runtime_drift_finding` and cross-provider reads merging
  `reducer_aws_cloud_runtime_drift_finding`.
- `terraform_config_state_findings.go`
  (`TerraformConfigStateDriftFindingStore`): bounded active-generation reads
  over `reducer_terraform_config_state_drift_finding`.

## Dependencies

Depends on `db`, `array`, `filters`, `aws/drift`, `facts/overlay`,
`facts/payload`, `queue/reducer`, `tfstate`, `wake`, `internal/pgshared`,
`facts`, `contract/*`, `tfstate`, `tfstate/resolver`, and `telemetry`.
Production code never imports the parent `storage/postgres` package.

## Telemetry

- `eshu_dp_terraform_drift_read_delta_union_total` (`read`, `outcome`) recorded
  by `TerraformDriftOverlay` via `facts/overlay`.
- `eshu_dp_terraform_backend_canonical_read_duration_seconds` (`read`,
  `caller`, `outcome`) recorded via `tfstate.RecordBackendRead`.
- `eshu_dp_config_state_drift_repo_reopen_outcomes_total`,
  `eshu_dp_reducer_requeue_total`, and
  `eshu_dp_correlation_drift_intents_enqueued_total` recorded by
  `ConfigStateDriftRuntimeTrigger`.
