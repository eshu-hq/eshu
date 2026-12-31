# storage/postgres/cloud/evidence

`evidence` owns the Postgres read-only evidence loaders for the
`cloud_inventory_admission` reducer domain and the global liveness probes for
`CloudResource` and EC2 instance retraction.

## Ownership boundary

- `inventory.go`, `inventory_sql.go`, `inventory_identity_decode.go`,
  `inventory_gcp_project_id.go`, `inventory_allowlists.go`
  (`PostgresCloudInventoryEvidenceLoader`): bounded generation-scoped reads of
  AWS, GCP, Azure, and Cloudflare inventory facts, closed attribute allowlists,
  typed AWS/Azure identity decode, and optional Terraform state/config origin
  enrichment.
- `tag.go`, `tag_sql.go`, `factschema_decode_tag.go`
  (`PostgresCloudTagEvidenceLoader`): bounded GCP/Azure tag-observation
  fingerprint reads decoded through `sdk/go/factschema`.
- `identity_policy.go`, `identity_policy_sql.go`
  (`PostgresCloudIdentityPolicyEvidenceLoader`): bounded Azure identity/policy
  fingerprint reads without raw principal GUIDs or assignment scopes.
- `resource_change.go`, `resource_change_sql.go`
  (`PostgresCloudResourceChangeEvidenceLoader`): bounded additive Azure
  resource-change freshness reads.
- `resource_liveness.go` (`CloudAdmissionDrainFilter`,
  `RequireCloudAdmissionDrainedForScope`, `LiveAdmissionCloudUIDsForScope`,
  `LiveEC2PostureUIDs`): scoped admission-drain fence and global active-generation
  liveness probes for graph node retraction.

## Dependencies

Depends on `db`, `aws/drift`, `cloud/drift`, `tfstate`, `facts`, `facts/cloud`,
`facts/payload`, `internal/pgshared`, `contract/cloud/*`, `contract/drift/cloud`,
`security/redact/uri`, `telemetry`, and `sdk/go/factschema`. Production code
never imports the parent `storage/postgres` package.

## Telemetry

Loader queries carry `db.WithQuerySummary` read labels and emit bounded WARN
skip diagnostics with safe resource fields on decode failures. Query durations
are recorded by the caller's `InstrumentedDB`.
