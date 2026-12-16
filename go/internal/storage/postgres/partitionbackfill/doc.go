// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package partitionbackfill runs the resumable online backfill that copies
// live fact_records into migration 517's shadow LIST-partition parent and
// stamps fact_records_partition_shadow_ready_v1 once the shadow is indexed,
// delta-drained, and equivalence-verified (#11944 Stage 2B PR4a part 2).
//
// The shadow target resolves from current_schema(): on public it is
// eshu_partition_stage.fact_records (leaves fact_records_<family>), in any
// other schema it is <schema>.fact_records_partition_shadow (leaves
// fact_records_partition_shadow_<family>). A missing shadow parent fails
// closed (517 not applied), as does a live fact_records that is already
// partitioned (post-cutover without a marker is not a state the backfill
// can converge from).
//
// Phase order is copy -> indexes -> delta_drain -> validate_fks -> verify
// -> ready marker. Copy keyset-copies live rows into the shadow parent in
// bounded ON CONFLICT DO NOTHING batches. Indexes rebuilds every surviving
// live secondary index from pg_index plus pg_get_indexdef, parent-attached
// for the kind-less globals or leaf-local per owning family, then adds both
// outbound foreign keys NOT VALID under a bounded lock_timeout and ANALYZEs
// the parent. Delta_drain replays the SECURITY DEFINER trigger's
// fact_records_partition_delta rows against live truth (present rows
// upserted, absent rows deleted, so deletes never resurrect) and deletes
// exactly the seqs it replayed. Validate_fks runs VALIDATE CONSTRAINT on
// both foreign keys only after the drain reports zero pending deltas, so a
// parent scope or generation deleted mid-backfill can never wedge Phase 2
// with 23503; a validation that still hits 23503 routes back to delta_drain
// instead of failing. Verify compares live and shadow in bounded fact_id
// chunks by COUNT(*) plus deterministic row hash in a single snapshot, and
// stamps the ready marker only after an exhausted sweep meets zero pending
// deltas and zero tail shadow rows past the sweep cursor.
//
// Every work unit is one short transaction; concurrent passes converge
// through the progress-row FOR UPDATE and idempotent DDL/DML. Leadership
// serializes on advisory lock (5318, 11945), taken by the scheduled leader
// in go/cmd/reducer, never by the pass itself, so the pass stays
// MaxOpenConns=1-safe. The ready marker short-circuits the pass in one
// marker query with zero shadow scans.
package partitionbackfill
