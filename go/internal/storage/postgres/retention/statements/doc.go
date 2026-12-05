// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package statements holds SQL text for the generation retention store in the
// parent postgres package. It has no logic and no imports: each exported
// constant is a statement the parent binds and runs in its own transaction.
//
// CandidateQuery selects prunable generations across the four per-class
// retention policies (deactivated, vuln_intel, failed, general) while
// preserving live_work (including pending rows for the failed class only,
// #12049), uncovered_writer, delta_base, active_generation_id, and
// synthetic-scope exclusions. TargetedCandidateLock re-locks the
// provisionally selected candidates in lockstep with CandidateQuery and
// re-checks uncovered_writer directly on the locked scope_generations row.
// LockAndRecheckCandidateWork then locks every candidate fact_work_items row
// in work_item_id COLLATE "C" order with FOR UPDATE NOWAIT and rechecks
// protected work status and the write-start marker in a fresh post-lock
// snapshot (#12049). FenceFailedGenerationForPredrain atomically transitions
// an eligible never-activated failed generation (and its terminal work rows)
// to superseded with superseded_at NULL inside the first predrain batch that
// commits an irreversible fact or supports deletion, fencing all replay and
// refinalize paths (#12049).
// PrescreenOwnRows counts own fact_records and supply_chain_impact_finding_supports
// rows per candidate generation before planning and predrain, and
// SupportsPredrainDelete deletes bounded batches of
// supply_chain_impact_finding_supports rows via the generation index and ctid
// Tid Scan before the prune transaction opens.
//
// The statements live here because the parent directory is over the dirgate
// cap (go/cmd/dirgate) and its retention files sit at the 500-line cap.
package statements
