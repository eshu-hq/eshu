// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package worker is the shared-projection substrate: the partition worker,
// runner, lease heartbeat, batch selection, readiness gating, and
// acceptance/repo-refresh machinery that every generic shared-projection
// domain (code_calls, repo_dependency, handles_route, runs_in, rationale,
// inheritance, sql_relationships, shell_exec, documentation, codeowners,
// submodule pins, workload_dependency, deployable_unit_edges) is drained
// through (issue #6061).
//
// [ProcessPartitionOnce] is the entry point one partition cycle runs: claim
// the partition lease, [SelectPartitionBatch] a batch of ready intents,
// retract/write their canonical edges through the caller-supplied
// [sharedintent.EdgeWriter], mark the batch completed, release the lease.
// [Runner] loops [ProcessPartitionOnce] across every domain
// and partition, sequentially or with a bounded worker pool.
//
// # Why this is a leaf
//
// Before this package existed, this machinery lived in the reducer root
// beside the domain families that need it, so a family that wanted the
// generic worker (or a symbol it exported) had to import the root — and the
// root imports the families. That is the import cycle issue #6061 keeps
// running into: 23-plus domains and the dedicated projection runners
// (code-call and repo-dependency) depend on this substrate, and none of them could become a subpackage while it
// stayed in the same package as the families it drains.
//
// This package therefore holds the worker's concurrency core: partition
// selection and dedup, lease claim/heartbeat/release, readiness and
// property-keyed presence gating, the repo-wide-retract fence, and the
// runner's config/telemetry. It depends on the already-hoisted leaves
// [sharedintent] (intent row shape, ports, pure row/partition helpers),
// [gpphase] (readiness phase/keyspace vocabulary, presence-key derivations),
// and [contract] (the Domain* constants the shared-projection domain list and
// readiness-phase mapping read), plus internal/reducer/payloadcore,
// internal/reducer/inheritance (one evidence-source constant),
// internal/cpubudget, internal/telemetry, and the standard library — and it
// must never import the reducer root.
//
// # Superseded generations
//
// [SupersededGenerationReader] is an optional port on the [IntentReader]. When
// implemented, [SelectPartitionBatch] drains, as stale (#7121), only the
// intents the readiness gate blocks whose scope generation is superseded and
// has no in-flight producer: the reader reports a generation only when no work
// item or durable phase-repair row of that generation can still publish the
// prerequisite phase row, so the phase never publishes. A producer already
// running when the successor activated (reducer claimed/running, a projector
// pending/retrying/claimed/running item, or a live graph_projection_phase_repair_queue
// row) defers the drain to a later pass: if it publishes the row is ready and
// projects, if it ends without publishing the row drains. Readiness is re-read
// for the rows about to drain after the lookup, so a producer that publishes
// between the first readiness read and the lookup keeps its row. This holds
// for every gated domain the shared runner serves, by [ReadinessPhase]:
// runs_in and handles_route (workload_materialization), invokes_cloud_action,
// inheritance_edges, sql_relationships, shell_exec and rationale_edges
// (canonical_nodes), documentation_edges (semantic_nodes); code_calls selects
// through its own runner and is not drained. Ready and terminal rows on a
// superseded generation are not drained and still project, because a delta
// successor generation would never re-emit their edge. Accepted residuals that
// can still lose an edge, tracked in #7130 except the first: a reducer claim whose
// snapshot predates the successor's activation committing after the lookup,
// admin projector replay of a superseded generation, and Ack re-activating a
// superseded generation. Deferred rows stay in the blocked metrics. The subset is reported as
// [PartitionBatchResult].SupersededGenerationCount and
// [PartitionProcessResult].SupersededGenerationIntents, and recorded on
// eshu_dp_shared_projection_stale_intents_total with reason
// generation_superseded ([StaleReasonGenerationSuperseded]).
//
// # Who calls this package
//
// The code-call projection runner (code/call/projection) imports this
// package directly. The repo-dependency projection runner and the
// shared-projection edge-materialization handlers still live in the
// reducer root.
//
// Most of the root's own test files (and one production file,
// repo_dependency_projection_concurrency_proof.go) call this package's
// exported surface directly — [ReadinessPhase], [ReadinessKeyspace],
// [FilterRowsByReadiness], [SelectPartitionBatch], [RowUsesRefreshFence],
// [PlanRepoWideRetractWork], and [GraphProjectionPhaseKeyForRow] — rather
// than through a root forwarder: those forwarders had no caller outside
// the reducer root's own tests, so the H5 root-remnant fold (issue #6061
// decision D12) deleted them instead of keeping them as compat entries.
//
// The root keeps aliases and forwarders under their original, pre-#6061
// exported spellings only for the names that still have a caller outside
// this package's own tests: SharedProjectionRunner ([Runner]),
// SharedProjectionRunnerConfig ([RunnerConfig]),
// DefaultSharedProjectionLeaseOwnerPrefix ([DefaultLeaseOwnerPrefix]),
// LoadSharedProjectionConfig ([LoadConfig]), PartitionProcessorConfig,
// PartitionProcessResult, ProcessPartitionOnce,
// SharedProjectionPartitionCandidateReader ([PartitionCandidateReader]),
// SharedProjectionUnhashedCandidateReader ([UnhashedCandidateReader]),
// LatestIntentsByRepoAndPartition, FilterAuthoritativeIntents,
// FirstProjectionLookup, sharedAcceptanceLookupEvent
// ([AcceptanceLookupEvent]), sharedAcceptanceTelemetry
// ([AcceptanceTelemetry]), the unexported default* constants (aliased to
// [DefaultBatchLimit], [DefaultPollInterval], [DefaultEvidenceSource]),
// and sharedProjectionDomains (copied from [Domains]'s result once at
// init, since Go has no cross-package var/const alias).
//
// # Naming
//
// This package's own exported surface drops the Shared/SharedProjection
// prefix that stuttered against its own intents/shared/worker path (e.g.
// [Runner] not SharedProjectionRunner, [IntentReader] not SharedIntentReader,
// [RecordStepDurations] not RecordSharedProjectionStepDurations). The three
// names kept as-is — [LatestIntentsByRepoAndPartition],
// [FilterAuthoritativeIntents], and repair.Repairer in the sibling
// intents/phase/repair package — do not stutter against this path and are
// unchanged. The root spellings above are unaffected: they are the
// pre-existing public surface and stay byte-identical for every caller
// outside the reducer.
//
// The partition lease claim, heartbeat renewals, and release each run on a
// context that survives shutdown cancellation, bounded at 10s, so a stalled
// database can delay shutdown by up to 20s (10s claim + 10s release; #12560).
// ReleasePartitionLease begins its transaction on the release context, so
// its COMMIT is bounded too. Every claim error is followed by an
// owner-scoped release, because a claim can commit before it errors, and
// the heartbeat always stops before the release runs. A renewal still in
// flight when the heartbeat stops runs to completion. If it returns an
// error, the error is logged once at INFO ("dropped late partition lease
// renewal error after heartbeat stop", #12606) and otherwise dropped: no
// error class proves the lease was lost, and the cycle's release follows, so
// it is not counted as a missed heartbeat or returned from the cycle. If it
// is refused, the refusal is always reported, even after stop: a refusal
// means another owner holds the lease, so it is counted, logged at ERROR, and
// joined into the cycle's error.
package worker
