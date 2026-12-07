# storage/postgres/retention/statements

SQL text for the generation retention store in `storage/postgres`. The
package has no logic and imports nothing. The parent package binds and runs
each statement.

## Contents

| Constant | Used by | What it does |
| --- | --- | --- |
| `CandidateQuery` | `generation_retention_sql.go` (as `generationRetentionCandidateQuery`) | Selects prunable generations oldest-first across the four retention classes (`deactivated`, `vuln_intel`, `failed`, `general`) while excluding `live_work` (including `pending` rows for the `failed` class only, #12049), `uncovered_writer`, `delta_base`, `active_generation_id`, and synthetic scopes. |
| `TargetedCandidateLock` | `generation_retention_relock.go` (as `generationRetentionTargetedCandidateQuery`) | Re-locks the provisionally selected candidates `FOR UPDATE OF generation, scope SKIP LOCKED`, in `(scope_id, generation_id)` order, and re-checks per-class eligibility, failed-class `pending` work (#12049), uncovered-writer coverage directly on the locked `generation` row (#7903, #12049), delta-base protection (#7802) and the same-SHA exemption (#7981) at lock time. |
| `LockAndRecheckCandidateWork` | `generation_retention_relock.go`, `generation_retention_chunk_predrain_batch.go` | Locks every `fact_work_items` row of the relocked candidates in `work_item_id COLLATE "C"` order (#8261) with `FOR UPDATE NOWAIT` (weakened to `FOR NO KEY UPDATE NOWAIT` in predrain) and rechecks protected work status and the write-start marker in a fresh post-lock snapshot before row counting or deletion (#12049). |
| `PrescreenOwnRows` | `generation_retention_events.go` (as `generationRetentionPrescreenQuery`) | Counts own `fact_records` plus `supply_chain_impact_finding_supports` rows per candidate generation unlocked before row-limit planning and pre-Begin predrain. |
| `SupportsPredrainDelete` | `generation_retention_chunk_predrain_batch.go` | Deletes one bounded committed batch of `supply_chain_impact_finding_supports` rows for a generation via `supply_chain_impact_finding_supports_generation_idx` and a `ctid` Tid Scan before the prune transaction opens. |
| `DeleteTerraformProviderDeclarationsForGenerations` | `generation_retention_sql.go` (`deleteTerraformProviderDeclarationsForGenerationsQuery`) | Deletes `terraform_provider_declarations` rows for pruned generations via `terraform_provider_declarations_generation_idx` (#12225). |
| `DeleteTerraformModuleDeclarationsForGenerations` | `generation_retention_sql.go` (`deleteTerraformModuleDeclarationsForGenerationsQuery`) | Deletes `terraform_module_declarations` rows for pruned generations via `terraform_module_declarations_generation_idx` (#12225). |

## Why it is a separate package

The parent directory is over the dirgate cap (`go/cmd/dirgate`), so a new file
there needs a growth trailer, and its retention files sit at the 500-line cap.

## Changing a statement

`TargetedCandidateLock` must stay in lockstep with `CandidateQuery`. The
parent's tests read both through forwarding constants: the hard ceiling,
same-SHA, delta-base, per-class, and re-lock live tests. Run them after any edit.
