// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package targeted owns the partition-scoped deferred relationship maintenance
// pass (#7584, updated in #11942 Stage 2B Option 2A and #12941). It discovers
// the owed partition closure under the current repository catalog (streaming
// inbound facts one (scope_id, generation_id) partition at a time through
// backfill.StreamAnchorScopedRelationshipFactsByPartition with per-partition
// byte-budget enforcement), writes evidence in
// bounded repository batches, publishes readiness, stamps memos solely for
// contributing affected partitions, and reopens succeeded reducer work in one
// transaction (`deployable_unit_correlation`, `workload_materialization`,
// `service_catalog_correlation`, `container_image_identity`, and
// `aws_cloud_runtime_drift` via derived partition-scoped changed-evidence
// listings). It records maintenance reopen owed rows before it publishes any
// memo row and clears the ones its reopen replays (#11728). The parent supplies
// phase, queue, memo, and owed-row collaborators.
//
// Terraform remote-state reads (#12701) join the closure in both directions.
// The pass loads the canonical index once through backfill.Store's required
// LoadTerraformRemoteState port (config validation rejects nil). A read whose
// reader is owed resolves forward; a read whose owning repository is owed
// pulls the reader's active partition into the closure as a source, so the
// evidence is written under the reader's generation and its memo hit is
// un-skipped and reopened. The closure loads the partition the index observed
// a read in, so a reader that advanced since the index load shows two
// generations of one scope to the snapshot and is skipped; a read observed in
// another generation than the one written under is refused. Evidence is
// emitted only for affected readers, and the result reports it as
// RemoteStateEvidenceFacts.
//
// Retraction (#12724) widens the reverse closure in two ways. A reader whose
// key has more than one owner joins when any of those owners is owed, so an
// ambiguity retracts its old edge. A reader whose stored remote-state evidence,
// under the generation the index observed it in, targets an owed repository
// joins too (loadStoredRemoteStateReaders), so a dropped or moved key retracts
// even though the current index no longer links the two. The pass plans
// remote-state retraction for affected readers only.
//
// Terraform module-source retraction (#13678) is gated on catalog anchors
// (`hasAnchors`) and runs only for `closure.load` partitions whose source
// facts loaded in full, excluding budget-parked partitions and partitions
// skipped by the fact loader's own memo gate (`loadSkipped`, kept separate
// from the reopen skip set so a secondary memo-lookup failure over
// `affected \ load` cannot drop a loader memo-hit exclusion). Stale
// `TERRAFORM_MODULE_SOURCE` `USES_MODULE` rows outside the partition's current
// discovered set are deleted under the batch lock, counted as changed so
// `deployment_mapping` reopens, and recorded on
// `eshu_dp_relationship_generation_retractions_total{kind="terraform_module_source_evidence_deleted"}`.
//
// An oversized partition parks alone (#11536). When a closure or main fact
// load breaches the fact-load budget on one partition (a streaming
// byte-budget breach or the deferred loader's statement timeout, both on
// the backfill budget sentinel), the pass avoids re-querying it, drops
// that scope from its snapshot, skip-set, and reopen/owed-clear target
// list, reports it in TargetedMaintenanceResult.Parked, and commits its
// healthy closure siblings normally. Only when a parked partition is
// itself owed does the pass refuse, with
// ErrTargetedMaintenanceFactLoadBudgetExceeded, so the consumer holds
// (obligation reason fact_load_budget_exceeded) at lease cadence; every
// other load error stays fatal as before.
package targeted
