// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package recovery owns replay and refinalize operations for the facts-first
// write plane.
//
// "Recovery" here means replaying durable projector or reducer work items
// through the queue, not direct graph mutation. ReplayFailed resets failed
// work items back to pending for the requested stage; DrainBacklog is the safe
// dead-letter backlog drain that defaults to the transient retry_exhausted
// bucket, refuses manual-review (poison) classes sourced from the projector
// triage, and reports backlog depth before replaying so an operator can watch
// progress; Refinalize re-enqueues projector work so generations are projected
// again, for an explicit list of scopes or — with RefinalizeFilter.AllScopes —
// for every recoverable scope, which is how the graph is rebuilt from preserved
// Postgres facts after a restore or a graph-backend swap. An active scope is
// re-enqueued through its active generation and a failed scope with no active
// generation through its newest failed generation (#7116). RefinalizeResult.Skipped
// reports, by closed reason, each scope considered but not re-enqueued, so a
// partial rebuild is visible. Refinalize also clears
// the downstream dedup state for exactly those generations — succeeded reducer
// work, completed shared projection intents, graph projection phase rows,
// active relationship generations, and shared projection acceptance rows —
// because all five outlive a graph wipe and would otherwise tell the pipeline
// the work is already done, leaving the rebuild stuck at source-local structure.
// RefinalizeResult reports each of those five counts. RefinalizeResult.DeltaActive
// reports, by closed outcome (DeltaActiveOutcome*), each re-enqueued scope whose
// generation is a delta (#7797): a delta restores only its changed files onto a
// wiped graph, so those scopes stay incomplete until a full generation activates.
// LogDeltaActive writes the delta-active logs of a committed refinalize with a
// bounded WARN budget: DeltaActiveScopeSampleLimit per-scope WARN lines, the
// rest at INFO, and one summary WARN with the exact count per outcome.
// IsGitDefaultBranchScope is the shared predicate that decides which delta
// scopes a reindex watermark can force; the admin reindex route uses it too.
// DeltaActiveScopes.ReindexRequestsWritten reports the per-repository reindex
// watermarks the refinalize wrote for them, the reindex_requests_written field.
// ReplayCollectorGenerations
// marks collector generation
// commit failures for source-level replay when the failure happened before
// durable projector work items existed; the source collector resolves those
// rows after a later successful commit for the same scope. Collector generation
// replay requires a non-blank collector kind before the store is called.
// Every filter's Validate also bounds its inputs (#10203): at most 1000
// named scopes and a Limit in [0, 10000], with Limit 0 keeping each
// filter's existing unlimited or store-defaulted meaning.
//
// UnsafeReplayFailureClasses is the one source of the failure classes that must
// not be replayed blindly; the admin replay endpoint and the supply-chain impact
// holder fan-out both read it, and UnsafeReplayFailureClassGuidance maps each
// class to the operator guidance the admin refusal returns.
package recovery
