# tfstate Drift Tier-2 E2E Fixture

Fixture corpus for Terraform config-vs-state drift Tier-2 E2E verification
(the legacy Compose wrapper script was retired in `#13372`).

Tier 1 at `../tfstate_drift/` seeds Postgres facts directly. Tier 2 starts from
Terraform backend facts, then runs workflow planning, `collector-terraform-state`,
MinIO-hosted state files, Phase 3.5 enqueue, and the same
`config_state_drift` reducer.

## File Map

| Path | Purpose |
| --- | --- |
| `repos/drift-a-tf-config/main.tf` | Bucket A config: backend only. |
| `repos/drift-b-tf-config/main.tf` | Bucket B config: declares `aws_s3_bucket.declared`. |
| `repos/drift-d-tf-config-a/main.tf` | Bucket D config repo A: same backend as repo B. |
| `repos/drift-d-tf-config-b/main.tf` | Bucket D config repo B: same backend as repo A. |
| `repos/drift-e-tf-config/main.tf` | Bucket E config: declares `aws_s3_bucket.logs` with SSE `AES256`. |
| `state/drift-a.tfstate` | Bucket A state: carries `aws_s3_bucket.unmanaged`. |
| `state/drift-b.tfstate` | Bucket B state: zero resources. |
| `state/drift-d.tfstate` | Bucket D state: present but rejected before read because ownership is ambiguous. |
| `state/drift-e.tfstate` | Bucket E state: `aws_s3_bucket.logs` with SSE `aws:kms`. |
| `minio-init.sh` | Bucket creation plus object upload for the compose overlay. |

## Expected Truth

- Bucket A emits `added_in_state`.
- Bucket B emits `added_in_config`.
- Bucket D emits `ambiguous_backend_owner` and no drift counter.
- Bucket E emits `attribute_drift`.
- Buckets C (`removed_from_state`) and F (`removed_from_config`) need two
  collector generations and live in `v25/`.

The verifier starts the compose overlay, waits for `config_state_drift` drain,
checks drift counters, and checks the ambiguous-owner log.

The `.tfstate` files are hand-written. They must keep the fields read by the
streaming parser: `version`, `lineage`, `serial`, and
`resources[].instances[].attributes`. Locator-hash rules are inherited from
the Tier-1 fixture.
