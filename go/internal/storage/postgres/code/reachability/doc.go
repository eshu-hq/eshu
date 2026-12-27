// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package reachabilitystore persists the reducer-materialized code
// reachable-set rows and root-kind verdicts the #5376/#5494 dead-code
// projection domain reads and writes.
//
// CodeReachabilityStore keys reachable-set rows and code_root_verdicts by
// active generation plus a per-repository completion watermark, so a
// standing lookup (ListLatestByEntities) serves dead-code reads without
// falling back to a compatibility scan over completed shared projection
// intents, and an empty reachable-set snapshot for a no-Ruby or
// zero-verdict repo still makes durable progress: ReplaceRepositoryRows
// always stamps the watermark, even when it writes zero rows. The watermark
// also carries CodeReachabilityVerdictSchemaEpoch so an upgraded deployment
// re-projects every already-indexed repo whose watermark predates the
// current verdict-schema epoch exactly once (LoadPendingCodeReachabilityInputs's
// upgrade-backfill predicate), without a watermark reset.
//
// LoadPendingCodeReachabilityInputs schedules active full and delta runs
// whose reducer materialization work items succeeded, have zero pending
// code_calls or inheritance_edges intents, and are not permanently
// unresolvable legacy unfenced non-incremental deltas (ReachabilityRunGateSQL),
// paginating past refused delta candidates via keyset continuation up to a
// 100-page safety cap (emitting a structured WARN log
// code_reachability.pending_scan_cap_reached if the cap is exhausted while
// more candidates remain).
// CompleteRunGateSQL keeps the stricter full-generation predicate
// (NOT generation.is_delta) unchanged for eshu-api's single-generation legacy
// incoming dead-code drift parity. For active delta candidates, the loader
// opens one READ ONLY REPEATABLE READ snapshot to re-verify the target
// generation is still active, resolve the cycle-safe lineage chain
// [F, D1, ..., Dk] (fenced commit-linked, legacy cumulative, or unfenced
// incremental filesystem), verify F against CompleteRunGateSQL and probe
// generation_retention_events for every superseded link, fold per-link intents
// after normalizing absolute and relative paths to canonical repo-relative
// form, and reconcile source and target liveness plus same-repo moved callees
// against content_entities (never rebinding cross-repo callees onto same-repo
// entities). Any missing, pruned, incomplete, superseded, cyclic, or
// over-depth lineage fails closed without returning a projection input or
// stamping a watermark, emits a structured WARN log, and notifies
// DeltaLoadObserver with DeltaLoadOutcomeBaseUnavailable. Each run's newest
// completed_at is read with one backward index-tip probe per traversed domain
// on shared_projection_intents_acceptance_completed_idx (#12926), which relies
// on migration 522's dependency statistics to stay priced above the
// acceptance_lookup_idx heap walk.
//
// LatestCompletedIntentTime is the #10870 idle cursor in front of that
// schedule: the newest completed_at across the two traversed domains, served
// by two backward LIMIT-1 index-only scans. The runner polls the cursor and
// runs the full schedule only when it moves (or the audit fires).
//
// The loader (LoadPendingCodeReachabilityInputs and its private per-repo
// readers) feeds codeintel.BuildCodeRootVerdicts the roots, Ruby class
// ancestry, and Rails route-fact snapshot it needs to confirm or downgrade a
// dead-code root, including the #5494 route-liveness extension that keeps a
// Rails controller action confirmed when the repo's own route surface
// cannot rule it reachable.
//
// This package must not import the parent internal/storage/postgres
// package from non-test code: leaves under storage/postgres must not depend
// on root (#6693). cmd/reducer constructs CodeReachabilityStore, and the
// applied DDL lives in the storage/postgres/migrations package. One live
// test (code_reachability_upgrade_backfill_live_test.go) stays in the
// parent postgres package because it defines per-test-suffix and live-DB
// helpers shared by unrelated root live tests; this package's own
// external route-liveness live test keeps its own copies of the same
// helpers rather than depend on that root file's test-only symbols, which
// Go does not expose across package boundaries.
package reachabilitystore
