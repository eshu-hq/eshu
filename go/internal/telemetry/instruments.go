// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package telemetry provides pre-registered OTEL metric instruments for the
// Go data plane.
package telemetry //nolint:filelength // data registry; ~6000 lines of frozen eshu_dp_* instrument definitions. Tracked in audit § T11 and issue eshu-hq/eshu#3761. Splitting is a separate, non-trivial work item because the contract is reviewed as a single table.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime/debug"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// QueueObserver provides queue depth and age readings for observable gauges.
type QueueObserver interface {
	// QueueDepths returns the current depth of each queue by status.
	// Keys: queue name -> status (pending, in_flight, retrying) -> count.
	QueueDepths(ctx context.Context) (map[string]map[string]int64, error)

	// QueueOldestAge returns the age in seconds of the oldest item per queue.
	QueueOldestAge(ctx context.Context) (map[string]float64, error)
}

// SourceQueueObserver provides queue pressure grouped by bounded source system.
// Keys for SourceQueueDepths are queue name -> source_system -> status -> count.
// Keys for SourceQueueOldestAge are queue name -> source_system -> age seconds.
type SourceQueueObserver interface {
	SourceQueueDepths(ctx context.Context) (map[string]map[string]map[string]int64, error)
	SourceQueueOldestAge(ctx context.Context) (map[string]map[string]float64, error)
}

// ProjectorClaimInvariantObserver reports the projector claim's scope-fence
// invariants (#7115). A QueueObserver that also implements it gets the
// eshu_dp_projector_scopes_multiple_live_leases and
// eshu_dp_projector_scopes_missing_claim_fence gauges on the same collection
// cadence as the queue depth gauges.
type ProjectorClaimInvariantObserver interface {
	// ProjectorScopesWithMultipleLiveLeases returns how many scopes currently
	// hold more than one unexpired claimed or running projector lease. The
	// projector claim's scope fence keeps this at zero; any other value means
	// two workers are projecting the same scope at once.
	ProjectorScopesWithMultipleLiveLeases(ctx context.Context) (int64, error)
	// ProjectorScopesMissingClaimFence returns how many scopes have claimable
	// projector work but no projector_scope_claim_fences row. The claim
	// inner-joins that row, so such a scope is silently unclaimable; the
	// ingestion_scopes insert trigger and the migration backfill keep this at
	// zero.
	ProjectorScopesMissingClaimFence(ctx context.Context) (int64, error)
}

// ProjectorMarkedWriteObserver reports the age of the oldest outstanding
// projector graph write (#7471). A QueueObserver that also implements it gets
// the eshu_dp_projector_marked_write_oldest_age_seconds gauge on the same
// collection cadence as the queue depth gauges.
type ProjectorMarkedWriteObserver interface {
	// ProjectorMarkedWriteOldestAge returns the age in seconds of the oldest
	// set projection_write_started_at marker on a non-terminal generation with
	// open projector work. A hung graph write with a live heartbeat keeps its
	// marker and its claimed row, so the age grows without bound; zero means
	// no marked write is outstanding.
	ProjectorMarkedWriteOldestAge(ctx context.Context) (float64, error)
}

// ReducerClaimedExpiredObserver reports the reducer reclaim backlog
// (#10865): how many reducer work items sit on an expired claimed or running
// lease, and the age of the oldest such lease. A QueueObserver that also
// implements it gets the eshu_dp_reducer_claimed_expired and
// eshu_dp_reducer_claimed_expired_oldest_age_seconds gauges on the same
// collection cadence as the queue depth gauges.
type ReducerClaimedExpiredObserver interface {
	// ReducerClaimedExpiredCounts returns how many reducer work items hold
	// an expired claimed or running lease and the age in seconds of the
	// oldest such lease. Zero/zero means no reclaim backlog is outstanding;
	// the counted rows are the expired-lease rows the claim floats first
	// (a claimed row with no lease stamped is excluded, and counted rows
	// can still wait behind claim gates).
	ReducerClaimedExpiredCounts(ctx context.Context) (count int64, oldestAgeSeconds float64, err error)
}

// ReducerLeaseOrphanObserver reports the reducer lease-mirror orphan residue
// (#11081): lease rows whose main row is missing or no longer live. A
// QueueObserver that also implements it gets the
// eshu_dp_reducer_lease_orphan_rows gauge on the same collection cadence as
// the queue depth gauges. Brief blips from expired-awaiting-reclaim are
// expected; a sustained nonzero value means a hold-end leaked its lease
// clear or version-skewed writers are still active.
type ReducerLeaseOrphanObserver interface {
	// ReducerLeaseOrphanRows returns how many stage='reducer' lease rows
	// fail the claim-time liveness definition: no matching live main row
	// (same work item, claimed/running, unexpired, same owner and
	// last_attempt_at). Zero means no residue is outstanding.
	ReducerLeaseOrphanRows(ctx context.Context) (int64, error)
}

// CorpusFenceObserver reports the state of the global relationship
// completeness fence that defers the correlation consumers (#8247): how many
// active scopes hold it, how many consumers are deferred on
// resolution-not-ready per domain, and the age of the oldest deferred
// consumer per domain. Domain keys are a closed set fixed by the observer
// query (the fence consumers), never raw scope identifiers.
type CorpusFenceObserver interface {
	// CorpusFenceCounts returns the fence-holder count, deferred consumer
	// counts by domain, and oldest deferred age in seconds by domain, all
	// from one statement snapshot.
	CorpusFenceCounts(ctx context.Context) (holders int64, deferredByDomain map[string]int64, oldestAgeSecondsByDomain map[string]float64, err error)
}

// WorkflowFamilyQueueDepthObserver provides outstanding claim-aware collector
// queue depth grouped by collector family and status, backing the per-family
// queue-depth gauge. Keys: collector_kind -> source_system -> status -> count.
// It is intentionally separate from QueueObserver so existing implementers are
// not forced to provide it.
type WorkflowFamilyQueueDepthObserver interface {
	WorkflowFamilyQueueDepths(ctx context.Context) (map[string]map[string]map[string]int64, error)
}

// WorkflowFairnessTopKeys bounds the per-family key series on the fairness
// depth gauge. The observer enforces it in SQL; the gauge never sees an
// unbounded key set.
const WorkflowFairnessTopKeys = 10

// WorkflowFairnessFamilyDepth is the pending-depth picture for one
// (collector_kind, collector_instance_id): the distinct pending key count
// (the denominator of the round-robin wait bound) and the top keys by
// pending depth (what separates "one account is enormous" from
// "everything is behind").
type WorkflowFairnessFamilyDepth struct {
	DistinctKeys int64
	Top          []WorkflowFairnessKeyPending
}

// WorkflowFairnessKeyPending is one top key's pending depth.
type WorkflowFairnessKeyPending struct {
	Key     string
	Pending int64
}

// WorkflowFairnessKeyDepthObserver provides pending fairness-key depth
// grouped by collector family, backing the fairness depth and key-count
// gauges. Keys: collector_kind -> collector_instance_id -> family depth.
// It is intentionally separate from WorkflowFamilyQueueDepthObserver so
// existing implementers are not forced to provide it.
type WorkflowFairnessKeyDepthObserver interface {
	WorkflowFairnessKeyDepths(ctx context.Context) (map[string]map[string]WorkflowFairnessFamilyDepth, error)
}

// WorkerObserver provides active worker counts for observable gauges.
type WorkerObserver interface {
	// ActiveWorkers returns the current active count per worker pool.
	ActiveWorkers(ctx context.Context) (map[string]int64, error)
}

// AcceptanceObserver provides shared acceptance row counts for observable
// gauges.
type AcceptanceObserver interface {
	// AcceptanceRowCount returns the number of durable shared acceptance rows.
	AcceptanceRowCount(ctx context.Context) (int64, error)
}

// GraphOrphanObserver provides bounded graph orphan counts by node label.
type GraphOrphanObserver interface {
	// GraphOrphanNodeCounts returns current zero-relationship node counts keyed
	// by a closed graph label such as Repository, Platform, or EvidenceArtifact.
	GraphOrphanNodeCounts(ctx context.Context) (map[string]int64, error)
}

// ActiveGenerationAgeObserver provides bounded active-generation counts keyed by
// a closed activation-age bucket (fresh, aging, draining, stuck). The stuck
// bucket is the operator alarm signal that generations are wedging; draining
// counts blocked generations whose shared-intent domain queues are still
// progressing inside the liveness progress window (#7265).
type ActiveGenerationAgeObserver interface {
	// ActiveGenerationsByAge returns current active generation counts keyed by a
	// closed age bucket. Implementations must never key by raw scope or
	// generation identifiers.
	ActiveGenerationsByAge(ctx context.Context) (map[string]int64, error)
}

// PoisonLivenessObserver provides the current dead-letter/poison class size:
// fact_work_items rows whose status is 'dead_letter' with no strictly-newer
// scope_generations row for the same scope (#4740). This is the class the
// generation-liveness ActiveGenerationAgeObserver above does not reach — a
// poison scope's newest generation is not 'active' (it is 'failed'), so it
// never appears in the fresh/aging/draining/stuck buckets at all.
type PoisonLivenessObserver interface {
	// PoisonDeadLetterCounts returns the current poison-class scope count, item
	// count, and the oldest item's age in seconds. Implementations must never
	// key or label by raw scope, generation, or work-item identifiers.
	PoisonDeadLetterCounts(ctx context.Context) (scopes int64, items int64, oldestAgeSeconds float64, err error)
}

// AWSClaimConcurrencyObserver provides active AWS claim counts by account.
type AWSClaimConcurrencyObserver interface {
	// AWSClaimConcurrency returns active claim counts keyed by AWS account ID.
	AWSClaimConcurrency(ctx context.Context) (map[string]int64, error)
}

// EdgesBySourceToolObserver provides bounded edge counts keyed by source_tool.
// Implementations must never include raw property values that are not members
// of the sourcetool canonical vocabulary; values outside the set are coerced
// to "unknown" before the label reaches the metric.
type EdgesBySourceToolObserver interface {
	// EdgesBySourceTool returns current graph edge counts keyed by the
	// bounded source_tool label. Only edges where source_tool IS NOT NULL
	// are counted. The returned map must have a cardinality bounded by the
	// closed sourcetool.Canonical set plus "unknown".
	EdgesBySourceTool(ctx context.Context) (map[string]int64, error)
}

// FilesByLanguageObserver provides bounded File node counts keyed by language.
// Implementations must only include non-empty language values; the language
// property is written by the parser registry, which is already bounded.
type FilesByLanguageObserver interface {
	// FilesByLanguage returns current File node counts keyed by language.
	// Only File nodes where language IS NOT NULL are counted.
	FilesByLanguage(ctx context.Context) (map[string]int64, error)
}

// Instruments holds all pre-registered OTEL metric instruments for the Go
// data plane. All instruments use the eshu_dp_ prefix to differentiate from
// Python eshu_ metrics.
type Instruments struct {
	// Counters track cumulative totals
	FactsEmitted              metric.Int64Counter
	FactsCommitted            metric.Int64Counter
	ProjectionsCompleted      metric.Int64Counter
	ReducerIntentsEnqueued    metric.Int64Counter
	ReducerAdmissionDeferrals metric.Int64Counter
	// ReducerAdmissionSourceConsultFailures counts per-source backpressure
	// consults the admission writer could not read (#10882): the group is
	// admitted, never dead-lettered, so an unreadable signal stays visible
	// without becoming pacing. Labeled by source_system (a bounded set of
	// collector kinds).
	ReducerAdmissionSourceConsultFailures metric.Int64Counter
	// ReducerAdmissionSourceConsultDuration records the wall time of one
	// per-source backpressure consult (#10882): the signal read or cache hit,
	// the latch read, and any latch write. Registered by
	// registerSourceConsultInstruments.
	ReducerAdmissionSourceConsultDuration metric.Float64Histogram
	ReducerExecutions                     metric.Int64Counter
	// ReducerHeartbeatMissed counts reducer lease heartbeat failures, whether
	// from the immediate pre-heartbeat emitted at claim time (#4447) or a
	// later periodic tick. Labeled by domain only (a bounded closed set). A
	// non-zero rate means a worker's lease heartbeat could not reach the
	// lease store and the intent's lease may be reclaimed and re-executed by
	// another worker.
	ReducerHeartbeatMissed metric.Int64Counter
	// ReducerHandlerAbandoned counts reducer intents whose handler never
	// returned before shutdown arrived, so the worker stopped the lease
	// heartbeat and failed the intent for retry (#8211). Labeled by domain
	// only (a bounded closed set). A non-zero rate means handlers are
	// wedging past process shutdown instead of observing their context.
	ReducerHandlerAbandoned metric.Int64Counter
	// ReducerHandlerTimedOut counts reducer intents whose handler never
	// returned before its configured per-domain bound expired, so the
	// worker stopped the lease heartbeat and failed the intent for retry
	// with the counting reducer_handler_timeout class (#10866). Labeled by
	// domain only (a bounded closed set). A non-zero rate means bound
	// pressure: handlers run longer than the configured bound, so either
	// the work genuinely needs longer (raise the bound) or the handler is
	// wedging (fix cancellation or split the work). Handlers that return at
	// the bound instead of abandoning also count here, and additionally
	// record their duration on ReducerHandlerDuration.
	ReducerHandlerTimedOut metric.Int64Counter
	// ReducerHandlerTimeoutSeconds exports the configured per-domain handler
	// bound in seconds for every known domain, so an alert can compare the
	// live execution age against the bound that applies to it (#10866).
	// Zero means unbounded. The value is operator configuration, not a
	// measurement; it changes only on redeploy.
	ReducerHandlerTimeoutSeconds metric.Float64ObservableGauge
	// ProjectorRetrySurge counts every projector work-item retry scheduled
	// via ProjectorQueue.Fail's retry path (#4450), labeled by failure_class
	// only (a bounded closed set from queuestore.QueueFailureMetadata/
	// DeadLetterTriageMetadata classification — never by scope_id or
	// generation_id). Retries now
	// carry exponential backoff plus jitter instead of a fixed delay, so a
	// burst of same-instant failures no longer reconverges on one
	// visible_at and starves new work. An operator can graph this
	// counter's rate by failure_class to spot a genuine retry surge (many
	// items failing the same way) independently of whether the spread
	// mitigation is working — the spread itself is not directly observable
	// from a counter and is proven by the deterministic backoff/jitter unit
	// tests instead.
	ProjectorRetrySurge metric.Int64Counter
	// ProjectorAdmissionWaitRetries counts projector work-item retries
	// scheduled for backpressure admission-timeout waits (#10671), when
	// Fail retries an admission-timeout failure against the dedicated
	// admission budget instead of the shared projection attempt budget.
	// Unlabeled by design: the per-item budget position is durable row
	// state (fact_work_items.admission_wait_attempts), queryable directly,
	// so a counter rate plus the row query gives the operator both the
	// pace of admission retries and which items approach the budget.
	ProjectorAdmissionWaitRetries metric.Int64Counter
	// ProjectorIdleWakes counts the times the first claim after the whole
	// projector process was idle woke its sleeping workers out of the idle poll
	// backoff (#11186). No labels: one series per process.
	ProjectorIdleWakes metric.Int64Counter

	// WorkWakeNotifications counts Postgres LISTEN/NOTIFY push-wake notifications
	// received by the dedicated unpooled WorkWakeListener (#11941), labeled by
	// closed stage ("projector" or "reducer").
	WorkWakeNotifications metric.Int64Counter
	// WorkWakeReconnects counts dedicated LISTEN/NOTIFY connection reconnects
	// after a drop or backend termination (#11941), labeled by closed stage
	// ("projector" or "reducer").
	WorkWakeReconnects metric.Int64Counter
	// WorkWakeFallbackPolls counts idle fallback poll wakes when the 2s-5s
	// safety-net timer expired without a push-wake notification (#11941),
	// labeled by closed stage ("projector" or "reducer").
	WorkWakeFallbackPolls metric.Int64Counter

	// ProjectorSourcePacedRetries counts projector work-item retries
	// scheduled because the batch's source was latched slowed and the
	// admission wait outlasted its bound (#10882). These retries spend no
	// attempt budget and never dead-letter. Unlabeled by design: the
	// per-item position is durable row state
	// (fact_work_items.source_paced_waits) and the per-source slowed state
	// already rides eshu_dp_reducer_admission_deferrals_total
	// {reason="source_behind"} plus the claim-pacing series, so the rate
	// here plus the row query shows how long items have been paced.
	ProjectorSourcePacedRetries metric.Int64Counter
	// ProjectorAckDeferrals counts projector Acks deferred because a
	// same-scope ingestion commit held the scope row (#6803), recorded by
	// projector.AckWhenScopeFree once per deferred Ack. The closed outcome
	// label says what the wait loop did next: retried (the loop went on to
	// renew the lease before another Ack; the renewal's own result lands in
	// eshu_dp_projector_ack_wait_seconds), abandoned
	// (DefaultAckWaitMaxRetries ran out), or shutdown (the worker context had
	// ended). A rising abandoned rate means a
	// scope row stayed locked for the whole bound and the item will be
	// re-projected after its lease expires.
	ProjectorAckDeferrals metric.Int64Counter
	// ProjectorAckWaitDuration records how long projector.AckWhenScopeFree
	// waited for a busy scope, from the first Ack attempt to the loop's exit,
	// only for Acks deferred at least once (#6803). The closed outcome label
	// is the terminal result: succeeded, abandoned, shutdown, superseded,
	// claim_lost, or failed. Acks that never waited record nothing, so the
	// distribution describes busy-scope waits rather than normal Ack latency.
	ProjectorAckWaitDuration metric.Float64Histogram
	// ProjectorWriteMarkerDeferrals counts projector write-marker attempts
	// deferred because a busy generation row held the lock (#7470), recorded
	// by projector.MarkProjectionWriteStarted once per deferred attempt. The
	// closed outcome label says what the wait loop did next: retried (the
	// loop ran the marker again), gave_up
	// (DefaultWriteMarkerMaxAttempts ran out), or shutdown (the worker
	// context had ended). A rising gave_up rate means a generation row
	// stayed locked for the whole bound and the item goes through the
	// queue's Fail path for a later retry.
	ProjectorWriteMarkerDeferrals metric.Int64Counter
	// ProjectorWriteMarkerWaitDuration records how long
	// projector.MarkProjectionWriteStarted waited for a busy generation row,
	// from the first marker attempt to the loop's exit, only for markers
	// deferred at least once (#7470). The closed outcome label is the
	// terminal result: written, gave_up, shutdown, superseded, claim_lost,
	// or failed. Markers that never waited record nothing, so the
	// distribution describes busy-generation waits rather than normal marker
	// latency.
	ProjectorWriteMarkerWaitDuration metric.Float64Histogram
	// ReducerRetrySurge counts every reducer intent retry scheduled via
	// ReducerQueue.failIntent's retry path (#4450), labeled by failure_class
	// only (a bounded closed set — the same self-classified or fallback
	// reducer_retryable class recorded on the row, never scope_id or
	// generation_id). Mirrors ProjectorRetrySurge: reducer retries now carry
	// exponential backoff plus jitter instead of a fixed delay, so a burst
	// of same-instant failures no longer reconverges on one visible_at.
	ReducerRetrySurge metric.Int64Counter
	// ReducerRequeueTotal counts every reducer queue row returned to an
	// outstanding state, labeled by closed-vocabulary requeue reason only
	// (#11615, the same bounded set as RequeueReason). No domain label: the
	// per-domain breakdown is a runbook SQL GROUP BY, and per-domain
	// execution counters already exist.
	ReducerRequeueTotal metric.Int64Counter
	// WorkflowRunTerminalDeadLetterBlocks counts workflow run completeness
	// reconciliations that terminated a run (blocked/failed, not left
	// wedged in reducer_converging) because a required graph-projection
	// phase's owning reducer domain had a genuinely terminal
	// fact_work_items dead-letter (#4459). Labeled by collector_kind and
	// domain only — both bounded closed sets — never by run_id, scope_id,
	// or generation_id. An operator alerting on this counter's rate can
	// distinguish "the pipeline is draining slowly" from "this run can
	// never converge on its own."
	WorkflowRunTerminalDeadLetterBlocks metric.Int64Counter
	// WorkflowRunUnknownTriggerSkips counts workflow runs skipped by
	// ReconcileWorkflowRuns because their trigger kind falls outside the
	// closed workflow.TriggerKind set (#10369). Unlabeled by design: the
	// trigger value comes from durable storage and is unbounded, so it
	// must never become a label value (the run_id and trigger text ride
	// on the WARN log instead). A nonzero rate means poison rows are
	// present: the pass keeps completing healthy runs, but an operator
	// should repair or remove the offending workflow_runs rows.
	WorkflowRunUnknownTriggerSkips metric.Int64Counter
	// WorkflowClaimQuotaExceeded counts claims that found eligible work but
	// granted nothing because the per-component generation quota blocked
	// them (#8471). Labeled by collector_kind and quota_kind (closed
	// contract.QuotaKind* set) — never by scope_id, which is unbounded
	// operator data. Lets an operator distinguish "throttled by quota"
	// from "slow".
	WorkflowClaimQuotaExceeded metric.Int64Counter
	// WorkflowClaimQuotaUnreadableFallback counts claims that took the
	// floor-rate fallback because the quota state was unreadable (#8471).
	// Labeled by collector_kind only. A nonzero rate means the quota
	// protection is degraded to the floor budget: healthy collectors keep
	// moving, but a runaway is no longer precisely bounded.
	WorkflowClaimQuotaUnreadableFallback metric.Int64Counter
	// WorkflowWorkItemsStatsAnalyze counts #9871 post-admission ANALYZE
	// (SKIP_LOCKED) runs on workflow_work_items by admission site (enqueue,
	// guarded, scanner) and outcome (analyzed, skipped, failed), once per
	// admission that reached the statistics gate with rows admitted.
	// Registered by registerWorkflowClaimStatsInstruments.
	WorkflowWorkItemsStatsAnalyze metric.Int64Counter
	SearchIndexMutations          metric.Int64Counter
	SearchIndexErrors             metric.Int64Counter
	CanonicalWrites               metric.Int64Counter
	SharedProjectionCycles        metric.Int64Counter
	// SharedProjectionIntentsCompleted counts shared-projection intents marked
	// completed per domain. Labeled by domain only (bounded: the
	// domain set is the fixed sharedProjectionDomains list). Never keyed by
	// intent_id, scope_id, or generation_id. Lets an operator derive per-domain
	// drain rate (completed/s) and — combined with an intent-emit counter —
	// pending depth per domain without a per-scrape table scan.
	SharedProjectionIntentsCompleted metric.Int64Counter
	SharedAcceptanceUpserts          metric.Int64Counter
	SharedAcceptanceLookupErrors     metric.Int64Counter
	// SharedAcceptanceStaleWrites counts shared-projection acceptance writes
	// the advance-only upsert guard rejected because the stored row already
	// carries a newer generation (#6679). Labeled by domain only (the bounded
	// reducer domain set). A non-zero rate means out-of-order or late
	// acceptance writers are racing; each skip kept the newer generation.
	SharedAcceptanceStaleWrites  metric.Int64Counter
	SharedProjectionStaleIntents metric.Int64Counter
	// SharedProjectionPartitionHeartbeatMissed counts shared-projection
	// partition lease heartbeat failures (#4449). Labeled by domain only (a
	// bounded closed set). A non-zero rate means a slow partition cycle's
	// lease heartbeat could not reach the lease store, risking reclaim and
	// double-write by another worker while the original holder is still
	// processing.
	SharedProjectionPartitionHeartbeatMissed metric.Int64Counter
	// SharedProjectionLeaseQuarantines counts fail-closed shard pauses after
	// an ambiguous, canceled, or lease-uncertain repo-dependency cycle. Labels
	// are domain and a bounded reason set; never repository or lease owner.
	SharedProjectionLeaseQuarantines metric.Int64Counter
	// SharedProjectionLaneBlocked counts shared-projection partition cycles
	// that a lane-wide gate held shut before any lease claim (#7133). Labels:
	// domain (code_calls, repo_dependency) and reason
	// (canonical_code_quiescence — some code scope's active generation has
	// not committed canonical nodes; reducer_graph_work_active — graph-writing
	// reducer work is still in flight on a local-authoritative profile). A
	// steady rate with no drop in pending intents is a wedged lane.
	SharedProjectionLaneBlocked metric.Int64Counter
	// SharedProjectionLaneBlockerCount is the number of scopes last seen
	// holding a lane-wide gate, sampled when a blocked episode starts, then
	// at a bounded interval, and set to zero on release (#7133). Labels:
	// domain and reason, as for SharedProjectionLaneBlocked. The scope ids
	// themselves are in the runner's "lane blocked" log line, never a label.
	SharedProjectionLaneBlockerCount metric.Int64Gauge
	// SharedProjectionLaneGateDuration records one lane-wide gate probe's
	// latency per successful gate consultation (#7166): every consultation
	// that produced an answer, open or held, so the gate's own cost is
	// visible even when the lane runs free. Labels: domain and reason, as
	// for SharedProjectionLaneBlocked. Emitted by the code-call and
	// repo-dependency poll loops only; the deployable-unit edge path has
	// no instruments handle and stays dark. Code-call cycles
	// short-circuited by active reducer-graph work return before the probe
	// and emit nothing, as do failed consultations.
	SharedProjectionLaneGateDuration metric.Float64Histogram
	// SharedProjectionPartitionVisits counts shared-projection partition
	// visits by domain and outcome (#7724). Every cell records exactly
	// one outcome per cycle (visited, backoff_skipped, lease_held,
	// error), so every non-skipped visit is one lease claim attempt: the
	// issue's idle-claim signal.
	SharedProjectionPartitionVisits metric.Int64Counter
	// SharedProjectionPartitionBackoff is the current per-partition
	// backoff delay by domain and partition_id (#7724). Zero means full
	// cadence; T_max means pinned. Bounded: 11 domains by 8 partitions.
	SharedProjectionPartitionBackoff metric.Float64Gauge
	// SharedProjectionCycleBackoff is the current global
	// shared-projection cycle backoff interval (#7724), sampled every
	// cycle (0 on productive ones: immediate re-poll, no wait) so it
	// never goes stale behind a drain.
	SharedProjectionCycleBackoff metric.Float64Gauge
	// CodeReachabilityProjectionCycles counts code-reachability projection
	// runner cycles by closed kind (probe_skip, probe_triggered_full,
	// audit_full, drain_full, productive). Registered by
	// registerCodeReachabilityIdle.
	CodeReachabilityProjectionCycles metric.Int64Counter
	// CodeReachabilityProjectionInputsFound counts projected inputs by the
	// closed trigger that surfaced them (probe, audit). Registered by
	// registerCodeReachabilityIdle.
	CodeReachabilityProjectionInputsFound metric.Int64Counter
	// CodeReachabilityProjectionBackoff is the current idle backoff delay
	// in seconds. Registered by registerCodeReachabilityIdle.
	CodeReachabilityProjectionBackoff metric.Float64Gauge
	// SharedProjectionPartitionsAtMaxBackoff counts partitions pinned at
	// T_max backoff, sampled each cycle (#7724).
	SharedProjectionPartitionsAtMaxBackoff metric.Int64Gauge
	// SharedProjectionPrefetchKeys counts distinct prefetch keys
	// submitted to the store by domain and kind (acceptance, readiness).
	// Readiness counts only queried keys; cache hits ride the
	// cache-hits counter (#7724).
	SharedProjectionPrefetchKeys metric.Int64Counter
	// SharedProjectionPrefetchQueries counts prefetch SQL queries by
	// domain and kind. Batched prefetches issue at most ceil(keys/1000)
	// (#7724).
	SharedProjectionPrefetchQueries metric.Int64Counter
	// SharedProjectionPrefetchRows counts prefetch rows returned
	// (found keys) by domain and kind (#7724).
	SharedProjectionPrefetchRows metric.Int64Counter
	// SharedProjectionPrefetchCacheHits counts readiness answers served
	// from the cross-round cache by domain and kind. Acceptance never
	// records hits: it is re-queried fresh every round (#7724).
	SharedProjectionPrefetchCacheHits metric.Int64Counter
	// SharedProjectionPrefetchDuration records prefetch store time by
	// domain and kind (#7724).
	SharedProjectionPrefetchDuration metric.Float64Histogram
	// SharedProjectionSelectionRounds counts selection widen rounds by
	// domain (#7724).
	SharedProjectionSelectionRounds  metric.Int64Counter
	GenerationRetentionPruned        metric.Int64Counter
	GenerationRetentionPrunedByClass metric.Int64Counter
	GenerationRetentionRowsPruned    metric.Int64Counter
	GenerationRetentionFailures      metric.Int64Counter
	GenerationRetentionSkipped       metric.Int64Counter
	// GenerationRetentionExpiredBlocked counts expired superseded
	// generations retained by a safety exception (#7585 PR3), by the closed
	// blocked reason (active_current, live_work, retrying, dependency_pin).
	// Only expired-but-blocked rows count: eligible rows need no attention
	// and scoped-out rows (uncovered #7472, delta-protected #7802) are
	// outside the verdict. No scope or generation identifier is ever a
	// label; identifiers ride span events and structured logs.
	GenerationRetentionExpiredBlocked metric.Int64Counter
	// GenerationRetentionExpiredReportDuration records one
	// expired-generations live-signal report read (#7585 PR3): the
	// lock-free SELECT plus the in-memory evaluation. One sample per
	// successful report, no labels.
	GenerationRetentionExpiredReportDuration metric.Float64Histogram
	// GenerationRetentionOverLimitBatches counts retention batches of one
	// generation admitted over BatchRowLimit by its changed-since ledger rows
	// (#7127); registered with the changed-since instruments. Since #10020
	// only ledger-alone overage on a lone batch reports; drainable
	// combined-over packs within the limit and reports 0
	// (arb-10020-batch-predrain-packing).
	GenerationRetentionOverLimitBatches metric.Int64Counter
	// Changed-since link writer (#7127 PR-3a, reducer/freshness/links). No
	// scope or generation identifier is ever a label; the per-link log line
	// carries them.
	//
	// ChangedSinceLinks counts link attempts by link_kind (root,
	// incremental, none) and outcome (linked, break, failed, poisoned, canceled).
	ChangedSinceLinks metric.Int64Counter
	// ChangedSinceAckJournal counts committed projector Acks that ran with the
	// changed-since journal on (#7127 PR-3b), by outcome: journaled (the Ack
	// wrote its activation row), exists (the generation already had one), and
	// gate_skipped (a journal pass held its key, so the Ack wrote nothing and
	// did not wait; the sweeper journals the generation later).
	ChangedSinceAckJournal metric.Int64Counter
	// ChangedSinceLinkRetries counts non-counting link outcomes by reason
	// (cursor_locked, generation_locked, generation_lock_timeout, slot_busy,
	// journal_busy); a journal pass that gives way on a generation lock counts
	// here too, and journal_busy counts a journal pass that skipped because a
	// projector Ack or another replica's pass held the journal key.
	ChangedSinceLinkRetries metric.Int64Counter
	// ChangedSinceLinkFailures counts counting link failures by
	// failure_class (statement_timeout, connection_lost, sql_error,
	// internal).
	ChangedSinceLinkFailures metric.Int64Counter
	// ChangedSinceChainBreaks counts chain breaks by reason
	// (pruned_before_link, delta_without_root, prior_mismatch,
	// overlay_unproven, link_poisoned, prior_pruned). Every reason but
	// prior_pruned advances the activation without a link; prior_pruned is
	// a rebase, which also writes a root link (#7127 PR-3e).
	ChangedSinceChainBreaks metric.Int64Counter
	// ChangedSinceLinkRetryingScopes and ChangedSinceLinkPoisonedScopes are
	// the fleet's scopes with a counted failure pending and with the
	// link_poisoned marker set, computed in SQL.
	ChangedSinceLinkRetryingScopes metric.Int64Gauge
	ChangedSinceLinkPoisonedScopes metric.Int64Gauge
	// ChangedSinceLinkBacklog is the number of activation rows above their
	// scope cursor, sampled once per runner cycle.
	ChangedSinceLinkBacklog metric.Int64Gauge
	// ChangedSinceLinkLag is the age in seconds of the oldest of them.
	ChangedSinceLinkLag metric.Float64Gauge
	// ChangedSinceStateBytes and ChangedSinceStateRows size the
	// changed_since_key_state table (rows are the planner estimate).
	ChangedSinceStateBytes metric.Int64Gauge
	ChangedSinceStateRows  metric.Int64Gauge
	// ChangedSinceDeltasBytes and ChangedSinceDeltasRows size the
	// changed_since_link_deltas table (rows are the planner estimate), which
	// generation retention bounds (#7127 ruling 7.5).
	ChangedSinceDeltasBytes metric.Int64Gauge
	ChangedSinceDeltasRows  metric.Int64Gauge
	// ChangedSinceLedgerOrphans is the orphan probe (#7127 PR-3e, arbiter
	// ruling arb-7127-3d C5) by kind: link (a link naming a pruned
	// generation or prior), activation (an activation of a pruned
	// generation) and bucket_group (bucket counts with no link). Sampled at
	// most once a minute; zero except briefly for a deleted scope.
	ChangedSinceLedgerOrphans metric.Int64Gauge
	// ChangedSinceLedgerReads counts changed-since read attempts with the
	// ledger-read switch on (#7127 PR-3c), by outcome: ledger_single (one
	// composed link served the window), ledger_chain (several composed
	// links served it), or fallback_<reason> (the legacy two-generation
	// diff answered; the wire contract is unchanged either way).
	ChangedSinceLedgerReads      metric.Int64Counter
	GenerationLivenessRecovered  metric.Int64Counter
	GenerationLivenessSuperseded metric.Int64Counter
	GenerationLivenessFailures   metric.Int64Counter
	// PoisonLivenessRecovered counts dead-letter/poison-class fact_work_items
	// rows re-enqueued to pending by the bounded poison-recovery sweep (#4740).
	// Only increments when the sweep's bounded auto-retry is enabled; the
	// stuck-gauge (PoisonDeadLetterScopes/Items) reports the class
	// independently of whether auto-retry is on.
	PoisonLivenessRecovered metric.Int64Counter
	// PoisonLivenessFailures counts poison-recovery sweep failures by bounded
	// reason (#4740).
	PoisonLivenessFailures metric.Int64Counter
	// WorkloadRepoEdgeRetractions counts stale DEFINES and repository-side
	// EXPOSES_ENDPOINT edges workload_materialization retracted on full
	// generations (#7285), by bounded write_phase. It is ordinary workload or
	// endpoint removal, kept off ReconciliationDriftRetractions, which means
	// collector disagreement.
	WorkloadRepoEdgeRetractions metric.Int64Counter
	WorkloadIdentityCollisions  metric.Int64Counter
	WorkloadIdentityRejected    metric.Int64Counter
	// WorkloadHandleResolutions counts #5385 handle-ladder outcomes on the
	// reducer surface, one point per resolved provider-asserted selector.
	// Labels: surface (bounded: reducer), outcome (bounded: exact,
	// unique_by_name, ambiguous, miss). A rising ambiguous count means a
	// collector must emit workload_repository_id.
	WorkloadHandleResolutions metric.Int64Counter
	// WorkloadLegacyRetirements counts name-only Workload nodes judged by an
	// executed /admin/retire-legacy-workloads request (#8795), one point per
	// node. Labels: outcome (bounded: deleted, blocked_has_instances,
	// blocked_no_twin, blocked_relationships). Dry runs record nothing.
	WorkloadLegacyRetirements metric.Int64Counter
	// GitRepoSyncFailures counts per-repository git sync operations (clone,
	// fetch, list_refs) that failed and were isolated to that one repository
	// for the cycle rather than aborting collection for the rest of the fleet
	// (#7001). Labels: operation (bounded: clone, fetch, list_refs).
	// Repository identity is never a label (unbounded cardinality); it stays
	// in the paired git_sync_failure log line.
	GitRepoSyncFailures    metric.Int64Counter
	DeltaBaselineFallbacks metric.Int64Counter
	// DeltaTouchedRatio records, per cumulative git delta sync (#8780), the
	// touched paths over the union base's tracked files. Labels: outcome
	// (bounded: delta, delta_exceeds_base_half). Repository identity and
	// commit SHAs never become labels.
	DeltaTouchedRatio metric.Float64Histogram
	// GitCommandDeadlineExceeded counts git commands the sync loop killed
	// because they ran past their per-command deadline (#8052). Labels:
	// operation (bounded: clone, fetch, ls_remote, resolve). One increment per
	// killed command; a shutdown cancel is never counted. Repository identity
	// stays in the paired git repository sync failed log line.
	GitCommandDeadlineExceeded metric.Int64Counter
	// GitCommandAttempts counts every attempt of a network git command the
	// sync loop ran, including the first (#8091). Labels: operation (clone,
	// fetch, ls_remote, resolve), host (the provider host), failure_class (the
	// closed class set, or none on success), outcome (success, retried,
	// failed). A shutdown cancel is never counted.
	GitCommandAttempts metric.Int64Counter
	// GitCommandRetries counts retries the loop started (#8091). Labels:
	// operation, host, failure_class (the class that caused the retry).
	GitCommandRetries metric.Int64Counter
	// GitCommandRetryBudgetExhausted counts failures that were retryable but
	// not retried because the per-sweep retry budget was spent (#8091). Label:
	// scope (closed: sweep).
	GitCommandRetryBudgetExhausted metric.Int64Counter
	// GitResolveCacheLookups counts Go-resolver lookups of a git provider host
	// for the per-host curloptResolve address cache (#8092). Labels: host (the
	// provider host), result (success, error, empty).
	GitResolveCacheLookups metric.Int64Counter
	// GitResolveCacheRefreshRequests counts address-refresh requests to the
	// cache (#8092). Labels: host, reason (initial, failure, periodic,
	// suppressed — a request inside the per-host minimum gap that started no
	// lookup).
	GitResolveCacheRefreshRequests metric.Int64Counter
	// GitResolveCacheFallback counts network git commands that ran without a
	// curloptResolve pin (#8092). Labels: host, reason (cache_empty,
	// proxy_set).
	GitResolveCacheFallback metric.Int64Counter
	// GitResolveCacheLookupDuration is the wall time of one cache lookup in
	// seconds (#8092). Labels: host, result.
	GitResolveCacheLookupDuration metric.Float64Histogram
	// GitHubAPIAttempts counts every attempt of a GitHub REST call the git
	// collector's discovery makes, including the first (#8084). Labels:
	// operation (list, mint), failure_class (none on success, else server_error,
	// rate_limited, client_error, decode, or a transport class), outcome
	// (success, retried, failed). A shutdown cancel is counted as failed with
	// its transport class.
	GitHubAPIAttempts metric.Int64Counter
	// GitHubAPIRetries counts retries the discovery call loop started (#8084).
	// Labels: operation, failure_class (the class that caused the retry).
	GitHubAPIRetries metric.Int64Counter
	// CollectorDiscoverySkippedCycles counts discovery cycles the collector
	// loop skipped after a retryable source failure instead of exiting (#8084).
	// Labels: collector_kind, operation (list or mint), failure_class (the bounded class of the failure).
	CollectorDiscoverySkippedCycles metric.Int64Counter
	// CollectorDiscoveryConsecutiveFailures is the number of discovery cycles
	// in a row that ended in a retryable failure, as the selector counts them
	// (#8084). It returns to 0 when a selection cycle succeeds; a webhook
	// sync resets only mint. Labels: collector_kind, operation.
	CollectorDiscoveryConsecutiveFailures metric.Int64Gauge
	// GitCommandAttemptDuration is the wall time of each attempt in seconds
	// (#8091). Labels: operation, outcome (success, retried, failed).
	GitCommandAttemptDuration metric.Float64Histogram
	// ReconciliationFullSnapshots counts git scopes the periodic sweep forced
	// to a full reconciliation snapshot. Labels: reason (bounded:
	// never_reconciled, interval_elapsed, in_flight_expired,
	// retry_after_unprojected, graph_dirty, reindex_requested,
	// repository_reindex_requested).
	ReconciliationFullSnapshots metric.Int64Counter
	// ReconciliationSuppressed counts sweep evaluations that held a scope off
	// because a full generation is still in flight or recently failed to
	// project (#7288). Labels: reason (bounded: reconcile_in_flight,
	// reconcile_retry_backoff). Scope identity is never a label; it stays in
	// the git_reconcile_forced log.
	ReconciliationSuppressed metric.Int64Counter
	// ReconciliationDueUnvisited samples, at the end of each git selection
	// cycle, how many repositories were due for a forced full but took no
	// per-cycle slot (#7987). Labels: reason (the closed due-reason set:
	// never_reconciled, interval_elapsed, in_flight_expired,
	// retry_after_unprojected, graph_dirty, reindex_requested,
	// repository_reindex_requested, reconcile_request_stale). Every reason is
	// recorded every cycle, including zero. Scope identity is never a label.
	ReconciliationDueUnvisited metric.Int64Gauge
	// ReconcileParseSkipDecisions counts the pre-parse skip decisions of
	// forced reconciles (#7978 follow-up, ruling a9-143), labeled by the closed
	// preparse.Outcomes set. Registered in instruments_reconcile_parse_skip.go.
	ReconcileParseSkipDecisions metric.Int64Counter
	// PreparseIdentityDropped counts snapshots and fact streams that kept the
	// pre-parse identity off a generation, by closed reason (review F-2, F-7).
	PreparseIdentityDropped metric.Int64Counter

	// ContentStorePolicyFiles counts files the git collector applied a
	// non-store content-store policy to (#8812), labeled policy and outcome.
	// outcome=redactor_failed means the file became a metadata row because the
	// redactor failed; the raw body is never stored.
	ContentStorePolicyFiles metric.Int64Counter
	// ContentFileUpserts counts content_files rows per ContentWriter upsert
	// batch by outcome (inserted, unchanged_skipped, metadata_only,
	// content_changed), snapshot (full, delta) and batch_class (small, large)
	// (#8950). The share of metadata_only rows is the unchanged-content rewrite
	// share. Registered by registerContentStorePolicyInstruments.
	ContentFileUpserts metric.Int64Counter
	// ContentFileUpsertBodyBytes counts the body bytes of those rows, with the
	// same labels as ContentFileUpserts: outcome, snapshot and batch_class
	// (#8950).
	ContentFileUpsertBodyBytes metric.Int64Counter
	// ContentFileUpsertUnclassifiedRows counts the rows of upsert batches that
	// were written but not classified, by reason (sampled_out, classify_failed),
	// snapshot (full, delta) and batch_class (small, large) (#8950). With
	// ContentFileUpserts it accounts for every row.
	ContentFileUpsertUnclassifiedRows metric.Int64Counter
	// ContentFileUpsertUnclassifiedBodyBytes counts the body bytes of those
	// rows, with the same labels as ContentFileUpsertUnclassifiedRows: reason,
	// snapshot and batch_class (#8950).
	ContentFileUpsertUnclassifiedBodyBytes metric.Int64Counter
	// ContentFileWriteConflictRetries counts content_files batches the
	// two-statement writer (#8950) retried after a transient deadlock or
	// serialization failure, by failure_class (deadlock,
	// serialization_failure). A rising rate means concurrent writers contend
	// on shared keys; the retry is bounded, so a sustained nonzero rate with
	// failing Writes behind it needs the batch's lock order investigated.
	// Registered by registerContentStorePolicyInstruments.
	ContentFileWriteConflictRetries metric.Int64Counter
	// ContentPolicyRawRows is eshu_dp_content_policy_raw_rows (#8833): raw
	// credential lines still stored on content-store governed paths.
	ContentPolicyRawRows metric.Int64ObservableGauge
	// ReconcileParseSkipPersistentDrops counts forced reconciles that skipped
	// the parse while carrying the active generation's recorded stream drops
	// (#8185): every recorded path still failed to open, so the skip replays
	// the same incomplete facts. One increment per skip, no labels — the
	// per-interval rate is the operator's count of scopes in drop debt.
	ReconcileParseSkipPersistentDrops metric.Int64Counter
	ReconciliationDriftRetractions    metric.Int64Counter
	ReconciliationConvergence         metric.Int64Counter
	DocumentationEntityMentions       metric.Int64Counter
	DocumentationClaimCandidates      metric.Int64Counter
	DocumentationClaimsSuppressed     metric.Int64Counter
	DocumentationDriftFindings        metric.Int64Counter
	// CodeFingerprintEntities counts function entities fingerprinted or
	// skipped by outcome, skip reason, and language (#6835).
	CodeFingerprintEntities                   metric.Int64Counter
	TerraformStateSnapshotsObserved           metric.Int64Counter
	TerraformStateResourcesEmitted            metric.Int64Counter
	TerraformStateOutputsEmitted              metric.Int64Counter
	TerraformStateModulesEmitted              metric.Int64Counter
	TerraformStateWarningsEmitted             metric.Int64Counter
	TerraformStateRedactionsApplied           metric.Int64Counter
	TerraformStateS3ConditionalGetNotModified metric.Int64Counter
	OCIRegistryAPICalls                       metric.Int64Counter
	OCIRegistryTagsObserved                   metric.Int64Counter
	OCIRegistryManifestsObserved              metric.Int64Counter
	OCIRegistryReferrersObserved              metric.Int64Counter
	KubernetesLiveAPICalls                    metric.Int64Counter
	KubernetesLiveResourcesListed             metric.Int64Counter
	KubernetesLiveFactsEmitted                metric.Int64Counter
	KubernetesLiveWarnings                    metric.Int64Counter
	SecretsIAMGraphNodesWritten               metric.Int64Counter
	SecretsIAMGraphEdgesWritten               metric.Int64Counter
	SecretsIAMGraphSkipped                    metric.Int64Counter
	PackageRegistryRequests                   metric.Int64Counter
	PackageRegistryFactsEmitted               metric.Int64Counter
	PackageRegistryRateLimited                metric.Int64Counter
	PackageRegistryParseFailures              metric.Int64Counter
	VulnerabilityIntelligenceObservations     metric.Int64Counter
	VulnerabilityIntelligenceFactsEmitted     metric.Int64Counter
	VulnerabilityIntelligenceRateLimited      metric.Int64Counter
	// NVDCursorLagSeconds gauges the NVD rolling-window lag in seconds per
	// source and transport (stored head minus cursor, both server-stamped;
	// #9877). On the feed transport the head is the feed horizon, not the
	// server clock (#10716).
	NVDCursorLagSeconds metric.Float64ObservableGauge
	// NVDCursorLags is the process-local tracker feeding NVDCursorLagSeconds.
	NVDCursorLags *NVDCursorLagTracker
	// NVDTimeAnomalies counts NVD unreliable-time observations per source
	// (#9877): unknown head, skew past the 5-minute budget, or record
	// timestamps past head plus budget. Labels stay source-only.
	NVDTimeAnomalies metric.Int64Counter
	// NVDWindowClaims counts NVD window claim outcomes by transport and
	// outcome (eshu-hq/eshu#10716), NVDWindowCursorAdvances counts the
	// cursor verdict of committed windows (advanced or held) by transport,
	// and NVDWindowClaimDuration records claim wall time by the same labels.
	NVDWindowClaims         metric.Int64Counter
	NVDWindowCursorAdvances metric.Int64Counter
	NVDWindowClaimDuration  metric.Float64Histogram
	// NVDFeedAgeSeconds gauges the age of the NVD 2.0 feed the satellite
	// last read, computed at scrape time from NVDFeedAges so it keeps
	// growing while no claim reads a feed. The four counters count the feed
	// selector's guard trips (by closed failure class), claims that fell
	// back because under 150 s of deadline remained, sha256 mismatches, and
	// a missing or failing feed meta file (#10716).
	NVDFeedAgeSeconds      metric.Float64ObservableGauge
	NVDFeedAges            *NVDFeedAgeTracker
	NVDFeedGuardTrips      metric.Int64Counter
	NVDFeedDeadlineShort   metric.Int64Counter
	NVDFeedSHA256Mismatch  metric.Int64Counter
	NVDFeedMetaUnavailable metric.Int64Counter
	// GHSACursorLagSeconds gauges the GHSA rolling-window lag in seconds
	// per advisory type (scrape clock minus the latest committed cursor;
	// #10037). Labels stay advisory-type-only.
	GHSACursorLagSeconds metric.Float64ObservableGauge
	// GHSACursorLags is the process-local tracker feeding
	// GHSACursorLagSeconds.
	GHSACursorLags *GHSACursorLagTracker
	// GHSAWindowAdvances counts GHSA window commit-policy outcomes per
	// advisory type (#10037): advanced, prefix, held, or no_progress.
	// Labels stay advisory-type and outcome only.
	GHSAWindowAdvances metric.Int64Counter
	// NVDBaselineAdvances counts NVD baseline commit-policy outcomes
	// (#10728): advanced, held, not_covered, or refused. Labels stay
	// outcome-only.
	NVDBaselineAdvances metric.Int64Counter
	// NVDBaselinePlans counts NVD baseline derivation verdicts per plan
	// call (#10728): planned, held, or complete. Labels stay
	// outcome-only; the hold reason rides the plan span.
	NVDBaselinePlans metric.Int64Counter
	// NVDBaselinePlanRows counts the per-year plan rows the guarded workflow
	// admission wrote or declined to write for NVD baseline chunks (#10828):
	// recorded or not_inserted. Labels stay outcome-only.
	NVDBaselinePlanRows metric.Int64Counter
	// NVDBaselineTripTransitions counts NVD baseline trip-line transitions
	// (#10728): opened, paged, eligible, closed, or close_refused. Labels stay
	// transition-only.
	NVDBaselineTripTransitions metric.Int64Counter
	// NVDBaselineTripLatchOutcomes counts durable NVD baseline trip latch
	// load and save outcomes (#10768). Labels stay outcome-only.
	NVDBaselineTripLatchOutcomes metric.Int64Counter
	// NVDBaselineDirtyProxyRate records the latest sampled NVD-proxy
	// dirty rate in rows/h (#10728).
	NVDBaselineDirtyProxyRate metric.Float64Gauge
	// NVDBaselineGHSAProxyRate records the latest sampled GHSA-proxy
	// dirty rate in rows/h, the GHSA leg of the NVD/GHSA inflow split
	// (#11078), reported beside the ruled rate, never tripped on.
	NVDBaselineGHSAProxyRate metric.Float64Gauge
	// NVDBaselineOldestDirtyAge records the latest sampled oldest pending
	// dirty age in seconds (#10728).
	NVDBaselineOldestDirtyAge metric.Float64Gauge
	// NVDBaselineSeedRotations counts NVD baseline seed rotations seen in the
	// checkpoint commit transaction (#10810), labeled by direction: forward
	// (a newer seed, the lane resumes) or rollback (an older seed, the whole
	// generation rolls back). Labels stay direction-only.
	NVDBaselineSeedRotations metric.Int64Counter
	// NVDBaselineSettlementEvictions counts chunk settlements the extension
	// host's bounded post-commit stash dropped to make room (#10746). The
	// chunk's commit is unaffected; if it had committed, its forward-rotation
	// count and committed-chunk log line are the only things lost. Unlabeled:
	// no work item or run id becomes a label value.
	NVDBaselineSettlementEvictions metric.Int64Counter
	// NVDBaselineYearsComplete, NVDBaselineYearsTotal,
	// NVDBaselineRecordsDone, and NVDBaselineRecordsTotal record the latest
	// planned run-wide baseline progress (#10809): years replayed whole of
	// the years the run covers, and records done of the records the started
	// years hold. Values, never labels, carry the figures.
	NVDBaselineYearsComplete metric.Int64Gauge
	NVDBaselineYearsTotal    metric.Int64Gauge
	NVDBaselineRecordsDone   metric.Int64Gauge
	NVDBaselineRecordsTotal  metric.Int64Gauge
	// NVDBaselinePlanHolds counts plan calls that minted no baseline chunk
	// because the lane held (#10814), labeled by the closed hold reason.
	NVDBaselinePlanHolds metric.Int64Counter
	// NVDBaselinePaceInterval records the latest pace interval the planner
	// applied, in seconds: one chunk per interval per slot (#10814).
	NVDBaselinePaceInterval metric.Float64Gauge
	// NVDBaselineHeldYears records the latest count of baseline years the
	// planner holds by stored state, labeled by the closed reason
	// downstream_failed, drain_unloaded, or retry_wait (#10814). It is
	// recorded every plan, zero included, and carries no year label.
	NVDBaselineHeldYears metric.Int64Gauge
	// NVDBaselineChunkCycle records each committed chunk's plan-to-drained
	// time in seconds (#10814).
	NVDBaselineChunkCycle metric.Float64Histogram
	// NVDBaselineETA records the estimated seconds until the baseline run
	// commits its remaining records at the sampler's trailing six-hour
	// rate (remaining records over that rate, started years only; #10746).
	NVDBaselineETA metric.Float64Gauge
	// NVDBaselineOldestNotDoneAge records the age in seconds of the run's
	// oldest not-done chunk, labeled by the closed drain phase it waits in
	// (#10746).
	NVDBaselineOldestNotDoneAge metric.Float64Gauge
	// NVDBaselineDrainProbeTimeouts counts the drain probe reads that hit
	// their statement timeout or context deadline on one plan tick
	// (#10746). Unlabeled: the held years are already visible on
	// eshu_dp_nvd_baseline_held_years.
	NVDBaselineDrainProbeTimeouts    metric.Int64Counter
	SecurityAlertProviderRequests    metric.Int64Counter
	SecurityAlertFactsEmitted        metric.Int64Counter
	SecurityAlertRateLimited         metric.Int64Counter
	CICDRunProviderRequests          metric.Int64Counter
	CICDRunWebhookHandoffs           metric.Int64Counter
	CICDRunWebhookReaps              metric.Int64Counter
	CICDRunPollFallback              metric.Int64Counter
	CICDRunFactsEmitted              metric.Int64Counter
	CICDRunRateLimited               metric.Int64Counter
	CICDRunPartialGenerations        metric.Int64Counter
	PagerDutyProviderRequests        metric.Int64Counter
	PagerDutyFactsEmitted            metric.Int64Counter
	PagerDutyRateLimited             metric.Int64Counter
	PagerDutyConfigResourcesObserved metric.Int64Counter
	PagerDutyConfigDriftCandidates   metric.Int64Counter
	PagerDutyConfigPartialFailures   metric.Int64Counter
	PagerDutyConfigRedactions        metric.Int64Counter
	JiraProviderRequests             metric.Int64Counter
	JiraFactsEmitted                 metric.Int64Counter
	JiraRateLimited                  metric.Int64Counter
	GrafanaProviderRequests          metric.Int64Counter
	GrafanaFactsEmitted              metric.Int64Counter
	GrafanaRateLimited               metric.Int64Counter
	GrafanaRetries                   metric.Int64Counter
	GrafanaRedactions                metric.Int64Counter
	PrometheusMimirProviderRequests  metric.Int64Counter
	PrometheusMimirFactsEmitted      metric.Int64Counter
	PrometheusMimirRateLimited       metric.Int64Counter
	PrometheusMimirRetries           metric.Int64Counter
	PrometheusMimirRedactions        metric.Int64Counter
	PrometheusMimirStale             metric.Int64Counter
	LokiProviderRequests             metric.Int64Counter
	LokiFactsEmitted                 metric.Int64Counter
	LokiRateLimited                  metric.Int64Counter
	LokiRetries                      metric.Int64Counter
	LokiRedactions                   metric.Int64Counter
	LokiHighCardinalityRejected      metric.Int64Counter
	LokiStale                        metric.Int64Counter
	TempoProviderRequests            metric.Int64Counter
	TempoFactsEmitted                metric.Int64Counter
	TempoRateLimited                 metric.Int64Counter
	TempoRetries                     metric.Int64Counter
	TempoRedactions                  metric.Int64Counter
	TempoHighCardinalityRejected     metric.Int64Counter
	TempoStale                       metric.Int64Counter
	ScannerWorkerClaims              metric.Int64Counter
	ScannerWorkerRetries             metric.Int64Counter
	ScannerWorkerDeadLetters         metric.Int64Counter
	ScannerWorkerFactsEmitted        metric.Int64Counter
	PackageSourceCorrelations        metric.Int64Counter
	// PackageConsumptionRepoEdges counts repo-to-repo DEPENDS_ON edge intents
	// derived from package consumption-to-owner correlation joins, labeled by
	// reducer domain and outcome (projected, skipped reason). It lets an
	// operator confirm the package-consumption projection lane is producing
	// edges and see why candidates were dropped (issue #3579).
	PackageConsumptionRepoEdges metric.Int64Counter
	// CodeImportRepoEdges counts repo-to-repo DEPENDS_ON edge outcomes derived
	// from per-file external import sources correlated to package-registry
	// ownership, labeled by reducer domain and outcome. The outcome label values
	// are exactly the strings the handler emits: "considered", "written",
	// "skipped_relative", "skipped_unresolved", "skipped_ambiguous",
	// "skipped_no_owner", "skipped_self", and "skipped_malformed_file". It lets
	// an operator confirm the code-import projection lane is producing edges and
	// see why candidate imports were dropped (issues #3642, #4749).
	CodeImportRepoEdges               metric.Int64Counter
	ContainerImageIdentityDecisions   metric.Int64Counter
	ContainerImageIdentityRetirements metric.Int64Counter
	// ProvenanceEdges counts canonical PUBLISHES, BUILT_FROM, and DERIVED_FROM
	// rows accepted by successful graph-writer calls. It is labeled by the
	// producing evidence_source domain and outcome="submitted". A submitted row
	// can still be a missing-endpoint no-op, and successful retries can count the
	// same identity again, so this event counter is not a unique durable-edge
	// gauge. Rows from a failed writer call are not counted. See
	// docs/internal/design/5472-graph-projection-policy.md and issues #5457 and
	// #5828.
	ProvenanceEdges            metric.Int64Counter
	CICDRunCorrelations        metric.Int64Counter
	ServiceCatalogCorrelations metric.Int64Counter
	// ServiceCatalogCorrelationGuardrails counts reducer service-catalog
	// admission guardrail events by reducer domain and bounded guardrail name.
	// It stays separate from ServiceCatalogCorrelations so decision outcomes
	// remain limited to the admission decision enum.
	ServiceCatalogCorrelationGuardrails metric.Int64Counter
	// ServiceCatalogRuntimeReadiness counts the #7816 runtime readiness fence
	// decisions of the service catalog correlation handler by reducer domain and
	// closed outcome: ready, no_producer, deferred, bound_exceeded.
	ServiceCatalogRuntimeReadiness metric.Int64Counter
	// SecurityAlertReconciliationImpactWait counts the #8827 impact-wait
	// decisions of the security alert reconciliation handler by reducer domain
	// and closed outcome: deferred_in_flight, gave_up_unmatched,
	// gave_up_bound_exceeded, producer_settled (#8956: the cap write after
	// every impact work item succeeded, a genuine no-match).
	SecurityAlertReconciliationImpactWait metric.Int64Counter
	// SupplyChainImpactAttachmentWait counts the #11105 sibling-wait decisions
	// of the supply_chain_impact handler on its own scope generation's
	// sbom_attestation_attachment work, by reducer domain and closed outcome:
	// deferred_in_flight, producer_failed, bound_exceeded.
	SupplyChainImpactAttachmentWait metric.Int64Counter
	// ServiceCatalogRuntimeRetrigger counts the #8169 re-trigger of service
	// catalog correlation by a succeeded workload_materialization ACK, by the
	// producer domain (domain) and closed outcome: reopened and replay_flagged
	// add the catalog rows touched, none adds one per ACK statement that
	// matched no catalog row.
	ServiceCatalogRuntimeRetrigger metric.Int64Counter
	// IncidentRepositoryCorrelations counts reducer-owned durable
	// incident-routing-to-repository correlation decisions by reducer domain and
	// outcome (exact, derived, ambiguous, unresolved, rejected). Only exact and
	// derived outcomes carry a durable repository edge; the counter lets an
	// operator see how often a confident tenant-safe link was found versus how
	// often the routing stayed provenance-only. Labels are bounded enums only:
	// domain and outcome. It never carries repo ids, provider service ids, or
	// backend locators.
	IncidentRepositoryCorrelations metric.Int64Counter
	// CloudInventoryAdmissions counts reducer cloud-inventory identity admission
	// records by provider and outcome (admitted, unresolved, ambiguous,
	// unsupported, skipped). Labels are bounded enums only: provider and outcome.
	// It never carries resource ids, names, project ids, subscription ids, or
	// ARNs. It is the reducer phase-count surface for the shared admission path.
	CloudInventoryAdmissions metric.Int64Counter
	// SearchDecayPolicyApplications counts decay-scoring decisions for
	// non-canonical search evidence. Labels: policy_id, evidence_class, and
	// outcome. It is ranking metadata only; it does not count or mutate
	// canonical graph truth.
	SearchDecayPolicyApplications metric.Int64Counter
	// SecretsIAMReducerTrustChains counts reducer-owned secrets/IAM
	// workload-to-identity read-model chains by result and confidence. Labels
	// stay bounded; raw IAM role ARNs, ServiceAccount names, Vault role names,
	// and Vault paths stay out of metrics.
	SecretsIAMReducerTrustChains metric.Int64Counter
	// SecretsIAMPostureObservations counts reducer-owned secrets/IAM posture
	// observations such as broad web-identity trust by bounded risk type and
	// severity. It is the 3 AM signal for why exact chains are not being
	// admitted.
	SecretsIAMPostureObservations metric.Int64Counter
	// ObservabilityCoverageCorrelations counts reducer-owned observability
	// coverage correlation decisions (issue #391). Labels: domain
	// (observability_coverage_correlation), outcome (exact / derived / ambiguous /
	// unresolved / stale / rejected / drifted / permission_hidden), and
	// coverage_signal (alarm / composite_alarm / dashboard / datasource / folder /
	// alert_rule / log_group / trace_sampling / scrape_target / rule /
	// metric_route / log_route / trace_route / log_signal / trace_signal /
	// unsupported). It lets an operator answer "which observability signal class
	// is losing coverage, and is it a gap, drift, hidden data, an ambiguous match,
	// or rejected weak signal?" at 3 AM.
	ObservabilityCoverageCorrelations metric.Int64Counter
	// KubernetesCorrelations counts reducer-owned live Kubernetes correlation
	// decisions (issue #388). Labels: domain (kubernetes_correlation), outcome
	// (exact / derived / ambiguous / unresolved / stale / rejected), and
	// drift_kind (in_sync / image_drift / missing_source / stale_source /
	// unknown). It lets an operator answer "which drift class is growing —
	// missing_source, image_drift, or stale_source — and is it an ambiguous
	// selector or a rejected weak ref?" at 3 AM.
	KubernetesCorrelations metric.Int64Counter
	// KubernetesWorkloadNodes counts canonical KubernetesWorkload graph nodes
	// committed by the live-workload node materialization reducer (issue #388).
	// Label: domain (kubernetes_workload_materialization). It lets an operator see
	// how many live-workload nodes one generation committed — the substrate the
	// later live-workload edge slice resolves against — and spot a generation that
	// produced zero nodes (every pod template lacked an object_id) at 3 AM.
	KubernetesWorkloadNodes metric.Int64Counter
	// EC2InstanceNodes counts canonical EC2 instance CloudResource graph nodes
	// committed by the EC2 instance node materialization reducer (issue #1146
	// PR-A). Label: domain (ec2_instance_node_materialization). It lets an operator
	// see how many instance nodes one generation committed — the substrate the
	// later USES_PROFILE edge slice resolves against — and spot a generation that
	// produced zero nodes (every posture fact lacked an identity) at 3 AM.
	EC2InstanceNodes metric.Int64Counter
	// EC2InstanceNodesSkipped counts ec2_instance_posture facts that produced no
	// node. Label: skip_reason (missing_identity — neither instance id nor arn was
	// present to form a uid; tombstone — a terminated instance no longer running).
	// It is the bounded, honest graceful-degradation surface: a skip is an
	// intentional no-fabrication outcome, not a silently dropped fact.
	EC2InstanceNodesSkipped metric.Int64Counter
	// KubernetesCorrelationEdges counts canonical RUNS_IMAGE edges the live-workload
	// correlation edge projection committed (issue #388 PR3). Label: resolution_mode
	// (digest — the only edge-eligible exact join). It counts only materialized
	// exact edges; provenance-only correlation (derived/ambiguous/unresolved/stale/
	// rejected) and exact decisions whose source digest resolved no canonical OCI
	// node (counted skipped in the completion log) never produce an edge. Lets an
	// operator see live-workload->image edge throughput, and a generation that
	// materialized zero edges, at 3 AM.
	KubernetesCorrelationEdges metric.Int64Counter
	// KubernetesTopologyWrites counts live Kubernetes topology graph writes the
	// kubernetes_topology_materialization domain committed (#12231). Labels:
	// write_kind (node or edge) and graph_label (the node label, or the edge
	// relationship type). Both label sets are closed by the topology
	// vocabulary. A generation that committed zero edges while it wrote nodes
	// shows up as a node-only series.
	KubernetesTopologyWrites metric.Int64Counter
	// KubernetesTopologyRefsSkipped counts topology references the domain did
	// not turn into an edge (#12231). Label: skip_reason (unresolved: no
	// object of that name in the same generation; ambiguous: two or more
	// objects claim the name, so the edge fails closed; endpoint_missing: a
	// relationship fact names an object this generation never observed).
	KubernetesTopologyRefsSkipped metric.Int64Counter
	// CrossplaneSatisfiedByEdges counts canonical SATISFIED_BY edges the
	// Crossplane Claim/XR -> XRD correlation edge projection committed
	// (issues #5347, #12641). Label: resolution_mode (group_claim_kind for a
	// Claim matched by spec.claimNames.kind, group_composite_kind for a
	// direct Composite Resource matched by spec.names.kind). It counts only materialized edges; a
	// zero-match candidate (an ordinary Kubernetes object) and an ambiguous
	// 2+ XRD match (counted ambiguous_skipped in the completion log, not a
	// metric label, to keep cardinality bounded) never produce an edge. Lets
	// an operator see Claim->XRD edge throughput, and a generation that
	// materialized zero edges, at 3 AM.
	CrossplaneSatisfiedByEdges metric.Int64Counter
	// CrossplaneSatisfiedByReadDeltaUnion counts the delta-base union
	// decisions of the Crossplane SATISFIED_BY reads, one per delta-active
	// scope a read reached (#10003, #10005). Labels: read (xrd or claim) and
	// outcome (union_base_found, union_base_unmatched, union_base_missing,
	// union_scope_mismatch, union_no_baseline, union_resolve_failed).
	// union_base_unmatched and union_no_baseline return that scope's delta
	// rows only, so the handler's retract-by-scope can drop the edges of
	// unchanged claims or of XRDs in untouched files; union_base_missing
	// and union_scope_mismatch fail the read with
	// CrossplaneDeltaBaseRefusedError before the retract, and
	// union_resolve_failed fails it with the resolution error.
	CrossplaneSatisfiedByReadDeltaUnion metric.Int64Counter
	// CrossplaneRedriveSweeps counts cross-scope SATISFIED_BY re-drive sweeps
	// attempted (issue #5476) by outcome (no_active_xrd / already_in_progress /
	// completed / reclaimed_mid_sweep / sweep_error). Low cardinality: no
	// scope or XRD identity label. Lets an operator see whether the sweep is
	// running at all, and whether it is finding work, at 3 AM.
	CrossplaneRedriveSweeps metric.Int64Counter
	// CrossplaneRedriveTargetsEnqueued counts distinct target Claim scopes the
	// cross-scope re-drive sweep enqueued or reopened a SATISFIED_BY
	// materialization intent for (issue #5476), by read: the discovery leg
	// that found the target, active or delta_base (#10094). A target both
	// legs reach counts once, for active. No scope or XRD label.
	CrossplaneRedriveTargetsEnqueued metric.Int64Counter
	// CrossplaneRedrivePagesProcessed counts keyset-paginated pages the
	// cross-scope re-drive sweep's target-discovery legs processed (issue
	// #5476), by read: active or delta_base (#10094). Bounds visibility into
	// fan-out size without per-scope cardinality.
	CrossplaneRedrivePagesProcessed metric.Int64Counter
	// SecurityGroupEndpointNodes counts canonical CidrBlock and PrefixList graph
	// nodes committed by the security-group endpoint materialization reducer
	// (issue #1135 PR2a). Label: endpoint_kind (cidr_block / prefix_list). It lets
	// an operator see how many network-reachability endpoint nodes one generation
	// committed — the substrate the later ALLOWS_INGRESS/EGRESS edge slice resolves
	// against — and spot a generation that produced zero endpoints (every rule
	// named a referenced group, or had an unparseable CIDR) at 3 AM.
	SecurityGroupEndpointNodes metric.Int64Counter
	// SecurityGroupReachabilityRuleNodes counts canonical :SecurityGroupRule graph
	// nodes committed by the network-reachability edge projection (issue #1135
	// PR2b, Option D). No label: it is the port-precise rule-node throughput for
	// one generation. A zero count is itself a signal (every rule named an
	// unscanned group or carried an unknown source), so the counter is recorded
	// even when no nodes materialized.
	SecurityGroupReachabilityRuleNodes metric.Int64Counter
	// SecurityGroupReachabilityEdges counts canonical reachability edges committed
	// by the network-reachability edge projection. Label: edge_type (sg_rule for
	// the SecurityGroup -> SecurityGroupRule ALLOWS_INGRESS/EGRESS edge,
	// rule_endpoint for the SecurityGroupRule -[:TO]-> endpoint edge). It lets an
	// operator see reachability edge throughput per family and spot a generation
	// that committed rule nodes but zero TO edges (every endpoint unscanned).
	SecurityGroupReachabilityEdges metric.Int64Counter
	// CICDDeploymentEventsSkipped counts ci.deployment_event facts LOST by the
	// ci_cd_run_correlation attach: rejected because the event and a
	// sha-matching run named DIFFERENT repositories, and attached to no other
	// run either. Label: skip_reason (repository_mismatch).
	//
	// It counts lost facts rather than rejected (run, event) pairs on purpose.
	// An event fans out to every run sharing its sha by design -- a re-run, or
	// two providers observing one push -- so a pair count multiplies by that
	// fan-out and overstates the loss, and an event rejected by one run but
	// attached to another was never lost at all.
	//
	// This is the only signal for that condition. The two repository ids are
	// derived independently -- a run's from the provider's repository html_url,
	// an event's from the configured source_uri -- and validateTarget can only
	// reject a PATH disagreement at startup, because html_url is unknown until
	// collection. A host disagreement (a typo'd or enterprise host) therefore
	// reaches the reducer, where every deployment event for that run is
	// dropped. Without this counter that loss is total and silent: the
	// collector's deployment_unanchored warning keys on sha, not repository, so
	// it cannot fire.
	CICDDeploymentEventsSkipped metric.Int64Counter
	// SecurityGroupReachabilitySkipped counts security_group_rule facts that
	// produced no graph truth. Label: skip_reason (unresolved_anchor — the SG was
	// not scanned; unresolved_endpoint — a referenced group / parseable CIDR /
	// prefix list endpoint did not resolve; unknown_source — the rule reported no
	// usable source). It is the bounded, honest diagnostic surface for graceful
	// degradation: a rising unresolved_anchor rate means reachability edges are
	// missing because security groups have not been scanned, not because the
	// reducer silently dropped rules.
	SecurityGroupReachabilitySkipped metric.Int64Counter
	// IAMEscalationEdges counts canonical CAN_ESCALATE_TO privilege-escalation edges
	// committed by the IAM escalation projection (issue #1134 PR3). No label: it is
	// the escalation-edge throughput for one generation. A zero count is itself a
	// signal (no principal held a complete primitive with a single resolved target),
	// so the counter is recorded even when no edges materialized.
	IAMEscalationEdges metric.Int64Counter
	// IAMEscalationSkipped counts escalation-primitive evaluations that produced no
	// edge. Label: skip_reason (skipped_ambiguous — wildcard/many-resource target;
	// skipped_unresolved — principal or target not scanned, incl. cross-account;
	// skipped_deny — a Deny blocked a required action; skipped_conditioned — a
	// condition-gated grant could not be conservatively trusted;
	// skipped_not_action_resource — a NotAction/NotResource grant; skipped_incomplete
	// — a multi-action primitive missing an action; deferred_can_assume —
	// sts:AssumeRole deferred to the CAN_ASSUME edge). It is the bounded, honest
	// graceful-degradation surface: a rising skipped_ambiguous rate means escalation
	// edges are missing because policies use wildcard resources, not a reducer bug.
	IAMEscalationSkipped metric.Int64Counter
	// IAMCanPerformEdges counts canonical CAN_PERFORM effective-permission edges
	// committed by the IAM CAN_PERFORM projection (issue #1134 PR4a/PR4b reducer).
	// Label: resolution_mode (exact_arn — the resource ARN matched exactly one
	// scanned node; single_glob — a glob/prefix matched exactly one scanned node of
	// the catalog-expected type). Edge properties carry grant_sources so operators
	// can distinguish identity-policy, resource-policy, and both-source grants. A
	// zero count is itself a signal (no principal held a catalogued action with a
	// single resolved resource), so the counter is recorded for both modes even when
	// no edges materialized.
	IAMCanPerformEdges metric.Int64Counter
	// IAMCanPerformSkipped counts CAN_PERFORM catalog-action evaluations that
	// produced no edge. Label: skip_reason (skipped_uncatalogued_action — action not
	// in the closed catalog; skipped_ambiguous — wildcard/many-resource target;
	// skipped_unresolved — principal or resource not scanned, incl. cross-account or
	// wrong-type ARN; skipped_deny — a Deny blocked the action; skipped_conditioned
	// — a condition-gated grant could not be conservatively trusted;
	// skipped_not_action_resource — a NotAction/NotResource grant; skipped_self_loop
	// — the resolved resource is the principal's own node;
	// skipped_permission_boundary — an attached permission boundary did not allow the
	// identity-policy grant). It is the bounded, honest graceful-degradation surface:
	// a rising skipped_ambiguous rate means CAN_PERFORM edges are missing because
	// policies use wildcard resources, not a reducer bug.
	IAMCanPerformSkipped metric.Int64Counter
	// IAMCanPerformConditioned counts condition-gated CAN_PERFORM evidence by
	// bounded confidence. Label: confidence (provenance_only). The reducer never
	// promotes conditioned evidence into exact CAN_PERFORM edges because scanner
	// facts omit condition values and request context.
	IAMCanPerformConditioned metric.Int64Counter
	// IAMCanPerformCrossScopeTargets counts exact identity-policy target ARNs the
	// CAN_PERFORM projection looked up in sibling service scopes of the same AWS
	// account (#6785), one data point per target per evaluation that commits
	// (a poll that writes nothing emits none). Label: outcome
	// (resolved — found in a scope whose CloudResource nodes committed;
	// unresolved — absent from every settled candidate scope; not_ready — found
	// in an uncommitted scope, or could still land in a never-activated pending
	// scope, so the intent waits after committing; scope_unregistered — the
	// scope the ARN names is not registered yet (the IAM scope ran first), so
	// the intent waits; abandoned — committed as unresolved because its wait
	// settled; glob_local_only — a glob
	// pattern that is matched only inside the permission's own scope). A rising
	// abandoned or not_ready rate means target scopes are stuck, not that
	// policies lost grants.
	IAMCanPerformCrossScopeTargets metric.Int64Counter
	// ReducerReadinessWaits counts evaluations of the #6785 commit-first
	// cross-scope readiness wait that had a missing set. Labels: domain (the
	// reducer domain), outcome (deferred — ready edges committed, then a
	// retryable readiness class was returned; abandoned — the missing set
	// settled at first-defer plus the bound, once per (scope, domain, missing
	// set); settled_missing — a later evaluation committed at once on an
	// already settled set). A steady abandoned or settled_missing rate names
	// upstream nodes that never materialize.
	ReducerReadinessWaits metric.Int64Counter
	// ValueFlowRefreshGateEvaluations counts value-flow refresh emit-gate
	// evaluations (issue #6785). Labels: domain (the producer reducer
	// domain), outcome (affected — the graph read found cloud-calling repos
	// and the ACK may emit; suppressed — an explicit zero withholds the
	// event; fail_open — the gate was unwired or its read errored, so the
	// ACK emits rather than risk silent accuracy loss). A steady fail_open
	// rate names a broken gate runner; a suppressed-heavy mix is the gate
	// earning its keep.
	ValueFlowRefreshGateEvaluations metric.Int64Counter
	SBOMAttestationAttachments      metric.Int64Counter
	SupplyChainImpactFindings       metric.Int64Counter
	// SupplyChainImpactOSAdvisoryJoins counts the OS advisory facts a
	// supply-chain impact pass loaded, labeled source (debian, ubuntu,
	// alpine, other) and outcome (joined, not_joined): whether any installed
	// os_package row of that vendor joined the fact (#9848). Loaded with zero
	// joined is a join defect or a fleet without that vendor's packages.
	SupplyChainImpactOSAdvisoryJoins metric.Int64Counter
	// SupplyChainImpactOSAdvisoryReleaseSelections counts the joined OS
	// advisory facts of a supply-chain impact pass by source and result
	// (release_matched, release_unlisted, release_untagged,
	// host_release_unknown, vendor_source, vendor_line_mismatch,
	// vendor_line_unknown): what the fact's release-tagged ranges say about the
	// installed row's release line (#9806 PR-2b), and for a vendor-sourced fact
	// whether its purl distro line is the host's (#9945).
	SupplyChainImpactOSAdvisoryReleaseSelections metric.Int64Counter
	// SupplyChainImpactOSAdvisoryUpstreamGroups counts the vulnerability.cve
	// records the OS advisory grouping pass examined, by source (debian,
	// ubuntu, alpine, alma, rocky, other) and result (grouped, ungrouped):
	// whether the record's upstream list filed it under a CVE id (#9914).
	SupplyChainImpactOSAdvisoryUpstreamGroups metric.Int64Counter
	// SupplyChainImpactOSAdvisoryAliasGroups counts the vulnerability.cve
	// records the alias-connected grouping pass examined, by result
	// (grouped, ungrouped, quarantined_record_cap, quarantined_group_cap,
	// denied): whether the record's aliases edges filed it under a group id
	// or fell back to its per-record key (#10407).
	SupplyChainImpactOSAdvisoryAliasGroups metric.Int64Counter
	// SupplyChainImpactAdvisoryGroupSize records one point per grouped
	// alias component: the component's member-id count (#10407).
	SupplyChainImpactAdvisoryGroupSize metric.Float64Histogram
	// SupplyChainImpactAdvisoryGroupComputeDuration records the
	// alias-connected grouping pass wall time in seconds (#10407).
	SupplyChainImpactAdvisoryGroupComputeDuration metric.Float64Histogram
	// SupplyChainImpactOSReleaseNotInAdvisory counts the OS findings whose
	// advisory carries release tags but none for the installed release,
	// labeled source (debian, ubuntu, alpine, alma, rocky, other) (#9806). Absence
	// of the installed release is not proven not-affected, so these stay
	// possibly_affected; a climbing rate on a steady corpus means advisories
	// stop listing the releases the fleet runs.
	SupplyChainImpactOSReleaseNotInAdvisory metric.Int64Counter
	// SupplyChainImpactOSRepresentativeJoins counts the OS-shaped (cve,
	// package_id) groups a supply-chain impact pass classified, once per index it
	// evaluated, labeled source (debian, ubuntu, alpine, alma, rocky, other: the
	// fact that named the group) and outcome (joined, reselected, other_anchor,
	// no_joinable_representative, no_installed_row) (#9990).
	// no_joinable_representative is a group with installed rows under its keys
	// and no fact of the group that can join them: no finding, by this count only.
	SupplyChainImpactOSRepresentativeJoins metric.Int64Counter
	// SupplyChainImpactFindingsRetracted counts prior supply-chain impact
	// finding rows a reducer pass tombstoned because its complete finding set
	// for the (scope, generation) no longer derives them (#6831) -- for
	// example a repo-less finding superseded once repository anchoring
	// evidence arrived. Label: domain (supply_chain_impact). A sustained
	// nonzero rate on a steady corpus means passes disagree about the same
	// generation's evidence and is worth a look.
	SupplyChainImpactFindingsRetracted metric.Int64Counter
	// SupplyChainImpactEvidenceTruncated counts supply-chain impact evidence
	// truncations, one increment per pass per reason, whose cause can hide a
	// live finding, so the pass wrote its findings but retracted nothing
	// (#7154). A pass stopped by both reasons increments twice.
	// Labels: domain (supply_chain_impact) and reason, a closed set of
	// active_expansion_rounds (the 8-round expansion cap) and evidence_budget
	// (the per-intent envelope count budget or the retained payload byte budget;
	// the WARN line carries both charges and both limits, #9781). A suppression-tail truncation is not
	// counted: it does not stop retraction. A scope that keeps incrementing
	// this on every pass keeps its stale findings; the WARN log line carries
	// the scope and generation.
	SupplyChainImpactEvidenceTruncated metric.Int64Counter
	// SupplyChainImpactPartialScopes and SupplyChainImpactEvidenceBudgetRatio
	// are the #9778 headroom gauges; SupplyChainImpactHeadroom is the
	// process-local tracker behind them (supply_chain_impact_headroom.go).
	SupplyChainImpactPartialScopes       metric.Int64ObservableGauge
	SupplyChainImpactEvidenceBudgetRatio metric.Float64ObservableGauge
	SupplyChainImpactHeadroom            *SupplyChainImpactHeadroomTracker
	// SupplyChainImpactWriteSuperseded counts supply-chain impact passes the
	// writer rejected because a fresher pass (a higher fencing token) was
	// already admitted for the same (scope, generation) (#7142). The pass
	// returns a retryable, non-counting error and the queue re-runs it with a
	// fresher token. Label: domain (supply_chain_impact). A steady rate under
	// continuous ingest is normal churn; a scope that stays superseded means two
	// workers keep overtaking each other, or the sequence lags the admitted watermark after a restore or manual reset. The WARN log line carries the scope.
	SupplyChainImpactWriteSuperseded metric.Int64Counter
	// SupplyChainImpactActiveEvidenceBranchDuration records the wall time of
	// one active-evidence statement (#8880). Label: branch, the closed
	// factimpact catalog name set plus scope_resolution, payload_page, and
	// identity. A branch whose p95 climbs names the anchor that stopped
	// serving it.
	SupplyChainImpactActiveEvidenceBranchDuration metric.Float64Histogram
	// PackageManifestDependencyReadDuration records the wall time of one
	// completed manifest dependency read across all its keyset pages (#9586).
	// Label: read (plain or maven_family). A tail that climbs while
	// PackageManifestDependencyReadPages holds means each page got slower, the
	// shape the generic-plan switch produced before #9586.
	PackageManifestDependencyReadDuration metric.Float64Histogram
	// PackageManifestDependencyReadPages records how many keyset pages one
	// completed manifest dependency read issued (#9586). Label: read.
	PackageManifestDependencyReadPages metric.Int64Histogram
	// PackageManifestDependencyReadDeltaUnion counts the delta-base union
	// decisions of manifest dependency reads, one per delta-active scope a
	// read reached (#9991). Labels: read and outcome (union_base_found,
	// union_base_unmatched, union_base_missing, union_scope_mismatch,
	// union_no_baseline, union_resolve_failed). Every outcome but
	// union_base_found returns that scope's delta rows only;
	// union_resolve_failed counts once per read whose lookups failed.
	PackageManifestDependencyReadDeltaUnion metric.Int64Counter
	// TerraformDriftReadDeltaUnion counts the delta-base union decisions
	// of the Terraform drift overlay readers (canonical backend rows,
	// backend facts, config resources; issue #10006), one per
	// delta-active scope a read reached. Labels: read and outcome (the
	// same union_* set as the manifest reader). Every outcome but
	// union_base_found returns that scope's delta rows only;
	// union_resolve_failed counts once per read whose lookups failed and
	// fails the read.
	TerraformDriftReadDeltaUnion metric.Int64Counter
	// CodeCallSymbolDefinitionReadDeltaUnion counts the delta-base union
	// decisions of code-call symbol definition reads, one per delta-active
	// scope a read reached (#10003 row 1). Same labels and outcome set as
	// PackageManifestDependencyReadDeltaUnion.
	CodeCallSymbolDefinitionReadDeltaUnion metric.Int64Counter
	// JVMReachabilityReadDeltaUnion counts the delta-base union decisions
	// of JVM reachability reads, one per delta-active scope a read reached
	// (#10003 row 2). Same labels and outcome set as
	// PackageManifestDependencyReadDeltaUnion.
	JVMReachabilityReadDeltaUnion metric.Int64Counter
	// SupplyChainImpactActiveEvidenceBranchRows counts rows each
	// active-evidence statement returned (#8880). Label: branch.
	SupplyChainImpactActiveEvidenceBranchRows metric.Int64Counter
	// SupplyChainImpactActiveEvidencePayloadBytes records the raw payload bytes
	// one active-evidence statement read (#9781). Label: branch, one of
	// payload_page, identity, or file_fold. A file_fold tail that climbs
	// while payload_page holds means the fold is absorbing a larger JS/TS
	// corpus; a payload_page tail that climbs means retained payloads grow
	// toward the evidence payload-byte budget.
	SupplyChainImpactActiveEvidencePayloadBytes metric.Int64Histogram
	// SupplyChainImpactActiveEvidenceGuardRows counts rows the foreign-key
	// guard statement returned (#8880). The guard admits only rows carrying
	// an identity key no branch probes for their kind, so any increment means
	// a payload contract drifted; the WARN log line names the kinds.
	SupplyChainImpactActiveEvidenceGuardRows metric.Int64Counter
	// SupplyChainSuppressionDecisions counts reducer suppression-state
	// outcomes per supply-chain impact finding. Labels: domain
	// (supply_chain_impact) and outcome (one of active, not_affected,
	// accepted_risk, false_positive, ignored, expired, provider_dismissed,
	// scope_mismatch, advisory_retracted). Lets operators detect drift between VEX/operator
	// suppression intent and finding identity at 3 AM without re-running the
	// reducer.
	SupplyChainSuppressionDecisions metric.Int64Counter
	// SupplyChainImpactFanOut counts the outcomes of the one-hop holder
	// fan-out a supply-chain impact pass runs after its writer commit (#9695).
	// Labels: domain (supply_chain_impact), outcome (reopened,
	// replay_flagged, pending_noop, enqueued, dead_letter_reopened,
	// dead_letter_skipped, no_active_generation, shadow_would_skip (#11613:
	// counted when a succeeded reopen met every freshness condition but PR1
	// still reopened it), crash_recovery, deferred,
	// read_error, read_timeout, reopen_error, state_error), and cause (#9878:
	// epss, kev, advisory, suppression, package_evidence, mixed, other — the
	// evidence family of the committing pass's own generation; enrichment
	// generations are single-source, so epss and kev name an enrichment
	// re-trigger exactly). The read outcomes (read_error, read_timeout) also
	// carry site (#10564: holders, in_flight, in_flight_early,
	// manifest_generation, package, repository), naming the read that failed.
	// The in-flight narrowing outcomes (#10972 D4b) count one point per
	// in-flight claim the fan-out read: in_flight_kept (flagged, in both
	// reads), in_flight_narrowed (claimed after the pass's evidence load, not
	// flagged), in_flight_early_read_failed and in_flight_early_read_skipped
	// (flagged because the load-end read failed or was not taken). The dead-letter outcomes
	// (dead_letter_reopened, dead_letter_skipped) also carry failure_class
	// (#11147), the dead letter's prior class. reopened, replay_flagged,
	// pending_noop (a queued or already-flagged holder), enqueued,
	// dead_letter_reopened, dead_letter_skipped, and no_active_generation
	// count holder scopes; crash_recovery counts a pass that fanned out
	// only because its attempt count showed an earlier attempt may have died
	// before the fan-out; deferred counts holders carried to a later claim;
	// read_error, read_timeout, reopen_error and state_error count a failed
	// holder read, reopen, or own-item state update, each of which fails the
	// pass so the queue retries it.
	SupplyChainImpactFanOut metric.Int64Counter
	// SupplyChainImpactRekeyTotal counts supply-chain impact passes whose
	// writer commit changed a group's identity, by their closed re-key
	// outcome (#10408): merge (old group keys retired while new keys
	// committed), split (the pass dropped suppression coverage a group
	// named), member_only (keys rewritten in place, membership refreshed),
	// or retire_only (rows retired, nothing derived). Labels: domain
	// (supply_chain_impact) and outcome. A pass that re-derives identical
	// groups (an EPSS refresh, admission-only, bootstrap, rollover, or
	// same-key rewrite) counts nothing — unless it dropped suppression
	// coverage, which reports split — so the steady state is silence,
	// not a member_only floor. Read the rate by outcome as the rollout's
	// first measurement of alias-churn; a split rate needs a deliberate
	// suppression re-issue, a merge converges on its own. Emitted from the
	// pass dispatcher in supplychain core's rekey_signals.go.
	SupplyChainImpactRekeyTotal metric.Int64Counter
	// SupplyChainImpactSuppressionCarriedViaMember counts suppression
	// coverage a re-key wave carried through a member anchor that is not
	// the finding's group key (#10408 L3, promoted to an instrument in
	// L7). Labels: domain (supply_chain_impact) and the re-key outcome of
	// the carrying pass. The same pass also reports the tally on the
	// suppression_carried_via_member result sub-signal.
	SupplyChainImpactSuppressionCarriedViaMember metric.Int64Counter
	// SupplyChainImpactSuppressionIdentityMatched counts scope-matched
	// suppression decisions by the identity field and route through which
	// the winning suppression named the finding (#10409 D1). Scope-mismatch
	// decisions are excluded: their identity named the finding but the
	// scope as a whole did not match. Labels: domain (supply_chain_impact),
	// matched_field (cve_id or advisory_id), and matched_via (direct for
	// the finding's own ids, group_member for an alias-group member). The
	// group_member rate is the operator's alias-match volume signal.
	SupplyChainImpactSuppressionIdentityMatched metric.Int64Counter
	// SupplyChainImpactSuppressionOrphanedBySplit counts loaded, unexpired
	// suppressions naming a re-key-touched id that no new finding cites
	// anymore (#10408 L3, promoted to an instrument in L7). Labels:
	// domain (supply_chain_impact) and the re-key outcome of the
	// orphaning pass. A nonzero rate is the operator's re-issue list. The
	// same pass also reports the tally on the suppression_orphaned_by_split
	// result sub-signal.
	SupplyChainImpactSuppressionOrphanedBySplit metric.Int64Counter
	// SupplyChainImpactPassTotal counts supply-chain impact findings passes
	// by how they ran (#9779). Labels: domain (supply_chain_impact) and
	// mode (full, scoped, scoped_fallback_sentinel,
	// scoped_fallback_out_of_stamp — the closed set in supplychain core's
	// pass-mode constants). scoped counts re-derivations that loaded and
	// published the stamped CVEs only; full counts everything else,
	// including genuine passes and sentinel fallbacks;
	// scoped_fallback_sentinel counts one-hop passes whose stamp names an
	// unbounded change; scoped_fallback_out_of_stamp counts one-hop passes
	// that ran full because out-of-stamp active rows were found (#10415).
	// Read scoped against full to see the rollout's share,
	// and scoped_fallback_sentinel to see how often the cap binds.
	SupplyChainImpactPassTotal metric.Int64Counter
	// SupplyChainImpactPassOutcomeTotal counts completed supply-chain impact
	// findings passes by domain, mode, re-pend cause, whether the pass
	// changed output, and change class (#10972). Unlike pass_total it fires
	// right after the writer commit and before the holder fan-out, because
	// whether a pass changed anything is known only once the write returns.
	// A pass whose fan-out later fails is still counted once. Registered by
	// registerSupplyChainImpactPassOutcomeInstruments.
	SupplyChainImpactPassOutcomeTotal metric.Int64Counter
	// CrossScopeCompletionSuppressed counts producer passes whose ack skips
	// the cross-scope completion event because nothing a consumer reads
	// changed (#10972 PR-4), by producer domain. Registered by
	// registerCrossScopeCompletionSuppressedInstruments.
	CrossScopeCompletionSuppressed metric.Int64Counter
	// CloudSecurityFindingSliceSkippedWarnings counts covered-service
	// aws_warning facts a cloud security finding pass left out because the
	// scope's slice is dedicated to another service (#12538), by service
	// (guardduty, securityhub, inspector2, or trustedadvisor).
	CloudSecurityFindingSliceSkippedWarnings metric.Int64Counter
	// CloudSecurityFindingTransientTAWarningsExcluded counts transient
	// Trusted Advisor aws_warning facts a cloud security finding pass
	// excluded from TA coverage (#12523), by service
	// (trustedadvisor) and error_class (throttled or network_timeout).
	// The transient warning was excluded from TA coverage, so prior TA
	// rows stay in place (with no carry age bound) unless another signal
	// in the same generation (TA facts, a control-plane fact, or a
	// covering non-transient TA warning) covers TA.
	CloudSecurityFindingTransientTAWarningsExcluded metric.Int64Counter
	// SupplyChainImpactFanOutSiteDuration records, per holder fan-out pass,
	// the total seconds spent in each site the pass entered (in_flight_early,
	// inflight_read, holder_reads, holder_prefilter, reopen_loop,
	// state_update; #10972). in_flight_early is measured before the writer and
	// credited to the fan-out it feeds. Registered by
	// registerSupplyChainImpactFanOutSiteInstruments.
	SupplyChainImpactFanOutSiteDuration metric.Float64Histogram
	// SupplyChainSuppressionDiffTotal counts suppression diff decisions per
	// supply-chain impact pass (#10019). Labels: domain
	// (supply_chain_impact), outcome (ran, skipped_kind, skipped_duplicate,
	// skipped_never_activated, deferred_unactivated, read_error), and baseline
	// (admitted, oldest_retained, none). deferred_unactivated is the writer's
	// invariant fail-closed check: any count means the runtime guard was
	// bypassed or is not wired.
	SupplyChainSuppressionDiffTotal metric.Int64Counter
	// SupplyChainSuppressionDiffDuration records the wall time of one pass's
	// suppression diff, from the kind check through the walk. Labels: domain
	// and outcome, as the total above.
	SupplyChainSuppressionDiffDuration metric.Float64Histogram
	// SupplyChainSuppressionWalkTruncatedTotal adds the unwalked generation
	// count of a pass whose walk exceeded the pair cap. Labels: domain and
	// baseline. Net-zero changes inside the unwalked span stay on the
	// holders' cadence.
	SupplyChainSuppressionWalkTruncatedTotal metric.Int64Counter
	// SupplyChainSuppressionNoIdentityScopeTotal adds the distinct changed
	// suppressions that name neither a CVE nor an advisory id on either side
	// of the diff (#10409). Label: domain
	// only. The holder fan-out cannot reach those suppressions by id, so the
	// count is what waits on each holder's own next pass.
	SupplyChainSuppressionNoIdentityScopeTotal metric.Int64Counter
	// SupplyChainImpactWinnersResweepDuration records the wall time of one
	// committed supply-chain impact winners resweep statement (#9774). It is
	// registered by registerSupplyChainImpactWinnersInstruments.
	SupplyChainImpactWinnersResweepDuration metric.Float64Histogram
	// SupplyChainImpactWinnersRows counts winner rows a committed resweep
	// handled, labeled action (inserted, updated, deleted, unchanged).
	SupplyChainImpactWinnersRows metric.Int64Counter
	// SupplyChainImpactWinnersResweepSkipped counts resweeps that found another
	// in flight, so wrote and stamped nothing.
	SupplyChainImpactWinnersResweepSkipped metric.Int64Counter
	// SupplyChainImpactWinnersWatermarkAge reports the seconds since the last
	// read watermark this process saw, computed at scrape time from
	// supplyChainImpactWinnersWatermarkUnixNano so it climbs through a stall.
	SupplyChainImpactWinnersWatermarkAge      metric.Float64ObservableGauge
	supplyChainImpactWinnersWatermarkUnixNano *atomic.Int64
	// The winners contract signals of #11117, registered by
	// registerSupplyChainImpactWinnersContractInstruments: in-flight resweep
	// age and last commit time by path, stored and binary contract version,
	// committed fulls by start reason, and stand-downs.
	SupplyChainImpactWinnersInFlightAge         metric.Float64ObservableGauge
	SupplyChainImpactWinnersLastCommit          metric.Float64ObservableGauge
	SupplyChainImpactWinnersAuditLastSuccessAge metric.Float64ObservableGauge
	SupplyChainImpactWinnersContractVersion     metric.Int64ObservableGauge
	SupplyChainImpactWinnersFullResweeps        metric.Int64Counter
	SupplyChainImpactWinnersStandDowns          metric.Int64Counter
	// SupplyChainImpactWinnersFullSweep* are the bounded full sweep's
	// signals (#11119): batch wall time, resweep-lock wait, starts,
	// finishes, budget halvings, skips, aborts, and the in-progress, batches-done and
	// copies-scanned gauges. See
	// instruments_supply_chain_impact_winners_full_sweep.go.
	SupplyChainImpactWinnersFullSweepBatchDuration metric.Float64Histogram
	SupplyChainImpactWinnersFullSweepLockWait      metric.Float64Histogram
	SupplyChainImpactWinnersFullSweepStarts        metric.Int64Counter
	SupplyChainImpactWinnersFullSweepFinishes      metric.Int64Counter
	SupplyChainImpactWinnersFullSweepHalvings      metric.Int64Counter
	SupplyChainImpactWinnersFullSweepSkips         metric.Int64Counter
	SupplyChainImpactWinnersFullSweepAborts        metric.Int64Counter
	SupplyChainImpactWinnersFullSweepInProgress    metric.Int64Gauge
	SupplyChainImpactWinnersFullSweepBatchesDone   metric.Int64Gauge
	SupplyChainImpactWinnersFullSweepCopiesScanned metric.Int64Gauge
	supplyChainImpactWinnersContract               *winnersContractState
	// SupplyChainImpactWinnersSupportsNotReady counts winners maintainer ticks
	// (and audit ticks) refused because the supports table is not ready
	// (#10880 PR-C1); registered with the supports signals.
	SupplyChainImpactWinnersSupportsNotReady metric.Int64Counter
	// The stable_fact_key fill's signals (#10880 PR-C1k): steps by outcome, rows
	// by outcome, pauses by reason, and the marker-complete gauge.
	SupplyChainImpactStableKeyFillSteps    metric.Int64Counter
	SupplyChainImpactStableKeyFillRows     metric.Int64Counter
	SupplyChainImpactStableKeyFillPauses   metric.Int64Counter
	SupplyChainImpactStableKeyFillComplete metric.Int64Gauge
	// The key_presence fill's signals (#9975, #11626): steps by outcome, rows by
	// outcome, pauses by reason, and the marker-complete gauge.
	SupplyChainImpactKeyPresenceFillSteps    metric.Int64Counter
	SupplyChainImpactKeyPresenceFillRows     metric.Int64Counter
	SupplyChainImpactKeyPresenceFillPauses   metric.Int64Counter
	SupplyChainImpactKeyPresenceFillComplete metric.Int64Gauge
	// The owner_scope_id fill's signals (#11943 Stage 2A): steps by outcome,
	// rows by outcome, pauses by reason, and the marker-complete gauge.
	SupplyChainImpactOwnerScopeFillSteps    metric.Int64Counter
	SupplyChainImpactOwnerScopeFillRows     metric.Int64Counter
	SupplyChainImpactOwnerScopeFillPauses   metric.Int64Counter
	SupplyChainImpactOwnerScopeFillComplete metric.Int64Gauge
	// SupplyChainImpactFactWriteRejected counts impact-finding fact writes the
	// PR-C reject trigger refused (#10880); registered with the supports signals.
	SupplyChainImpactFactWriteRejected metric.Int64Counter
	// SupplyChainImpactStoredKeyMissing counts stored findings the writer read
	// with no stable key on the support or its fact twin (#10880 PR-C1 b);
	// registered with the supports signals.
	SupplyChainImpactStoredKeyMissing metric.Int64Counter
	// SupplyChainImpactStoredKeyFallback counts stored findings the writer read
	// through the fact_records fallback because the support key was NULL (#11415);
	// registered with the supports signals.
	SupplyChainImpactStoredKeyFallback metric.Int64Counter
	// The go-evidence lock signals of #11327, registered with the supports
	// signals: passes aborted before their write because the Go evidence they
	// loaded went stale, and the Go-modules fence's wait on the exclusive lock.
	SupplyChainImpactGoEvidenceRecheckAborts metric.Int64Counter
	GoFenceAdvisoryLockTimeouts              metric.Int64Counter
	GoFenceAdvisoryLockWait                  metric.Float64Histogram
	// The pass-side duration signals of #11327: wall time of the impact write
	// transaction by outcome, and the pass's wait on the shared go-evidence lock.
	SupplyChainImpactWriteTxDuration    metric.Float64Histogram
	SupplyChainImpactGoEvidenceLockWait metric.Float64Histogram
	// The per-statement write-transaction signal of #11430: wall time of one
	// statement group inside an impact write transaction, by statement and
	// outcome. Registered by registerSupplyChainImpactSupportsInstruments.
	SupplyChainImpactWriteTxStatementDuration metric.Float64Histogram

	// The per-support table signals of #10880 PR-B1, registered by
	// registerSupplyChainImpactSupportsInstruments.
	SupplyChainImpactSupportsRows                 metric.Int64Counter
	SupplyChainImpactSupportsBackfillSteps        metric.Int64Counter
	SupplyChainImpactSupportsReads                metric.Int64Counter
	SupplyChainImpactSupportsDrainRawRows         metric.Int64Histogram
	SupplyChainImpactSupportsDrainDuration        metric.Float64Histogram
	SupplyChainImpactSupportsBackfillReady        metric.Int64Gauge
	SupplyChainImpactSupportsDirtyScopes          metric.Int64Gauge
	SupplyChainImpactFactWriteStopArmed           metric.Int64Gauge
	SupplyChainImpactSupportsBackfillLastSuccess  metric.Int64Gauge
	SupplyChainImpactSupportsBackfillStepDuration metric.Float64Histogram
	// The bounded verification slices of the supports backfill (#10880
	// decision 6), registered by registerSupplyChainImpactSupportsInstruments.
	SupplyChainImpactSupportsVerifySlices        metric.Int64Counter
	SupplyChainImpactSupportsVerifySliceDuration metric.Float64Histogram
	// Coalesced per-asset dirty-trigger signals (#11943 Stage 1) and catalog/asset
	// index sync, invalidation, evaluation-mode, and backfill signals (#11943 Stage 2B-1),
	// registered by registerSupplyChainImpactAssetDirtyTriggerInstruments.
	SupplyChainImpactAssetDirtyTriggersEnqueued     metric.Int64Counter
	SupplyChainImpactAssetDirtyTriggersCompleted    metric.Int64Counter
	SupplyChainImpactAssetDirtyTriggersBacklogDepth metric.Int64Gauge
	SupplyChainImpactCatalogIndexSyncDuration       metric.Float64Histogram
	SupplyChainImpactCatalogIndexSyncRows           metric.Int64Counter
	SupplyChainImpactAssetInvalidationTargets       metric.Int64Counter
	SupplyChainImpactEvaluationMode                 metric.Int64Counter
	SupplyChainImpactAssetIndexBackfillComplete     metric.Int64Gauge
	// The keyed-resweep signals of #9805, registered by
	// registerSupplyChainImpactWinnersKeyedInstruments: keys recomputed per
	// keyed tick, dirty-log identifiers consumed, consumed rows by capture
	// source, audit repairs, and the dirty log's depth and oldest-row age.
	SupplyChainImpactWinnersKeysPerSweep        metric.Int64Histogram
	SupplyChainImpactWinnersIdentifiersConsumed metric.Int64Counter
	SupplyChainImpactWinnersCaptureRows         metric.Int64Counter
	SupplyChainImpactWinnersBackstopRepairs     metric.Int64Counter
	SupplyChainImpactWinnersDirtyLogDepth       metric.Float64ObservableGauge
	SupplyChainImpactWinnersDirtyLogOldestAge   metric.Float64ObservableGauge
	supplyChainImpactWinnersDirtyLog            *supplyChainImpactWinnersDirtyLog
	supplyChainImpactWinnersStaging             *supplyChainImpactWinnersStaging
	// SupplyChainImpactWinnersStagingDepth and ...StagingOldestAge report the
	// shared staging queue's backlog (#10837 direction C): rows waiting to
	// collapse and the age of the oldest staged row. Registered by
	// registerSupplyChainImpactWinnersKeyedInstruments.
	SupplyChainImpactWinnersStagingDepth     metric.Float64ObservableGauge
	SupplyChainImpactWinnersStagingOldestAge metric.Float64ObservableGauge
	// SupplyChainImpactWinnersStagingDepthUpperBound is 1 when the last
	// staging-depth sample (and so the dirty-log depth that unions it) is an
	// upper bound: the visible seq span past the exact-count cap (#11129),
	// and 0 when the depth is exact.
	SupplyChainImpactWinnersStagingDepthUpperBound metric.Float64ObservableGauge
	// SupplyChainImpactWinnersStagingCollapsed counts staged rows one keyed
	// tick collapsed into the dirty log (#10837 direction C). Registered by
	// registerSupplyChainImpactWinnersKeyedInstruments.
	SupplyChainImpactWinnersStagingCollapsed metric.Int64Counter
	// SupplyChainImpactWinnersScopeRemainderConverted counts the dirty-log
	// fact rows a keyed tick wrote when it converted the unapplied remainder
	// of a partly applied scope row (#11145). Registered by
	// registerSupplyChainImpactWinnersKeyedInstruments.
	SupplyChainImpactWinnersScopeRemainderConverted metric.Int64Counter
	// SupplyChainImpactWinnersScopePairs, ...ShardScopePairsDeferred,
	// ...ScopeRowsExpanded, ...DirtyLogScopeMarks and ...FullSweepPrefolds are
	// the budgeted keyed scope expansion and sweep prefold signals (#11836,
	// #11964). Registered by registerSupplyChainImpactWinnersScopeBudgetInstruments.
	SupplyChainImpactWinnersScopePairs              metric.Int64Counter
	SupplyChainImpactWinnersShardScopePairsDeferred metric.Int64Counter
	SupplyChainImpactWinnersScopeRowsExpanded       metric.Int64Counter
	SupplyChainImpactWinnersDirtyLogScopeMarks      metric.Float64ObservableGauge
	SupplyChainImpactWinnersFullSweepPrefolds       metric.Int64Counter
	supplyChainImpactWinnersScopeMarks              *supplyChainImpactWinnersScopeMarks
	// SupplyChainImpactWinnersSettleSkipped counts admitted dirty-log rows
	// the applied drain left queued, by reason (#9975 drain discriminator).
	// Registered by registerSupplyChainImpactWinnersKeyedInstruments.
	SupplyChainImpactWinnersSettleSkipped metric.Int64Counter
	// SupplyChainImpactWinnersAuditSkipped counts audits that could not take
	// the resweep lock, so ran no verification and queued nothing (#9957).
	SupplyChainImpactWinnersAuditSkipped metric.Int64Counter
	// SupplyChainImpactWinnersAuditRangeDuration records one staged audit
	// sweep range's wall time by outcome (#11131).
	SupplyChainImpactWinnersAuditRangeDuration metric.Float64Histogram
	// SupplyChainImpactStaleCopyRepairs counts the retraction-state flips a
	// supply_chain_impact pass wrote against its stored baseline (#10765),
	// labeled transition (active_to_retracted, retracted_to_active). The scope
	// that first derives a retraction counts its own flip too, so it is not a
	// count of holder fan-out repairs, and the stale copies still waiting are
	// not measured; read it with eshu_dp_supply_chain_impact_fanout_total and
	// the winners watermark age.
	// It is registered by registerSupplyChainImpactWinnersInstruments.
	SupplyChainImpactStaleCopyRepairs metric.Int64Counter
	// SupplyChainImpactWinnersTickPhaseDuration records the wall time of each
	// phase of one keyed winners tick, labeled phase (#9975). It is registered by
	// registerSupplyChainImpactWinnersKeyedInstruments.
	SupplyChainImpactWinnersTickPhaseDuration metric.Float64Histogram
	// SupplyChainImpactWinnersChunkedTicks counts keyed ticks that stopped at
	// the identifier chunk bound with dirty rows still queued, so stamped no
	// watermark (#9805 chunked consume). Steady state is zero outside a
	// backlog drain.
	SupplyChainImpactWinnersChunkedTicks metric.Int64Counter
	// SupplyChainImpactWinnersWriteConflicts counts writer and tick
	// statements the database aborted with a deadlock (40P01), a
	// serialization failure (40001), or the Dec 7 statement-timeout guard
	// tripping (57014), by site (writer_capture: the capture statement,
	// writer_commit: the writer transaction commit, tick: any keyed-tick
	// phase including the collapse, the settle, and the tick commit) and
	// failure_class (deadlock, serialization_failure, statement_timeout)
	// (#10851, Dec 7). The counter classifies the victim only: nothing
	// retries, the transaction rolls back and the queue re-drives it.
	// Steady state is zero; a rising rate names the contending site.
	// Registered by registerSupplyChainImpactWinnersKeyedInstruments.
	SupplyChainImpactWinnersWriteConflicts metric.Int64Counter
	// The advisory-group graph projection signals of #10411, registered by
	// registerAdvisoryGroupProjectionInstruments: groups reconciled by
	// outcome, AFFECTED_BY edges created and retracted, AdvisoryGroup
	// nodes deleted, oversized member unions, projection enqueue failures,
	// reconcile duration, enqueue-to-completion lag, the #11075
	// winners-watermark wait split (pre-claim lag, post-claim deferral,
	// watermark age and gap, wait verdicts by failure class and attempt
	// bucket), and the #12030 full-sweep hold classifications
	// (active_sweep, stalled_sweep, post_sweep_drain). Labels are domain,
	// a closed outcome, failure class, hold_state, origin, or reason, and
	// the closed attempt bucket only; no group, CVE, repository, or
	// package id ever reaches a label.
	AdvisoryGroupProjectionGroups               metric.Int64Counter
	AdvisoryGroupProjectionEdgesUpserted        metric.Int64Counter
	AdvisoryGroupProjectionEdgesRetracted       metric.Int64Counter
	AdvisoryGroupProjectionNodesDeleted         metric.Int64Counter
	AdvisoryGroupProjectionMemberUnionOversized metric.Int64Counter
	AdvisoryGroupProjectionEnqueueFailures      metric.Int64Counter
	AdvisoryGroupProjectionReconcileDuration    metric.Float64Histogram
	AdvisoryGroupProjectionLag                  metric.Float64Histogram
	AdvisoryGroupProjectionFirstClaimLag        metric.Float64Histogram
	AdvisoryGroupProjectionPostClaimDeferral    metric.Float64Histogram
	AdvisoryGroupProjectionWatermarkAge         metric.Float64Histogram
	AdvisoryGroupProjectionWatermarkGap         metric.Float64Histogram
	AdvisoryGroupProjectionWatermarkWaits       metric.Int64Counter
	AdvisoryGroupProjectionWatermarkMarkerLoss  metric.Int64Counter
	AdvisoryGroupProjectionWatermarkSweepHolds  metric.Int64Counter
	// InvariantViolations counts core data-platform invariant violations
	// caught by go/internal/invariant Always/Never assertions, labeled by
	// the closed assertion name (MetricDimensionInvariant). Registered by
	// registerRuntimeInvariantInstruments; recorded by
	// RecordInvariantViolation, usually through InvariantReporter wired
	// into invariant.SetViolationReporter.
	InvariantViolations metric.Int64Counter
	// SupplyChainRemediationDecisions counts reducer-owned advisory-only
	// safe-upgrade decisions per supply-chain impact finding (issue #595).
	// Labels: domain (supply_chain_impact), outcome (confidence label
	// exact, partial, or unknown), and reason (closed enum:
	// direct_upgrade_allowed, direct_range_blocked,
	// transitive_parent_upgrade_required, no_patched_version,
	// multiple_patched_branches, package_manager_unsupported,
	// manifest_range_missing, manifest_range_malformed,
	// installed_version_missing, installed_version_malformed).
	// Operators read this to see how often Eshu can compute an exact
	// upgrade path versus how many findings need parent-dependency or
	// ecosystem support to graduate from unknown without re-running the
	// reducer.
	SupplyChainRemediationDecisions metric.Int64Counter
	// SupplyChainSeverityDecisions counts, per supply-chain impact finding,
	// where the finding's severity came from (#9693). Labels: domain
	// (supply_chain_impact) and outcome (closed set: source_reported,
	// derived_from_vector, label_only, none). Operators read the
	// derived_from_vector and label_only rate to see OSV scopes regenerate
	// after the vector/label derivation lands, and a persistent none rate
	// on a source that publishes severity as a collector gap.
	SupplyChainSeverityDecisions    metric.Int64Counter
	ConfluenceHTTPRequests          metric.Int64Counter
	ConfluencePermissionDeniedPages metric.Int64Counter
	ConfluenceDocumentsObserved     metric.Int64Counter
	ConfluenceSectionsEmitted       metric.Int64Counter
	ConfluenceLinksEmitted          metric.Int64Counter
	ConfluenceSyncFailures          metric.Int64Counter
	AWSAPICalls                     metric.Int64Counter
	AWSThrottles                    metric.Int64Counter
	AWSAssumeRoleFailed             metric.Int64Counter
	AWSBudgetExhausted              metric.Int64Counter
	AWSCheckpointEvents             metric.Int64Counter
	AWSResourcesEmitted             metric.Int64Counter
	AWSRelationshipsEmitted         metric.Int64Counter
	AWSTagObservationsEmitted       metric.Int64Counter
	AWSFreshnessEvents              metric.Int64Counter
	AWSOrgAccessSkipped             metric.Int64Counter
	// AWSRelationshipEdges counts AWS relationship edge projection outcomes
	// (issue #805). Labels: relationship_type, join_mode (arn / bare_id /
	// correlation_anchor / unresolved). The unresolved join_mode is the bounded,
	// honest diagnostic surface for forward-looking targets that did not
	// materialize an edge because their endpoint node was not scanned in this
	// scope; resolved modes count materialized edges.
	AWSRelationshipEdges metric.Int64Counter
	// CrossScopeOwnershipContendedRows counts #5007 owner-ledger node rows a
	// graphowner Gate batch lost to a higher-order-key contributor from
	// another scope (cross-scope same-uid contention, resolved
	// deterministically by the Postgres owner ledger). Labels: family
	// (cloud_resource / ec2_instance / kubernetes_workload). Zero is the
	// common, healthy case; a sustained non-zero rate is the 3 AM signal that
	// two ingestion scopes are racing the same canonical node uid.
	CrossScopeOwnershipContendedRows metric.Int64Counter
	// LockOnlyGateLockedRows counts #5062/#5101 graphowner LockOnlyGate rows
	// written under the per-uid advisory-lock critical section (RDS/EC2/S3
	// posture and internet-exposure property writers, and the EC2 instance
	// identity writer). Labels: family (rds_posture / ec2_internet_exposure /
	// ec2_block_device_kms_posture / s3_internet_exposure /
	// ec2_instance_identity / indirect_exposure / cloudflare_node_properties). This is the operator-facing volume signal
	// LockOnlyGate had no metric for before #5101 — how much lock-only gating
	// traffic each posture/exposure writer is doing, alongside the pre-existing
	// "slow lock wait" structured log.
	LockOnlyGateLockedRows metric.Int64Counter
	// LockOnlyGateLockWaitDuration records the #5062/#5101 graphowner
	// LockOnlyGate advisory-lock acquisition wait, in seconds, for every chunk
	// (not only the >=100ms outliers the "slow lock wait" structured log
	// captures). Labels: family, the same closed enum as
	// LockOnlyGateLockedRows. Gives an operator the full lock-wait
	// distribution, not just the slow tail, to see whether lock-only
	// contention with a concurrent Gate-resolved base-property write is
	// trending up.
	LockOnlyGateLockWaitDuration metric.Float64Histogram
	// ReducerInputInvalidFacts counts reducer facts quarantined during typed
	// payload decode because a required identity field was missing or null
	// (issue #4568, input_invalid). Labels: domain (the reducer domain that
	// consumed the fact), fact_kind (the malformed fact kind). Each increment is
	// a per-fact dead-letter: the fact is skipped and NOT projected, while the
	// batch's valid facts still materialize, so one malformed fact never stalls a
	// scope generation's graph. A non-zero rate signals a collector emitting a
	// fact without its emitter-guaranteed identity fields — a genuine collector
	// defect an operator can locate through the paired structured error log
	// (fact_id + field). The count is a rate signal, not exactly-once: an intent
	// retried after a post-decode failure re-quarantines the same facts and may
	// over-count, which is acceptable for an alerting rate.
	ReducerInputInvalidFacts metric.Int64Counter
	// ReducerInputInvalidFactWriteBatchSize records the row count of each
	// batched write to the durable reducer_input_invalid_facts read surface
	// (issue #4630), one observation per intent that quarantined at least one
	// fact (persistQuarantinedFacts, factschema_decode.go). No labels: the
	// batch is always one reducer intent's quarantined facts across every
	// domain, so a domain breakdown would defeat the point of batching one
	// round trip per intent. Compare against
	// ReducerInputInvalidFacts (the per-fact counter) to see the write
	// amplification ratio; a healthy deployment keeps this close to 1
	// (nearly every intent that emits ReducerInputInvalidFacts writes exactly
	// once).
	ReducerInputInvalidFactWriteBatchSize metric.Float64Histogram
	// ReducerInputInvalidFactsCommitted counts rows successfully committed to
	// reducer_input_invalid_facts (issue #4630). No labels. This is the
	// write-success counterpart to ReducerInputInvalidFacts (which counts
	// every quarantine regardless of durable-write outcome); a sustained gap
	// between the two signals a durable-write outage — the fact is still
	// safely quarantined (the batch's valid facts still project) but the
	// operator-facing durable row is missing.
	ReducerInputInvalidFactsCommitted metric.Int64Counter
	// ReducerInputInvalidFactWriteErrors counts failed batched writes to
	// reducer_input_invalid_facts (issue #4630). Labels: reason (a bounded
	// enum, currently only "write_error"). This write is best-effort and
	// never fails the owning reducer intent (persistQuarantinedFacts,
	// factschema_decode.go swallows the error after logging and counting it
	// here) — a non-zero rate is an operator signal that the durable
	// quarantine read surface is degraded, not that facts are being lost from
	// the graph (they remain correctly quarantined either way).
	ReducerInputInvalidFactWriteErrors metric.Int64Counter
	// QueryInputInvalidFactsDuration records the wall-clock duration of the
	// bounded reducer_input_invalid_facts read (issue #4630,
	// POST /api/v0/admin/input-invalid-facts/query), regardless of outcome.
	// No labels: the route is always scoped to one scope/generation, so a
	// per-domain breakdown would not add diagnostic value over the existing
	// structured request log.
	QueryInputInvalidFactsDuration metric.Float64Histogram
	// QueryInputInvalidFactsErrors counts failed reducer_input_invalid_facts
	// reads (issue #4630). Labels: reason (a bounded enum: "timeout" or
	// "store_error").
	QueryInputInvalidFactsErrors metric.Int64Counter
	// QueryChangedSincePoisonedLinksDuration records the wall-clock duration
	// of the bounded changed_since_scope_cursor poisoned/retrying read
	// (#7290, POST /api/v0/admin/changed-since/poisoned-links/query),
	// regardless of outcome. No labels: the route is a bounded fleet-wide
	// page, so a per-status breakdown would not add diagnostic value over the
	// existing structured request log.
	QueryChangedSincePoisonedLinksDuration metric.Float64Histogram
	// QueryChangedSincePoisonedLinksErrors counts failed changed-since
	// poisoned/retrying-link reads (#7290). Labels: reason (a bounded enum:
	// "timeout" or "store_error").
	QueryChangedSincePoisonedLinksErrors metric.Int64Counter
	// RecoveryScopesSkipped counts scopes an operator refinalize
	// (POST /api/v0/admin/recover-generations, POST /api/v0/admin/refinalize)
	// considered but did not re-enqueue, so a partial graph rebuild is visible
	// on a dashboard and not only in the HTTP response (issue #7116). Labels:
	// reason, the closed recovery.SkipReason* set (no_recoverable_generation,
	// newest_generation_not_failed, no_active_generation, unknown_scope). Never
	// carries scope ids.
	RecoveryScopesSkipped metric.Int64Counter
	// RecoveryDeltaActiveScopes counts scopes an operator refinalize
	// re-enqueued through a delta generation (issue #7797). A delta carries
	// only the files that changed since its baseline, so after a graph wipe
	// those scopes stay incomplete until a full generation activates. Labels:
	// outcome, the closed recovery.DeltaActiveOutcome* set (reindex_requested,
	// reindex_unsupported). Never carries scope ids. Registered in
	// instruments_recovery_delta_active.go.
	RecoveryDeltaActiveScopes metric.Int64Counter
	// IngestionSuccessorGuardDecisions counts destructive-successor guard
	// decisions (#8750) by kind (full, delta), the closed
	// SuccessorGuardRule* rule set, and outcome (stored, refused).
	IngestionSuccessorGuardDecisions metric.Int64Counter
	// IngestionGenerationOutcomes counts refresh outcomes at ingestion commit
	// (#10020) by collector_kind, outcome (minted, skipped) and reason (none,
	// or the closed RefreshSkipReasons set). Never carries a scope id.
	// Registered in refresh.go.
	IngestionGenerationOutcomes metric.Int64Counter
	// IngestionSuccessorHeldStaleScopes reports, by collector_kind, the scopes
	// whose consecutive commits the destructive-successor guard keeps
	// refusing (#9694). SuccessorHolds is the process-local tracker that
	// feeds it; the ingestion store records into it. Registered in
	// refresh.go.
	IngestionSuccessorHeldStaleScopes metric.Int64ObservableGauge
	SuccessorHolds                    *SuccessorHoldTracker
	// ProjectorDeltaUnion counts delta-base union fact-load decisions by the
	// closed outcome set (union_base_found, union_base_missing_refused,
	// union_resolve_failed, union_scope_mismatch),
	// and ProjectorDeltaUnionFacts carries the base, delta, and union fact
	// counts behind each decision as histogram values (#7797). Labels never
	// carry scope ids, generation ids, or commit SHAs. Registered in
	// instruments_delta_union.go.
	ProjectorDeltaUnion      metric.Int64Counter
	ProjectorDeltaUnionFacts metric.Int64Histogram
	// ConfigArtifactCandidates counts the config-artifact candidates of the
	// deployment-artifact load of the repository story, repository context
	// and service story or context routes (issue #7951), by outcome:
	// hydrated (read or blank-checked under the per-repository floor and the
	// per-request budget), unhydrated (inside a list window but left unread
	// because the request budget ran out), list_truncated (one per related
	// repository whose file list was cut at the 5,000-file window; its
	// candidates past the window are unknown). A non-zero unhydrated or
	// list_truncated rate is the operator signal that responses carried a
	// budget or window reason. No repository label. Registered in
	// instruments_config_artifacts.go.
	ConfigArtifactCandidates metric.Int64Counter
	// ConfigArtifactDerives counts per-repository config-artifact derives
	// (#8155) by trigger (write, backfill, repair) and outcome (ok,
	// superseded, error, panic, timeout, canceled, encoding_unsupported,
	// fence_missing), and ConfigArtifactDeriveDuration records each derive's
	// wall time by trigger, on buckets from 1 ms to 30 s. No repository
	// label. Registered in instruments_config_artifacts.go; the content
	// Write emits trigger write since PR3b-2c-2, the reducer walker emits
	// triggers backfill and repair since PR3b-2.
	ConfigArtifactDerives        metric.Int64Counter
	ConfigArtifactDeriveDuration metric.Float64Histogram
	// IngestionClaimFenceRejections counts claim-plane commits the #9376
	// commit fence refused, by the closed reason set (stale_fence,
	// not_found, pin_unavailable, deadline, fence_token,
	// fence_claim_mismatch). IngestionCommitRepins counts re-pins during a
	// plane-path commit by outcome (ok, stale, error), and
	// IngestionCommitPinSlack records the latest pin deadline minus the Go
	// clock at the pre-COMMIT check. No id is a label. Registered in
	// instruments_ingestion_claim_fence.go.
	IngestionClaimFenceRejections metric.Int64Counter
	IngestionCommitRepins         metric.Int64Counter
	IngestionCommitPinSlack       metric.Float64Histogram
	// ConfigArtifactReconcile counts per-repository config-artifact walker
	// outcomes (#8155) by outcome (match, repaired, superseded, error,
	// skipped), and ConfigArtifactStaleRepos gauges the repositories
	// needing a derive at the last walker cycle by dirty-join reason. No
	// repository label. Registered and emitted since PR3b-2 in
	// instruments_config_artifacts.go.
	ConfigArtifactReconcile  metric.Int64Counter
	ConfigArtifactStaleRepos metric.Int64Gauge
	// ConfigArtifactShadowCompare counts per-repository config-artifact
	// shadow compare outcomes (#8155 PR3c) by outcome (match, mismatch,
	// stored_missing). A non-zero mismatch rate is the operator signal that
	// the stored read model disagrees with the live extractor; the request
	// still serves the live answer. No repository label. Registered in
	// instruments_config_artifacts.go since PR3c-shadow; the shadow wiring
	// slice first emits it.
	ConfigArtifactShadowCompare metric.Int64Counter
	// ConfigArtifactReads counts related repositories of the
	// deployment-artifact read path served stored or live (#8155 PR3c
	// stored cutover) by source (stored, live) and reason (trusted,
	// missing, stale_version, stale_extractor, failed, mode_live,
	// stored_error). At 3 AM a slow story shows as a high source="live"
	// share, and its reason label names the cause. No repository label.
	// Registered in instruments_config_artifacts.go; the wiring slice
	// first emits it.
	ConfigArtifactReads metric.Int64Counter
	// QueryK8sSelectCandidateScanTruncated counts k8s SELECTS relationship
	// builds (GET /api/v0/entities/{id}/context on a Service or Deployment
	// K8sResource) whose K8sResource candidate scan hit the
	// repositorySemanticEntityLimit ceiling and was truncated (issue #5343
	// follow-up #5367: the scan is not yet paginated). Labels: direction
	// ("outgoing" for Service->Deployment, "incoming" for Deployment->Service).
	// A non-zero rate is the 3 AM operator signal that a repo outgrew the
	// 5000-row K8sResource ceiling and some SELECTS edges may be missing from
	// the response; the response also carries relationships_complete=false
	// with reason k8s_resource_candidate_scan_truncated_at_5000 for the
	// specific request that hit it.
	QueryK8sSelectCandidateScanTruncated metric.Int64Counter
	// QueryOCIRegistryTruthTruncated counts bounded OCI registry-truth reads
	// (POST /api/v0/impact/trace-deployment-chain) whose tag-observation or
	// image-by-digest statement hit its LIMIT $row_limit and had to withhold
	// one or more image refs (issue #6590: those statements carried no LIMIT
	// at all before, so the declared per-key row bound was not enforced).
	// Labels: reason, the closed telemetry.AttrReason set
	// (tag_observation_row_limit | image_row_limit) naming which statement
	// shape overflowed. A non-zero rate is the 3 AM operator signal that a
	// deployment's OCI tag or digest fan-out exceeds
	// ociRegistryTruthRowLimit; the response also carries
	// image_registry_truth_complete=false with reason
	// oci_registry_truth_row_limit_reached and the withheld refs for the
	// specific request that hit it.
	QueryOCIRegistryTruthTruncated metric.Int64Counter
	// QueryScopedGrantDenied counts a scoped caller's read decided closed on
	// one of the #6786 Go-side grant-decision seams (GetEntityContext,
	// FetchWorkloadContextForOperation, ResolveWorkloadSelector) --
	// those routes stopped rendering the scoped grant as a Cypher predicate
	// (NornicDB v1.3.3 could silently drop it) and now decide admission in
	// Go instead, so this is the operator-visible replacement for what a
	// backend-side WHERE denial used to leave no trace of at all. Labels:
	// operation and reason.
	//
	// operation is the bounded caller-supplied value FetchWorkloadContextForOperation
	// and ResolveWorkloadSelector are invoked with, not a fixed
	// per-function constant -- GetEntityContext is the one exception, always
	// "entity_context". The full closed set actually emitted, by call site:
	// "entity_context" (GetEntityContext, handler.go), "workload_context"
	// (fetchWorkloadContext, workload_context.go), "service_context"
	// (fetchServiceWorkloadContext via GetServiceContext,
	// service_context_handler.go), "service_story" (BuildServiceStoryEnvelope
	// via GetServiceStory, service_story_handler.go), "service_investigation"
	// (fetchServiceWorkloadContextWithSelector via InvestigateService,
	// service_investigation.go), "deployment_trace" (fetchServiceTraceContext,
	// family_impact_trace_deployment.go), and "deployment_trace_selector"
	// (ResolveWorkloadSelector's own internal constant,
	// workload_selection.go -- distinct from the
	// "deployment_trace" its caller passes to the FOLLOW-UP
	// FetchWorkloadContextForOperation call in the same request). Adding a
	// caller with a new operation string does not require touching this
	// list -- it is documentation of the current closed set, not a runtime
	// enum -- but MUST update it in the same change so this comment does not
	// drift from the emitted values again (see TestQueryScopedGrantDeniedOperationValues,
	// entity, and TestResolveWorkloadSelectorOperationLabel, deployment,
	// which each pin one call site's literal against this list).
	//
	// reason is "grant_denied" for an ordinary scoped-caller-not-granted-this-row
	// outcome, expected at whatever rate scoped callers probe ids they cannot
	// see. The scoped name reads filter by grant in Cypher first (#6801), so
	// on those paths grant_denied counts only rows the backend returned despite
	// that predicate; or "backend_anchor_mismatch" for a row whose own id/name did not
	// match the request anchor at all -- never expected, and the 3 AM signal
	// that a backend regressed the query's identity anchor, paired with a
	// Warn log carrying the same reason.
	//
	// Only the top-level HTTP-visible decision points above count here, not
	// every internal candidate-filtering pass that feeds one of them (e.g.
	// FetchWorkloadRepositoryForAccess's DEFINES re-check, or
	// HydrateResolvedEntityRepoIdentity's hydration re-check): those decide a
	// component the top-level function still has to act on, and counting
	// both would report one caller-visible denial as two or three. For the
	// same reason a request that tries more than one lookup
	// (fetchServiceWorkloadContext's name, id, and read-model fallbacks, or
	// ResolveWorkloadSelector's id then name lookup) counts "grant_denied"
	// at most once, and only when no lookup admitted a workload: a denied
	// first lookup followed by an admitted second one is a successful
	// request, not a denial (#6786 review).
	QueryScopedGrantDenied metric.Int64Counter
	// QueryImpactScopedPathsWithheld counts traversal paths (or whole
	// answers) the #5167 impact routes withheld from a scoped caller because a
	// node on them is not owned by the caller's grant (impact/ownership).
	// Labels: route (the three POST /api/v0/impact/{trace-resource-to-code,
	// explain-dependency-path, trace-exposure-path} patterns) and reason
	// (ungranted_node, unchecked_over_cap, withheld_sink_class,
	// anchor_ungranted). A rising unchecked_over_cap rate is the 3 AM signal
	// that pages are larger than the ownership budget at the callers' grant
	// sizes, so answers come back truncated.
	QueryImpactScopedPathsWithheld metric.Int64Counter
	// SupplyChainImpactReadRoute counts every supply-chain impact list, count,
	// inventory, grouped-inventory and explain read statement by the read model its
	// route function chose (#10880 PR-B2a): winners, winners_supplement (unscoped
	// precise), supports_grant, supports_image, supports_finding_id (the public-id
	// explain), supports_selector (the ungranted explain selector read: a CVE or an advisory
	// driven from its own key's index, or a finding id with neither driven from the identity
	// indexes, #11370), or legacy (the gate off). The label is bounded to those seven values. A refused
	// list, count, inventory or grouped call still counts the route it tried, so an
	// operator reads which route 503s; an explain counts only the statements it runs
	// (a refused explain counts nothing). With the route span attribute it also names
	// which statement shape ran.
	SupplyChainImpactReadRoute metric.Int64Counter
	// SupplyChainImpactReadDuration observes the wall time of one supply-chain
	// impact read statement by the same route label, so a slow read is attributed
	// to the read model that ran it and the QA reading (candidate counts and skew)
	// can be tied to a route (#10880 PR-B2a). The duration covers the statement and
	// the scan of its rows, plus the jit-off transaction on the routes that open one.
	SupplyChainImpactReadDuration metric.Float64Histogram
	// QueryImpactOwnershipCheckDuration observes one impact ownership
	// statement's wall time (one chunk of at most ownership.ChunkSize = 50
	// keys), labelled by route, node_label (WorkloadInstance, CloudResource,
	// TerraformStateResource) and outcome (ok, error). It is the per-class
	// cost the ownership budget in impact/ownership/budget.go is sized from.
	QueryImpactOwnershipCheckDuration metric.Float64Histogram
	// QueryResourceToCodeTraversalDuration observes the trace-resource-to-code
	// graph-stage wall time (#7931 option C, observability only): traversal
	// build plus the bounded graph run, excluding Go-side page shaping (which
	// the query.resource_to_code.traversal span duration covers). Labelled by
	// route (the POST /api/v0/impact/trace-resource-to-code pattern),
	// node_label (the resolved anchor's closed Cypher label, never an id or
	// name) and outcome (ok, error). Nil-tolerant emission: a nil Instruments
	// or a nil histogram records nothing, so tests can build Handler without
	// the full telemetry stack.
	QueryResourceToCodeTraversalDuration metric.Float64Histogram
	// QueryScopeGrantInlineCapped counts scoped-token reads whose grant set
	// overflowed the SHAPE-A inline-map cap (maxScopeGrantInlineTerms,
	// currently 128), so the USES and/or DEFINES-collision admission families
	// were truncated (issue #5408). The infra reads truncate both families. The
	// workload name reads (#6801; reasons workload_context_name and
	// deployment_trace_selector) truncate DEFINES-collision admission only. Counted once per read, not once per clause: one
	// request builds that disjunction more than once, and per-clause counting
	// would report a single degraded read as three.
	//
	// The degradation is fail-closed — the token loses collision/USES
	// admission for the overflow, so rows go missing but never appear that
	// should not, and direct-ownership and DEPLOYMENT_SOURCE admission still
	// apply. A non-zero rate is the 3 AM signal that a token is granted more
	// than 128 repositories and its reads are quietly incomplete (missing
	// infrastructure, or a missing DEFINES-only workload by name). The fix is
	// to widen the cap or move that caller to an all-scopes token, not to treat
	// the missing rows as absence.
	QueryScopeGrantInlineCapped metric.Int64Counter
	// InfraInventoryReads counts unscoped and scoped reads of the infra
	// resource aggregate routes by which store served them (#6793). Labels:
	// route (count, inventory) and source (read_model, graph). read_model
	// means the Postgres infra_resource_entities table served the
	// content-derived nodes, with one graph pass for the rest; graph means no
	// table served the read: the caller is a scoped token, the read model is
	// not ready (the backfill marker is not recorded yet, or a repository
	// carries a rolling-upgrade fence mark), or the category resolves only
	// graph-only labels (category=cloud). An unscoped graph share that does
	// not fall to near zero after a deploy means the backfill never completed
	// or fence marks are not draining (see InfraInventoryDirtyRepos).
	InfraInventoryReads metric.Int64Counter
	// InfraInventoryDerives counts content-writer derives of the infra read
	// model by outcome (#6793): ok, ok_unfenced_session (the derive succeeded
	// on a connection without the derive-aware writer setting, so the fence
	// marked its content writes and readers stay on the graph until the
	// reducer repairs them), skipped_not_installed (migration 109 not applied
	// yet; the content Write still succeeds and the backfill covers the
	// repository later), or error (the content Write fails and retries).
	InfraInventoryDerives metric.Int64Counter
	// InfraInventoryBackfillRuns counts background infra read model backfill
	// attempts by outcome: completed, already_complete, or failed (retried with
	// backoff). failed without a later completed means readers are still on the
	// graph path.
	InfraInventoryBackfillRuns metric.Int64Counter
	// GraphIDAnchorUnreachableNodes is the number of graph nodes with an id that
	// the labeled Neo4j entity-context anchor cannot reach, as of the last
	// successful census pass. It is a snapshot, not a point in time, and it keeps
	// its last good value when a later pass fails (#7212).
	GraphIDAnchorUnreachableNodes metric.Int64Gauge
	// GraphIDAnchorIDBearingNodes is the number of graph nodes that carry an id,
	// recorded from the same successful census pass as
	// GraphIDAnchorUnreachableNodes. An empty graph reads zero unreachable
	// nodes, so a metrics-based rollout gate reads "unreachable = 0 AND
	// id-bearing > 0" from this pair. A failed pass keeps its last good value
	// (#7212).
	GraphIDAnchorIDBearingNodes metric.Int64Gauge
	// GraphIDAnchorCensusLastSuccess is the Unix second of the last successful
	// census pass; time() minus this gauge is the age of the snapshot.
	GraphIDAnchorCensusLastSuccess metric.Int64Gauge
	// GraphIDAnchorCensusPasses counts census passes by the closed outcome set
	// ok and failed.
	GraphIDAnchorCensusPasses metric.Int64Counter
	// GraphIDAnchorCensusDuration measures each census pass.
	GraphIDAnchorCensusDuration metric.Float64Histogram
	// PackageManifestBackfillPasses counts elected, contended, and failed
	// sidecar-repair passes by the closed outcome set.
	PackageManifestBackfillPasses metric.Int64Counter
	// PackageManifestBackfillDuration measures each election and repair pass.
	PackageManifestBackfillDuration metric.Float64Histogram
	// PackageManifestBackfillLastSuccess is the Unix second of the last
	// successful elected pass; time() minus this gauge is pass age.
	PackageManifestBackfillLastSuccess metric.Int64Gauge
	// PackageManifestBackfillDirtyScopes is a capped dirty-scope count from
	// the elected pass. Its ceiling of 26 means more than one pass remains.
	PackageManifestBackfillDirtyScopes metric.Int64Gauge
	// PackageManifestBackfillCursorUpdated is the initial walk cursor's last
	// update time in Unix seconds, or zero before the first scope.
	PackageManifestBackfillCursorUpdated metric.Int64Gauge
	// PackageManifestBackfillReady is one when both sidecars are ready.
	PackageManifestBackfillReady metric.Int64Gauge
	// PackageManifestBackfillPageDuration measures each scope-rebuild
	// transaction (the start transaction and every fact page) from begin to
	// commit or rollback, by the closed outcome set committed, lock_timeout,
	// failed (#7663). Its count is the number of rebuild transactions.
	PackageManifestBackfillPageDuration metric.Float64Histogram
	// PackageManifestBackfillScopeLockWait measures how long each
	// scope-rebuild transaction waited for its ingestion_scopes row lock.
	PackageManifestBackfillScopeLockWait metric.Float64Histogram
	// PackageManifestBackfillScopeRebuilds counts scope rebuilds by phase
	// (initial, dirty_repair) and outcome (cleared, left_dirty, skipped,
	// disappeared, lock_timeout, failed).
	PackageManifestBackfillScopeRebuilds metric.Int64Counter
	// SecurityAlertKeyBackfillPasses counts elected, contended, and failed
	// security-alert reconciliation key backfill passes by closed outcome (#12012).
	SecurityAlertKeyBackfillPasses metric.Int64Counter
	// SecurityAlertKeyBackfillDuration measures each security-alert key
	// backfill election and pass by closed outcome (#12012).
	SecurityAlertKeyBackfillDuration metric.Float64Histogram
	// SecurityAlertKeyBackfillReady is 1 once the security-alert key ready
	// marker is present after an elected successful pass, else 0 (#12012).
	SecurityAlertKeyBackfillReady metric.Int64Gauge
	// SecurityAlertKeyBackfillOrphans is the remaining orphan count observed
	// after a completed elected security-alert key backfill pass (#12012).
	SecurityAlertKeyBackfillOrphans metric.Int64Gauge
	// SecurityAlertKeyBackfillLastSuccess is the Unix second of the last
	// successful elected security-alert key backfill pass (#12012).
	SecurityAlertKeyBackfillLastSuccess metric.Int64Gauge
	// RelationshipReferenceKeyBackfillPasses counts elected, contended, and
	// failed relationship reference candidate key backfill passes by closed
	// outcome (#12019).
	RelationshipReferenceKeyBackfillPasses metric.Int64Counter
	// RelationshipReferenceKeyBackfillDuration measures each relationship
	// reference candidate key backfill election and pass by closed outcome (#12019).
	RelationshipReferenceKeyBackfillDuration metric.Float64Histogram
	// RelationshipReferenceKeyBackfillReady is 1 once
	// relationship_reference_candidate_keys_v3 is present after an elected
	// successful pass, else 0 (#12019, #12533).
	RelationshipReferenceKeyBackfillReady metric.Int64Gauge
	// RelationshipReferenceKeyBackfillOrphans is the remaining orphan count
	// observed during Pass 3 verification sweeps and zero once the ready marker
	// is stamped (#12019).
	RelationshipReferenceKeyBackfillOrphans metric.Int64Gauge
	// RelationshipReferenceKeyBackfillLastSuccess is the Unix second of the
	// last successful elected relationship reference candidate key backfill
	// pass (#12019).
	RelationshipReferenceKeyBackfillLastSuccess metric.Int64Gauge
	// FactRecordsDomainFamilyBackfillPasses counts elected, contended, and
	// failed fact_records.domain_family backfill passes by closed outcome
	// (#11944 Stage 2B PR2b).
	FactRecordsDomainFamilyBackfillPasses metric.Int64Counter
	// FactRecordsDomainFamilyBackfillDuration measures each
	// fact_records.domain_family backfill election and pass by closed outcome
	// (#11944 Stage 2B PR2b).
	FactRecordsDomainFamilyBackfillDuration metric.Float64Histogram
	// FactRecordsDomainFamilyBackfillReady is 1 once
	// fact_records_domain_family_v1 is stamped after a clean sweep, else 0
	// (#11944 Stage 2B PR2b).
	FactRecordsDomainFamilyBackfillReady metric.Int64Gauge
	// FactRecordsDomainFamilyBackfillRowsUpdated counts committed
	// fact_records rows whose NULL domain_family was backfilled (#11944 Stage
	// 2B PR2b).
	FactRecordsDomainFamilyBackfillRowsUpdated metric.Int64Counter
	// FactRecordsDomainFamilyBackfillLastSuccess is the Unix second of the
	// last successful elected fact_records.domain_family backfill pass (#11944
	// Stage 2B PR2b).
	FactRecordsDomainFamilyBackfillLastSuccess metric.Int64Gauge
	// PackageManifestNonASCIINames counts manifest dependency rows, written by
	// the ingester's sidecar writer, whose package name holds a non-ASCII byte.
	// Their consumption keys keep those letters as written instead of folding
	// them onto an ASCII name (#9584), so they join only an identically
	// spelled advisory. Labeled by the closed ecosystem set.
	PackageManifestNonASCIINames metric.Int64Counter
	// InfraInventoryReconcile counts repositories the reducer's infra read
	// model reconcile checked, by outcome: match (table equals
	// content_entities), suspect (it differed once and is re-checked next
	// cycle; nothing written), repaired (it differed on two checks and was
	// re-derived under the repository lock), fenced (it carried a
	// rolling-upgrade fence mark and was re-derived, once per mark), or error
	// (a repository check or repair failed, or a whole cycle failed: any
	// cycle error, such as reading the fence state, listing fence-marked
	// repositories, or claiming the walk page, counts once; retried next
	// cycle). A sustained repaired or fenced rate outside a deploy window
	// means some content writer is not deriving.
	InfraInventoryReconcile metric.Int64Counter
	// InfraInventoryReconcileDuration records the wall time of one ready
	// reconcile cycle (at most the configured repository budget), failed
	// cycles included; a cycle that ran before the backfill marker exists is
	// not recorded.
	InfraInventoryReconcileDuration metric.Float64Histogram
	// InfraInventoryDirtyRepos records, each reducer reconcile cycle, how many
	// repositories carry a rolling-upgrade fence mark (#6793). While it is
	// above zero, unscoped infra aggregate reads stay on the graph.
	InfraInventoryDirtyRepos metric.Int64Gauge
	// InfraInventoryDirtyOldestAge records the age of the oldest fence mark at
	// each reducer reconcile cycle; a growing value means nothing is draining.
	InfraInventoryDirtyOldestAge metric.Float64Gauge
	// ProjectorInputInvalidFacts counts projector canonical-extractor facts
	// quarantined during typed payload decode because a required identity field
	// was missing or null (input_invalid). Labels: stage (the projector
	// canonical extractor that consumed the fact, e.g.
	// "oci_registry_canonical"), fact_kind (the malformed fact kind). Each
	// increment is a per-fact dead-letter: the fact is skipped and NOT
	// projected, while the batch's valid facts (OCI and non-OCI) still
	// materialize, so one malformed fact never fails the whole repository
	// generation's projection. A non-zero rate signals a collector emitting a
	// fact without its emitter-guaranteed identity fields — a genuine collector
	// defect an operator can locate through the paired structured error log
	// (fact_id + field). The count is a rate signal, not exactly-once: a
	// re-projected generation re-quarantines the same facts and may over-count,
	// which is acceptable for an alerting rate. This is the projector-side
	// counterpart to ReducerInputInvalidFacts; the two are separate instruments
	// so an operator can tell which pipeline stage quarantined a fact.
	ProjectorInputInvalidFacts metric.Int64Counter
	// GCPRelationshipEdges counts GCP relationship edge projection outcomes
	// (issue #2348). Labels: relationship_type, join_mode (full_resource_name /
	// unresolved / partial / unsupported / invalid_type / empty_type /
	// unknown_state). full_resource_name counts materialized edges; every other
	// mode is the bounded, honest diagnostic surface for a relationship that did
	// not materialize an edge.
	GCPRelationshipEdges metric.Int64Counter
	// GCPMaterializationFacts counts GCP materialization input facts by reducer
	// domain and fact kind. Labels are bounded enums: domain and fact_kind. Raw
	// scope ids, generation ids, and provider resource names stay in logs/traces.
	GCPMaterializationFacts metric.Int64Counter
	// GCPMaterializationGraphWrites counts GCP materialization graph writes by
	// reducer domain and write kind (node or edge). Labels are bounded enums:
	// domain and kind.
	GCPMaterializationGraphWrites metric.Int64Counter
	// GCPFreshnessEvents counts GCP Cloud Asset Inventory feed freshness
	// events by bounded kind and action, mirroring AWSFreshnessEvents. Labels
	// are bounded enums: kind (asset_change / asset_deleted / unknown),
	// action (a closed intake or handoff action), and auth_path (see
	// AuthPathNotApplicable). Emitters: the webhook intake host (intake_stored,
	// intake_coalesced, intake_failed with auth_path "n/a", #9814), the
	// coordinator handoff loop (handoff and claim actions with "n/a"), and the
	// in-tree listener until it is removed (the full intake action set with the
	// real auth_path). Raw asset names, parent
	// scope ids, and push payload bodies must never appear in these metric
	// labels; the push payload body is dropped entirely and never reaches
	// logs, traces, or metrics.
	GCPFreshnessEvents metric.Int64Counter
	// GCPFreshnessFanOut records the number of configured scopes one GCP
	// freshness trigger resolved to (#4338). A CAI asset-change event carries
	// no content_family signal, so one trigger legitimately fans out to every
	// configured scope sharing (parent_scope_kind, parent_scope_id,
	// asset_type_family, location_bucket) regardless of content_family. This
	// histogram is the fan-out cardinality distribution an operator reads to
	// confirm the coordinator is not systematically over- or under-scanning.
	// No labels; value is the resolved scope count for one trigger.
	GCPFreshnessFanOut metric.Int64Histogram
	// ObservabilityCoverageEdges counts observability COVERS edge projection
	// outcomes (issue #391 PR3). Labels: coverage_signal (alarm / composite_alarm
	// / dashboard / log_group / trace_sampling) and resolution_mode (arn /
	// bare_id / correlation_anchor). It counts only materialized exact-coverage
	// edges; provenance-only coverage (derived/ambiguous/unresolved/stale/
	// rejected) never produces an edge and is surfaced by the
	// ObservabilityCoverageCorrelations counter and the completion log instead.
	// Lets an operator answer "which coverage signal class is materializing
	// COVERS edges, and by which identity path?" at 3 AM.
	ObservabilityCoverageEdges metric.Int64Counter
	// IncidentRoutingEvidence counts PagerDuty incident-routing graph evidence
	// projection outcomes (issue #1168). Labels: domain
	// (incident_routing_materialization), outcome (exact / drifted / ambiguous /
	// unresolved / stale / rejected / permission_hidden / missing), source
	// (declared / applied / observed / provenance), and kind (intended_routing /
	// applied_routing / live_routing / routing). It never labels incident ids,
	// service names, PagerDuty object ids, Jira keys, commits, PRs, or image refs.
	IncidentRoutingEvidence metric.Int64Counter
	// IAMCanAssumeEdges counts IAM CAN_ASSUME trust-graph edge projection
	// outcomes (issue #1134 PR2). Labels: principal_kind (role / user — the
	// resolved assuming-principal node type) and resolution_mode (arn). It counts
	// only materialized edges; external, AWS-service, wildcard, account-root, and
	// unscanned assume-principals never produce an edge and are surfaced by the
	// "iam can-assume materialization completed" completion log's skip tally
	// instead. Lets an operator answer "which assuming-principal kind is
	// materializing CAN_ASSUME edges, and did a generation produce zero?" at
	// 3 AM.
	IAMCanAssumeEdges metric.Int64Counter
	// AWSCloudImageEdges counts AWS cloud-image edge projection outcomes (issue
	// #5450). Label: resolution_mode (container_image_digest — the only
	// resolution path, an exact registry+repository@digest reference). It
	// counts only materialized CloudResource -> ContainerImage edges; the
	// tag-only ECS policy skip, an unresolved digest, an unparseable digest
	// ref, and an unscanned source endpoint never produce an edge and are
	// surfaced by the "aws cloud image materialization completed" completion
	// log's skip tally instead. Lets an operator answer "are
	// LambdaFunctionUsesImage edges landing, and did a generation produce
	// zero?" at 3 AM.
	AWSCloudImageEdges metric.Int64Counter
	// CloudResourceOwnershipLinks counts derived CloudResource and
	// OciRegistryRepository ownership correlation outcomes (#12462) by closed
	// resource_type, outcome, and resolution_mode (MatchBasis or "none").
	CloudResourceOwnershipLinks metric.Int64Counter
	// TerraformStateCloudEdges counts Terraform-state-to-cloud APPLIED_AS edge
	// outcomes (#12219) by closed outcome (materialized, unmanaged, ambiguous,
	// skipped).
	TerraformStateCloudEdges metric.Int64Counter
	// TerraformStateCrossStackEdges counts Phase 2 cross-stack Terraform edges
	// (APPLIED_FROM_MODULE, READS_REMOTE_STATE, READS_CLOUD_RESOURCE) by closed
	// edge_type and outcome (materialized, ambiguous, unresolved, skipped).
	TerraformStateCrossStackEdges metric.Int64Counter
	// TerraformStateTagCorrelations counts Phase 2 normalized tag-join
	// decisions (TAG_CORRELATED_WITH) and bounded lookup truncations by closed
	// outcome (matched_unambiguous, ambiguous_refused, skipped, truncated).
	TerraformStateTagCorrelations metric.Int64Counter
	// KubernetesLiveObjectRows counts kubernetes_live_objects_current row
	// outcomes (#12230) per cluster generation projection by bounded outcome
	// (projected, stale_skipped, deleted, pruned, quarantined).
	KubernetesLiveObjectRows metric.Int64Counter
	// SupplyChainReadModelRows counts supply-chain read model row outcomes
	// (#12257) by bounded table (sbom_components_current,
	// security_scanning_alerts_current, cicd_runs_current,
	// cicd_deployments_current) and outcome (projected, stale_skipped,
	// deleted, pruned, quarantined, superseded).
	SupplyChainReadModelRows metric.Int64Counter
	// CurrentStateReadModelRows counts Goal 5 current-state read model row
	// outcomes (#12262) by bounded table (work_items_current,
	// vault_inventory_current, gcp_iam_bindings_current) and outcome
	// (projected, stale_skipped, deleted, pruned, quarantined, superseded,
	// skipped, principal_filtered).
	CurrentStateReadModelRows metric.Int64Counter
	// ObservabilityAssetRows counts observability_assets_current row outcomes
	// (#12235) per scope generation projection by bounded outcome
	// (projected, stale_skipped, deleted, pruned, quarantined).
	ObservabilityAssetRows metric.Int64Counter
	// PagerDutyEntityRows counts pagerduty_entities_current row outcomes
	// (#12235) per scope generation projection by bounded outcome
	// (projected, stale_skipped, deleted, pruned, quarantined).
	PagerDutyEntityRows metric.Int64Counter
	// IncidentsCurrentRows counts incidents_current row outcomes (#12235) per
	// scope generation projection by bounded outcome
	// (projected, stale_skipped, deleted, pruned, quarantined).
	IncidentsCurrentRows metric.Int64Counter
	// ReadModelZeroRefresh counts #12436 zero-refresh decisions for the
	// observability_assets and pagerduty read-model lanes by bounded lane and
	// outcome (emitted, skipped_no_prior_rows, refreshed, superseded). Prune volume stays
	// on the lanes' *_rows_total{outcome="pruned"} counters.
	ReadModelZeroRefresh metric.Int64Counter
	// DNSRecordMaterializationRecords counts multi-cloud DNS record materialization
	// record outcomes (#12224) by bounded provider (aws, gcp, azure) and outcome
	// (materialized, fingerprinted, skipped_invalid).
	DNSRecordMaterializationRecords metric.Int64Counter
	// DNSRecordMaterializationEdges counts multi-cloud DNS record IN_ZONE and
	// ROUTES_TO edge resolution outcomes (#12224) by bounded provider (aws, gcp,
	// azure) and outcome (in_zone, routes_to, zone_unresolved, target_unresolved,
	// target_ambiguous).
	DNSRecordMaterializationEdges metric.Int64Counter
	// TerraformCatalogDeclarationsProjected counts Terraform provider and
	// module catalog declarations projected into Postgres (#12225) by closed
	// kind (provider, module) and source_kind (lockfile, required_providers,
	// provider_block, applied_state, registry, git, local).
	TerraformCatalogDeclarationsProjected metric.Int64Counter
	// TerraformCatalogQueryDuration measures Postgres reads behind
	// GET /api/v0/terraform/providers and GET /api/v0/terraform/modules (#12225)
	// by closed operation (list_providers, list_modules, excluded_providers,
	// excluded_modules, module_consumer_counts, module_relationships) and outcome (ok, error).
	TerraformCatalogQueryDuration metric.Float64Histogram
	// CloudflareMatchedOrigins counts Cloudflare proxied DNS records matched to
	// a unique AWS or GCP origin candidate (#12303) by bounded origin provider
	// (aws, gcp) and resolution_mode (hostname_exact, ip_unique).
	CloudflareMatchedOrigins metric.Int64Counter
	// CloudflareUnresolvedOriginTargets counts proxied Cloudflare DNS records
	// that did not emit origin edges (#12303) by closed reason
	// (no_matching_origin, ambiguous_origin_match, target_redacted,
	// origin_evidence_truncated).
	CloudflareUnresolvedOriginTargets metric.Int64Counter
	// CloudflareOriginBypassFindings counts Cloudflare origin-bypass posture
	// evaluations (#12303) by outcome (protected, bypass_risk, unknown) and
	// closed reason.
	CloudflareOriginBypassFindings metric.Int64Counter
	// QueryReadCacheRequests counts query read-cache middleware request outcomes
	// by closed route family and outcome (#12490). Registered by
	// registerQueryReadCacheInstruments.
	QueryReadCacheRequests metric.Int64Counter
	// QueryReadCacheEvictions counts query read-cache entry evictions by closed
	// route family and reason (#12490). Registered by
	// registerQueryReadCacheInstruments.
	QueryReadCacheEvictions metric.Int64Counter
	// QueryReadCacheEntries records the current live entry count in the query
	// read cache (#12490). Registered by registerQueryReadCacheInstruments.
	QueryReadCacheEntries metric.Int64Gauge
	// QueryReadCacheBytes records the current cached payload byte footprint in
	// the query read cache (#12490). Registered by
	// registerQueryReadCacheInstruments.
	QueryReadCacheBytes metric.Int64Gauge
	// S3LogsToEdges counts S3 LOGS_TO server-access-log edge projection outcomes
	// (issue #1144 PR2). Label: resolution_mode (name — the only resolution path,
	// bucket-name equality against the in-memory join index). It counts only
	// materialized edges; cross-account, out-of-scope, and unscanned log targets
	// never produce an edge and are surfaced by S3LogsToSkipped and the "s3
	// logs-to materialization completed" completion log instead. Lets an operator
	// answer "are LOGS_TO edges landing, and did a generation produce zero?" at
	// 3 AM.
	S3LogsToEdges metric.Int64Counter
	// S3LogsToSkipped counts s3_bucket_posture facts that named a log target but
	// produced no LOGS_TO edge. Label: skip_reason (source_unresolved — the
	// posture fact's own bucket did not scan as a node; target_unresolved — the
	// named log bucket was not scanned in this scope, e.g. a cross-account central
	// log account). It is the bounded, honest graceful-degradation surface: a
	// rising target_unresolved rate means LOGS_TO edges are missing because the
	// central log bucket has not been scanned, not because the reducer silently
	// dropped facts. A blank logging_target_bucket (logging disabled) is NOT
	// counted here — it is the normal no-edge state.
	S3LogsToSkipped metric.Int64Counter
	// EC2UsesProfileEdges counts EC2 USES_PROFILE instance-profile edge projection
	// outcomes (issue #1146 PR-B). Label: resolution_mode (arn — the only
	// resolution path, exact instance-profile ARN equality against the in-memory
	// join index). It counts only materialized edges; cross-account, out-of-scope,
	// and unscanned profiles never produce an edge and are surfaced by
	// EC2UsesProfileSkipped and the "ec2 uses-profile materialization completed"
	// completion log instead. Lets an operator answer "are USES_PROFILE edges
	// landing, and did a generation produce zero?" at 3 AM.
	EC2UsesProfileEdges metric.Int64Counter
	// EC2UsesProfileSkipped counts ec2_instance_posture facts that named an
	// instance profile but produced no USES_PROFILE edge. Label: skip_reason
	// (source_unresolved — the posture fact carried no instance identity;
	// target_unresolved — the named instance profile was not scanned in this scope,
	// e.g. a cross-account profile). It is the bounded, honest graceful-degradation
	// surface: a rising target_unresolved rate means USES_PROFILE edges are missing
	// because the profile's account has not been scanned, not because the reducer
	// silently dropped facts. A blank instance_profile_arn (no attached profile) is
	// NOT counted here — it is the normal no-edge state.
	EC2UsesProfileSkipped metric.Int64Counter
	// IAMInstanceProfileRoleEdges counts IAM instance-profile HAS_ROLE edge
	// projection outcomes (issue #1299). Label: resolution_mode (arn — the only
	// resolution path, exact role ARN equality against the in-memory join index).
	// It counts only materialized edges; cross-account, out-of-scope, and
	// unscanned roles never produce an edge and are surfaced by
	// IAMInstanceProfileRoleSkipped and the completion log instead.
	IAMInstanceProfileRoleEdges metric.Int64Counter
	// IAMInstanceProfileRoleSkipped counts profile role_arns that produced no
	// HAS_ROLE edge. Label: skip_reason (source_unresolved — the instance-profile
	// fact carried no stable profile identity; target_unresolved — the named role
	// was not scanned in this scope, e.g. a cross-account role). Profiles with no
	// roles are not counted here because they are the normal no-edge state.
	IAMInstanceProfileRoleSkipped metric.Int64Counter
	// EC2InternetExposureDecisions counts EC2 internet-exposure node-property
	// decisions derived from ec2_instance_posture plus ENI/security-group/rule
	// evidence (issue #1301). Labels: outcome (exposed / not_exposed / unknown)
	// and reason. Unknown preserves missing reachability evidence instead of
	// converting it into a safe false.
	EC2InternetExposureDecisions metric.Int64Counter
	// EC2InternetExposureSkipped counts ec2_instance_posture facts that could not
	// produce a stable EC2 CloudResource uid. Label: skip_reason
	// (missing_identity / tombstone). Missing identities are counted and logged,
	// never fabricated.
	EC2InternetExposureSkipped metric.Int64Counter
	// EC2BlockDeviceKMSPostureDecisions counts EC2 block-device KMS posture
	// decisions derived from ec2_instance_posture joined to EBS volume and KMS
	// facts (issue #1304). Labels: outcome (encrypted / not_encrypted / mixed /
	// unknown) and reason. Unknown preserves missing volume facts, missing KMS key
	// facts, AWS-managed/default keys, detached volumes, and absent evidence
	// instead of converting them into a safe encrypted value.
	EC2BlockDeviceKMSPostureDecisions metric.Int64Counter
	// EC2BlockDeviceKMSPostureSkipped counts ec2_instance_posture facts that
	// could not attach to an existing EC2 CloudResource identity for posture
	// projection. Label: skip_reason (source_unresolved / tombstone). Missing EC2
	// identity is counted and logged, never fabricated.
	EC2BlockDeviceKMSPostureSkipped metric.Int64Counter
	// S3InternetExposureDecisions counts S3 internet-exposure node-property
	// decisions derived from s3_bucket_posture (issue #1232). Labels: outcome
	// (exposed / not_exposed / unknown) and reason. Unknown preserves partial or
	// absent evidence instead of converting it into a safe false.
	S3InternetExposureDecisions metric.Int64Counter
	// S3InternetExposureSkipped counts s3_bucket_posture facts that could not
	// attach to an existing S3 CloudResource node. Label: skip_reason
	// (source_unresolved). Missing bucket nodes are counted and logged, never
	// fabricated.
	S3InternetExposureSkipped metric.Int64Counter
	// AWSScanStatusStaleFence counts AWS scan-status rejections caused by a
	// stale fencing token, labeled by service, account, region, and the
	// operation (start, observe, commit) that was rejected. Operators read
	// this to separate the orphaned-row symptom in issue #612 from credential,
	// throttle, and network-class failures. A non-zero rate after the
	// orphan-handoff SQL widening means a stale collector instance is still
	// alive after its lease was reaped and is being correctly fenced out.
	AWSScanStatusStaleFence metric.Int64Counter
	// WorkflowClaimAttemptBudgetExhausted counts retryable workflow claim
	// failures that the bounded retry guard escalated to terminal because the
	// work item AttemptCount reached ClaimedService.MaxAttempts. Labeled by
	// collector_kind and source_system so the operator can attribute runaway
	// loops to the right collector. Pair with workflow_claims state counts to
	// see that runtime backpressure is working and failed_retryable rows are
	// no longer unbounded (issue #612).
	WorkflowClaimAttemptBudgetExhausted metric.Int64Counter
	// WorkflowClaimCommitObserverFailures counts ClaimedService post-commit
	// observer hook errors (ClaimedGenerationCommitObserver), labeled by
	// collector_kind and source_system. The hook runs after a durable commit
	// or an unchanged-generation resolution (#9420); its error never fails
	// the claim, so this counter and the claimed_generation_commit_observer_failed
	// span event are how an operator sees a source's progress state lag.
	WorkflowClaimCommitObserverFailures metric.Int64Counter
	// WorkflowClaimRetries counts retryable workflow claim failures that were
	// re-queued (not yet terminal), labeled by collector_kind, source_system,
	// and failure_class so an operator can see which collector family is
	// generating retry pressure and why, without high-cardinality labels.
	// failure_class is the bounded classified failure class: a closed set for
	// built-in collectors (collect_failure, commit_failure, registry_rate_limited,
	// ...) and a validated, pattern-bounded value for extension-host collectors
	// (issue #2699).
	WorkflowClaimRetries metric.Int64Counter
	// WorkflowClaimProviderThrottles counts retryable workflow claim failures
	// classified as provider rate-limiting/throttling, labeled by
	// collector_kind, source_system, and outcome (retry_after_honored or
	// poll_backoff). It lets an operator see provider backpressure per family
	// without putting provider targets, accounts, or URLs in labels
	// (issue #2699).
	WorkflowClaimProviderThrottles metric.Int64Counter
	// WorkflowClaimLeaseAge records the observed heartbeat age (seconds since the
	// last successful heartbeat) for an active claim, labeled by collector_kind
	// and source_system. Rising lease age before lease-TTL expiry is the 3 AM
	// signal that a collector family is stalling under load (issue #2699).
	WorkflowClaimLeaseAge metric.Float64Histogram
	// WorkflowClaimLeaseLost counts background workflow claim heartbeat
	// renewals that failed and canceled the active claim context, labeled by
	// collector_kind, source_system, and outcome (fenced or heartbeat_error)
	// (#12854).
	WorkflowClaimLeaseLost metric.Int64Counter
	// GraphWriteBackpressureEngaged counts graph writes that had to block waiting
	// for an in-flight permit because the write path was at its concurrency
	// ceiling, labeled by operation and gate ("canonical" or "semantic"; issue
	// #4448 split the single shared pool into these two independent classes so
	// one write class cannot starve the other). A non-zero rate is the 3 AM
	// signal that the graph backend is slow enough that the BackpressureExecutor
	// is slowing intake instead of letting concurrent writes time out and flood
	// the dead-letter queue (issue #3560). Sustained engagement means the
	// backend needs headroom or the per-gate ceiling needs tuning; zero means
	// writes on that gate never contended for a permit.
	GraphWriteBackpressureEngaged metric.Int64Counter
	// GraphWriteBackpressureWaitDuration records, in seconds, how long a graph
	// write blocked for an in-flight permit, labeled by operation and gate
	// ("canonical" or "semantic"; issue #4448). Only writes that actually
	// waited are recorded, so the histogram count equals
	// GraphWriteBackpressureEngaged and the distribution shows how hard
	// backpressure is biting per gate. Rising p95 wait on one gate without a
	// corresponding rise on the other is the signal that class needs its own
	// ceiling raised rather than the whole pool.
	GraphWriteBackpressureWaitDuration metric.Float64Histogram
	// CorrelationRuleMatches counts rule-match outcomes recorded by
	// engine.Evaluate.Results[i].MatchCounts, labeled by pack and rule.
	// The engine populates MatchCounts for RuleKindMatch rules only
	// (correlation/engine/engine.go:50-56), keyed by rule name with
	// boundedMatchCount(MaxMatches, len(Evidence)). Handlers emit one
	// counter Add(count) per (rule, admitted candidate) pair, so
	// rate(eshu_dp_correlation_rule_matches_total[5m]) by (rule)
	// reflects match-phase activity per rule, not admission throughput.
	// Used by the drift pack (terraform_config_state_drift) in v1;
	// available for any future pack that needs match-frequency observability.
	CorrelationRuleMatches metric.Int64Counter
	// CorrelationDriftDetected counts admitted drift candidates emitted by
	// the terraform_config_state_drift correlation pack, labeled by
	// pack, rule, and drift_kind (added_in_state, added_in_config,
	// attribute_drift, removed_from_state, removed_from_config).
	//
	// The `rule` label here is always the admission-producing rule
	// (TerraformConfigStateDriftRuleAdmitDriftEvidence) by design; the drift
	// pack's match/derive/explain rules are pre-admission and post-admission
	// bookkeeping stages that do not gate emission. The pairing of the two
	// counters lets operators relate match-phase activity (CorrelationRuleMatches)
	// to admit-phase outcome volume (this counter) per pack.
	CorrelationDriftDetected metric.Int64Counter
	// CorrelationDriftIntentsEnqueued counts config_state_drift reducer intents
	// enqueued by either of this domain's two producers: the bootstrap-index
	// Phase 3.5 trigger (IngestionStore.EnqueueConfigStateDriftIntents) or the
	// runtime delta-trigger (postgres.ConfigStateDriftRuntimeTrigger, issue
	// #5593) fired from ProjectorQueue.Ack when a state_snapshot:* scope
	// generation activates outside a bootstrap-index pass. The counter
	// advances by 1 per enqueue attempt for the runtime trigger, and by the
	// number of state_snapshot:* scopes with active generations at the time
	// the bootstrap trigger fires (0 is itself a useful "trigger ran but
	// produced zero work" signal for either producer).
	//
	// Pairing this with CorrelationDriftDetected lets operators decouple
	// enqueue health (intents reaching the queue) from admission health
	// (classifier admitted them). A drop in CorrelationDriftDetected with
	// flat CorrelationDriftIntentsEnqueued points at the classifier or the
	// loader; a drop in both points at the producing trigger or the upstream
	// fact set.
	//
	// Labels: pack (frozen string "terraform_config_state_drift"), source
	// ("bootstrap_index", "ingester_runtime_trigger" — shared runtime
	// projector trigger wired in cmd/ingester and cmd/projector — or
	// "reducer_catch_up_sweep").
	CorrelationDriftIntentsEnqueued metric.Int64Counter
	// ConfigStateDriftRuntimeTriggerFailures counts config_state_drift
	// runtime delta-trigger failures (issue #5593), by outcome
	// (trigger_error). Fires when ProjectorQueue.Ack's
	// runConfigStateDriftTriggerHook's call to
	// ConfigStateDriftTrigger.TriggerConfigStateDrift errors -- mirrors
	// CrossplaneRedriveSweeps' outcome-labeled shape for the same reason:
	// the hook's structured log carries scope_id/generation_id for
	// per-incident triage, but a systematically failing trigger needs a
	// bounded-cardinality counter an operator can dashboard and alert on
	// without grepping logs for the message string.
	ConfigStateDriftRuntimeTriggerFailures metric.Int64Counter
	// ConfigStateDriftRepoReopenOutcomes counts repository-activation
	// config_state_drift reopen evaluations in
	// ConfigStateDriftRuntimeTrigger.TriggerConfigStateDriftForRepository
	// (#12217) by closed outcome (non_tf_skip, non_tf_cleared, unchanged,
	// reopened, no_active_targets, ambiguous_skipped, unowned_skipped,
	// superseded, error).
	ConfigStateDriftRepoReopenOutcomes metric.Int64Counter
	// CorrelationOrphanDetected counts admitted AWS cloud-runtime candidates
	// where an observed cloud resource has no Terraform-state backing for the
	// same ARN. Labels: pack, rule.
	CorrelationOrphanDetected metric.Int64Counter
	// CorrelationUnmanagedDetected counts admitted AWS cloud-runtime candidates
	// where AWS and Terraform state agree on an ARN but current Terraform
	// config has no backing declaration. Labels: pack, rule.
	CorrelationUnmanagedDetected metric.Int64Counter
	// DriftUnresolvedModuleCalls counts Terraform module {} calls the drift
	// loader could not resolve to a local-filesystem callee directory under
	// the same repo snapshot. Each increment carries a `reason` label drawn
	// from the closed enum documented at
	// MetricDimensionDriftUnresolvedModuleReason: external_registry,
	// external_git, external_archive, cross_repo_local, cycle_detected,
	// depth_exceeded, module_renamed. State-side resources whose canonical
	// address would have been prefixed by the unresolved call surface as
	// added_in_state (the existing classifier fallback); module_renamed
	// increments when prior-config projection sees a prior generation module
	// prefix differ from the current generation prefix for the same callee
	// path.
	//
	// Cardinality is bounded by the seven closed-enum reasons. Pairing this
	// with CorrelationDriftDetected{drift_kind="added_in_state"} lets
	// operators distinguish "real operator-imported resource" from
	// "callee module out of scope for v1 join."
	//
	// Owned by PostgresDriftEvidenceLoader (issue #169 / ADR
	// 2026-05-11-module-aware-drift-joining). Tolerates a nil Instruments
	// handle through an interface adapter so tests can substitute a
	// stub recorder.
	DriftUnresolvedModuleCalls metric.Int64Counter
	// DriftAmbiguousOwnerWriteFailed counts failed durable writes of an
	// "ambiguous" terraform_config_state_drift finding — the
	// TerraformConfigStateDriftFindingWriter call
	// TerraformConfigStateDriftHandler.writeAmbiguousOwner issues when
	// backend-owner resolution finds more than one candidate config repo.
	// That write failure is deliberately non-fatal (Handle() still returns
	// Status=Succeeded and logs a warning — retrying an ambiguous-owner
	// rejection cannot resolve it), which makes it invisible to an operator
	// who is not grepping logs; this counter is the metric-visible signal.
	//
	// Unlike CorrelationDriftDetected (the per-address admitted-candidate
	// path, which already has metric plus reducer-retry coverage via the
	// non-ambiguous write failure returning a Handle() error), the ambiguous
	// path has no retry to recover through, so this counter is the only
	// durability signal for it. Labels: pack (frozen string
	// "terraform_config_state_drift", matching CorrelationDriftDetected and
	// CorrelationRuleMatches so operators can group all three by pack).
	DriftAmbiguousOwnerWriteFailed metric.Int64Counter
	// DriftUnresolvedOwnerWriteFailed counts failed durable writes of an
	// "unresolved" terraform_config_state_drift finding — the
	// TerraformConfigStateDriftFindingWriter call
	// TerraformConfigStateDriftHandler.writeUnresolvedOwner issues when
	// backend-owner resolution finds zero candidate config repos
	// (tfstatebackend.ErrNoConfigRepoOwnsBackend). Mirrors
	// DriftAmbiguousOwnerWriteFailed's rationale exactly: the write is
	// deliberately non-fatal (Handle() still returns Status=Succeeded — an
	// unresolved-owner rejection has no retry that could fix it), so this
	// counter is the only durability signal for it (issue #5594). Labels:
	// pack (frozen string "terraform_config_state_drift").
	DriftUnresolvedOwnerWriteFailed metric.Int64Counter
	// WebhookRequests counts webhook requests by provider, bounded outcome,
	// and reason. Two runtimes emit it: the in-tree webhook listener and the
	// webhook intake host (#9811). Provider is a closed set that includes
	// github, gitlab, bitbucket, pagerduty, jira_cloud, aws_freshness,
	// gcp_freshness, or unknown; reason values are closed enums, including
	// the intake-only unsupported_api_version, unsupported_provider, and
	// invalid_trigger.
	WebhookRequests metric.Int64Counter
	// WebhookTriggerDecisions counts normalized provider events handed to
	// trigger storage, labeled by provider, event kind, decision, reason, and
	// the stored lifecycle status. The intake host also counts a failed write
	// or a route with no store here, with status failed, on purpose: the
	// EshuTriggerHandoffFailed alert selects it. A delivery that coalesces
	// into an already-failed row reads failed too.
	WebhookTriggerDecisions metric.Int64Counter
	// WebhookStoreOperations counts durable trigger upserts attempted by the
	// webhook listener or the intake host, labeled by provider, outcome, and
	// stored status. A failed write has outcome failed and status failed on
	// the intake host.
	WebhookStoreOperations metric.Int64Counter
	// WebhookTriggerClaimReaps counts stale webhook trigger claims the git
	// collector recovered per tick, labeled by outcome: requeued (below
	// the attempt cap, back to queued), exhausted (at the cap, failed
	// with claim_lease_exhausted) (#7661), or ignored_decision (decision
	// not accepted, failed with ignored_decision instead of requeueing)
	// (#7795).
	WebhookTriggerClaimReaps metric.Int64Counter
	// WebhookTriggerIgnoredDecisions counts webhook triggers the git
	// collector actually terminated because their decision was not
	// accepted, whether the claiming tick marked them or the lease reap
	// recovered them (#7795). A same-tick row flipped back to accepted
	// under the live claim stays on the handoff path and is never
	// counted. It separates the ignored-decision terminal from the
	// accepted-row claim_lease_exhausted path.
	WebhookTriggerIgnoredDecisions metric.Int64Counter
	// WebhookTriggerStaleClaims is the residual rows stuck in claimed past
	// the lease window after the tick's reap sweep: a nonzero value means
	// stale claims arrived faster than one reap limit per tick (#7661).
	WebhookTriggerStaleClaims metric.Int64Gauge
	// WebhookTriggerClaimWait is the seconds an accepted webhook trigger
	// sat queued between receipt and claim (#8123): the operator proof
	// that a webhook-announced push beats the polling sweep. Recorded
	// once per accepted row at claim time, with no labels.
	WebhookTriggerClaimWait metric.Float64Histogram
	// CollectorSweepYields counts scheduled git sweeps that stopped at a
	// repository boundary for a queued webhook trigger (#8123). Rising
	// yields with a flat claim wait means the yield budget or probe
	// interval needs tuning; yields with a slow sweep period point at
	// the batch drain instead.
	CollectorSweepYields metric.Int64Counter

	// VulnerabilityIntelligenceAffectedEntriesSkipped counts OSV affected
	// entries left out of a record by source, target ecosystem, and reason.
	VulnerabilityIntelligenceAffectedEntriesSkipped metric.Int64Counter
	// VulnerabilityIntelligenceRecordsSkipped counts whole OSV records left out
	// because no affected entry was usable, by source, target ecosystem, and
	// reason.
	VulnerabilityIntelligenceRecordsSkipped metric.Int64Counter

	// VulnerabilityIntelligenceIdentityEdgesEmitted counts the identity-edge
	// elements (aliases, related, upstream ids) written on vulnerability.cve
	// facts, by source, closed edge kind, and closed status (active or
	// withdrawn) (#9954). It counts edge elements, not facts, so a distro record
	// naming ten CVEs adds ten to the upstream series.
	VulnerabilityIntelligenceIdentityEdgesEmitted metric.Int64Counter

	// DriftSchemaUnknownComposite counts Terraform-state composite attributes
	// the streaming nested walker dropped because the loaded
	// ProviderSchemaResolver did not recognize the (resource_type,
	// attribute_key) pair. Each increment carries a `resource_type` label
	// (bounded by the schema bundle); the high-cardinality attribute_key
	// stays in the structured log, never a metric label.
	//
	// Operators read this counter to detect provider-schema drift: real
	// state JSON shipped a nested block (or composite-typed attribute) the
	// bundled schema is behind on, and drift detection for that attribute
	// silently regresses until somebody refreshes the bundle. Paired with
	// the slog.Warn line emitted at the same call site, the counter is the
	// operator-visible signal and the log carries the diagnostic detail.
	//
	// Owned by terraformstate.compositeCaptureLoggingRecorder
	// (go/internal/collector/tfstateruntime/composite_capture_recorder.go).
	// Tolerates a nil Instruments handle so fixtures and early-bootstrap
	// paths stay operable.
	DriftSchemaUnknownComposite metric.Int64Counter

	// DependencyListErrors counts failed GET /api/v0/dependencies graph reads,
	// labeled by the bounded `direction` (forward or reverse) so an operator can
	// tell whether forward dependency or reverse dependent traversals are
	// failing. High-cardinality package anchors stay in the span, not the label.
	//
	// Owned by query.DependenciesHandler. Tolerates a nil Instruments handle so
	// the handler stays operable when telemetry is not wired (tests, local
	// lightweight profile).
	DependencyListErrors metric.Int64Counter

	// ManifestDependencyListErrors counts failed GET
	// /api/v0/repository/manifest-dependencies store reads, including refused
	// delta bases. High-cardinality repository anchors stay in the span, not
	// the label.
	//
	// Owned by query/manifest.Handler. Tolerates a nil Instruments handle so
	// the handler stays operable when telemetry is not wired (tests, local
	// lightweight profile).
	ManifestDependencyListErrors metric.Int64Counter

	// DeploymentConfigQueryErrors counts failed POST
	// /api/v0/deployment-config/query reads (#12308). Owned by
	// query/deploy/config.Handler; nil-tolerant.
	DeploymentConfigQueryErrors metric.Int64Counter

	// LiveActivityQueryErrors counts failed executions of the bounded
	// live-activity Postgres query backing GET /api/v0/status/operations
	// (#5137: the live operations board's in-flight work-item read model).
	//
	// Owned by postgres.LiveActivityStore. Nil-tolerant so the store stays
	// operable when telemetry is not wired.
	LiveActivityQueryErrors metric.Int64Counter

	// RepositoryFreshnessQueryErrors counts failed executions of the
	// bounded repository-freshness Postgres composite read backing GET
	// /api/v0/repositories/{id}/freshness (#5143: per-repo commit receipt
	// and build-completeness verdict).
	//
	// Owned by postgres.RepositoryFreshnessStore. Nil-tolerant so the store
	// stays operable when telemetry is not wired.
	RepositoryFreshnessQueryErrors metric.Int64Counter

	// Histograms track distributions
	// CodeFingerprintDuration records per-file function fingerprinting time (#6835).
	CodeFingerprintDuration         metric.Float64Histogram
	CollectorObserveDuration        metric.Float64Histogram
	WorkflowClaimWaitDuration       metric.Float64Histogram
	TerraformStateClaimWaitDuration metric.Float64Histogram
	TerraformStateSnapshotBytes     metric.Int64Histogram
	TerraformStateParseDuration     metric.Float64Histogram
	OCIRegistryScanDuration         metric.Float64Histogram
	KubernetesLiveListDuration      metric.Float64Histogram
	// RepositoryCatalogLoadRows records rows returned by one cross-scope
	// repository catalog load, labeled by the calling reducer domain (#9567).
	RepositoryCatalogLoadRows metric.Int64Histogram
	// RepositoryCatalogLoadBytes records raw payload bytes scanned by
	// one cross-scope repository catalog load, labeled by the calling reducer
	// domain (#9567). It is the per-intent allocation driver to watch.
	RepositoryCatalogLoadBytes metric.Int64Histogram
	// DependencyListDuration measures GET /api/v0/dependencies graph read
	// latency in seconds, labeled by the bounded `direction` (forward or
	// reverse). Owned by query.DependenciesHandler; nil-tolerant.
	DependencyListDuration metric.Float64Histogram
	// ManifestDependencyListDuration measures GET
	// /api/v0/repository/manifest-dependencies store read latency in
	// seconds. Owned by query/manifest.Handler; nil-tolerant.
	ManifestDependencyListDuration metric.Float64Histogram
	// DeploymentConfigQueryDuration measures POST /api/v0/deployment-config/query
	// read latency in seconds (#12308). Owned by query/deploy/config.Handler;
	// nil-tolerant.
	DeploymentConfigQueryDuration metric.Float64Histogram
	// LiveActivityQueryDuration measures the bounded live-activity Postgres
	// query duration in seconds for GET /api/v0/status/operations (#5137).
	// Owned by postgres.LiveActivityStore; nil-tolerant.
	LiveActivityQueryDuration metric.Float64Histogram
	// RepositoryFreshnessQueryDuration measures the bounded
	// repository-freshness Postgres composite read duration in seconds for
	// GET /api/v0/repositories/{id}/freshness (#5143). Owned by
	// postgres.RepositoryFreshnessStore; nil-tolerant.
	RepositoryFreshnessQueryDuration       metric.Float64Histogram
	PackageRegistryObserveDuration         metric.Float64Histogram
	PackageRegistryGenerationLag           metric.Float64Histogram
	VulnerabilityIntelligenceFetchDuration metric.Float64Histogram
	SecurityAlertFetchDuration             metric.Float64Histogram
	CICDRunFetchDuration                   metric.Float64Histogram
	CICDRunWebhookLag                      metric.Float64Histogram
	PagerDutyFetchDuration                 metric.Float64Histogram
	PagerDutyGenerationLag                 metric.Float64Histogram
	JiraFetchDuration                      metric.Float64Histogram
	GrafanaFetchDuration                   metric.Float64Histogram
	PrometheusMimirFetchDuration           metric.Float64Histogram
	LokiFetchDuration                      metric.Float64Histogram
	TempoFetchDuration                     metric.Float64Histogram
	ScannerWorkerQueueWaitDuration         metric.Float64Histogram
	ScannerWorkerScanDuration              metric.Float64Histogram
	ScannerWorkerTargetCount               metric.Int64Histogram
	ScannerWorkerResultCount               metric.Int64Histogram
	ScannerWorkerCPUSeconds                metric.Float64Histogram
	ScannerWorkerMemoryBytes               metric.Int64Histogram
	ConfluenceFetchDuration                metric.Float64Histogram
	AWSScanDuration                        metric.Float64Histogram
	ScopeAssignDuration                    metric.Float64Histogram
	FactEmitDuration                       metric.Float64Histogram
	ProjectorRunDuration                   metric.Float64Histogram
	ProjectorStageDuration                 metric.Float64Histogram
	ReducerRunDuration                     metric.Float64Histogram
	ReducerQueueWaitDuration               metric.Float64Histogram
	// ReducerHandlerDuration records reducer handler wall time, from
	// Executor.Execute entry to return, labeled by domain (#8211). It is the
	// measurement behind the handler bound (#10866): only handlers that
	// return are recorded, so a stuck handler that is abandoned at shutdown
	// lands on ReducerHandlerAbandoned (and one released by its bound lands
	// on ReducerHandlerTimedOut) instead, with its elapsed time visible on
	// the release log line. A cooperative timeout — the handler returning at
	// the bound — records here as well as on ReducerHandlerTimedOut.
	ReducerHandlerDuration   metric.Float64Histogram
	SearchIndexWriteDuration metric.Float64Histogram
	// GCPMaterializationDuration measures GCP resource and relationship
	// materialization stages by reducer domain and write_phase.
	GCPMaterializationDuration metric.Float64Histogram
	// SearchVectorBuildPhaseDuration splits the search-vector build sweep
	// (#4430) into scheduling_wait, query_load, embed_build, and
	// write_upsert phases via write_phase, so the reducer-tail sweep's
	// dominant cost slice is isolable without recomputing it from logs.
	SearchVectorBuildPhaseDuration       metric.Float64Histogram
	GenerationRetentionDuration          metric.Float64Histogram
	GenerationRetentionBatchSize         metric.Int64Histogram
	GenerationRetentionOldestEligibleAge metric.Float64Histogram
	// GenerationRetentionPhaseDuration splits one retention transaction into
	// its bounded phases (key_index_check, select_candidates, count_rows, the
	// prunes, commit) via phase (#7279).
	GenerationRetentionPhaseDuration metric.Float64Histogram
	// GenerationRetentionScopeLockHold is how long one retention transaction
	// held its ingestion_scopes row locks: the wait a concurrent fact insert
	// into one of those scopes can see (#7279).
	GenerationRetentionScopeLockHold metric.Float64Histogram
	// GenerationRetentionSearchIndexBatches is the search index pre-delete
	// batch transactions one retention pass committed before its prune (#7427).
	GenerationRetentionSearchIndexBatches metric.Int64Histogram
	// GenerationRetentionChunkPredeleteBatches is the chunk pre-delete
	// batch transactions one retention pass committed before its prune (#10020).
	GenerationRetentionChunkPredeleteBatches metric.Int64Histogram
	// GenerationRetentionPredrainedOverLimitGenerations is the drain
	// members that exceeded the row limit on own facts at the predrain
	// read (#10020): Gate-3 tells a predrained-normal cycle from a
	// chunk-shaped one by this count.
	GenerationRetentionPredrainedOverLimitGenerations metric.Int64Histogram
	// GenerationRetentionPredrainedSkippedRows is the fact and content rows
	// the chunk pre-delete drained for generations one retention pass did
	// not prune (#10677), per pass. They merge into RowsPruned beside the
	// row_limit_chunked skip; this signal names them so rows_pruned_total
	// reconciles against the retention events.
	GenerationRetentionPredrainedSkippedRows metric.Int64Histogram
	// GenerationRetentionSupportsPredrainRows counts rows deleted from
	// supply_chain_impact_finding_supports in committed predrain batches
	// (#11936).
	GenerationRetentionSupportsPredrainRows metric.Int64Counter
	// GenerationRetentionSupportsPredrainBatchDuration records the duration of
	// each committed supply_chain_impact_finding_supports predrain batch
	// (#11936).
	GenerationRetentionSupportsPredrainBatchDuration metric.Float64Histogram
	// SearchIndexOrphanGenerations and SearchIndexOrphanRowsSwept are the
	// search index orphan census and sweep by table (#7427 PR2).
	SearchIndexOrphanGenerations metric.Int64Gauge
	SearchIndexOrphanRowsSwept   metric.Int64Counter
	// SearchIndexSupersededRowsSwept counts the search index rows the #8231
	// superseded sweep deleted from a still-existing superseded generation,
	// by table (terms, documents, stats).
	SearchIndexSupersededRowsSwept metric.Int64Counter
	// SearchIndexPartitionBytes is the per-leaf size census gauge (#10874):
	// pg_total_relation_size by partition (p00-p63) and component
	// (heap, index, total). The partition label is closed; scope_id and
	// generation_id never appear in labels.
	SearchIndexPartitionBytes metric.Int64Gauge
	// SearchIndexPartitionEstimatedRows is the per-leaf estimated live rows
	// gauge (#10874), by partition (p00-p63). A suspect-detector from
	// n_live_tup-or-reltuples, never a byte-exact claim.
	SearchIndexPartitionEstimatedRows metric.Int64Gauge
	// SearchIndexPartitionBytesPerRow is the per-leaf total-bytes-per-row
	// gauge (#10874), by partition (p00-p63). The WARN/PAGE thresholds read
	// this series.
	SearchIndexPartitionBytesPerRow metric.Float64Gauge
	// SearchIndexPartitionReindexRuns counts automated per-leaf PK reindex
	// outcomes (#11944 Stage 2), by closed partition (p00-p63) and closed
	// outcome (reindexed, failed, skipped_lock_held, skipped_advisory_busy,
	// skipped_stale_stats).
	SearchIndexPartitionReindexRuns metric.Int64Counter
	// SearchIndexPartitionReindexBytesReclaimed counts PK bytes reclaimed by
	// completed per-leaf REINDEX INDEX CONCURRENTLY runs (#11944 Stage 2), by
	// closed partition (p00-p63).
	SearchIndexPartitionReindexBytesReclaimed metric.Int64Counter
	// SearchIndexPartitionReindexDuration measures automated per-leaf PK
	// reindex duration (#11944 Stage 2) up to 3600s, by closed partition
	// (p00-p63) and outcome.
	SearchIndexPartitionReindexDuration metric.Float64Histogram
	// RelationshipRetentionOrphanGenerations is the distinct orphan
	// generations of the relationship tables the last census listed, by
	// table (#10823); it saturates at the census list limit. The census
	// runs whether or not deletes are enabled.
	RelationshipRetentionOrphanGenerations metric.Int64Gauge
	// RelationshipRetentionRowsSwept counts the relationship rows the
	// sweep deleted, by table (evidence, candidates, generations).
	RelationshipRetentionRowsSwept metric.Int64Counter
	// RelationshipRetentionGenerationsSkipped counts the generations a
	// sweep pass left for a later pass, by reason (lock_busy, lock_timeout,
	// ineligible).
	RelationshipRetentionGenerationsSkipped metric.Int64Counter
	// RelationshipRetentionCapped counts the sweep passes that stopped with
	// orphans left, by cap (rows, deadline, list): the lag signal.
	RelationshipRetentionCapped metric.Int64Counter
	// RetentionContainerImageSupportUnreferencedSets is the count of
	// unreferenced container-image support sets older than the grace window
	// listed by the last census (#12152); it saturates at the census list
	// limit. The census runs whether or not deletes are enabled.
	RetentionContainerImageSupportUnreferencedSets metric.Int64Gauge
	// RetentionContainerImageSupportRowsSwept counts the container-image
	// support rows the sweep deleted, by table (container_image_identity_supports,
	// container_image_identity_support_sets).
	RetentionContainerImageSupportRowsSwept metric.Int64Counter
	// RetentionContainerImageSupportSetsSkipped counts the unreferenced
	// support sets a sweep pass left for a later pass, by reason (lock_busy,
	// lock_timeout, ineligible).
	RetentionContainerImageSupportSetsSkipped metric.Int64Counter
	// RetentionContainerImageSupportCapped counts the container-image support
	// sweep passes that stopped with unreferenced sets left, by cap (rows,
	// deadline, list).
	RetentionContainerImageSupportCapped metric.Int64Counter
	// ChangedSinceLinkDuration, ChangedSinceLinkDeltaRows and
	// ChangedSinceLinkKeys describe committed links by link_kind.
	ChangedSinceLinkDuration  metric.Float64Histogram
	ChangedSinceLinkDeltaRows metric.Int64Histogram
	ChangedSinceLinkKeys      metric.Int64Histogram
	CanonicalWriteDuration    metric.Float64Histogram
	QueueClaimDuration        metric.Float64Histogram
	PostgresQueryDuration     metric.Float64Histogram
	// TerraformBackendCanonicalReadDuration times the canonical
	// terraform-backends ownership read and its filtered sibling sharing
	// the migration-273 hot arm (#8875 observational sensor), labeled by
	// the closed read (canonical, filtered) and outcome (success, error)
	// dimensions. One sample per adapter call; the histogram count and sum
	// give calls and seconds for week-over-week comparison.
	TerraformBackendCanonicalReadDuration metric.Float64Histogram
	Neo4jQueryDuration                    metric.Float64Histogram

	// QueueClaimConflictRetries counts claim statements that lost a transient
	// database lock conflict and were retried by the storage layer, labeled
	// by queue and failure_class (deadlock or serialization_failure). A
	// rising rate means claimers contend on shared rows (#7108).
	QueueClaimConflictRetries metric.Int64Counter

	// QueueDeadLetters counts work items a Fail path moved to dead_letter
	// (eshu_dp_queue_dead_letters_total), labeled queue (projector or reducer)
	// and a bounded failure_class. Operator dead-letters are not counted (#7386).
	QueueDeadLetters metric.Int64Counter

	// SupersededGenerationFence counts projector work a superseded-generation
	// fence stopped (#7130), labeled by a closed failure_class:
	// projector_ack_generation_superseded (Ack refused to re-activate a
	// superseded generation and marked the work superseded),
	// projector_heartbeat_generation_superseded (Heartbeat stopped running
	// work whose own generation is superseded, typically a worker whose lease
	// expired while a newer generation was acked), and
	// projector_replay_generation_superseded (a replay left a terminal row
	// whose generation is superseded instead of moving it back to pending,
	// counted per replay call). A nonzero ack or heartbeat rate means
	// superseded-generation work reached a worker.
	SupersededGenerationFence metric.Int64Counter

	// ProjectorZombieHeal counts active-generation heal attempts after a
	// zombie refusal (#7209), labeled by a closed outcome: healed (the
	// active row was re-opened), skipped_in_flight (a live claim owns the
	// active row), skipped_already_open (the active row is already open),
	// skipped_no_write_marker (the refused generation never wrote),
	// skipped_no_active_generation (no other active generation exists),
	// error (the heal statement failed). A nonzero error rate means
	// refused zombies may have left canonical nodes missing.
	ProjectorZombieHeal metric.Int64Counter

	// ProjectorDeltaBaselineFence counts delta-baseline fence decisions
	// (#7319), labeled by phase (preflight, ack) and a closed outcome:
	// matched, unfenced, already_active, refused_active_differs,
	// refused_no_active, refused_base_missing. Passes count once, at Ack;
	// preflight counts only refusals. Full generations are not counted.
	ProjectorDeltaBaselineFence metric.Int64Counter

	// ProjectorDeltaBaseMissingReindex counts the reindex-watermark request a
	// base-missing refusal issues after its refusal mark commits, labeled by
	// a closed outcome: requested (one watermark stored), failed (the
	// statement returned an error), incomplete (the rows errored or the
	// statement stored other than one watermark), skipped_unsupported_scope
	// (not a git default-branch scope, which cannot carry a watermark). A
	// failed or incomplete rate that does not fall means a scope keeps
	// refusing without a repair request.
	ProjectorDeltaBaseMissingReindex metric.Int64Counter

	// SearchDocumentGenerationSuperseded counts search-document projections
	// the handler abandoned because its generation was superseded mid-write
	// (#7458), labeled by a closed phase: page (the check before a page write
	// noticed) or finalize (the check before the authoritative retire
	// noticed). The abandoned intent is acked as a superseded result; its rows
	// are left to retention instead of being cancelled.
	SearchDocumentGenerationSuperseded metric.Int64Counter

	// RepoDependencyReplaySkipped counts workload-materialization replay
	// requests the repo-dependency runner skipped as nothing to replay
	// (#7670), labeled by a closed reason: inactive_generation (the request's
	// generation is no longer its scope's active generation). A
	// request on the active generation that cannot be scheduled is not
	// counted here: it still fails the cycle.
	RepoDependencyReplaySkipped metric.Int64Counter

	// RepoDependencyGenerationAnomalies counts repo-dependency generation
	// states an operator should see (#7670), labeled by a closed reason:
	// superseded_item_on_active_generation (a replay on the active generation
	// found its stable work item terminally superseded and failed the cycle
	// closed), unscheduled_fenced_replay_on_active_generation (a RUNS_ON
	// fenced replay on the active generation could not be scheduled and
	// failed the cycle closed), or inactive_accepted_generation (active rows
	// whose accepted generation is no longer the scope's active generation
	// still project).
	RepoDependencyGenerationAnomalies metric.Int64Counter

	// CanonicalRepositoryRetirements counts the canonical writer's
	// path-conflict retirements of a different-id Repository (#7324), by a
	// closed outcome: clean (no relationships deleted) or
	// dropped_relationships (the backend deleted relationships with it,
	// both directions counted). Steady-state projections match nothing and
	// record nothing.
	CanonicalRepositoryRetirements metric.Int64Counter

	// CanonicalRepositoryRetiredRelationships counts the relationships the
	// canonical writer's path-conflict retirement dropped with the retired
	// Repository (#7324 item: per-direction/per-type split), by closed
	// direction (incoming, outgoing) and owner class (reducer, projector,
	// other). It moves only when the executor consumed the statement's
	// RETURN dropped record; unattributed retirements move only
	// CanonicalRepositoryRetirements.
	CanonicalRepositoryRetiredRelationships metric.Int64Counter

	// OperatorRepositoryRetirementsPurged counts the operator-driven
	// repository retirements the narrowed purge completed and tombstoned
	// (#7766), one per completed tombstone, unlabelled. The
	// terminal_not_reached exit is not counted: it surfaces only through
	// the WARN log carrying the read-back blocking generation statuses.
	OperatorRepositoryRetirementsPurged metric.Int64Counter

	// OperatorRepositoryRetirements counts the operator-driven repository
	// retirement trigger outcomes (#8602) by closed outcome (accepted,
	// refused, blocked, completed, failed), one event per marked
	// repository. The trigger emits accepted when the tombstone mark
	// commits and exactly one terminal outcome per marked repository
	// after the fence and purge steps, so accepted plus terminal counts
	// reconstruct the trigger funnel. A repository the call never marked
	// stays counter-silent.
	// It is distinct from OperatorRepositoryRetirementsPurged (purge
	// completions only) and from CanonicalRepositoryRetirements (the #7324
	// path-conflict retirement, unrelated to this operator path).
	OperatorRepositoryRetirements metric.Int64Counter

	// DerivedScopesPurged counts the derived scopes (today only
	// go-reachability://<repository id>) a committed repository retirement
	// purge removed with their repository (#10054), unlabelled. A repository
	// with no derived scope moves nothing.
	DerivedScopesPurged metric.Int64Counter

	// DerivedScopeCommitsRefused counts derived scope commits refused because
	// the parent repository has an open tombstone (#10054), by closed outcome:
	// retiring (a scan racing an open retirement, expected and short) and
	// retired (a claim still landing after the purge). A refused commit writes
	// nothing and the claim reports success, so this counter and the WARN log
	// are the only signals of the refusal.
	DerivedScopeCommitsRefused metric.Int64Counter

	// CollectorTerminalFailureAcknowledgements counts the operator
	// acknowledgement requests for a collector terminal failure (#8830) by
	// closed outcome: acknowledged (a new acknowledgement committed),
	// duplicate (a completed idempotency key replayed its stored outcome), and
	// refused (the request was invalid, the caller not allowed, or an expected
	// refusal such as an unknown instance or no unresolved failure on the
	// scope). A server fault, a malformed body, an unconfigured service and a
	// replay still in flight are not counted; they are on the request span.
	CollectorTerminalFailureAcknowledgements metric.Int64Counter

	// AdminReplayLedgerOutcomes counts admin replay-ledger outcomes across
	// all ledger-backed admin mutation handlers (#11779) by closed operation
	// (replay, reopen, recover_generations, acknowledge, backfill,
	// dead_letter, skip, reindex) and closed outcome (claimed, duplicate,
	// in_progress, key_reuse). Never carries an idempotency key or caller
	// selector label.
	AdminReplayLedgerOutcomes metric.Int64Counter

	// CollectorInstanceProjectionRepairPasses counts the workflow
	// coordinator's collector_instances projection repair passes (#11715) by
	// closed outcome (success, error, canceled).
	// CollectorInstanceProjectionRepairRows counts the rows a pass tried by
	// outcome: repaired (the compare-and-set made the row current), raced (the
	// row changed under it), or suppressed (a row-level trigger dropped the
	// write). The CollectorInstanceProjectionNotCurrentRows gauge is the count
	// of enabled, live rows still not current after the last successful pass:
	// exactly the rows the satellite collector-failure reader refuses.
	CollectorInstanceProjectionRepairPasses   metric.Int64Counter
	CollectorInstanceProjectionRepairRows     metric.Int64Counter
	CollectorInstanceProjectionNotCurrentRows metric.Int64Gauge

	// VulnerabilitySourceStateStaleWritesSkipped and
	// VulnerabilitySourceStateWriteFailures count the extension host's
	// vulnerability_source_states writes (#9420): writes the monotonic upsert
	// skipped, and writes the store failed. Labels are status
	// (freshness_state) and result (terminal_status). Registered by
	// registerVulnerabilitySourceStateInstruments.
	VulnerabilitySourceStateStaleWritesSkipped metric.Int64Counter
	VulnerabilitySourceStateWriteFailures      metric.Int64Counter
	// VulnerabilitySourceStateRefusedCommits counts claims whose generation the
	// committer refused, labelled by source only (#10037).
	VulnerabilitySourceStateRefusedCommits metric.Int64Counter

	// VulnerabilitySourceStateLastSuccessClamped counts success rows whose
	// extension-reported observed time was in the future and was recorded as
	// the host's processing time (#10008). Its only label is source, a closed
	// vulnsource set. Registered by registerVulnerabilitySourceStateInstruments.
	VulnerabilitySourceStateLastSuccessClamped metric.Int64Counter

	// RuntimeDeclarationQueryDuration measures the graph reads behind the
	// runtime declaration read surface (#8817) by closed operation (list,
	// excluded_count, repository_names, context_section) and closed outcome
	// (ok, error). It is recorded by the handler in
	// go/internal/query/runtime/declaration and tolerates a nil Instruments
	// handle.
	RuntimeDeclarationQueryDuration metric.Float64Histogram

	// RuntimeDeclarationQueryExcluded counts the declarations a version
	// comparison could not place (#8817), by closed reason: range, alias,
	// unresolved, partial, or other. A rising count means more declarations
	// are being reported in partial_reasons instead of compared.
	RuntimeDeclarationQueryExcluded metric.Int64Counter

	// EcosystemDependencyGraphDuration measures the bounded graph and
	// summary reads behind GET /api/v0/ecosystem/dependency-graph by closed
	// scope (platform, connected, all) and closed outcome (ok, error). It
	// tolerates a nil Instruments handle through
	// RecordEcosystemDependencyGraph.
	EcosystemDependencyGraphDuration metric.Float64Histogram

	// EcosystemDependencyGraphErrors counts failed ecosystem dependency
	// graph reads by the same closed scope label, so an operator can alert
	// on the route without a repository identity in any label.
	EcosystemDependencyGraphErrors metric.Int64Counter

	// RepositorySelectionEvaluations counts git collector repository
	// selection evaluations (#7625) by collector_kind and a closed outcome
	// (evaluated, listing_truncated, guard_tripped, store_error).
	RepositorySelectionEvaluations metric.Int64Counter

	// RepositorySelectionScopes samples, after each evaluated cycle, the
	// known repository scopes of the evaluating selector by collector_kind and
	// a closed state (selected, not_listed_pending, not_listed,
	// archived_excluded, rule_excluded) (#7625).
	RepositorySelectionScopes metric.Int64Gauge

	// RepositorySelectionProbe counts git collector upstream classification
	// probe answers (#8454) by collector_kind and a closed outcome: the
	// classification (transferred, renamed, still_present,
	// not_found_or_inaccessible), or kept_prior when the probe was
	// inconclusive (5xx, rate-limit, network, or decode failure, or a probe
	// error) and the prior verdict stands.
	RepositorySelectionProbe metric.Int64Counter

	// RepositorySelectionClassifications samples, after each evaluated
	// github_org cycle that probed, the selector's Confirmed not_listed
	// repository scopes by collector_kind and classification (the four
	// verdicts, or unclassified when no probe has reported yet) (#8454).
	RepositorySelectionClassifications metric.Int64Gauge

	// RepositorySelectionObservationsDeleted counts expired
	// repository_selection_observations rows the git collector's sweep
	// deleted (#7774), by collector_kind.
	RepositorySelectionObservationsDeleted metric.Int64Counter

	// RepositorySelectionNotListedReclaimed counts the subset of
	// RepositorySelectionObservationsDeleted that were abandoned selectors'
	// not_listed rows (#7840), by collector_kind: a nonzero value means a
	// selector stopped cycling for longer than its rows' window plus grace
	// (credential rotation, rules change, owner change, or a dead
	// collector).
	RepositorySelectionNotListedReclaimed metric.Int64Counter

	// RepositoryListingRequests counts git collector repository listing
	// requests (#7765) by collector_kind, provider, and a closed outcome
	// (success, retried, rate_limited, http_error, transport_error,
	// decode_error). Only the GitLab group client records it today.
	RepositoryListingRequests metric.Int64Counter

	// CanonicalRepositoryStubsCreated counts Repository nodes the
	// repo_dependency and submodule_pin shared-edge writers MERGE-created by
	// id because no node held that id (#7446): a path-less stub, typically
	// under an id the path-conflict retirement removed. Labeled by a closed
	// writer (repo_dependency, submodule_pin), from the backend's
	// NodesCreated write summary. A write to live targets records nothing.
	CanonicalRepositoryStubsCreated metric.Int64Counter

	// RelationshipBreakdownPermitWaitDuration measures time spent waiting for
	// one of the four handler-wide relationship source-tool breakdown permits.
	// RelationshipBreakdownQueued and RelationshipBreakdownInFlight expose the
	// current number of callers waiting for and holding those permits. All three
	// instruments are label-free because the limiter is one fixed conflict
	// domain shared by every relationship-catalog request in the process.
	RelationshipBreakdownPermitWaitDuration metric.Float64Histogram
	RelationshipBreakdownQueued             metric.Int64UpDownCounter
	RelationshipBreakdownInFlight           metric.Int64UpDownCounter
	OIDCLoginThrottled                      metric.Int64Counter
	// AuthIdentityStoreUnavailable counts credentials the API could not
	// evaluate because the identity store (PostgreSQL) was unreachable or timed
	// out, by failure_class (unavailable, timeout, topology) (#7586). Each is answered with
	// a retryable 503, not a 401, so a rising count points an operator at
	// PostgreSQL instead of at credentials.
	AuthIdentityStoreUnavailable metric.Int64Counter
	// Activation obligation consumer (#7584, reducer/maintenance and
	// storage/postgres/activation): per-status row gauge and oldest open age
	// sampled each cycle, claim age, finalize outcomes, woken rows,
	// maintenance callback duration, catch-up inserts, prune deletes and
	// step failures by reason. Registered in
	// instruments_activation_obligation.go.
	ActivationObligations                   metric.Int64Gauge
	ActivationObligationOldestOpenAge       metric.Float64Gauge
	ActivationObligationClaimAge            metric.Float64Histogram
	ActivationObligationFinalizes           metric.Int64Counter
	ActivationObligationWoken               metric.Int64Counter
	ActivationObligationMaintenanceDuration metric.Float64Histogram
	ActivationObligationCatchUpInserted     metric.Int64Counter
	ActivationObligationPruned              metric.Int64Counter
	ActivationObligationFailures            metric.Int64Counter
	// ProducerActivations, ProducerActivationOldestOpenAge,
	// ProducerActivationClaimAge, ProducerActivationSettles,
	// ProducerActivationReopened, ProducerActivationPruned and
	// ProducerActivationFailures are the #7635 producer activation
	// consumer's signals (internal/reducer/maintenance): per-status row
	// gauge and oldest open age sampled each cycle, claim age, settle
	// outcomes, reopened rows by consumer domain, prune deletes and step
	// failures by reason. Registered in
	// instruments_producer_activation.go.
	ProducerActivations             metric.Int64Gauge
	ProducerActivationOldestOpenAge metric.Float64Gauge
	ProducerActivationClaimAge      metric.Float64Histogram
	ProducerActivationSettles       metric.Int64Counter
	ProducerActivationReopened      metric.Int64Counter
	ProducerActivationPruned        metric.Int64Counter
	ProducerActivationFailures      metric.Int64Counter
	// AuthSecretSealTotal and AuthSecretOpenTotal count go/internal/secretcrypto
	// Keyring.Seal/Open calls made by identity bootstrap-credential seeding
	// (epic #4962/#4963) and, later, provider-secret write/read (#4966), by
	// bounded operation and result. Producers must never attach plaintext,
	// ciphertext, or key material as attributes.
	AuthSecretSealTotal metric.Int64Counter
	AuthSecretOpenTotal metric.Int64Counter
	// AuthBootstrapCredentialGeneratedTotal counts
	// IdentitySubjectStore.GenerateBootstrapCredential outcomes by result
	// ("generated" on a true first insert, "already_provisioned" on an
	// idempotent conflict), so an operator can tell a fresh generation from a
	// restart-before-first-login no-op.
	AuthBootstrapCredentialGeneratedTotal metric.Int64Counter
	// AuthBootstrapSeedTotal counts the startup bootstrap identity seeding
	// stage's outcome by bounded outcome value (sealed_existing, seeded_env,
	// generated, skipped, error).
	AuthBootstrapSeedTotal metric.Int64Counter
	// AuthSetupWizardTotal counts first-run setup wizard (#4965) outcomes by
	// bounded step and result (claim/success, claim/denied, admin/success,
	// admin/denied, mfa/success, mfa/denied, error), so an operator can tell
	// a legitimate completion from repeated wrong-credential guesses at the
	// exposed claim step.
	AuthSetupWizardTotal metric.Int64Counter
	// AuthSignInPolicyGuardrailTotal counts every attempt to enable
	// require_sso on a tenant's sign-in policy (issue #4968, epic #4962), by
	// bounded decision value (allowed, denied_no_provider,
	// denied_no_sso_proof). Lets an operator see guardrail rejections trying
	// to lock a tenant out of local login without a proven SSO path, not just
	// successful policy changes.
	AuthSignInPolicyGuardrailTotal metric.Int64Counter
	// AuthRequireSSOLoginGateTotal counts every local password login attempt
	// evaluated against a tenant's require_sso policy (issue #4968, epic
	// #4962), by bounded decision value (not_required, allowed_admin,
	// denied_non_admin, policy_read_error_admin_allowed,
	// policy_read_error_fail_closed_non_admin). allowed_admin covers both the
	// normal login form (when require_sso is off) and the break-glass path
	// (/login?local=1 — a console-only UI hint with no server meaning): the
	// server applies the identical admin-only rule either way, so this
	// counter cannot distinguish which URL the caller used, only whether the
	// authenticated identity was an admin. The two policy_read_error_*
	// values cover a sign-in-policy read failure: admins still get in
	// (break-glass does not depend on a readable policy), non-admins are
	// denied (a non-admin's session depends on confirming require_sso is
	// off, which an unreadable policy cannot do).
	AuthRequireSSOLoginGateTotal       metric.Int64Counter
	SharedAcceptanceUpsertDuration     metric.Float64Histogram
	SharedAcceptanceLookupDuration     metric.Float64Histogram
	SharedProjectionIntentWaitDuration metric.Float64Histogram
	SharedProjectionProcessingDuration metric.Float64Histogram
	SharedProjectionStepDuration       metric.Float64Histogram
	// SharedProjectionPartitionProcessingDuration records per-(domain,
	// partition_id) wall time for one ProcessPartitionOnce call (lease claim +
	// selection + retract + write + mark_completed). Bounded dims: domain
	// is the fixed domain set; partition_id is 0-based ≤ ESHU_SHARED_PROJECTION_PARTITION_COUNT.
	// This is the primary long-pole signal for #3624: an operator reads which
	// (domain, partition) pair dominates cycle latency without a full corpus run.
	SharedProjectionPartitionProcessingDuration metric.Float64Histogram
	DocumentationDriftGenerationDuration        metric.Float64Histogram
	WebhookRequestDuration                      metric.Float64Histogram
	WebhookStoreDuration                        metric.Float64Histogram

	// Collector concurrency histograms and counters
	RepoSnapshotDuration           metric.Float64Histogram
	CollectorSnapshotStageDuration metric.Float64Histogram
	FileParseDuration              metric.Float64Histogram
	FilePreScanDuration            metric.Float64Histogram
	ReposSnapshotted               metric.Int64Counter
	FilesParsed                    metric.Int64Counter
	SCIPSnapshotAttempts           metric.Int64Counter
	SCIPProcessWaitDuration        metric.Float64Histogram

	GenerationFactCount metric.Float64Histogram

	// Discovery skip counters — per-name breakdown of what discovery prunes
	DiscoveryDirsSkipped  metric.Int64Counter
	DiscoveryFilesSkipped metric.Int64Counter
	// RepositoryBasenameCollision counts discovered repository paths whose
	// basename (the last path segment) matches at least one other discovered
	// path in the same collector cycle. Each colliding path beyond the first
	// increments the counter by one, so the total equals the number of surplus
	// (non-first) occurrences of a given basename across all discovered roots.
	//
	// Basename is a cheap, label-free signal for LIKELY accidental corpus
	// nesting (e.g. repos/repos/… recursive copies — issue #3677); it is NOT a
	// true repository identity. Distinct repositories can share a basename
	// (org-a/utils and org-b/utils, or monorepo common/ directories), so a
	// non-zero value warrants inspecting the logged paths before concluding
	// duplication. Labels are intentionally absent: paths and basenames are
	// unbounded and must never appear as metric labels. Use the accompanying
	// structured warning log (key "repository basename collision detected
	// (possible accidental corpus nesting)") to see the colliding basename, the
	// surplus count, and a bounded sample of paths.
	//
	// Owned by collector.reportRepositoryBasenameCollisions (issue #3677).
	RepositoryBasenameCollision metric.Int64Counter

	// Size-tiered scheduling metrics
	LargeRepoClassifications metric.Int64Counter
	LargeRepoSemaphoreWait   metric.Float64Histogram

	// Reducer batch claim metric
	BatchClaimSize metric.Int64Histogram

	// Reducer batch prefetch buffer metrics (#10867). The claimer holds up
	// to BatchPrefetchDepth claimed items with a lease heartbeat each until
	// a worker pops them, so the 3 AM question "are leases held safely in
	// the buffer or expiring?" is answered by depth (current buffered items,
	// queue=reducer), dwell (claim-to-execution-start per executed item;
	// dropped items record none), and hold-heartbeat failures (evictions by
	// domain).
	BatchBufferDepth               metric.Int64UpDownCounter
	BatchBufferDwell               metric.Float64Histogram
	BatchBufferHoldHeartbeatFailed metric.Int64Counter

	// Reducer batch-claim funnel metrics (#10565 box 6, #12919): periodic
	// async sampler (flag-gated via snapshot.Refresher, off ClaimBatch)
	// reconciles per snapshot: candidates = representatives + the five
	// pre-claim stage drops by closed reason.
	BatchClaimCandidates      metric.Int64Histogram
	BatchClaimRepresentatives metric.Int64Histogram
	BatchClaimDrops           metric.Int64Counter
	// ReducerClaimLiveLeaseConflicts counts reducer claims deferred by a
	// live lease conflict (#11081): a concurrent claimer holds the live
	// lease on the conflict key, so this claim defers instead of
	// double-claiming (#4137). Labeled by closed claim_mode (batch, single)
	// and constraint (main, mirror). A sustained mirror-constraint rate
	// names leftover lease residue; a main-constraint rate names genuine
	// contention. Nil-tolerant like the neighboring counters.
	ReducerClaimLiveLeaseConflicts metric.Int64Counter

	// ReservedSlotClaims counts #10581 reserved search-doc slot outcomes
	// per batch claim, by closed outcome (reserved_used, fallback). One
	// count per non-empty batch: the reserved slot engages at most once
	// per claim (k = 1), so the series shows the mechanism engaging
	// without a per-row label.
	ReservedSlotClaims metric.Int64Counter

	// Neo4j batch write metrics
	Neo4jBatchSize        metric.Float64Histogram
	Neo4jBatchesExecuted  metric.Int64Counter
	SharedEdgeWriteGroups metric.Int64Counter
	// SharedEdgeRunsOnRetractOmissions counts source-capability decisions that
	// omit an impossible shared-edge RUNS_ON retract. Labels are limited to the
	// bounded projection domain and reason enums; evidence source and repository
	// identity stay in the accompanying structured log.
	SharedEdgeRunsOnRetractOmissions metric.Int64Counter
	// SharedEdgeUnroutableRows counts shared-projection rows a canonical edge
	// write could not route to a statement, so no edge was written for them
	// (#5984). The reason label separates a partial batch loss from a batch
	// that produced nothing at all; the evidence source and a sample intent id
	// stay in the accompanying structured log.
	//
	// This counts each rejected row ONCE. The write reports the rows it could
	// not route, the reducer records them durably and then completes the
	// intent, so the batch is not re-selected and the count does not inflate
	// on repeat cycles. An earlier revision of this change failed the intent
	// instead, which did re-count every poll; that approach was replaced
	// because a payload-deterministic rejection can never be retried away
	// (#5984, PR #6008 review).
	SharedEdgeUnroutableRows metric.Int64Counter
	// SharedEdgeTargetMiss counts shared-edge write batches deferred because
	// a runtime target was absent from the graph (#6184). Labels are limited
	// to the bounded projection domain; evidence source and sample intent
	// stay in the accompanying structured log. Each detection counts once;
	// a batch held across retry cycles re-counts on every detection.
	SharedEdgeTargetMiss metric.Int64Counter
	// DeployableUnitEdgeVerify counts the post-write verification verdicts of
	// admitted CORRELATES_DEPLOYABLE_UNIT edges (#8283, verified success), by
	// the closed outcome label present, missing_target, missing_edge, or
	// probe_error. A run records its reopen fingerprint only when every edge
	// reads present; missing_edge (both endpoints present, edge absent) is a
	// counting failure that dead-letters when it repeats. Sample ids and the
	// verdict travel in the WARN, not the labels.
	DeployableUnitEdgeVerify metric.Int64Counter
	// RationaleRetractProbeOutcomes counts the #5998 rationale EXPLAINS
	// retract probe-guard decision by two bounded labels: outcome (skipped /
	// deleted / unsupported / probe_error) and scope (whole_scope /
	// delta_by_file_path) -- see retractRationaleEdgesWithProbe and
	// executeGuardedRationaleDeltaRetracts in
	// go/internal/storage/cypher/edge/writer/rationale_labels.go and
	// edge/writer/retract.go.
	//
	// scope separates the two guarded paths because they fire at very
	// different rates: whole_scope runs one statement per RetractEdges batch
	// (binding every repository in that batch), while delta_by_file_path runs
	// one statement per target label (seven) per batch on every incremental
	// sync. Collapsed into one series a
	// "skipped" count could not show which guard is doing the work, and a
	// delta guard that silently stopped engaging would hide behind the
	// whole-scope path's counts.
	//
	// The outcome dimension answers exactly one question: is the guard ACTIVE
	// (skipped or deleted -- the probe ran and its answer decided whether the
	// DELETE fired) or INERT (unsupported or probe_error -- the DELETE ran
	// unconditionally without the probe's answer mattering, the pre-#5998
	// fail-safe behavior). unsupported means the OUTERMOST executor the writer
	// holds fails the ProbeExecutor type assertion, so no probe was ever
	// attempted; probe_error means a probe was attempted and did not return a
	// usable answer. A forwarding gap partway down the chain surfaces as
	// probe_error, NOT unsupported: every wrapper below the outermost one
	// defines ExecuteProbe unconditionally and returns "inner executor does
	// not support ExecuteProbe" when its own inner lacks the capability. So
	// sustained probe_error means either the backend is failing the probe or a
	// wrapper stopped forwarding -- check the chain before concluding it is
	// the backend.
	//
	// It does NOT distinguish a correct skip from a wrongly-skipped
	// repository: both increment "skipped" identically, because a probe that
	// wrongly reports zero rows (a bug in the probe/retract MATCH/WHERE
	// mirroring, or a backend that mis-evaluates the probe's predicate) is
	// indistinguishable from a probe that correctly reports zero rows using
	// only this counter. Proving the skip was correct requires graph-truth
	// evidence (a live-backend positive-branch check, or the golden-corpus
	// gate), not this metric.
	RationaleRetractProbeOutcomes      metric.Int64Counter
	SharedEdgeWriteGroupDuration       metric.Float64Histogram
	SharedEdgeWriteGroupStatementCount metric.Int64Histogram
	CodeCallEdgeBatches                metric.Int64Counter
	CodeCallEdgeDuration               metric.Float64Histogram
	// CodeCallEdgeSubmittedRows counts code-call edge rows a partition
	// visit's write attempted: the rows that reached a statement (#10938).
	// The label is the bounded projection domain; evidence source and
	// sample intent stay in the accompanying structured log.
	CodeCallEdgeSubmittedRows metric.Int64Counter
	// CodeCallEdgeMatchedRows counts code-call rows whose MATCH bound and
	// whose MERGE committed (#10938). A shortfall against the submitted
	// series on an enforced relationship parks the visit instead of
	// completing it; the park itself counts on SharedEdgeTargetMiss.
	CodeCallEdgeMatchedRows metric.Int64Counter
	// CodeCallDeltaScopeUnusable counts delta-generation repositories whose
	// code-call file scope could not be built (#10023), labeled by the closed
	// reason set in registerCodeCallDeltaScopeUnusable. Registered by that
	// function.
	CodeCallDeltaScopeUnusable metric.Int64Counter

	// ProducerManifestTagOutcomes counts code-call producer manifest rows by
	// generation-tag outcome (#7760), labeled by a closed kind
	// (package|composer|gomod) and outcome
	// (clean|null_tag|dangling_tag|unactivated_tag|manifest_less). A nonzero
	// dirty rate is normal during migration convergence (legacy NULL tags);
	// a sustained unactivated_tag rate afterwards means ahead writes keep
	// landing, and a dangling_tag rate means generation rows are pruned
	// while their content survives.
	ProducerManifestTagOutcomes metric.Int64Counter

	CanonicalProjectionDuration metric.Float64Histogram

	// Canonical atomic write metrics
	CanonicalAtomicWrites    metric.Int64Counter
	CanonicalAtomicFallbacks metric.Int64Counter
	// CanonicalFilelessWipeGuard counts the canonical writer's file-less
	// wipe guard decisions (#8657), by the closed outcome
	// (refused_prior_files, probe_unsupported, probe_failed).
	// Steady-state projections record nothing: only a refusal or a
	// degraded unprobed decision moves the counter.
	CanonicalFilelessWipeGuard metric.Int64Counter
	// CanonicalTerraformTracksStateSkipped counts TerraformStateResource rows
	// that did not emit a TRACKS_STATE edge in the canonical writer (#12220),
	// by the closed reason set (resolver_not_wired, blank_backend_uid,
	// no_owner, ambiguous_owner, blank_backend_identity, transient_failure,
	// unresolved_ownership). Steady-state rows that emit a TRACKS_STATE edge
	// record nothing.
	CanonicalTerraformTracksStateSkipped metric.Int64Counter
	// GraphOversizedIndexKeysSkipped counts graph node writes dropped before
	// they reach the backend because a schema index key exceeded
	// graph.MaxIndexKeyBytes (#7058). It is emitted by the canonical
	// materialization guard and by the statement guard every graph write
	// passes through (cypher.InstrumentedExecutor), once per write attempt.
	// Labels: node_label and property, both from the Go-owned graph schema,
	// so both sets are closed. The value and repository stay in the paired
	// WARN log line, never in a label.
	GraphOversizedIndexKeysSkipped metric.Int64Counter
	// GraphIndexKeyGuardUnanalyzed counts graph write statement attempts that
	// write a schema-indexed label in a shape the index-key analyzer cannot
	// read, so an oversized value written that way is neither dropped nor
	// counted (#7058). The rows still reach the backend. It is emitted by
	// cypher.InstrumentedExecutor, once per attempt per (label, reason).
	// Labels: node_label (a schema-indexed label) and reason
	// (unbound_label, unresolved_value, or unparsed_write), both closed sets.
	// The statement text stays in the once-per-statement WARN, never in a label.
	GraphIndexKeyGuardUnanalyzed metric.Int64Counter

	// Neo4j transient error retry metrics
	Neo4jDeadlockRetries metric.Int64Counter

	// Evidence discovery metrics (during ingestion)
	EvidenceFactsDiscovered metric.Int64Counter

	// Ingestion-TX lock split (issue #4451, § T8)
	IngestionSharedLockHoldDuration metric.Float64Histogram

	// Deferred bootstrap backfill and reopen metrics
	DeferredBackfillDuration              metric.Float64Histogram
	DeferredBackfillBatchDuration         metric.Float64Histogram
	DeferredBackfillBatchesCompleted      metric.Int64Counter
	DeferredBackfillEvidence              metric.Int64Counter
	DeferredBackfillPartitions            metric.Int64Counter
	DeferredBackfillPartitionWorkers      metric.Int64Histogram
	DeferredBackfillPartitionLoadDuration metric.Float64Histogram
	// DeferredBackfillPartitionLoadFactCount is the #5096 promotion of the
	// deferred_backfill_fact_load_task_completed log's loaded_facts field to a
	// first-class metric: it records the fact count one per-scope/per-chunk
	// query task loaded, recorded alongside
	// DeferredBackfillPartitionLoadDuration in the same worker goroutine and
	// left unattributed for the same reason -- no scope_id or repo_id label,
	// so the metric cardinality stays bounded regardless of catalog size. A
	// long tail here isolates the task whose fact-load payload (not only its
	// wall time) dominates the pass, complementing
	// DeferredBackfillPartitionLoadDuration for the #5092 skewed-partition
	// diagnosis.
	DeferredBackfillPartitionLoadFactCount metric.Int64Histogram
	DeploymentMappingReopened              metric.Int64Counter
	CodeImportRepoEdgeReopened             metric.Int64Counter
	CorrelationReopened                    metric.Int64Counter
	// CorrelationReopenSkipped counts succeeded correlation work items the
	// deferred-maintenance reopen left succeeded because their recorded input
	// fingerprint still matches their current resolved input (#8283, #10878),
	// labeled by domain and reason=input_unchanged.
	// deployable_unit_correlation, aws_cloud_runtime_drift, and
	// container_image_identity are gated today. Read it beside
	// eshu_dp_correlation_reopened_total: a wave that skips every item means
	// the reopen saw no changed input.
	CorrelationReopenSkipped metric.Int64Counter
	// AWSDriftIncrementalChangedKeys counts the ARN keys one
	// aws_cloud_runtime_drift run classified, labeled by mode=delta|full
	// (#10878 AC6). Delta runs dominate at steady state; a full run reports
	// the whole generation size.
	AWSDriftIncrementalChangedKeys metric.Int64Counter
	// AWSDriftIncrementalSkipped counts aws_cloud_runtime_drift runs that
	// re-derived nothing because the ARN snapshot matched the last success,
	// labeled by reason=input_unchanged (#10878 AC6).
	AWSDriftIncrementalSkipped metric.Int64Counter
	// AWSDriftIncrementalFallbackFull counts aws_cloud_runtime_drift runs
	// that re-derived the whole generation because the change signal was
	// unreadable, labeled by the closed fallback reason (#10878 AC6,
	// #10861-D3 (b) counting). Sustained nonzero here is a defect.
	AWSDriftIncrementalFallbackFull metric.Int64Counter
	// AWSDriftIncrementalAuditCorrections counts the admitted candidates a
	// daily #10861-D3 audit found the delta run missed: full-minus-delta on
	// correlation keys (#10878 AC3). The comparison replays the delta over
	// the audit's own loaded rows, so it counts the same-evidence misses the
	// audit exists to correct (config-anchor moves that never move the ARN
	// snapshot). Sustained nonzero means the skip path is systematically
	// blind to a real input class and needs a design pass. Two consecutive
	// correcting audits page the owner via EshuAWSDriftConsecutiveCorrectingAudits
	// (#11032, evaluated in Prometheus over AWSDriftIncrementalAudits); this
	// magnitude counter never files issues by itself.
	AWSDriftIncrementalAuditCorrections metric.Int64Counter
	// AWSDriftIncrementalAudits counts daily #10861-D3 audit_due
	// reconstructions by closed outcome (#11032): clean when the replay
	// agrees with the full run, correcting when it misses keys the audit
	// re-derived, failed when the reconstruction itself errors. Exactly one
	// point per audit_due run, including the error path; delta, skip, and
	// fallback runs record nothing. The corrections magnitude stays on
	// AWSDriftIncrementalAuditCorrections, which still records no point on
	// a zero-miss audit.
	AWSDriftIncrementalAudits              metric.Int64Counter
	IaCReachabilityMaterializationDuration metric.Float64Histogram
	IaCReachabilityRows                    metric.Int64Counter

	// Deferred backfill partition memo gate metrics (issue #3624 Track 1 / B').
	// DeferredBackfillPartitionsSkipped counts partitions the memo gate skipped
	// (memo hit under an unchanged catalog fingerprint, not ArgoCD-bearing).
	// DeferredBackfillPartitionsLoaded counts partitions that loaded, labeled
	// reason=memo_miss (no memo row, or the catalog fingerprint changed).
	// ArgoCD-bearing partitions are excluded from the memo on the write side, so
	// they surface here as memo_miss reloads rather than a distinct label.
	// Together they let an operator watch the memo gate's skip rate rise once the
	// corpus reaches steady state.
	DeferredBackfillPartitionsSkipped metric.Int64Counter
	DeferredBackfillPartitionsLoaded  metric.Int64Counter

	// Deferred backfill fan-in publication metrics. The fan-in is a separate
	// concurrent stage from the evidence batches: it runs after every batch has
	// committed and opens one transaction per (scope, generation) partition, so
	// DeferredBackfillDuration -- which covers the whole pass -- cannot separate
	// its cost from the evidence phase, and the two scale differently.
	//
	// These are deliberately NOT the DeferredBackfillPartitionsSkipped /
	// DeferredBackfillPartitionsLoaded pair above. That pair belongs to the memo
	// gate on the FACT-LOAD side and answers "did this partition's facts need
	// reloading". These answer "did this partition's readiness and memo get
	// published". Folding a fan-in skip into the memo gate's skip counter would
	// silently blend a publication decision into a fact-load decision and corrupt
	// the steady-state skip-rate signal the gate counter exists to provide.
	//
	// DeferredBackfillFanInPublished and DeferredBackfillFanInSkipped stay
	// separate counters rather than one counter split by outcome, because
	// published + skipped accounting for every partition the pass committed
	// evidence for is the property an operator checks; a shortfall means the
	// fan-in was cut short rather than that partitions were skipped.
	DeferredBackfillFanInDuration  metric.Float64Histogram
	DeferredBackfillFanInPublished metric.Int64Counter
	DeferredBackfillFanInSkipped   metric.Int64Counter

	// DeferredBackfillTargetedDuration, DeferredBackfillTargetedOutcomes and
	// DeferredBackfillTargetedReopened instrument the partition-scoped deferred
	// maintenance pass (#7584). It reuses the whole pass's loader, batch and
	// fan-in code with instruments off, so the whole pass's
	// eshu_dp_deferred_backfill_* series keep measuring only the whole pass.
	// See registerDeferredBackfillTargeted.
	DeferredBackfillTargetedDuration metric.Float64Histogram
	DeferredBackfillTargetedOutcomes metric.Int64Counter
	DeferredBackfillTargetedReopened metric.Int64Counter
	// DeferredBackfillTargetedInboundRows and DeferredBackfillTargetedInboundBytes
	// count the anchor-scoped inbound facts the partition-scoped pass's closure
	// streamed across all partitions and rounds (#9781, #12941), in total rows
	// and raw payload bytes. They are recorded once per pass, by the pass itself,
	// without per-partition cardinality; the inbound byte budget bounds each
	// individual partition rather than the cumulative pass total. The whole
	// pass's eshu_dp_deferred_backfill_partition_load_* series stay its own (the
	// partition-scoped pass runs with instruments off on the shared loader).
	DeferredBackfillTargetedInboundRows  metric.Int64Counter
	DeferredBackfillTargetedInboundBytes metric.Int64Counter

	// DeferredBackfillBlockDuration times each block of the whole deferred
	// maintenance pass (#8082), labeled by the closed MetricDimensionBlock set.
	// One point per block per pass; the reopen block records once per domain
	// call under the single value "reopen". The partition-scoped pass runs with
	// instruments off and so never records here. See
	// registerDeferredBackfillBlockInstruments.
	DeferredBackfillBlockDuration metric.Float64Histogram

	// ArgoCDManifestScopeIndexLookups counts partitions resolved through
	// argocd_manifest_scope_index versus conservative unindexed decisions
	// (#11942), labeled by operation (bearing_probe, generator_config,
	// coverage_audit) and result (index_hit, conservative_unindexed).
	ArgoCDManifestScopeIndexLookups metric.Int64Counter

	// ArgoCDManifestScopeProbeDuration times ArgoCD manifest scope probes,
	// generator config loads, and parity audits (#11942), labeled by
	// operation (bearing_probe, generator_config, parity_audit) and outcome
	// (success, timeout, error).
	ArgoCDManifestScopeProbeDuration metric.Float64Histogram

	// ArgoCDManifestScopeParityDrift counts discrepancies detected by backstop
	// parity verification between argocd_manifest_scope_index and fact_records
	// (#11942), labeled by direction (index_only, legacy_only).
	ArgoCDManifestScopeParityDrift metric.Int64Counter

	// RelationshipIncrementalTriggerDuration, RelationshipBackstopDrift, and
	// RelationshipBackstopShardDuration measure Option 2A incremental relationship
	// maintenance triggers and sharded backstop sweeps (#11942 Stage 2B). See
	// registerRelationshipMaintenanceInstruments.
	RelationshipIncrementalTriggerDuration metric.Float64Histogram
	RelationshipBackstopDrift              metric.Int64Counter
	RelationshipBackstopShardDuration      metric.Float64Histogram

	// ReopenSkippedByPartitionMemo counts succeeded deployment_mapping and
	// code_import_repo_edge reducer work items whose replay was skipped because
	// their (scope_id, generation_id) partition already committed backward
	// evidence under the CURRENT catalog fingerprint (issue #4770 / #3624
	// Track 2). Labeled by domain (deployment_mapping, code_import_repo_edge)
	// and reason=catalog_unchanged. A rising skip count with a stable catalog is
	// the operator-visible steady-state signal that the reopen gate is
	// eliminating redundant reducer replay, mirroring
	// DeferredBackfillPartitionsSkipped for the fact-load side of the same memo.
	ReopenSkippedByPartitionMemo metric.Int64Counter

	// MaintenanceReopenParkedByBreaker counts succeeded deployment_mapping and
	// code_import_repo_edge reducer work items the periodic maintenance pass
	// wanted to reopen but deferred into the durable owed set
	// (deferred_maintenance_reopen_owed) because the bounded reopen wave had
	// no budget left this pass (#11593 storm bound, #11728 owed set). Labeled
	// by domain. A nonzero count means the wave was budget-bound that pass
	// (fingerprint flip, withheld memo publication, or a large catalog
	// change): read it beside MaintenanceReopenOwedPartitions and
	// MaintenanceReopenOwedOldestAgeSecs, which show the debt draining.
	MaintenanceReopenParkedByBreaker metric.Int64Counter

	// MaintenanceReopenOwed* are the #11728 owed-set signals, registered by
	// registerMaintenanceReopenOwedInstruments.
	MaintenanceReopenOwedReplayed      metric.Int64Counter
	MaintenanceReopenOwedPartitions    metric.Int64Gauge
	MaintenanceReopenOwedOldestAgeSecs metric.Float64Gauge

	// AdvisoryCatalogRollup* and AdvisoryCatalogReadRoute are the #11492
	// precomputed advisory catalog rollup read-model signals, registered by
	// registerAdvisoryCatalogRollupInstruments.
	AdvisoryCatalogReadRoute              metric.Int64Counter
	AdvisoryCatalogRollupRuns             metric.Int64Counter
	AdvisoryCatalogRollupDuration         metric.Float64Histogram
	AdvisoryCatalogRollupKeysRecomputed   metric.Int64Counter
	AdvisoryCatalogRollupDirtyRowsDrained metric.Int64Counter
	AdvisoryCatalogRollupDirtyQueueDepth  metric.Int64Gauge
	AdvisoryCatalogRollupBackfillComplete metric.Int64Gauge

	// Cross-repo resolution metrics
	CrossRepoResolutionDuration metric.Float64Histogram
	CrossRepoEvidenceLoaded     metric.Int64Counter
	// CrossRepoEdgesResolved counts resolved edges routed for materialization.
	// Label: relationship_type. Preserve this counter's established routed-edge
	// semantics and label shape for existing dashboards.
	CrossRepoEdgesResolved metric.Int64Counter
	// CrossRepoEdgesDropped counts resolved edges withheld at the ownership
	// partition. Labels: relationship_type and reason (foreign_owned).
	CrossRepoEdgesDropped metric.Int64Counter
	// CrossRepoActivationFenced counts generations whose publish (generation
	// activation) was withheld because the durable graph-acceptance intents
	// failed to commit, leaving the generation un-published so no stranded
	// denormalized edges are stranded at the source.
	CrossRepoActivationFenced metric.Int64Counter

	// FluxCrossRepoURLResolution counts every Flux GitRepository spec.url
	// discoverStructuredFluxEvidence considered during evidence discovery
	// (go/internal/storage/postgres/ingestion.go), labeled by outcome (linked,
	// unresolved, ambiguous, self; issue #5483 C2). An operator reads a
	// sustained unresolved/ambiguous rate as a signal that cross-repo Flux
	// lineage is under-linking, without inspecting graph state directly.
	FluxCrossRepoURLResolution metric.Int64Counter

	// CrossplanePackageResolution counts every Crossplane package reference
	// (a pkg.crossplane.io spec.package or a meta.pkg.crossplane.io
	// spec.dependsOn entry) discoverCrossplanePackageEvidence considered
	// during evidence discovery (go/internal/storage/postgres/ingestion.go),
	// labeled by outcome (linked, unresolved, ambiguous, self; issue #12641).
	// A sustained unresolved rate means packages name repositories Eshu has
	// not indexed or whose owner/name differs from the package path; a
	// sustained ambiguous rate means two indexed repositories share the
	// package's repository name.
	CrossplanePackageResolution metric.Int64Counter

	// TerraformRemoteStateResolution counts every data "terraform_remote_state"
	// read the deferred relationship backfill resolved against the canonical
	// backend owners (go/internal/storage/postgres/backfill, issue #12701),
	// labeled by direction (forward: the reader's partition is in the pass;
	// reverse: only a key owner's partition is) and outcome (linked,
	// ambiguous, unresolved). A sustained ambiguous rate means two indexed
	// repositories declare the same S3 state key; a sustained unresolved rate
	// means stacks read state no indexed repository owns.
	TerraformRemoteStateResolution metric.Int64Counter

	// RelationshipGenerationRetractions counts what a same-generation rerun
	// took back out of relationship storage (issue #12724), labeled by kind:
	// remote_state_evidence_deleted (stale TERRAFORM_REMOTE_STATE evidence rows
	// the deferred backfill deleted), remote_state_retract_skipped_stale_index
	// (readers whose index snapshot predates their current generation, so no
	// delete ran), and from deployment_mapping resolved_pruned,
	// candidates_pruned, intents_pruned (rows of the generation the new
	// resolution no longer produces) and retract_reopened (repo_dependency
	// retract intents reopened so the graph drops the pruned edges).
	RelationshipGenerationRetractions metric.Int64Counter

	// ArgoCDApplicationSetTemplateSource counts the ApplicationSet template
	// sources that resolved to a catalog repository during evidence discovery
	// (go/internal/storage/postgres/ingestion.go), labeled by outcome
	// (deploy_source, template_source_self_reference,
	// template_source_control_config, skipped_control_repo,
	// skipped_templated_destination; issues #7767, #7778). The first three
	// count newly emitted facts and the skips count once per (control
	// repository, deployed repository, file), so the series matches the
	// persisted facts rather than every considered url as the Flux counter
	// does. skipped_templated_destination is a per-matched-repository extra
	// on top of the emitted outcomes, not a partition.
	// skipped_control_repo is a designed skip. A sustained
	// skipped_templated_destination rate means platform edges are not being
	// recorded because destinations are templated; the repository edge was
	// still emitted. An ApplicationSet whose generator reads config from the
	// control repository itself is covered by template_source_control_config
	// (issue #7778).
	ArgoCDApplicationSetTemplateSource metric.Int64Counter

	// RepoDependencyGateDecisions counts per-key gate decisions emitted from
	// GateAcceptedGenerationOnActive, labeled by the bounded decision enum
	// bypassed, deferred_inactive, deferred_error, active. It increments once per
	// intent key resolved, never per prefetch batch. Operators read this to
	// distinguish scope-gen bypass (bypassed, healthy) from transient deferral
	// (deferred_inactive, expected until activation), lookup failures
	// (deferred_error, fail-safe), and successful pass-through (active).
	// Sustained deferred_inactive signals a generation that's accepted but not
	// yet active — the alertable wedge signal the B-13 post-mortem identified.
	// Labels are bounded enums only: decision. Never carries generation ids,
	// scope ids, or repository ids. Counter uses context.Background() because
	// AcceptedGenerationLookup closures lack a context parameter.
	RepoDependencyGateDecisions metric.Int64Counter

	// ContentEntityEmitted counts content_entity facts streamed during
	// collection, broken down by source_file_kind (code, package_manifest,
	// config, other). This is the single most valuable counter for surfacing
	// lockfile/minified entity explosions without manual SQL.
	ContentEntityEmitted metric.Int64Counter

	// BootstrapPipelinePhaseDuration records the wall time of each named
	// bootstrap pipeline phase (collection, projection, relationship_backfill,
	// iac_reachability, config_state_drift, content_index_finalization) so
	// operators can see the long pole in a full-corpus run from the metrics port
	// without strace.
	BootstrapPipelinePhaseDuration metric.Float64Histogram

	// SecretLinesBackfillBatches counts finalizer batches of the hardcoded-secret
	// side table (#7125) by outcome (committed or retried after a lock or
	// deadlock yield to a steady-state writer). A rising retried share means the
	// finalizer is contending with live writers; zero committed while the state
	// is building means it is stuck.
	SecretLinesBackfillBatches metric.Int64Counter

	// SecretLinesBackfillFiles counts content_files rows the finalizer re-derived
	// into content_file_secret_lines, so progress is visible against the corpus
	// size while the ready state row still reads building.
	SecretLinesBackfillFiles metric.Int64Counter

	// SecretLinesRepairRuns counts reducer polls of the hardcoded-secret side
	// table repair (#8833) by outcome: skipped_ready, skipped_locked,
	// published, superseded, or failed. A not-ready state with only
	// skipped_locked means another session holds the bulk-load lock; repeated
	// failed means reads stay on the legacy scan.
	SecretLinesRepairRuns metric.Int64Counter

	// HardcodedSecretReads counts hardcoded-secret investigation reads by source
	// (side_table or legacy_scan). Any legacy_scan means a bulk load has not yet
	// published the side table as ready, and that read pays the full content scan.
	HardcodedSecretReads metric.Int64Counter

	// ContentSearchUnscoped counts unscoped file- and entity-content searches
	// by table (content_files, content_entities) and outcome (exact,
	// exhausted, partial). A rising partial share on one table means the work
	// budget is cutting that route's searches short (#7730, #7009).
	ContentSearchUnscoped metric.Int64Counter

	// ContentSearchTailCancel counts trigram tails the server cancelled at
	// their statement timeout inside an unscoped content search, by table.
	ContentSearchTailCancel metric.Int64Counter

	// ContentSearchStepCancel counts key-ordered windows (the probe and the
	// continuation steps) the server cancelled at their statement timeout
	// inside an unscoped content search, by table. A cancelled window advances
	// nothing, so a rising rate means large documents are stopping walks.
	ContentSearchStepCancel metric.Int64Counter

	// ContentSearchNoProgress counts unscoped content searches, by table, that
	// returned a partial result without advancing the cursor: resuming them
	// repeats the identical request, so each one is a dead end for the caller.
	ContentSearchNoProgress metric.Int64Counter

	// ContentSearchUnscopedDuration records the SQL wall time of one unscoped
	// content search, in seconds, labeled by table and outcome.
	ContentSearchUnscopedDuration metric.Float64Histogram

	// ContentSearchUnscopedOverrun records, in seconds, how far a cancelled
	// statement ran past its own timeout in one unscoped content search,
	// labeled by table. One candidate's recheck cannot be interrupted, so the
	// distribution shows how large that effect is on the deployed corpus.
	ContentSearchUnscopedOverrun metric.Float64Histogram

	// ContentSearchScoped counts scoped file- and entity-content searches by
	// operation (search_file_content_page, search_file_content_in_repos,
	// search_file_content_grouped_in_repos, search_entity_content_page,
	// search_entity_content_in_repos), scope
	// class (single, multi), pattern class (trigram, no_trigram, short,
	// wildcard), and outcome (ok, error, context_deadline,
	// context_canceled). None of the labels carries the search pattern, a
	// repo id, or any caller string. A rising context_deadline share past the
	// #10606 threshold (1% over 7 days at >=1000 calls, or p95 >= 10 s) is
	// the evidence that unlocks a query/timeout investigation.
	ContentSearchScoped metric.Int64Counter

	// ContentSearchScopedDuration records the SQL wall time of one scoped
	// content search, in seconds, with the same labels as ContentSearchScoped.
	ContentSearchScopedDuration metric.Float64Histogram

	// WorkflowClaimRunDuration records the wall time of one claimed-service
	// processing cycle (ClaimedService.processClaimed) in seconds, labeled by
	// collector_kind, source_system, and outcome. It is the per-collector
	// long-pole signal: sum by (collector_kind) of run duration / count gives
	// mean run time per family. Outcome values are the bounded
	// CollectorRunOutcome* constants (success, refused, unchanged, released,
	// fail_retryable, fail_terminal) so claim-state tables do not need to be
	// joined to attribute cost. Duration is recorded on every return path
	// (including failures) via defer so no cycle is silently dropped.
	// Concurrency-safe: metric.Float64Histogram.Record is safe for concurrent
	// callers; timing is call-local (time.Now diff on the stack frame).
	WorkflowClaimRunDuration metric.Float64Histogram

	// WorkflowClaimFactsEmitted counts facts committed per claimed-service run,
	// labeled by collector_kind and source_system. It uses
	// CollectedGeneration.FactCount (already populated at the seam) so no extra
	// scan or IO is introduced. Only recorded on success — unchanged, released,
	// and failed runs contribute zero facts but are not counted here (they are
	// visible via the outcome label on WorkflowClaimRunDuration). Join with
	// eshu_dp_bootstrap_pipeline_phase_seconds on collector_kind to attribute
	// volume to a pipeline phase.
	WorkflowClaimFactsEmitted metric.Int64Counter

	// WorkflowClaimDispatchLeaseRemaining records the granted lease seconds
	// remaining when a claimed-service run dispatches its satellite, labeled
	// by collector_kind and source_system. It is the early-warning signal for
	// eshu-hq/eshu#9205: values approaching zero mean the satellite launches
	// with a nearly-expired deadline and will fail closed. A dispatch whose
	// incoming snapshot lease was already past also logs a warning with the
	// stale skew so the frozen-snapshot recurrence is diagnosable without a
	// database dive.
	WorkflowClaimDispatchLeaseRemaining metric.Float64Histogram

	// ProducerGrantDecisions counts producer-grant allow/deny decisions for
	// core-owned fact kinds (#6726), labeled by decision, stage, reason, and
	// fact_kind. Every label is closed or registry-bounded; the producer id is
	// never a label. Record it through ProducerGrantDecisionRecorder, which
	// pre-builds attribute sets so the per-emission recheck never allocates.
	ProducerGrantDecisions metric.Int64Counter

	// ComponentExtensionResults, ComponentExtensionStatusRecords,
	// ComponentExtensionReportedFacts, ComponentExtensionReportedWarnings,
	// ComponentExtensionSourceLatency, and ComponentExtensionRetryAfter are the
	// #8908 component-extension status family: what an out-of-tree collector
	// reported on each claim result. Labels are collector_kind, state,
	// status_class, and failure_class only. Registered by
	// registerComponentExtensionInstruments; record through
	// ComponentExtensionStatusRecorder.
	ComponentExtensionResults          metric.Int64Counter
	ComponentExtensionStatusRecords    metric.Int64Counter
	ComponentExtensionReportedFacts    metric.Int64Counter
	ComponentExtensionReportedWarnings metric.Int64Counter
	ComponentExtensionSourceLatency    metric.Float64Histogram
	ComponentExtensionRetryAfter       metric.Float64Gauge
	// ExtensionExecutionAborts counts component-extension satellite runs
	// aborted by the host execution ceiling, claim lease loss, or context
	// cancellation, labeled by collector_kind and closed reason
	// (execution_timeout, claim_lease_lost, context_deadline_exceeded,
	// context_canceled) (#12854). Registered by
	// registerComponentExtensionInstruments.
	ExtensionExecutionAborts metric.Int64Counter

	// AWSCarryForwardSlices and AWSCarryForwardFacts are the #12471 AWS
	// carry-forward family: slices of a multi-service AWS claim whose loader
	// failed transiently, and cut posture reads (#12540), by failure_class and
	// outcome (carried, expired, no_predecessor, no_source_rows,
	// grant_denied, source_changed), and the predecessor rows carried into the
	// new generation, dropped because a slice or posture row outlived the bound
	// (expired), or rejected by the live grants. AWSCarryForwardAge observes
	// the age in seconds of the oldest row a slice or cut carried or expired
	// (an expired slice: the row that expired it), by failure_class and outcome.
	// Registered by registerComponentExtensionInstruments; record through
	// awscarry.RecordSliceOutcome, awscarry.RecordSliceAge, and
	// awscarry.RecordDeniedFacts. Never a scope, account, or service label.
	AWSCarryForwardSlices metric.Int64Counter
	AWSCarryForwardFacts  metric.Int64Counter
	AWSCarryForwardAge    metric.Float64Histogram

	// OCRRecognitions, OCRRecognitionDuration, OCRPeakRSS, OCRExtractions,
	// and OCRRedactedRegions are the #9728 out-of-process OCR family the
	// tesseract engine records. Labels are outcome (recognitions, duration)
	// and status (extractions) only. Registered by registerOCRInstruments.
	OCRRecognitions        metric.Int64Counter
	OCRRecognitionDuration metric.Float64Histogram
	OCRPeakRSS             metric.Int64Histogram
	OCRExtractions         metric.Int64Counter
	OCRRedactedRegions     metric.Int64Counter

	// Pipeline overlap metric — how long collector and projector ran concurrently
	PipelineOverlapDuration metric.Float64Histogram

	// Observable gauges for autoscaling signals
	QueueDepth           metric.Int64ObservableGauge
	QueueOldestAge       metric.Float64ObservableGauge
	SourceQueueDepth     metric.Int64ObservableGauge
	SourceQueueOldestAge metric.Float64ObservableGauge
	// RequeueReasonDepth and RequeueReasonOldestAge break the live queue
	// down by closed-vocabulary requeue reason (#11615). The
	// legacy_unclassified series is the rollout-ramp proof: it must trend
	// to ~0 for reducer rows as the fleet rolls.
	RequeueReasonDepth     metric.Int64ObservableGauge
	RequeueReasonOldestAge metric.Float64ObservableGauge
	WorkerPoolActive       metric.Int64ObservableGauge
	// ReducerBatchWorkerExecutionAge reports each busy reducer batch-claim
	// worker's current execution age in seconds (#10480). Observed only for
	// busy workers: an absent worker series means idle. Registered by
	// RegisterReducerBatchWorkerOccupancyGauge.
	ReducerBatchWorkerExecutionAge metric.Float64ObservableGauge
	SharedAcceptanceRows           metric.Int64ObservableGauge
	GraphOrphanNodes               metric.Int64ObservableGauge
	AWSClaimConcurrency            metric.Int64ObservableGauge
	ActiveGenerationsByAge         metric.Int64ObservableGauge

	// ProjectorScopesMultipleLiveLeases reports how many scopes hold more than
	// one unexpired projector lease (#7115). It is an invariant gauge: any
	// value above zero means the scope claim fence was bypassed.
	ProjectorScopesMultipleLiveLeases metric.Int64ObservableGauge
	// ProjectorScopesMissingClaimFence reports how many scopes have claimable
	// projector work but no claim fence row (#7115). Any value above zero is a
	// silent projection stall for those scopes.
	ProjectorScopesMissingClaimFence metric.Int64ObservableGauge
	// ProjectorMarkedWriteOldestAgeSeconds reports the age, in seconds, of the
	// oldest set projection_write_started_at marker on a non-terminal
	// generation with open projector work (#7471). A value climbing past the
	// graph-write bound means a marked write is stuck; zero means none is
	// outstanding.
	ProjectorMarkedWriteOldestAgeSeconds metric.Float64ObservableGauge
	// ReducerClaimedExpired reports how many reducer work items sit on an
	// expired claimed or running lease (#10865). Any nonzero value names the
	// reclaim backlog the claim floats first; it drains as claims reclaim.
	ReducerClaimedExpired metric.Int64ObservableGauge
	// ReducerClaimedExpiredOldestAgeSeconds reports the age, in seconds, of
	// the oldest expired reducer claim lease (#10865). A value climbing past
	// the claim lease duration means an expired hold is waiting behind the
	// backlog instead of being reclaimed; zero means none is outstanding.
	ReducerClaimedExpiredOldestAgeSeconds metric.Float64ObservableGauge
	// ReducerLeaseOrphanRows reports how many reducer lease-mirror rows
	// have no matching live main row (#11081). A sustained nonzero value
	// means a hold-end leaked its lease clear or version-skewed writers
	// are still active; brief blips from expired-awaiting-reclaim are
	// expected. Zero means no residue is outstanding.
	ReducerLeaseOrphanRows metric.Int64ObservableGauge

	// CorpusFenceHolders reports how many active scopes hold the global
	// relationship completeness fence (#8247): a retired-or-pending current
	// relationship generation, or none yet with live deployment_mapping work.
	// Zero means the fence is open.
	CorpusFenceHolders metric.Int64ObservableGauge
	// CorpusFenceDeferredConsumers reports, by closed domain label, the
	// correlation consumers currently deferred on relationship-resolution
	// readiness (#8247): retrying rows in the consumers' non-counting
	// resolution-not-ready classes. This includes consumers waiting on
	// their own relationship generation, not only the global fence.
	CorpusFenceDeferredConsumers metric.Int64ObservableGauge
	// CorpusFenceOldestDeferredAgeSeconds reports, by closed domain label,
	// the age in seconds of the oldest consumer deferred on
	// relationship-resolution readiness (#8247), including consumers
	// waiting on their own relationship generation, not only the global
	// fence, so a consumer parked for days is visible on a dashboard.
	CorpusFenceOldestDeferredAgeSeconds metric.Float64ObservableGauge

	// PoisonDeadLetterScopes and PoisonDeadLetterItems report the current
	// dead-letter/poison class size (#4740): fact_work_items rows whose status
	// is 'dead_letter' with no strictly-newer scope_generations row for the same
	// scope. A non-zero, non-draining value is the alarm signal that a scope has
	// permanently wedged and cannot self-heal without an operator or the bounded
	// poison-recovery arm.
	PoisonDeadLetterScopes metric.Int64ObservableGauge
	PoisonDeadLetterItems  metric.Int64ObservableGauge
	// PoisonDeadLetterOldestAgeSeconds reports the age, in seconds, of the
	// oldest poison-class item's updated_at (when it was dead-lettered). Zero
	// when the class is empty.
	PoisonDeadLetterOldestAgeSeconds metric.Float64ObservableGauge
	// WorkflowFamilyQueueDepth reports outstanding claim-aware collector queue
	// depth by collector_kind, source_system, and status (issue #2699/#2857).
	WorkflowFamilyQueueDepth metric.Int64ObservableGauge
	// WorkflowFairClaimsTotal counts granted workflow claims by
	// collector_kind and claim_priority (#8469). The tier share proves the
	// rotation serves every priority class; a stalled tier shows here
	// first. Owned by the collector claim path; nil-tolerant.
	WorkflowFairClaimsTotal metric.Int64Counter
	// WorkflowFairnessKeyDepth reports pending work-item depth for the top
	// WorkflowFairnessTopKeys fairness keys per collector family (#8469).
	// It separates "one account is enormous" from "everything is behind".
	WorkflowFairnessKeyDepth metric.Int64ObservableGauge
	// WorkflowFairnessKeyCount reports distinct pending fairness-key counts
	// per collector family (#8469): the denominator of the round-robin wait
	// bound, and the only signal separating "fairness is working and there
	// are simply many keys" from "fairness is broken".
	WorkflowFairnessKeyCount metric.Int64ObservableGauge
	// WorkflowClaimPacingEngagedTotal counts claim-pacing latch engagements
	// by pacing signal (#8470). Transitions matter, and a gauge sampled
	// between engagements reads as "fine". Owned by the workflow control
	// store; nil-tolerant.
	WorkflowClaimPacingEngagedTotal metric.Int64Counter
	// WorkflowClaimPacingStuckTotal counts pacing verdicts that stayed
	// engaged past MaxEngagement with depth still above the release
	// watermark (#8470): a stuck throttle must be loud, not silently
	// lifted. Owned by the workflow control store; nil-tolerant.
	WorkflowClaimPacingStuckTotal metric.Int64Counter
	// WorkflowClaimPacingActive tracks whether the pacing latch is engaged
	// (+1 on engage, -1 on release) by pacing signal (#8470). The engaged
	// counter alone cannot answer "is pacing on right now": both are
	// needed, the counter for how often, this for now. Owned by the
	// workflow control store; nil-tolerant.
	WorkflowClaimPacingActive metric.Int64UpDownCounter
	// WorkflowClaimPacingDelayDuration reports the grant delay a paced claim
	// carries (#8470). Owned by the workflow control store; nil-tolerant.
	WorkflowClaimPacingDelayDuration metric.Float64Histogram
	// WorkflowClaimPacingDepthPending reports the pending work-item depth
	// behind one pacing consult (#8472): the claiming family's depth with
	// the domain label (the operator-configured family set, so the label
	// stays bounded) and the system-wide depth without it. It is recorded
	// from the same depth observation that feeds the pacing verdict, so an
	// operator can see why pacing engaged from metrics alone. Owned by the
	// workflow control store; nil-tolerant.
	WorkflowClaimPacingDepthPending metric.Int64Gauge
	// EdgesBySourceTool reports bounded graph edge counts by source_tool. The
	// only metric label is source_tool; values not in the sourcetool.Canonical
	// set are coerced to "unknown" before the label reaches the metric (#3997).
	EdgesBySourceTool metric.Int64ObservableGauge
	// FilesByLanguage reports bounded File node counts by language. The only
	// metric label is language; values are bounded by the parser registry
	// (#4003).
	FilesByLanguage metric.Int64ObservableGauge
	// APIShutdownDuration records the graceful shutdown duration of the API HTTP
	// server. Recorded from the shutdown goroutine once per process exit. Labeled
	// by result (success, error, timeout) to let operators distinguish clean
	// shutdowns from forced terminations.
	APIShutdownDuration metric.Float64Histogram
	// StatusSnapshotReadDuration records each read of a status snapshot
	// (StatusStore.ReadStatusSnapshotFiltered), one sample per read until the
	// reader returns. Labeled by read (AttrRead), a closed set of reader names
	// such as active_work_summary, and by outcome (error for any query, scan,
	// or decode failure), so an operator can tell which of a slow status
	// route's reads spent the time (#6794). It replaced the retired status
	// stage-counts cache counter.
	StatusSnapshotReadDuration metric.Float64Histogram
	// StatusSummaryWriterPasses, StatusSummaryWriterPassDuration,
	// StatusSummaryWriterOverruns, and StatusSummaryWriterUp are the reducer's
	// periodic status summary writer signals (#7009), registered by
	// registerStatusSummaryWriterInstruments and labeled by model_key (and
	// outcome for passes and durations).
	StatusSummaryWriterPasses       metric.Int64Counter
	StatusSummaryWriterPassDuration metric.Float64Histogram
	StatusSummaryWriterOverruns     metric.Int64Counter
	StatusSummaryWriterUp           metric.Int64Gauge
	// StatusSummaryReads and StatusSummaryReadAge are the status reader's
	// stored-summary signals (#7009), registered by
	// registerStatusSummaryReadInstruments: one count per read by model_key,
	// source, and reason, and the age of each stored row actually served.
	StatusSummaryReads   metric.Int64Counter
	StatusSummaryReadAge metric.Float64Histogram
	// StatusSummaryScrapes counts runtime /metrics scrapes by model_key,
	// source (model, last_row, zero), and reason; see
	// registerStatusSummaryReadInstruments.
	StatusSummaryScrapes metric.Int64Counter
	// EntityContextResolution counts GET /api/v0/entities/{entity_id}/context
	// requests that ended without an error, by resolved_by (anchor, fallback,
	// content, none; #7212). none is the true-miss share: the graph and the
	// content store both had no row. Registered by
	// registerEntityContextResolutionInstruments.
	EntityContextResolution metric.Int64Counter
	// LanguageQueryMetadataRows counts POST /api/v0/code/language-query graph
	// rows sent to content-metadata enrichment, by metadata_path (anchored,
	// page_read) and outcome (enriched, missing; #7247). missing means the row
	// merged no content metadata: no matching content row, a content row whose
	// metadata holds nothing beyond fingerprint keys, or (anchored) a content
	// row in another repository.
	// Registered by registerLanguageQueryMetadataInstruments.
	LanguageQueryMetadataRows metric.Int64Counter
	// QuerySecurityAlertEmptyAnswers counts empty security-alert
	// reconciliation answers classified from collector state, by
	// coverage_state and reason (#8803). Registered by
	// registerSecurityAlertQueryInstruments.
	QuerySecurityAlertEmptyAnswers metric.Int64Counter
	// InfraSearchPath counts infra resource searches by the statement that
	// served them (search_path: fulltext, legacy) and reason (#7245). Registered
	// by registerInfraSearchKeyInstruments.
	InfraSearchPath metric.Int64Counter
	// InfraSearchKeyReady is 1 when the last readiness probe found the
	// infra_search_key_ft index ONLINE and no unkeyed infra node that holds a
	// searched field (#7245).
	InfraSearchKeyReady metric.Int64Gauge
	// InfraSearchKeyIndexOnline is 1 when the last readiness probe read the
	// infra_search_key_ft index as ONLINE (#7245).
	InfraSearchKeyIndexOnline metric.Int64Gauge
	// InfraSearchKeyUnkeyedNodes is the count of unkeyed infra nodes that hold
	// a searched field at the last successful readiness probe (#7245).
	InfraSearchKeyUnkeyedNodes metric.Int64Gauge
	// FactIDScopeConflicts counts facts the streaming fact save found with a
	// fact_id held by another scope or generation (#11203), by reason (scope,
	// generation), before it refuses the generation. Registered by
	// registerFactIDOwnerConflictInstruments.
	FactIDScopeConflicts metric.Int64Counter
	// ReducerOwnGateWake counts #7597 own-gate wake statements by site
	// (activation, fail) and outcome (reopened, noop, error), once per
	// statement. Registered by registerOwnGateWakeInstruments.
	ReducerOwnGateWake metric.Int64Counter
	// ReducerMaintenanceGatePauses counts maintgate pauses by loop and
	// reason, once per paused pass. Registered by
	// registerMaintenanceGateInstruments.
	ReducerMaintenanceGatePauses metric.Int64Counter
	// ReducerWaitingWake counts #10876 waiting-set-aside wake statements by
	// site (in_tx, audit) and outcome (reopened, noop, error), once per
	// statement. Registered by registerReducerWaitingInstruments.
	ReducerWaitingWake metric.Int64Counter
	// ReducerWaitingMissedWake counts #10876 waits the audit reopened a full
	// audit interval after they parked. Registered by
	// registerReducerWaitingInstruments.
	ReducerWaitingMissedWake metric.Int64Counter
	// ReducerWaitingKeyBounded counts #11297 narrowed corpus waits whose
	// waits_for_key could not carry the full blocking or read scope set inside
	// the btree row limit, by reason: cut (parked with a sorted prefix),
	// unrepresentable (nothing parked; the queue's 10-minute backstop
	// retries), or index_row_rejected (Postgres still refused the park INSERT
	// with SQLSTATE 54000; Fail logged it and returned nil). Registered by
	// registerReducerWaitingInstruments.
	ReducerWaitingKeyBounded metric.Int64Counter
	// ReducerWaitingParkDeadlockRetries counts #12617 atomic-park attempts
	// Postgres aborted with a deadlock (40P01) that Fail is about to retry,
	// by phase: park_transaction (the whole park transaction re-runs) or
	// recheck (only the post-commit satisfaction re-check re-runs). The
	// bound and classifier are the shared claim ones (#12143). Registered
	// by registerReducerWaitingInstruments.
	ReducerWaitingParkDeadlockRetries metric.Int64Counter
	// ReducerWaitingFallbackResolved counts parked waits a fallback
	// resolved instead of a wake (#11228): the #10876 slow audit (outcome
	// reopened or reconciled) or the reducer claim at the 10-minute
	// backstop (outcome backstop), by reason (failure_class) and the
	// reason's registered wake site (wake_site). A reopened or backstop
	// wait whose wake site is not audit means its wake was lost.
	// Registered by registerReducerWaitingInstruments.
	ReducerWaitingFallbackResolved metric.Int64Counter
	// ReducerWaitingReconcileSkipped counts wait-row reconciles the #10876
	// audit left for a later pass to protect a re-parked wait (#12621), by
	// failure_class and reason (wait_row_unavailable, queue_row_parked).
	// Registered by registerReducerWaitingInstruments.
	ReducerWaitingReconcileSkipped metric.Int64Counter
	// ReducerWaitingCount is the parked-wait count by reason (failure_class),
	// recorded by the waiting audit each cycle. Registered by
	// registerReducerWaitingInstruments.
	ReducerWaitingCount metric.Int64Gauge
	// ReducerWaitingOldestAge is the oldest parked-wait age in seconds by
	// reason (failure_class), recorded by the waiting audit each cycle.
	// Registered by registerReducerWaitingInstruments.
	ReducerWaitingOldestAge metric.Int64Gauge
	// ReducerStaleSweptRows counts fact_work_items rows the #10863
	// periodic stale-generation sweep terminalized as superseded.
	// Registered by registerReducerStaleSweepInstruments.
	ReducerStaleSweptRows metric.Int64Counter
	// ReducerStaleSweepPasses counts #10863 stale-generation sweep cycles
	// by outcome (ok, failed), once per cycle. Registered by
	// registerReducerStaleSweepInstruments.
	ReducerStaleSweepPasses metric.Int64Counter
	// ReducerStaleSweepDuration records one #10863 stale-generation sweep
	// cycle's wall time in seconds by outcome (ok, failed). Registered by
	// registerReducerStaleSweepInstruments.
	ReducerStaleSweepDuration metric.Float64Histogram
	// SupplyChainImpactFanOutReadDuration records one #10643 holder fan-out
	// read statement's duration in seconds by kind (holders,
	// holders_hot, holders_cold, holders_key_range, mass_probe, and
	// holders_key_range_read for a whole key-range read) and outcome (ok,
	// read_timeout, read_error). Registered by
	// registerFanOutReadDurationInstruments.
	SupplyChainImpactFanOutReadDuration metric.Float64Histogram
	// ReducerCompletionWake counts #8294 completion-driven
	// deployable_unit_correlation wake transactions by outcome (reopened,
	// noop, error), once per transaction. Registered by
	// registerCompletionWakeInstruments.
	ReducerCompletionWake metric.Int64Counter
	// CrossScopeCompletionMarkersSkipped is a census: the manifest markers in
	// an eligible state at an active generation when a cross-scope completion
	// fan-out for a producer that feeds supply_chain_impact committed (#10972),
	// added once per fan-out, by producer domain. It is an upper bound on the
	// re-pends avoided, not a measured saving, and a fan-out that scheduled
	// nothing still adds it. Registered by registerCrossScopeCompletionInstruments.
	CrossScopeCompletionMarkersSkipped metric.Int64Counter
	// ReducerAdmissionDepthReads counts #11233 ingester reducer admission
	// depth lookups per decision by operation (the depth signal) and outcome
	// (read, shared, held, error, cancelled). Registered by
	// registerReducerAdmissionDepthInstruments.
	ReducerAdmissionDepthReads metric.Int64Counter
	// ReducerAdmissionDepthAge records the age of the oldest depth an
	// admission decision used (#11233). Registered by
	// registerReducerAdmissionDepthInstruments.
	ReducerAdmissionDepthAge metric.Float64Histogram
	// ReducerAdmissionReadBackoff is the current read interval while the
	// admission gate defers, 0 while it admits (#11233). Registered by
	// registerReducerAdmissionDepthInstruments.
	ReducerAdmissionReadBackoff metric.Float64Gauge
	// ReducerWorkloadCandidateProbe counts #9986 workload bulk-load pre-gate
	// candidate-precondition probe calls by outcome (may_hold, no_candidates,
	// error) and error cause_class. Registered by
	// registerWorkloadCandidateProbeInstruments.
	ReducerWorkloadCandidateProbe metric.Int64Counter
	// SupplyChainGraphWrites counts #12258 supply-chain graph projection
	// outcomes by closed family and outcome. Registered by
	// registerSupplyChainGraphInstruments.
	SupplyChainGraphWrites metric.Int64Counter
	// GraphBridgeWrites counts #12263 graph bridge projection outcomes
	// (eshu_dp_graph_bridge_writes_total{family, outcome}): the WorkItem
	// graph, the Incident TRACKED_BY bridge, and the documentation document
	// graph.
	GraphBridgeWrites metric.Int64Counter
	// ServiceStorySectionWithheld counts bounded service-story sections
	// withheld for scoped callers (eshu_dp_service_story_section_withheld_total{family, reason})
	// (#12264).
	ServiceStorySectionWithheld metric.Int64Counter
	// WorkflowClaimPlaneRequests counts #8875 collector requests to the
	// workflow claim plane by operation and outcome. Registered by
	// registerClaimPlaneInstruments.
	WorkflowClaimPlaneRequests metric.Int64Counter
	// WorkflowClaimPlaneRequestDuration records the round trip of one #8875
	// claim-plane request by operation and outcome. Registered by
	// registerClaimPlaneInstruments.
	WorkflowClaimPlaneRequestDuration metric.Float64Histogram
	// WorkflowControlStoreSelections counts the claim store each collector
	// selected at startup by backend_kind (#8875). Registered by
	// registerClaimPlaneInstruments.
	WorkflowControlStoreSelections metric.Int64Counter
	// WorkflowUnclaimedRetired counts workflow work items the sanctioned
	// never-claimed retirement moved to failed_terminal, by collector kind
	// and collector instance (the operator-supplied pair the request names,
	// never row-derived scope ids), with the retired count as the value
	// (#10532). It increments once per successful retirement call that
	// retired at least one row; a call that retired nothing logs without
	// emitting, so every exported data point names work that actually
	// moved. A rare operator action over a bounded instance set, so the
	// instance label is safe here unlike on the hot claim path.
	// Registered by registerClaimPlaneInstruments.
	WorkflowUnclaimedRetired metric.Int64Counter
	// SecurityAlertTruncatedReads counts #8805 provider security-alert reads
	// that hit max_pages, by provider and endpoint operation
	// (list_repo_alerts, list_org_alerts).
	SecurityAlertTruncatedReads metric.Int64Counter
	// ActivationDerivedScopesPlanned counts #9311 derived scopes the workflow
	// coordinator plans for a component activation, by collector kind,
	// collector instance, and ecosystem. Registered by
	// registerActivationDerivedScopeInstruments.
	ActivationDerivedScopesPlanned metric.Int64Counter
	// ActivationDerivedScopesFenced counts #10055 go-reachability generations the
	// commit-skew fence retracted, by collector kind, ecosystem, and reason.
	// Registered by registerActivationDerivedScopeInstruments.
	ActivationDerivedScopesFenced metric.Int64Counter
	// SecurityAlertOrgFanoutRepositories counts #8805 allowlisted
	// repositories handled by the org-scope per-repository fan-out, by
	// provider and the closed outcome set in contract/security_alert.go.
	SecurityAlertOrgFanoutRepositories metric.Int64Counter
	// OIDCBearerValidationTotal counts every IdP bearer-token (Authorization:
	// Bearer <access_token>) validation outcome the internal/oidcbearer
	// resolver reaches (issue #5162, epic #5161), by bounded outcome value:
	// valid, expired, wrong_audience, unknown_issuer, bad_signature,
	// malformed, jwks_fetch_failure, or no_grants. A credential that is not
	// JWT-shaped, or a deployment with zero enabled bearer IdPs, never
	// increments this counter at all — those paths fall through to the rest
	// of the scoped-token resolver chain instead of being "denied" (see
	// oidcbearer.Resolver.ResolveScopedToken's doc comment). Never labeled
	// with the raw token, issuer, or subject — those go to the paired
	// structured log only.
	OIDCBearerValidationTotal metric.Int64Counter
	// CloudFormationPositionFallbacks counts every degraded-position row a
	// CloudFormation adapter records when it cannot attribute a real
	// per-entity line_number/end_line to a Parameters/Conditions/Resources/
	// Outputs entity and falls back to the section header line or the
	// document-root line instead. Both adapters feed it: the YAML
	// gopkg.in/yaml.v3 Node.Line walk (issue #5328) and the JSON ordered-entry
	// walk (issue #5348). Labeled with the bounded cloudformation_section
	// (Parameters, Conditions, Resources, Outputs) and skip_reason the fallback
	// occurred under — YAML: unresolved_section_mapping, entity_position_missing,
	// root_node_unavailable, root_not_mapping; JSON: ordered_walk_failed,
	// section_entry_missing, unresolved_section_object, entity_position_missing.
	// Both adapters measure real per-entity positions on the happy path; a JSON
	// fallback is unreachable in practice because stdjson.Unmarshal already
	// accepted the same bytes the ordered walk re-reads.
	CloudFormationPositionFallbacks metric.Int64Counter
	// IdentityCacheHitTotal counts identity-fact cache hits (#5438).
	IdentityCacheHitTotal metric.Int64Counter
	// IdentityCacheMissTotal counts identity-fact cache misses (epoch changed → reload) (#5438).
	IdentityCacheMissTotal metric.Int64Counter
	// IdentityCacheReloadTotal counts identity-fact load attempts, including the
	// one in-flight retry a flight makes when the epoch moved during the paged
	// load (#5438, #7805).
	IdentityCacheReloadTotal metric.Int64Counter
	// IdentityCachePassthroughTotal counts identity-fact loads that were not
	// cached, by reason: cap_exceeded and size_unknown serve the consistent set
	// uncached; epoch_moved and probe_error discard an unvalidated set (#5438,
	// #7805).
	IdentityCachePassthroughTotal metric.Int64Counter
	// IdentityCacheFlightWaiterTotal counts callers that arrived while an
	// identity-fact load was in flight, by outcome (shared, shared_error,
	// stale_epoch, leader_canceled, torn_set, gave_up_flights, gave_up_wall) (#7805).
	IdentityCacheFlightWaiterTotal metric.Int64Counter
	// IdentityCacheLoadRetryTotal counts identity-fact loads discarded and
	// repeated inside one flight because the epoch moved during the paged load
	// (#7805).
	IdentityCacheLoadRetryTotal metric.Int64Counter
	// IdentityCacheReloadDuration records the duration of identity-fact cache reloads (#5438).
	IdentityCacheReloadDuration metric.Float64Histogram
	// IdentityCacheProbeDuration records the duration of identity-fact epoch probe queries (#5438).
	IdentityCacheProbeDuration metric.Float64Histogram
	// MediaTranscriptEngineRuns counts local media transcript engine runs by
	// closed outcome (#9729).
	MediaTranscriptEngineRuns metric.Int64Counter
	// MediaTranscriptEngineDuration records one engine run's wall time by
	// closed outcome (#9729).
	MediaTranscriptEngineDuration metric.Float64Histogram
	// MediaTranscriptEngineSegments counts engine segments by closed kind:
	// kept or non_speech_dropped (#9729).
	MediaTranscriptEngineSegments metric.Int64Counter
	// MediaTranscriptExtractions counts media transcript extractions by
	// closed transcript_status (completed, no_text, no_speech, skipped,
	// failed). It is recorded by the whisper.cpp Extract wrapper with
	// caller-provided instruments, so extraction telemetry is counted by
	// the caller (#9729, caller lane #8879).
	MediaTranscriptExtractions metric.Int64Counter
	// MediaTranscriptRedactedSegments counts transcript segments whose text
	// was redacted before documentation facts were built (#9729, caller
	// lane #8879).
	MediaTranscriptRedactedSegments metric.Int64Counter
}

// NewInstruments creates and registers all OTEL metric instruments using the
// provided meter. Returns an error if the meter is nil or if any instrument
// registration fails.
func NewInstruments(meter metric.Meter) (*Instruments, error) {
	if meter == nil {
		return nil, errors.New("meter is required")
	}

	inst := &Instruments{}
	var err error

	// Register counters
	inst.FactsEmitted, err = meter.Int64Counter(
		"eshu_dp_facts_emitted_total",
		metric.WithDescription("Total facts emitted by collector"),
	)
	if err != nil {
		return nil, fmt.Errorf("register FactsEmitted counter: %w", err)
	}

	inst.FactsCommitted, err = meter.Int64Counter(
		"eshu_dp_facts_committed_total",
		metric.WithDescription("Total facts committed to store"),
	)
	if err != nil {
		return nil, fmt.Errorf("register FactsCommitted counter: %w", err)
	}

	inst.ProjectionsCompleted, err = meter.Int64Counter(
		"eshu_dp_projections_completed_total",
		metric.WithDescription("Total projection cycles completed"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ProjectionsCompleted counter: %w", err)
	}

	inst.ReducerIntentsEnqueued, err = meter.Int64Counter(
		"eshu_dp_reducer_intents_enqueued_total",
		metric.WithDescription("Total reducer intents enqueued"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerIntentsEnqueued counter: %w", err)
	}

	inst.ReducerAdmissionDeferrals, err = meter.Int64Counter(
		"eshu_dp_reducer_admission_deferrals_total",
		metric.WithDescription("Total reducer intent enqueue admission deferrals"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerAdmissionDeferrals counter: %w", err)
	}

	inst.ReducerAdmissionSourceConsultFailures, err = meter.Int64Counter(
		"eshu_dp_reducer_admission_source_consult_failures_total",
		metric.WithDescription("Total per-source reducer backpressure consults the admission writer failed to read and failed open on, by source_system (#10882)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerAdmissionSourceConsultFailures counter: %w", err)
	}

	inst.ReducerExecutions, err = meter.Int64Counter(
		"eshu_dp_reducer_executions_total",
		metric.WithDescription("Total reducer intent executions"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerExecutions counter: %w", err)
	}

	inst.ReducerHeartbeatMissed, err = meter.Int64Counter(
		"eshu_dp_reducer_heartbeat_missed_total",
		metric.WithDescription("Total reducer lease heartbeat failures, including the immediate pre-heartbeat emitted at claim time"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerHeartbeatMissed counter: %w", err)
	}

	inst.ReducerHandlerAbandoned, err = meter.Int64Counter(
		"eshu_dp_reducer_handler_abandoned_total",
		metric.WithDescription("Total reducer intents abandoned at shutdown because the handler never returned"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerHandlerAbandoned counter: %w", err)
	}

	inst.ReducerHandlerTimedOut, err = meter.Int64Counter(
		"eshu_dp_reducer_handler_timed_out_total",
		metric.WithDescription("Total reducer intents released because the handler never returned before its configured per-domain bound expired"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerHandlerTimedOut counter: %w", err)
	}

	inst.ProjectorRetrySurge, err = meter.Int64Counter(
		"eshu_dp_projector_retry_surge_total",
		metric.WithDescription("Total projector work-item retries scheduled with exponential backoff and jitter, labeled by failure_class (#4450)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ProjectorRetrySurge counter: %w", err)
	}

	inst.ProjectorAdmissionWaitRetries, err = meter.Int64Counter(
		"eshu_dp_projector_admission_wait_retries_total",
		metric.WithDescription("Total projector work-item retries scheduled for backpressure admission-timeout waits against the dedicated admission budget (#10671)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ProjectorAdmissionWaitRetries counter: %w", err)
	}

	inst.ProjectorIdleWakes, err = meter.Int64Counter(
		"eshu_dp_projector_idle_wakes_total",
		metric.WithDescription("Times the first claim after the whole projector process was idle (no claim for 5 s) woke its sleeping workers out of the idle poll backoff (#11186); at most one per poll interval per process"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ProjectorIdleWakes counter: %w", err)
	}

	inst.WorkWakeNotifications, err = meter.Int64Counter(
		"eshu_dp_work_wake_notifications_total",
		metric.WithDescription("Total PostgreSQL LISTEN/NOTIFY push-wake notifications received by the dedicated unpooled work-wake listener, labeled by closed stage (projector, reducer) (#11941)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkWakeNotifications counter: %w", err)
	}

	inst.WorkWakeReconnects, err = meter.Int64Counter(
		"eshu_dp_work_wake_reconnects_total",
		metric.WithDescription("Total reconnects of the dedicated unpooled PostgreSQL LISTEN/NOTIFY work-wake listener after a connection drop, labeled by closed stage (projector, reducer) (#11941)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkWakeReconnects counter: %w", err)
	}

	inst.WorkWakeFallbackPolls, err = meter.Int64Counter(
		"eshu_dp_work_wake_fallback_polls_total",
		metric.WithDescription("Total idle fallback poll wakes triggered by the 2s-5s safety-net timer when no push-wake notification arrived, labeled by closed stage (projector, reducer) (#11941)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkWakeFallbackPolls counter: %w", err)
	}

	inst.ProjectorSourcePacedRetries, err = meter.Int64Counter(
		"eshu_dp_projector_source_paced_retries_total",
		metric.WithDescription("Total projector work-item retries scheduled because the batch's source was paced and the admission wait outlasted its bound; spends no attempt budget (#10882)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ProjectorSourcePacedRetries counter: %w", err)
	}

	inst.ProjectorAckDeferrals, err = meter.Int64Counter(
		"eshu_dp_projector_ack_deferrals_total",
		metric.WithDescription("Total projector Acks deferred by a busy scope row, labeled by what the wait loop did next: retried, abandoned, or shutdown (#6803)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ProjectorAckDeferrals counter: %w", err)
	}

	ackWaitBuckets := []float64{1, 2.5, 5, 10, 30, 60, 120, 180, 300, 600}
	inst.ProjectorAckWaitDuration, err = meter.Float64Histogram(
		"eshu_dp_projector_ack_wait_seconds",
		metric.WithDescription("Time a projector Ack waited for a busy scope row, recorded only for deferred Acks and labeled by terminal outcome (#6803)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(ackWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ProjectorAckWaitDuration histogram: %w", err)
	}

	inst.ProjectorWriteMarkerDeferrals, err = meter.Int64Counter(
		"eshu_dp_projector_write_marker_deferrals_total",
		metric.WithDescription("Total projector write-marker attempts deferred by a busy generation row, labeled by what the wait loop did next: retried, gave_up, or shutdown (#7470)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ProjectorWriteMarkerDeferrals counter: %w", err)
	}

	writeMarkerWaitBuckets := []float64{1, 2.5, 5, 10, 30, 60, 120, 180, 300, 600}
	inst.ProjectorWriteMarkerWaitDuration, err = meter.Float64Histogram(
		"eshu_dp_projector_write_marker_wait_seconds",
		metric.WithDescription("Time a projector write marker waited for a busy generation row, recorded only for deferred markers and labeled by terminal outcome (#7470)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(writeMarkerWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ProjectorWriteMarkerWaitDuration histogram: %w", err)
	}

	inst.ReducerRetrySurge, err = meter.Int64Counter(
		"eshu_dp_reducer_retry_surge_total",
		metric.WithDescription("Total reducer intent retries scheduled with exponential backoff and jitter, labeled by failure_class (#4450)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerRetrySurge counter: %w", err)
	}

	inst.WorkflowRunTerminalDeadLetterBlocks, err = meter.Int64Counter(
		"eshu_dp_workflow_run_terminal_dead_letter_blocks_total",
		metric.WithDescription("Total workflow run completeness reconciliations that terminated a run because a required phase's owning reducer domain had a terminal fact_work_items dead-letter, labeled by collector_kind and domain (#4459)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowRunTerminalDeadLetterBlocks counter: %w", err)
	}

	inst.WorkflowRunUnknownTriggerSkips, err = meter.Int64Counter(
		"eshu_dp_workflow_run_unknown_trigger_skips_total",
		metric.WithDescription("Total workflow runs skipped by run reconciliation because their trigger kind is outside the closed trigger set, unlabeled (#10369)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowRunUnknownTriggerSkips counter: %w", err)
	}

	inst.WorkflowClaimQuotaExceeded, err = meter.Int64Counter(
		"eshu_dp_workflow_claim_quota_exceeded_total",
		metric.WithDescription("Total claims that found eligible work but granted nothing because the per-component generation quota blocked them, labeled by collector_kind and quota_kind (#8471)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowClaimQuotaExceeded counter: %w", err)
	}

	inst.WorkflowClaimQuotaUnreadableFallback, err = meter.Int64Counter(
		"eshu_dp_workflow_claim_quota_unreadable_fallback_total",
		metric.WithDescription("Total claims that took the floor-rate fallback because the quota state was unreadable, labeled by collector_kind (#8471)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowClaimQuotaUnreadableFallback counter: %w", err)
	}

	inst.SearchIndexMutations, err = meter.Int64Counter(
		"eshu_dp_search_index_mutations_total",
		metric.WithDescription("Total persisted search index document and term mutations by reducer domain, kind, operation, and result"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SearchIndexMutations counter: %w", err)
	}

	inst.SearchIndexErrors, err = meter.Int64Counter(
		"eshu_dp_search_index_errors_total",
		metric.WithDescription("Total persisted search index write failures by reducer domain and operation"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SearchIndexErrors counter: %w", err)
	}

	inst.CanonicalWrites, err = meter.Int64Counter(
		"eshu_dp_canonical_writes_total",
		metric.WithDescription("Total canonical graph write batches"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CanonicalWrites counter: %w", err)
	}

	inst.SharedProjectionCycles, err = meter.Int64Counter(
		"eshu_dp_shared_projection_cycles_total",
		metric.WithDescription("Total shared projection partition cycles"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedProjectionCycles counter: %w", err)
	}

	inst.SharedProjectionIntentsCompleted, err = meter.Int64Counter(
		"eshu_dp_shared_projection_intents_completed_total",
		metric.WithDescription("Total shared-projection intents marked completed, labeled by domain (bounded domain set only). Combine with intent-emit counters to derive per-domain pending depth without a per-scrape table scan."),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedProjectionIntentsCompleted counter: %w", err)
	}

	inst.SharedAcceptanceUpserts, err = meter.Int64Counter(
		"eshu_dp_shared_acceptance_upserts_total",
		metric.WithDescription("Total shared acceptance upserts"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedAcceptanceUpserts counter: %w", err)
	}

	inst.SharedAcceptanceLookupErrors, err = meter.Int64Counter(
		"eshu_dp_shared_acceptance_lookup_errors_total",
		metric.WithDescription("Total shared acceptance lookup errors"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedAcceptanceLookupErrors counter: %w", err)
	}

	inst.SharedAcceptanceStaleWrites, err = meter.Int64Counter(
		"eshu_dp_shared_acceptance_stale_writes_total",
		metric.WithDescription("Total shared acceptance writes skipped because the stored row already carries a newer generation, labeled by domain"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedAcceptanceStaleWrites counter: %w", err)
	}

	inst.SharedProjectionStaleIntents, err = meter.Int64Counter(
		"eshu_dp_shared_projection_stale_intents_total",
		metric.WithDescription("Total stale shared projection intents filtered"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedProjectionStaleIntents counter: %w", err)
	}

	inst.SharedProjectionPartitionHeartbeatMissed, err = meter.Int64Counter(
		"eshu_dp_shared_projection_partition_heartbeat_missed_total",
		metric.WithDescription("Total shared projection partition lease heartbeat failures"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedProjectionPartitionHeartbeatMissed counter: %w", err)
	}

	inst.SharedProjectionLeaseQuarantines, err = meter.Int64Counter(
		"eshu_dp_shared_projection_lease_quarantines_total",
		metric.WithDescription("Total fail-closed shared-projection lease quarantines by domain and bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedProjectionLeaseQuarantines counter: %w", err)
	}

	inst.SharedProjectionLaneBlocked, err = meter.Int64Counter(
		"eshu_dp_shared_projection_lane_blocked_total",
		metric.WithDescription("Total shared-projection partition cycles held shut by a lane-wide gate before lease claim, by domain and bounded reason (canonical_code_quiescence/reducer_graph_work_active)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedProjectionLaneBlocked counter: %w", err)
	}

	inst.SharedProjectionLaneBlockerCount, err = meter.Int64Gauge(
		"eshu_dp_shared_projection_lane_blocking_scopes",
		metric.WithDescription("Scopes last seen holding a shared-projection lane-wide gate, by domain and reason; sampled per blocked episode at a bounded interval and zeroed on release"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedProjectionLaneBlockerCount gauge: %w", err)
	}

	laneGateBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}
	inst.SharedProjectionLaneGateDuration, err = meter.Float64Histogram(
		"eshu_dp_shared_projection_lane_gate_seconds",
		metric.WithDescription("One lane-wide gate probe's latency per successful gate consultation, by domain and bounded reason; recorded on every consultation that produced an answer so the gate's own cost is visible even when the lane runs free (#7166)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(laneGateBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedProjectionLaneGateDuration histogram: %w", err)
	}

	inst.GenerationRetentionPruned, err = meter.Int64Counter(
		"eshu_dp_generation_retention_generations_pruned_total",
		metric.WithDescription("Total superseded scope generations pruned by retention policy"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GenerationRetentionPruned counter: %w", err)
	}

	inst.GenerationRetentionRowsPruned, err = meter.Int64Counter(
		"eshu_dp_generation_retention_rows_pruned_total",
		metric.WithDescription("Total rows pruned by generation retention policy, labeled by bounded table name"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GenerationRetentionRowsPruned counter: %w", err)
	}

	inst.GenerationRetentionFailures, err = meter.Int64Counter(
		"eshu_dp_generation_retention_failures_total",
		metric.WithDescription("Total generation retention pruning failures by bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GenerationRetentionFailures counter: %w", err)
	}

	inst.GenerationRetentionSkipped, err = meter.Int64Counter(
		"eshu_dp_generation_retention_skipped_total",
		metric.WithDescription("Total generation retention candidates skipped by bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GenerationRetentionSkipped counter: %w", err)
	}

	inst.GenerationLivenessRecovered, err = meter.Int64Counter(
		"eshu_dp_generation_liveness_recovered_total",
		metric.WithDescription("Total wedged active generations re-driven through projector re-enqueue by the liveness sweep"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GenerationLivenessRecovered counter: %w", err)
	}

	inst.GenerationLivenessSuperseded, err = meter.Int64Counter(
		"eshu_dp_generation_liveness_superseded_total",
		metric.WithDescription("Total orphaned older active generations superseded by the liveness sweep"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GenerationLivenessSuperseded counter: %w", err)
	}

	inst.GenerationLivenessFailures, err = meter.Int64Counter(
		"eshu_dp_generation_liveness_failures_total",
		metric.WithDescription("Total generation liveness recovery sweep failures by bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GenerationLivenessFailures counter: %w", err)
	}

	inst.PoisonLivenessRecovered, err = meter.Int64Counter(
		"eshu_dp_poison_liveness_recovered_total",
		metric.WithDescription("Total dead-letter/poison-class fact_work_items rows re-enqueued to pending by the bounded poison-recovery sweep"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PoisonLivenessRecovered counter: %w", err)
	}

	inst.PoisonLivenessFailures, err = meter.Int64Counter(
		"eshu_dp_poison_liveness_failures_total",
		metric.WithDescription("Total poison dead-letter recovery sweep failures by bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PoisonLivenessFailures counter: %w", err)
	}

	inst.GitRepoSyncFailures, err = meter.Int64Counter(
		"eshu_dp_git_repo_sync_failures_total",
		metric.WithDescription("Total per-repository git sync operations (clone, fetch, list_refs) that failed and were isolated to that repository for the cycle, by bounded operation"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GitRepoSyncFailures counter: %w", err)
	}

	inst.GitCommandDeadlineExceeded, err = meter.Int64Counter(
		"eshu_dp_git_command_deadline_exceeded_total",
		metric.WithDescription("Total git commands the sync loop killed at their per-command deadline, by bounded operation (clone, fetch, ls_remote, resolve)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GitCommandDeadlineExceeded counter: %w", err)
	}

	inst.GitCommandAttempts, err = meter.Int64Counter(
		"eshu_dp_git_command_attempts_total",
		metric.WithDescription("Total attempts of network git commands the sync loop ran, by bounded operation, host, failure_class and outcome (success, retried, failed)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GitCommandAttempts counter: %w", err)
	}

	inst.GitCommandRetries, err = meter.Int64Counter(
		"eshu_dp_git_command_retries_total",
		metric.WithDescription("Total retries of network git commands after a retryable connectivity failure, by bounded operation, host and failure_class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GitCommandRetries counter: %w", err)
	}

	inst.GitHubAPIAttempts, err = meter.Int64Counter(
		"eshu_dp_github_api_attempts_total",
		metric.WithDescription("Total attempts of GitHub REST calls made by repository discovery (org listing page, App token mint), by bounded operation (list, mint), failure_class and outcome (success, retried, failed)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GitHubAPIAttempts counter: %w", err)
	}

	inst.CollectorDiscoverySkippedCycles, err = meter.Int64Counter(
		"eshu_dp_collector_discovery_skipped_cycles_total",
		metric.WithDescription("Total collector discovery cycles skipped after a retryable source failure instead of exiting the process, by collector_kind, operation and bounded failure_class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CollectorDiscoverySkippedCycles counter: %w", err)
	}

	inst.CollectorDiscoveryConsecutiveFailures, err = meter.Int64Gauge(
		"eshu_dp_collector_discovery_consecutive_failures",
		metric.WithDescription("Consecutive collector discovery cycles that ended in a retryable failure, by collector_kind and operation; 0 after a successful selection"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CollectorDiscoveryConsecutiveFailures gauge: %w", err)
	}

	inst.GitHubAPIRetries, err = meter.Int64Counter(
		"eshu_dp_github_api_retries_total",
		metric.WithDescription("Total retries of GitHub REST calls made by repository discovery after a retryable failure, by bounded operation (list, mint) and failure_class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GitHubAPIRetries counter: %w", err)
	}

	inst.GitCommandRetryBudgetExhausted, err = meter.Int64Counter(
		"eshu_dp_git_command_retry_budget_exhausted_total",
		metric.WithDescription("Total retryable git command failures not retried because the per-sweep retry budget was spent, by bounded scope"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GitCommandRetryBudgetExhausted counter: %w", err)
	}

	// Same boundaries as the documented scanner-worker-scan-seconds set: it
	// spans sub-second successes up to the 600 s clone deadline.
	gitAttemptBuckets := []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 600, 1200}
	inst.GitCommandAttemptDuration, err = meter.Float64Histogram(
		"eshu_dp_git_command_attempt_duration_seconds",
		metric.WithDescription("Wall time of each network git command attempt in seconds, by bounded operation and outcome (success, retried, failed)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(gitAttemptBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register GitCommandAttemptDuration histogram: %w", err)
	}

	inst.GitResolveCacheLookups, err = meter.Int64Counter(
		"eshu_dp_git_resolve_cache_lookups_total",
		metric.WithDescription("Total Go-resolver lookups of a git provider host for the curloptResolve address cache, by bounded host and result (success, error, empty)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GitResolveCacheLookups counter: %w", err)
	}

	inst.GitResolveCacheRefreshRequests, err = meter.Int64Counter(
		"eshu_dp_git_resolve_cache_refresh_requests_total",
		metric.WithDescription("Total address-refresh requests to the git resolve cache, by bounded host and reason (initial, failure, periodic, suppressed)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GitResolveCacheRefreshRequests counter: %w", err)
	}

	inst.GitResolveCacheFallback, err = meter.Int64Counter(
		"eshu_dp_git_resolve_cache_fallback_total",
		metric.WithDescription("Total network git commands that ran without a curloptResolve pin, by bounded host and reason (cache_empty, proxy_set)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GitResolveCacheFallback counter: %w", err)
	}

	// Same boundaries as the documented fetch-duration-seconds set: the 5 s
	// default lookup deadline and the 60 s maximum are both boundaries, so a
	// fast cached answer and a lookup that ran out its whole budget split.
	gitResolveBuckets := []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.GitResolveCacheLookupDuration, err = meter.Float64Histogram(
		"eshu_dp_git_resolve_cache_lookup_duration_seconds",
		metric.WithDescription("Wall time of each git resolve cache lookup in seconds, by bounded host and result (success, error, empty)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(gitResolveBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register GitResolveCacheLookupDuration histogram: %w", err)
	}

	inst.DeltaBaselineFallbacks, err = meter.Int64Counter(
		"eshu_dp_collector_delta_baseline_fallback_total",
		metric.WithDescription("Total git delta syncs that fell back to a full snapshot, by bounded skip_reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeltaBaselineFallbacks counter: %w", err)
	}

	inst.ReconciliationFullSnapshots, err = meter.Int64Counter(
		"eshu_dp_collector_reconciliation_full_snapshots_total",
		metric.WithDescription("Total git scopes forced to a full reconciliation snapshot to retract delta-path drift, by bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReconciliationFullSnapshots counter: %w", err)
	}

	inst.ReconciliationSuppressed, err = meter.Int64Counter(
		"eshu_dp_collector_reconciliation_suppressed_total",
		metric.WithDescription("Total git reconciliation sweep evaluations held off because a full generation is in flight or in retry backoff, by bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReconciliationSuppressed counter: %w", err)
	}

	inst.ReconciliationDueUnvisited, err = meter.Int64Gauge(
		"eshu_dp_collector_reconciliation_due_unvisited",
		metric.WithDescription("Repositories due for a forced reconciliation snapshot that took no per-cycle slot in the last git selection cycle, by bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReconciliationDueUnvisited gauge: %w", err)
	}

	inst.ReconciliationDriftRetractions, err = meter.Int64Counter(
		"eshu_dp_reconciliation_drift_retractions_total",
		metric.WithDescription("Total graph nodes and edges retracted by forced reconciliation snapshots, by bounded domain, write phase, and kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReconciliationDriftRetractions counter: %w", err)
	}

	inst.WorkloadRepoEdgeRetractions, err = meter.Int64Counter(
		"eshu_dp_workload_repository_edge_retractions_total",
		metric.WithDescription("Total stale DEFINES and repository-side EXPOSES_ENDPOINT edges workload materialization retracted on full generations, by bounded write_phase"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkloadRepoEdgeRetractions counter: %w", err)
	}

	inst.WorkloadIdentityCollisions, err = meter.Int64Counter(
		"eshu_dp_workload_identity_collision_total",
		metric.WithDescription("Total workload identity collisions detected at materialization dedupe, by bounded mode (same_scope_drop, cross_scope_merge); any cross_scope_merge after the repository-scoped re-key is a leaked name-only key"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkloadIdentityCollisions counter: %w", err)
	}

	inst.WorkloadIdentityRejected, err = meter.Int64Counter(
		"eshu_dp_workload_identity_rejected_total",
		metric.WithDescription("Total workload and workload-instance candidates dropped at materialization for an unusable repository-scoped identity, by bounded reason (blank_segment, colon_in_name, colon_in_environment); a drop is counted, never silent (#5385)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkloadIdentityRejected counter: %w", err)
	}

	inst.WorkloadHandleResolutions, err = meter.Int64Counter(
		"eshu_dp_workload_handle_resolution_total",
		metric.WithDescription("Total provider-asserted workload handle resolutions through the #5385 ladder, by bounded surface (reducer) and outcome (exact, unique_by_name, ambiguous, miss); rising ambiguous on reducer means a collector needs workload_repository_id"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkloadHandleResolutions counter: %w", err)
	}

	inst.WorkloadLegacyRetirements, err = meter.Int64Counter(
		"eshu_dp_workload_legacy_retirements_total",
		metric.WithDescription("Total name-only Workload nodes (pre-#5385 leftovers) judged by an executed legacy-workload retirement request, by bounded outcome (deleted, blocked_has_instances, blocked_no_twin, blocked_relationships); dry runs record nothing, and a blocked outcome means the node was kept (#8795)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkloadLegacyRetirements counter: %w", err)
	}

	inst.ReconciliationConvergence, err = meter.Int64Counter(
		"eshu_dp_reconciliation_convergence_total",
		metric.WithDescription("Total denormalized graph edges classified by a dual-write reconciliation pass, by domain and drift_kind (in_sync / stale_generation / orphan_resolved_id); non-in_sync values are stranded edges being converged back to Postgres truth"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReconciliationConvergence counter: %w", err)
	}

	inst.DocumentationEntityMentions, err = meter.Int64Counter(
		"eshu_dp_documentation_entity_mentions_extracted_total",
		metric.WithDescription("Total documentation entity mentions extracted by resolution outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DocumentationEntityMentions counter: %w", err)
	}

	inst.DocumentationClaimCandidates, err = meter.Int64Counter(
		"eshu_dp_documentation_claim_candidates_extracted_total",
		metric.WithDescription("Total documentation claim candidates extracted by outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DocumentationClaimCandidates counter: %w", err)
	}

	inst.DocumentationClaimsSuppressed, err = meter.Int64Counter(
		"eshu_dp_documentation_claim_candidates_suppressed_total",
		metric.WithDescription("Total documentation claim candidates suppressed before exact finding emission"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DocumentationClaimsSuppressed counter: %w", err)
	}

	inst.DocumentationDriftFindings, err = meter.Int64Counter(
		"eshu_dp_documentation_drift_findings_total",
		metric.WithDescription("Total documentation drift findings generated by outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DocumentationDriftFindings counter: %w", err)
	}

	inst.CodeFingerprintEntities, err = meter.Int64Counter(
		"eshu_dp_code_fingerprint_entities_total",
		metric.WithDescription("Total function entities fingerprinted or skipped by outcome, reason, and language"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CodeFingerprintEntities counter: %w", err)
	}

	codeFingerprintBuckets := []float64{0, 0.0001, 0.0005, 0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1, 5}
	inst.CodeFingerprintDuration, err = meter.Float64Histogram(
		"eshu_dp_code_fingerprint_duration_seconds",
		metric.WithDescription("Per-file function fingerprinting time"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(codeFingerprintBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register CodeFingerprintDuration histogram: %w", err)
	}

	inst.TerraformStateSnapshotsObserved, err = meter.Int64Counter(
		"eshu_dp_tfstate_snapshots_observed_total",
		metric.WithDescription("Total Terraform state snapshot observations by backend kind and result"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformStateSnapshotsObserved counter: %w", err)
	}

	inst.TerraformStateResourcesEmitted, err = meter.Int64Counter(
		"eshu_dp_tfstate_resources_emitted_total",
		metric.WithDescription("Total Terraform state resource facts emitted"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformStateResourcesEmitted counter: %w", err)
	}

	inst.TerraformStateOutputsEmitted, err = meter.Int64Counter(
		"eshu_dp_tfstate_outputs_emitted_total",
		metric.WithDescription("Total Terraform state output facts emitted, labeled by safe locator hash"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformStateOutputsEmitted counter: %w", err)
	}

	inst.TerraformStateModulesEmitted, err = meter.Int64Counter(
		"eshu_dp_tfstate_modules_emitted_total",
		metric.WithDescription("Total Terraform state module observation facts emitted, labeled by safe locator hash"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformStateModulesEmitted counter: %w", err)
	}

	inst.TerraformStateWarningsEmitted, err = meter.Int64Counter(
		"eshu_dp_tfstate_warnings_emitted_total",
		metric.WithDescription("Total Terraform state warning facts emitted, labeled by warning kind and safe locator hash"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformStateWarningsEmitted counter: %w", err)
	}

	inst.TerraformStateRedactionsApplied, err = meter.Int64Counter(
		"eshu_dp_tfstate_redactions_applied_total",
		metric.WithDescription("Total Terraform state value redactions by reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformStateRedactionsApplied counter: %w", err)
	}

	inst.TerraformStateS3ConditionalGetNotModified, err = meter.Int64Counter(
		"eshu_dp_tfstate_s3_conditional_get_not_modified_total",
		metric.WithDescription("Total Terraform state S3 conditional reads that returned not modified"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformStateS3ConditionalGetNotModified counter: %w", err)
	}

	inst.OCIRegistryAPICalls, err = meter.Int64Counter(
		"eshu_dp_oci_registry_api_calls_total",
		metric.WithDescription("Total OCI registry API calls by provider, operation, and result"),
	)
	if err != nil {
		return nil, fmt.Errorf("register OCIRegistryAPICalls counter: %w", err)
	}

	inst.OCIRegistryTagsObserved, err = meter.Int64Counter(
		"eshu_dp_oci_registry_tags_observed_total",
		metric.WithDescription("Total OCI registry tags observed by provider and result"),
	)
	if err != nil {
		return nil, fmt.Errorf("register OCIRegistryTagsObserved counter: %w", err)
	}

	inst.OCIRegistryManifestsObserved, err = meter.Int64Counter(
		"eshu_dp_oci_registry_manifests_observed_total",
		metric.WithDescription("Total OCI registry manifests observed by provider and media family"),
	)
	if err != nil {
		return nil, fmt.Errorf("register OCIRegistryManifestsObserved counter: %w", err)
	}

	inst.OCIRegistryReferrersObserved, err = meter.Int64Counter(
		"eshu_dp_oci_registry_referrers_observed_total",
		metric.WithDescription("Total OCI registry referrers observed by provider and artifact family"),
	)
	if err != nil {
		return nil, fmt.Errorf("register OCIRegistryReferrersObserved counter: %w", err)
	}

	inst.KubernetesLiveAPICalls, err = meter.Int64Counter(
		"eshu_dp_kubernetes_api_calls_total",
		metric.WithDescription("Total Kubernetes live API calls by operation and result"),
	)
	if err != nil {
		return nil, fmt.Errorf("register KubernetesLiveAPICalls counter: %w", err)
	}

	inst.KubernetesLiveResourcesListed, err = meter.Int64Counter(
		"eshu_dp_kubernetes_resources_listed_total",
		metric.WithDescription("Total Kubernetes live resources listed by resource scope and result"),
	)
	if err != nil {
		return nil, fmt.Errorf("register KubernetesLiveResourcesListed counter: %w", err)
	}

	inst.KubernetesLiveFactsEmitted, err = meter.Int64Counter(
		"eshu_dp_kubernetes_facts_emitted_total",
		metric.WithDescription("Total Kubernetes live facts emitted by fact kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register KubernetesLiveFactsEmitted counter: %w", err)
	}

	inst.KubernetesLiveWarnings, err = meter.Int64Counter(
		"eshu_dp_kubernetes_warnings_total",
		metric.WithDescription("Total Kubernetes live warnings emitted by reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register KubernetesLiveWarnings counter: %w", err)
	}

	inst.SecretsIAMGraphNodesWritten, err = meter.Int64Counter(
		"eshu_dp_secrets_iam_graph_nodes_written_total",
		metric.WithDescription("Total secrets/IAM graph projection nodes written by node type"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecretsIAMGraphNodesWritten counter: %w", err)
	}

	inst.SecretsIAMGraphEdgesWritten, err = meter.Int64Counter(
		"eshu_dp_secrets_iam_graph_edges_written_total",
		metric.WithDescription("Total secrets/IAM graph projection edges written by edge type"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecretsIAMGraphEdgesWritten counter: %w", err)
	}

	inst.SecretsIAMGraphSkipped, err = meter.Int64Counter(
		"eshu_dp_secrets_iam_graph_skipped_total",
		metric.WithDescription("Total secrets/IAM graph projection rows skipped by skip reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecretsIAMGraphSkipped counter: %w", err)
	}

	inst.CloudSecurityFindingSliceSkippedWarnings, err = meter.Int64Counter(
		"eshu_dp_cloud_security_finding_slice_skipped_warnings_total",
		metric.WithDescription("Covered-service aws_warning facts a cloud security finding pass left out because the scope's slice is dedicated to another service, by service (#12538)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CloudSecurityFindingSliceSkippedWarnings counter: %w", err)
	}

	inst.CloudSecurityFindingTransientTAWarningsExcluded, err = meter.Int64Counter(
		"eshu_dp_cloud_security_finding_transient_ta_warnings_excluded_total",
		metric.WithDescription("Transient Trusted Advisor aws_warning facts a cloud security finding pass excluded from TA coverage, so prior TA rows stay unless TA facts, a control-plane fact, or a covering non-transient TA warning in the same generation covers TA, by service and error_class (#12523)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CloudSecurityFindingTransientTAWarningsExcluded counter: %w", err)
	}

	inst.PackageRegistryRequests, err = meter.Int64Counter(
		"eshu_dp_package_registry_requests_total",
		metric.WithDescription("Total package registry metadata requests by ecosystem and status class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageRegistryRequests counter: %w", err)
	}

	inst.PackageRegistryFactsEmitted, err = meter.Int64Counter(
		"eshu_dp_package_registry_facts_emitted_total",
		metric.WithDescription("Total package registry facts emitted by ecosystem and fact kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageRegistryFactsEmitted counter: %w", err)
	}

	inst.PackageRegistryRateLimited, err = meter.Int64Counter(
		"eshu_dp_package_registry_rate_limited_total",
		metric.WithDescription("Total package registry metadata requests that were rate limited by ecosystem"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageRegistryRateLimited counter: %w", err)
	}

	inst.PackageRegistryParseFailures, err = meter.Int64Counter(
		"eshu_dp_package_registry_parse_failures_total",
		metric.WithDescription("Total package registry metadata parse failures by ecosystem and document type"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageRegistryParseFailures counter: %w", err)
	}

	inst.VulnerabilityIntelligenceObservations, err = meter.Int64Counter(
		"eshu_dp_vulnerability_intelligence_observations_total",
		metric.WithDescription("Total vulnerability source target observations by source and status class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register VulnerabilityIntelligenceObservations counter: %w", err)
	}

	inst.VulnerabilityIntelligenceFactsEmitted, err = meter.Int64Counter(
		"eshu_dp_vulnerability_intelligence_facts_emitted_total",
		metric.WithDescription("Total vulnerability intelligence facts emitted by source and fact kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register VulnerabilityIntelligenceFactsEmitted counter: %w", err)
	}

	inst.VulnerabilityIntelligenceRateLimited, err = meter.Int64Counter(
		"eshu_dp_vulnerability_intelligence_rate_limited_total",
		metric.WithDescription("Total vulnerability source observations that ended rate limited by source"),
	)
	if err != nil {
		return nil, fmt.Errorf("register VulnerabilityIntelligenceRateLimited counter: %w", err)
	}

	inst.VulnerabilityIntelligenceAffectedEntriesSkipped, err = meter.Int64Counter(
		"eshu_dp_vulnerability_intelligence_affected_entries_skipped_total",
		metric.WithDescription("Total OSV affected entries skipped by source, target ecosystem, and reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register VulnerabilityIntelligenceAffectedEntriesSkipped counter: %w", err)
	}

	inst.VulnerabilityIntelligenceRecordsSkipped, err = meter.Int64Counter(
		"eshu_dp_vulnerability_intelligence_records_skipped_total",
		metric.WithDescription("Total OSV records skipped whole because no affected entry was usable, by source, target ecosystem, and reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register VulnerabilityIntelligenceRecordsSkipped counter: %w", err)
	}
	inst.VulnerabilityIntelligenceIdentityEdgesEmitted, err = meter.Int64Counter(
		"eshu_dp_vulnerability_intelligence_identity_edges_emitted_total",
		metric.WithDescription("Total vulnerability identity-edge elements (aliases, related, upstream) written on CVE facts by source, edge kind, and status (active or withdrawn)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register VulnerabilityIntelligenceIdentityEdgesEmitted counter: %w", err)
	}

	inst.SecurityAlertProviderRequests, err = meter.Int64Counter(
		"eshu_dp_security_alert_provider_requests_total",
		metric.WithDescription("Total provider security-alert requests by provider and status class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecurityAlertProviderRequests counter: %w", err)
	}

	inst.SecurityAlertFactsEmitted, err = meter.Int64Counter(
		"eshu_dp_security_alert_facts_emitted_total",
		metric.WithDescription("Total provider security-alert source facts emitted by provider and fact kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecurityAlertFactsEmitted counter: %w", err)
	}

	inst.SecurityAlertRateLimited, err = meter.Int64Counter(
		"eshu_dp_security_alert_rate_limited_total",
		metric.WithDescription("Total provider security-alert requests that ended rate limited by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecurityAlertRateLimited counter: %w", err)
	}

	inst.SecurityAlertTruncatedReads, err = meter.Int64Counter(
		"eshu_dp_security_alert_truncated_reads_total",
		metric.WithDescription("Provider security-alert reads that hit max_pages before the provider stream ended, by provider and endpoint operation (list_repo_alerts, list_org_alerts) (#8805)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecurityAlertTruncatedReads counter: %w", err)
	}

	inst.SecurityAlertOrgFanoutRepositories, err = meter.Int64Counter(
		"eshu_dp_security_alert_org_fanout_repositories_total",
		metric.WithDescription("Allowlisted repositories handled by the per-repository fan-out after a truncated org-scope security-alert read, by provider and outcome (complete, truncated, failed, alerts_disabled, rate_limited, skipped_cap, stopped) (#8805)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecurityAlertOrgFanoutRepositories counter: %w", err)
	}

	inst.CICDRunProviderRequests, err = meter.Int64Counter(
		"eshu_dp_ci_cd_run_provider_requests_total",
		metric.WithDescription("Total CI/CD run provider requests by provider and status class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CICDRunProviderRequests counter: %w", err)
	}

	inst.CICDRunFactsEmitted, err = meter.Int64Counter(
		"eshu_dp_ci_cd_run_facts_emitted_total",
		metric.WithDescription("Total CI/CD run source facts emitted by provider and fact kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CICDRunFactsEmitted counter: %w", err)
	}

	inst.CICDRunRateLimited, err = meter.Int64Counter(
		"eshu_dp_ci_cd_run_rate_limited_total",
		metric.WithDescription("Total CI/CD run provider requests that ended rate limited by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CICDRunRateLimited counter: %w", err)
	}

	inst.CICDRunPartialGenerations, err = meter.Int64Counter(
		"eshu_dp_ci_cd_run_partial_generations_total",
		metric.WithDescription("Total CI/CD run generations with bounded partial provider evidence by provider and reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CICDRunPartialGenerations counter: %w", err)
	}

	inst.PagerDutyProviderRequests, err = meter.Int64Counter(
		"eshu_dp_pagerduty_provider_requests_total",
		metric.WithDescription("Total PagerDuty provider requests by provider and status class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PagerDutyProviderRequests counter: %w", err)
	}

	inst.PagerDutyFactsEmitted, err = meter.Int64Counter(
		"eshu_dp_pagerduty_facts_emitted_total",
		metric.WithDescription("Total PagerDuty incident and routing source facts emitted by provider and fact kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PagerDutyFactsEmitted counter: %w", err)
	}

	inst.PagerDutyRateLimited, err = meter.Int64Counter(
		"eshu_dp_pagerduty_rate_limited_total",
		metric.WithDescription("Total PagerDuty provider requests that ended rate limited by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PagerDutyRateLimited counter: %w", err)
	}

	inst.PagerDutyConfigResourcesObserved, err = meter.Int64Counter(
		"eshu_dp_pagerduty_config_resources_observed_total",
		metric.WithDescription("Total live PagerDuty configuration resources observed by provider and resource type"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PagerDutyConfigResourcesObserved counter: %w", err)
	}

	inst.PagerDutyConfigDriftCandidates, err = meter.Int64Counter(
		"eshu_dp_pagerduty_config_drift_candidates_total",
		metric.WithDescription("Total live PagerDuty configuration drift candidates by provider and bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PagerDutyConfigDriftCandidates counter: %w", err)
	}

	inst.PagerDutyConfigPartialFailures, err = meter.Int64Counter(
		"eshu_dp_pagerduty_config_partial_failures_total",
		metric.WithDescription("Total partial live PagerDuty configuration failures by provider and bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PagerDutyConfigPartialFailures counter: %w", err)
	}

	inst.PagerDutyConfigRedactions, err = meter.Int64Counter(
		"eshu_dp_pagerduty_config_redactions_total",
		metric.WithDescription("Total live PagerDuty configuration redactions by provider and bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PagerDutyConfigRedactions counter: %w", err)
	}

	inst.JiraProviderRequests, err = meter.Int64Counter(
		"eshu_dp_jira_provider_requests_total",
		metric.WithDescription("Total Jira provider requests by provider and status class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register JiraProviderRequests counter: %w", err)
	}

	inst.JiraFactsEmitted, err = meter.Int64Counter(
		"eshu_dp_jira_facts_emitted_total",
		metric.WithDescription("Total Jira work-item source facts emitted by provider and fact kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register JiraFactsEmitted counter: %w", err)
	}

	inst.JiraRateLimited, err = meter.Int64Counter(
		"eshu_dp_jira_rate_limited_total",
		metric.WithDescription("Total Jira provider requests that ended rate limited by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register JiraRateLimited counter: %w", err)
	}

	inst.GrafanaProviderRequests, err = meter.Int64Counter(
		"eshu_dp_grafana_provider_requests_total",
		metric.WithDescription("Total Grafana provider requests by provider and status class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GrafanaProviderRequests counter: %w", err)
	}

	inst.GrafanaFactsEmitted, err = meter.Int64Counter(
		"eshu_dp_grafana_facts_emitted_total",
		metric.WithDescription("Total live Grafana observability source facts emitted by provider and fact kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GrafanaFactsEmitted counter: %w", err)
	}

	inst.GrafanaRateLimited, err = meter.Int64Counter(
		"eshu_dp_grafana_rate_limited_total",
		metric.WithDescription("Total Grafana provider requests that ended rate limited by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GrafanaRateLimited counter: %w", err)
	}

	inst.GrafanaRetries, err = meter.Int64Counter(
		"eshu_dp_grafana_retries_total",
		metric.WithDescription("Total Grafana provider retry attempts by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GrafanaRetries counter: %w", err)
	}

	inst.GrafanaRedactions, err = meter.Int64Counter(
		"eshu_dp_grafana_redactions_total",
		metric.WithDescription("Total live Grafana metadata redactions by provider and bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GrafanaRedactions counter: %w", err)
	}

	inst.PrometheusMimirProviderRequests, err = meter.Int64Counter(
		"eshu_dp_prometheus_mimir_provider_requests_total",
		metric.WithDescription("Total Prometheus/Mimir provider requests by provider and status class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PrometheusMimirProviderRequests counter: %w", err)
	}

	inst.PrometheusMimirFactsEmitted, err = meter.Int64Counter(
		"eshu_dp_prometheus_mimir_facts_emitted_total",
		metric.WithDescription("Total live Prometheus/Mimir observability source facts emitted by provider and fact kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PrometheusMimirFactsEmitted counter: %w", err)
	}

	inst.PrometheusMimirRateLimited, err = meter.Int64Counter(
		"eshu_dp_prometheus_mimir_rate_limited_total",
		metric.WithDescription("Total Prometheus/Mimir provider requests that ended rate limited by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PrometheusMimirRateLimited counter: %w", err)
	}

	inst.PrometheusMimirRetries, err = meter.Int64Counter(
		"eshu_dp_prometheus_mimir_retries_total",
		metric.WithDescription("Total Prometheus/Mimir provider retry attempts by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PrometheusMimirRetries counter: %w", err)
	}

	inst.PrometheusMimirRedactions, err = meter.Int64Counter(
		"eshu_dp_prometheus_mimir_redactions_total",
		metric.WithDescription("Total live Prometheus/Mimir metadata redactions by provider and bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PrometheusMimirRedactions counter: %w", err)
	}

	inst.PrometheusMimirStale, err = meter.Int64Counter(
		"eshu_dp_prometheus_mimir_stale_total",
		metric.WithDescription("Total live Prometheus/Mimir stale observations by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PrometheusMimirStale counter: %w", err)
	}

	inst.LokiProviderRequests, err = meter.Int64Counter(
		"eshu_dp_loki_provider_requests_total",
		metric.WithDescription("Total Loki provider requests by provider and status class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register LokiProviderRequests counter: %w", err)
	}

	inst.LokiFactsEmitted, err = meter.Int64Counter(
		"eshu_dp_loki_facts_emitted_total",
		metric.WithDescription("Total live Loki observability source facts emitted by provider and fact kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register LokiFactsEmitted counter: %w", err)
	}

	inst.LokiRateLimited, err = meter.Int64Counter(
		"eshu_dp_loki_rate_limited_total",
		metric.WithDescription("Total Loki provider requests that ended rate limited by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register LokiRateLimited counter: %w", err)
	}

	inst.LokiRetries, err = meter.Int64Counter(
		"eshu_dp_loki_retries_total",
		metric.WithDescription("Total Loki provider retry attempts by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register LokiRetries counter: %w", err)
	}

	inst.LokiRedactions, err = meter.Int64Counter(
		"eshu_dp_loki_redactions_total",
		metric.WithDescription("Total live Loki metadata redactions by provider and bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register LokiRedactions counter: %w", err)
	}

	inst.LokiHighCardinalityRejected, err = meter.Int64Counter(
		"eshu_dp_loki_high_cardinality_rejected_total",
		metric.WithDescription("Total live Loki label values rejected as high cardinality by provider and bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register LokiHighCardinalityRejected counter: %w", err)
	}

	inst.LokiStale, err = meter.Int64Counter(
		"eshu_dp_loki_stale_total",
		metric.WithDescription("Total live Loki stale observations by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register LokiStale counter: %w", err)
	}

	inst.TempoProviderRequests, err = meter.Int64Counter(
		"eshu_dp_tempo_provider_requests_total",
		metric.WithDescription("Total Tempo provider metadata requests by provider and status class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TempoProviderRequests counter: %w", err)
	}

	inst.TempoFactsEmitted, err = meter.Int64Counter(
		"eshu_dp_tempo_facts_emitted_total",
		metric.WithDescription("Total Tempo observability source facts emitted by provider and fact kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TempoFactsEmitted counter: %w", err)
	}

	inst.TempoRateLimited, err = meter.Int64Counter(
		"eshu_dp_tempo_rate_limited_total",
		metric.WithDescription("Total Tempo provider metadata requests that ended rate limited by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TempoRateLimited counter: %w", err)
	}

	inst.TempoRetries, err = meter.Int64Counter(
		"eshu_dp_tempo_retries_total",
		metric.WithDescription("Total Tempo provider metadata request retries by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TempoRetries counter: %w", err)
	}

	inst.TempoRedactions, err = meter.Int64Counter(
		"eshu_dp_tempo_redactions_total",
		metric.WithDescription("Total Tempo metadata redactions by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TempoRedactions counter: %w", err)
	}

	inst.TempoHighCardinalityRejected, err = meter.Int64Counter(
		"eshu_dp_tempo_high_cardinality_rejected_total",
		metric.WithDescription("Total Tempo high-cardinality tag-value reads rejected by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TempoHighCardinalityRejected counter: %w", err)
	}

	inst.TempoStale, err = meter.Int64Counter(
		"eshu_dp_tempo_stale_total",
		metric.WithDescription("Total Tempo metadata observations classified stale by provider"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TempoStale counter: %w", err)
	}

	inst.ScannerWorkerClaims, err = meter.Int64Counter(
		"eshu_dp_scanner_worker_claims_total",
		metric.WithDescription("Total scanner-worker workflow claims by analyzer, target kind, and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ScannerWorkerClaims counter: %w", err)
	}

	inst.ScannerWorkerRetries, err = meter.Int64Counter(
		"eshu_dp_scanner_worker_retries_total",
		metric.WithDescription("Total scanner-worker retryable failures by analyzer, target kind, and failure class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ScannerWorkerRetries counter: %w", err)
	}

	inst.ScannerWorkerDeadLetters, err = meter.Int64Counter(
		"eshu_dp_scanner_worker_dead_letters_total",
		metric.WithDescription("Total scanner-worker terminal failures by analyzer, target kind, and failure class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ScannerWorkerDeadLetters counter: %w", err)
	}

	inst.ScannerWorkerFactsEmitted, err = meter.Int64Counter(
		"eshu_dp_scanner_worker_facts_emitted_total",
		metric.WithDescription("Total scanner-worker source facts emitted by analyzer, target kind, and fact kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ScannerWorkerFactsEmitted counter: %w", err)
	}

	inst.PackageSourceCorrelations, err = meter.Int64Counter(
		"eshu_dp_package_source_correlations_total",
		metric.WithDescription("Total package source-correlation decisions by reducer domain and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageSourceCorrelations counter: %w", err)
	}

	inst.PackageConsumptionRepoEdges, err = meter.Int64Counter(
		"eshu_dp_package_consumption_repo_edges_total",
		metric.WithDescription("Total repo-to-repo DEPENDS_ON edge intents derived from package consumption-to-owner correlations by reducer domain and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageConsumptionRepoEdges counter: %w", err)
	}

	inst.CodeImportRepoEdges, err = meter.Int64Counter(
		"eshu_dp_code_import_repo_edges_total",
		metric.WithDescription("Total repo-to-repo DEPENDS_ON edge outcomes derived from per-file external import sources correlated to package-registry ownership by reducer domain and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CodeImportRepoEdges counter: %w", err)
	}

	inst.ContainerImageIdentityDecisions, err = meter.Int64Counter(
		"eshu_dp_container_image_identity_decisions_total",
		metric.WithDescription("Total container image identity decisions by reducer domain and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ContainerImageIdentityDecisions counter: %w", err)
	}

	inst.ContainerImageIdentityRetirements, err = meter.Int64Counter(
		"eshu_dp_container_image_identity_retirements_total",
		metric.WithDescription("Total container image identity retirement actions by reducer domain and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ContainerImageIdentityRetirements counter: %w", err)
	}

	inst.ProvenanceEdges, err = meter.Int64Counter(
		"eshu_dp_provenance_edges_total",
		metric.WithDescription("Total canonical PUBLISHES, BUILT_FROM, and DERIVED_FROM rows accepted by successful graph-writer calls, by evidence_source domain and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ProvenanceEdges counter: %w", err)
	}

	inst.CICDRunCorrelations, err = meter.Int64Counter(
		"eshu_dp_ci_cd_run_correlations_total",
		metric.WithDescription("Total CI/CD run correlation decisions by reducer domain and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CICDRunCorrelations counter: %w", err)
	}

	inst.ServiceCatalogCorrelations, err = meter.Int64Counter(
		"eshu_dp_service_catalog_correlations_total",
		metric.WithDescription("Total service catalog correlation decisions by reducer domain and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ServiceCatalogCorrelations counter: %w", err)
	}

	inst.ServiceCatalogCorrelationGuardrails, err = meter.Int64Counter(
		"eshu_dp_service_catalog_correlation_guardrails_total",
		metric.WithDescription("Total service catalog correlation guardrail events by reducer domain and guardrail"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ServiceCatalogCorrelationGuardrails counter: %w", err)
	}

	inst.IncidentRepositoryCorrelations, err = meter.Int64Counter(
		"eshu_dp_incident_repository_correlations_total",
		metric.WithDescription("Total durable incident-routing-to-repository correlation decisions by reducer domain and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IncidentRepositoryCorrelations counter: %w", err)
	}

	inst.CloudInventoryAdmissions, err = meter.Int64Counter(
		"eshu_dp_cloud_inventory_admissions_total",
		metric.WithDescription("Total reducer cloud-inventory identity admission records by provider and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CloudInventoryAdmissions counter: %w", err)
	}

	inst.SearchDecayPolicyApplications, err = meter.Int64Counter(
		"eshu_dp_search_decay_policy_applications_total",
		metric.WithDescription("Total search decay scoring decisions by policy, evidence class, and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SearchDecayPolicyApplications counter: %w", err)
	}

	inst.SecretsIAMReducerTrustChains, err = meter.Int64Counter(
		"eshu_dp_secrets_iam_reducer_trust_chains_total",
		metric.WithDescription("Total secrets/IAM trust-chain read-model decisions by result and confidence"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecretsIAMReducerTrustChains counter: %w", err)
	}

	inst.SecretsIAMPostureObservations, err = meter.Int64Counter(
		"eshu_dp_secrets_iam_posture_observations_total",
		metric.WithDescription("Total secrets/IAM privilege posture observations by risk type and severity"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecretsIAMPostureObservations counter: %w", err)
	}

	inst.ObservabilityCoverageCorrelations, err = meter.Int64Counter(
		"eshu_dp_observability_coverage_correlations_total",
		metric.WithDescription("Total observability coverage correlation decisions by reducer domain, outcome, and coverage signal"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ObservabilityCoverageCorrelations counter: %w", err)
	}

	inst.KubernetesCorrelations, err = meter.Int64Counter(
		"eshu_dp_kubernetes_correlations_total",
		metric.WithDescription("Total live Kubernetes correlation decisions by reducer domain, outcome, and drift kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register KubernetesCorrelations counter: %w", err)
	}

	inst.KubernetesWorkloadNodes, err = meter.Int64Counter(
		"eshu_dp_kubernetes_workload_nodes_total",
		metric.WithDescription("Total canonical KubernetesWorkload graph nodes committed by reducer domain"),
	)
	if err != nil {
		return nil, fmt.Errorf("register KubernetesWorkloadNodes counter: %w", err)
	}

	inst.EC2InstanceNodes, err = meter.Int64Counter(
		"eshu_dp_ec2_instance_nodes_total",
		metric.WithDescription("Total canonical EC2 instance CloudResource graph nodes committed by reducer domain"),
	)
	if err != nil {
		return nil, fmt.Errorf("register EC2InstanceNodes counter: %w", err)
	}

	inst.EC2InstanceNodesSkipped, err = meter.Int64Counter(
		"eshu_dp_ec2_instance_nodes_skipped_total",
		metric.WithDescription("Total ec2_instance_posture facts that produced no node, by skip_reason (missing_identity/tombstone)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register EC2InstanceNodesSkipped counter: %w", err)
	}

	inst.KubernetesCorrelationEdges, err = meter.Int64Counter(
		"eshu_dp_kubernetes_correlation_edges_total",
		metric.WithDescription("Total canonical RUNS_IMAGE live-workload edges committed by resolution_mode (digest)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register KubernetesCorrelationEdges counter: %w", err)
	}

	inst.KubernetesTopologyWrites, err = meter.Int64Counter(
		"eshu_dp_kubernetes_topology_writes_total",
		metric.WithDescription("Total live Kubernetes topology graph writes by write_kind (node, edge) and graph_label (#12231)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register KubernetesTopologyWrites counter: %w", err)
	}

	inst.KubernetesTopologyRefsSkipped, err = meter.Int64Counter(
		"eshu_dp_kubernetes_topology_refs_skipped_total",
		metric.WithDescription("Total live Kubernetes topology references that produced no edge, by skip_reason (unresolved, ambiguous, endpoint_missing) (#12231)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register KubernetesTopologyRefsSkipped counter: %w", err)
	}

	inst.CrossplaneSatisfiedByEdges, err = meter.Int64Counter(
		"eshu_dp_crossplane_satisfied_by_edges_total",
		metric.WithDescription("Total canonical SATISFIED_BY Crossplane Claim/XR -> XRD edges committed by resolution_mode"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CrossplaneSatisfiedByEdges counter: %w", err)
	}

	inst.CrossplaneSatisfiedByReadDeltaUnion, err = meter.Int64Counter(
		"eshu_dp_crossplane_satisfied_by_read_delta_union_total",
		metric.WithDescription("Delta-base union decisions of Crossplane SATISFIED_BY reads, one per delta-active scope a read reached (union_resolve_failed: once per failed read), by read (xrd or claim) and outcome (#10003, #10005)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CrossplaneSatisfiedByReadDeltaUnion counter: %w", err)
	}

	inst.CrossplaneRedriveSweeps, err = meter.Int64Counter(
		"eshu_dp_crossplane_redrive_sweeps_total",
		metric.WithDescription("Total cross-scope Crossplane SATISFIED_BY re-drive sweeps attempted by outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CrossplaneRedriveSweeps counter: %w", err)
	}

	inst.CrossplaneRedriveTargetsEnqueued, err = meter.Int64Counter(
		"eshu_dp_crossplane_redrive_targets_enqueued_total",
		metric.WithDescription("Total distinct target Claim scopes the cross-scope Crossplane re-drive sweep enqueued or reopened a SATISFIED_BY intent for, by read (active or delta_base discovery leg, #10094)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CrossplaneRedriveTargetsEnqueued counter: %w", err)
	}

	inst.CrossplaneRedrivePagesProcessed, err = meter.Int64Counter(
		"eshu_dp_crossplane_redrive_pages_processed_total",
		metric.WithDescription("Total keyset-paginated pages the cross-scope Crossplane re-drive sweep's target-discovery legs processed, by read (active or delta_base, #10094)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CrossplaneRedrivePagesProcessed counter: %w", err)
	}

	inst.SecurityGroupEndpointNodes, err = meter.Int64Counter(
		"eshu_dp_security_group_endpoint_nodes_total",
		metric.WithDescription("Total canonical CidrBlock and PrefixList graph nodes committed by endpoint kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecurityGroupEndpointNodes counter: %w", err)
	}

	inst.SecurityGroupReachabilityRuleNodes, err = meter.Int64Counter(
		"eshu_dp_security_group_reachability_rule_nodes_total",
		metric.WithDescription("Total canonical SecurityGroupRule graph nodes committed by the network-reachability edge projection"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecurityGroupReachabilityRuleNodes counter: %w", err)
	}

	inst.SecurityGroupReachabilityEdges, err = meter.Int64Counter(
		"eshu_dp_security_group_reachability_edges_total",
		metric.WithDescription("Total canonical security-group reachability edges committed by edge_type (sg_rule/rule_endpoint)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecurityGroupReachabilityEdges counter: %w", err)
	}

	inst.SecurityGroupReachabilitySkipped, err = meter.Int64Counter(
		"eshu_dp_security_group_reachability_skipped_total",
		metric.WithDescription("Total security_group_rule facts skipped by the reachability edge projection by skip_reason (unresolved_anchor/unresolved_endpoint/unknown_source)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecurityGroupReachabilitySkipped counter: %w", err)
	}

	inst.CICDDeploymentEventsSkipped, err = meter.Int64Counter(
		"eshu_dp_cicd_deployment_events_skipped_total",
		metric.WithDescription("Total ci.deployment_event facts lost by the ci_cd_run_correlation attach -- rejected by every candidate run and attached to none -- by skip_reason (repository_mismatch)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CICDDeploymentEventsSkipped counter: %w", err)
	}

	inst.IAMEscalationEdges, err = meter.Int64Counter(
		"eshu_dp_iam_escalation_edges_total",
		metric.WithDescription("Total canonical IAM CAN_ESCALATE_TO privilege-escalation edges committed by the escalation projection"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IAMEscalationEdges counter: %w", err)
	}

	inst.IAMEscalationSkipped, err = meter.Int64Counter(
		"eshu_dp_iam_escalation_skipped_total",
		metric.WithDescription("Total IAM escalation-primitive evaluations skipped by the escalation projection by skip_reason (skipped_ambiguous/skipped_unresolved/skipped_deny/skipped_conditioned/skipped_not_action_resource/skipped_incomplete/deferred_can_assume)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IAMEscalationSkipped counter: %w", err)
	}

	inst.IAMCanPerformEdges, err = meter.Int64Counter(
		"eshu_dp_iam_can_perform_edges_total",
		metric.WithDescription("Total canonical IAM CAN_PERFORM effective-permission edges committed by the CAN_PERFORM projection by resolution_mode (exact_arn/single_glob); edge properties carry identity/resource grant_sources"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IAMCanPerformEdges counter: %w", err)
	}

	inst.IAMCanPerformSkipped, err = meter.Int64Counter(
		"eshu_dp_iam_can_perform_skipped_total",
		metric.WithDescription("Total IAM CAN_PERFORM catalog-action evaluations skipped by the CAN_PERFORM projection by skip_reason (skipped_uncatalogued_action/skipped_ambiguous/skipped_unresolved/skipped_deny/skipped_conditioned/skipped_not_action_resource/skipped_self_loop/skipped_permission_boundary)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IAMCanPerformSkipped counter: %w", err)
	}

	inst.IAMCanPerformCrossScopeTargets, err = meter.Int64Counter(
		"eshu_dp_iam_can_perform_cross_scope_targets_total",
		metric.WithDescription("Total IAM CAN_PERFORM identity-policy target ARNs looked up in sibling service scopes of the same AWS account by outcome (resolved/unresolved/not_ready/scope_unregistered/abandoned/glob_local_only)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IAMCanPerformCrossScopeTargets counter: %w", err)
	}

	inst.ReducerReadinessWaits, err = meter.Int64Counter(
		"eshu_dp_reducer_readiness_waits_total",
		metric.WithDescription("Total reducer cross-scope readiness-wait evaluations with a missing set, by domain and outcome (deferred/abandoned/settled_missing)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerReadinessWaits counter: %w", err)
	}

	inst.ValueFlowRefreshGateEvaluations, err = meter.Int64Counter(
		"eshu_dp_value_flow_refresh_gate_evaluations_total",
		metric.WithDescription("Total value-flow refresh emit-gate evaluations by producer domain and outcome (affected/suppressed/fail_open)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ValueFlowRefreshGateEvaluations counter: %w", err)
	}

	inst.IAMCanPerformConditioned, err = meter.Int64Counter(
		"eshu_dp_iam_can_perform_conditioned_total",
		metric.WithDescription("Total condition-gated IAM CAN_PERFORM evidence classified by bounded confidence (provenance_only)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IAMCanPerformConditioned counter: %w", err)
	}

	inst.SBOMAttestationAttachments, err = meter.Int64Counter(
		"eshu_dp_sbom_attestation_attachments_total",
		metric.WithDescription("Total SBOM and attestation attachment decisions by reducer domain and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SBOMAttestationAttachments counter: %w", err)
	}

	inst.SupplyChainImpactFindings, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_findings_total",
		metric.WithDescription("Total supply-chain impact findings by reducer domain and outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactFindings counter: %w", err)
	}

	inst.SupplyChainImpactOSAdvisoryJoins, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_os_advisory_joins_total",
		metric.WithDescription("OS advisory facts a supply-chain impact pass loaded, by source (debian, ubuntu, alpine, alma, rocky, other) and outcome (joined, not_joined): whether any installed os_package row of that vendor joined the fact. A source with not_joined and no joined over time means advisories load but no host matches them."),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactOSAdvisoryJoins counter: %w", err)
	}

	inst.SupplyChainImpactOSAdvisoryReleaseSelections, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_os_advisory_release_selections_total",
		metric.WithDescription("Joined OS advisory facts a supply-chain impact pass evaluated, by source (debian, ubuntu, alpine, alma, rocky, other) and result (release_matched, release_unlisted, release_untagged, host_release_unknown, vendor_source, vendor_line_mismatch, vendor_line_unknown): whether the fact's release-tagged ranges named the installed row's release line. release_matched decides on the host's own range and fix; release_untagged keeps the untagged union rules. For a vendor-sourced fact, vendor_source means its purl distro line is the host's, vendor_line_mismatch means it names another release and is excluded from the verdict, and vendor_line_unknown means no line could be compared, so it carries no release evidence: it never yields affected_exact or not_affected_known_fixed, its fixed versions are withheld, and a list or range that names the host reads possibly_affected. A non-OSV fact from any other source, and an rpm exact-version list (the line table has no rpm row), read the same way."),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactOSAdvisoryReleaseSelections counter: %w", err)
	}
	inst.SupplyChainImpactOSAdvisoryUpstreamGroups, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_os_advisory_upstream_groups_total",
		metric.WithDescription("Vulnerability records a supply-chain impact pass examined for OS advisory grouping, by source (debian, ubuntu, alpine, alma, rocky, other) and result (grouped, ungrouped): grouped means the record's upstream list named a CVE and the record is indexed under it; ungrouped means an OS vendor record with no usable CVE in its upstream list keeps its own group. A source that reads only ungrouped means the producer's upstream lists are not reaching the reducer."),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactOSAdvisoryUpstreamGroups counter: %w", err)
	}
	inst.SupplyChainImpactOSAdvisoryAliasGroups, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_os_advisory_alias_groups_total",
		metric.WithDescription("Vulnerability records a supply-chain impact pass examined for alias-connected advisory grouping, by result (grouped, ungrouped, quarantined_record_cap, quarantined_group_cap, denied): grouped means the record's aliases edges filed it under the component's group id; ungrouped means the record's component is its own singleton; quarantined means the record or its component exceeded a cap and keeps its per-record key with a marker; denied means a deny-listed id dropped the record entirely (#10407)."),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactOSAdvisoryAliasGroups counter: %w", err)
	}
	// Group sizes run 2 (one alias edge) to the 32-member cap; compute runs
	// in milliseconds on a 10k-record index. Both bucket sets keep the
	// production shape (small groups, millisecond passes) inside the
	// measured bands instead of the default OTEL set.
	advisoryGroupSizeBuckets := []float64{2, 3, 5, 8, 13, 21, 32}
	advisoryGroupComputeBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5}
	inst.SupplyChainImpactAdvisoryGroupSize, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_advisory_group_size",
		metric.WithDescription("Member-id count of each grouped alias-connected advisory component one supply-chain impact pass formed (#10407)."),
		metric.WithExplicitBucketBoundaries(advisoryGroupSizeBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactAdvisoryGroupSize histogram: %w", err)
	}
	inst.SupplyChainImpactAdvisoryGroupComputeDuration, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_advisory_group_compute_duration_seconds",
		metric.WithDescription("Wall time in seconds of the alias-connected advisory grouping pass per supply-chain impact index build (#10407)."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(advisoryGroupComputeBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactAdvisoryGroupComputeDuration histogram: %w", err)
	}
	inst.SupplyChainImpactOSReleaseNotInAdvisory, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_os_release_not_in_advisory_total",
		metric.WithDescription("OS findings whose advisory carries release tags but none for the installed release, by source (debian, ubuntu, alpine, alma, rocky, other)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactOSReleaseNotInAdvisory counter: %w", err)
	}
	inst.SupplyChainImpactOSRepresentativeJoins, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_os_representative_joins_total",
		metric.WithDescription("OS-shaped advisory package groups a supply-chain impact pass classified, once per index it evaluated, by source (debian, ubuntu, alpine, alma, rocky, other: the fact that named the group) and outcome: joined means the source-order representative joined an installed row, reselected means another fact of the group joined it because the source-order fact had no anchor, other_anchor means an SBOM path or consuming repository anchors the finding, no_joinable_representative means installed rows sit under the group's keys but no fact of the group can join them so no finding is emitted, no_installed_row means no installed row sits under the group's lookup keys in that index"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactOSRepresentativeJoins counter: %w", err)
	}

	inst.SupplyChainImpactFindingsRetracted, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_findings_retracted_total",
		metric.WithDescription("Total superseded supply-chain impact finding rows tombstoned by a reducer pass whose complete finding set no longer derives them, by reducer domain"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactFindingsRetracted counter: %w", err)
	}

	inst.SupplyChainImpactEvidenceTruncated, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_evidence_truncated_total",
		metric.WithDescription("Total supply-chain impact evidence truncations, one per pass per reason (active expansion rounds or per-intent evidence budget), whose pass retracted nothing, by reducer domain and reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactEvidenceTruncated counter: %w", err)
	}

	inst.SupplyChainImpactWriteSuperseded, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_write_superseded_total",
		metric.WithDescription("Total supply-chain impact passes rejected at write admission because a fresher pass was already admitted for the same scope and generation, by reducer domain"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactWriteSuperseded counter: %w", err)
	}

	inst.SupplyChainImpactActiveEvidenceBranchDuration, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_active_evidence_branch_seconds",
		metric.WithDescription("Wall time of one supply-chain impact active-evidence statement, by closed branch label (#8880)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactActiveEvidenceBranchDuration histogram: %w", err)
	}

	inst.SupplyChainImpactActiveEvidenceBranchRows, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_active_evidence_branch_rows_total",
		metric.WithDescription("Total rows returned by supply-chain impact active-evidence statements, by closed branch label (#8880)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactActiveEvidenceBranchRows counter: %w", err)
	}

	inst.SupplyChainImpactActiveEvidencePayloadBytes, err = meter.Int64Histogram(
		"eshu_dp_supply_chain_impact_active_evidence_payload_bytes",
		metric.WithDescription("Raw payload bytes one supply-chain impact active-evidence statement read, by closed branch label: payload_page and identity are retained decoded, file_fold is folded and dropped (#9781)"),
		metric.WithUnit("By"),
		metric.WithExplicitBucketBoundaries(1e4, 1e5, 1e6, 4e6, 16e6, 64e6, 256e6, 1e9),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactActiveEvidencePayloadBytes histogram: %w", err)
	}

	inst.SupplyChainImpactActiveEvidenceGuardRows, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_active_evidence_foreign_key_guard_rows_total",
		metric.WithDescription("Total rows the supply-chain impact foreign-key guard returned; nonzero means a payload contract carries an identity key its branch does not probe (#8880)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactActiveEvidenceGuardRows counter: %w", err)
	}

	inst.SupplyChainSuppressionDecisions, err = meter.Int64Counter(
		"eshu_dp_supply_chain_suppression_decisions_total",
		metric.WithDescription("Total VEX/operator-policy suppression decisions per supply-chain impact finding by reducer domain and outcome state"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainSuppressionDecisions counter: %w", err)
	}

	inst.SupplyChainImpactFanOut, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_fanout_total",
		metric.WithDescription("Total one-hop holder fan-out outcomes after a supply-chain impact write, by reducer domain, outcome, and cause (the committing generation's evidence family: epss, kev, advisory, suppression, package_evidence, mixed, other); read outcomes (read_error, read_timeout) also carry the site dimension naming the failed read (#10564)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactFanOut counter: %w", err)
	}

	inst.SupplyChainImpactRekeyTotal, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_rekey_total",
		metric.WithDescription("Total supply-chain impact passes that touched an advisory group, by reducer domain and closed re-key outcome (merge, split, member_only, retire_only; #10408)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactRekeyTotal counter: %w", err)
	}

	inst.SupplyChainImpactSuppressionCarriedViaMember, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_suppression_carried_via_member_total",
		metric.WithDescription("Total suppression coverage a supply-chain impact re-key wave carried through a member anchor, by reducer domain and re-key outcome (#10408)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactSuppressionCarriedViaMember counter: %w", err)
	}

	inst.SupplyChainImpactSuppressionIdentityMatched, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_suppression_identity_matched_total",
		metric.WithDescription("Total supply-chain suppression decisions by the identity field and route (direct or advisory-group member) through which the winning suppression named the finding (#10409)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactSuppressionIdentityMatched counter: %w", err)
	}

	inst.SupplyChainImpactSuppressionOrphanedBySplit, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_suppression_orphaned_by_split_total",
		metric.WithDescription("Total suppressions a supply-chain impact re-key wave orphaned, by reducer domain and re-key outcome (#10408)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactSuppressionOrphanedBySplit counter: %w", err)
	}

	inst.SupplyChainImpactPassTotal, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_pass_total",
		metric.WithDescription("Total supply-chain impact findings passes, by reducer domain and mode (full, scoped, scoped_fallback_sentinel, scoped_fallback_out_of_stamp)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactPassTotal counter: %w", err)
	}

	suppressionDiffBuckets := []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}
	inst.SupplyChainSuppressionDiffTotal, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_suppression_diff_total",
		metric.WithDescription("Total supply-chain impact suppression diff decisions per pass, by reducer domain, outcome, and baseline kind (#10019)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainSuppressionDiffTotal counter: %w", err)
	}

	inst.SupplyChainSuppressionDiffDuration, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_suppression_diff_duration_seconds",
		metric.WithDescription("Wall time of one supply-chain impact pass's suppression diff, by reducer domain and outcome (#10019)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(suppressionDiffBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainSuppressionDiffDuration histogram: %w", err)
	}

	inst.SupplyChainSuppressionWalkTruncatedTotal, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_suppression_walk_truncated_total",
		metric.WithDescription("Total unwalked generations of supply-chain impact suppression diff walks that exceeded the pair cap, by reducer domain and baseline kind (#10019)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainSuppressionWalkTruncatedTotal counter: %w", err)
	}

	inst.SupplyChainSuppressionNoIdentityScopeTotal, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_suppression_no_identity_scope_total",
		metric.WithDescription("Total distinct changed suppressions naming neither a CVE nor an advisory id on either side of the supply-chain impact suppression diff, by reducer domain (#10019, #10409)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainSuppressionNoIdentityScopeTotal counter: %w", err)
	}

	inst.SupplyChainRemediationDecisions, err = meter.Int64Counter(
		"eshu_dp_supply_chain_remediation_decisions_total",
		metric.WithDescription("Total advisory-only safe-upgrade decisions per supply-chain impact finding by reducer domain, confidence outcome, and reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainRemediationDecisions counter: %w", err)
	}

	inst.SupplyChainSeverityDecisions, err = meter.Int64Counter(
		"eshu_dp_supply_chain_severity_decisions_total",
		metric.WithDescription("Total supply-chain impact findings by reducer domain and severity outcome: source_reported, derived_from_vector, label_only, or none"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainSeverityDecisions counter: %w", err)
	}

	inst.ConfluenceHTTPRequests, err = meter.Int64Counter(
		"eshu_dp_confluence_http_requests_total",
		metric.WithDescription("Total Confluence HTTP GET requests by bounded operation, result, and status class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ConfluenceHTTPRequests counter: %w", err)
	}

	inst.ConfluencePermissionDeniedPages, err = meter.Int64Counter(
		"eshu_dp_confluence_permission_denied_pages_total",
		metric.WithDescription("Total Confluence pages skipped because the read-only credential could not view them"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ConfluencePermissionDeniedPages counter: %w", err)
	}

	inst.ConfluenceDocumentsObserved, err = meter.Int64Counter(
		"eshu_dp_confluence_documents_observed_total",
		metric.WithDescription("Total Confluence documentation documents observed by bounded result"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ConfluenceDocumentsObserved counter: %w", err)
	}

	inst.ConfluenceSectionsEmitted, err = meter.Int64Counter(
		"eshu_dp_confluence_sections_emitted_total",
		metric.WithDescription("Total Confluence documentation sections emitted by bounded result"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ConfluenceSectionsEmitted counter: %w", err)
	}

	inst.ConfluenceLinksEmitted, err = meter.Int64Counter(
		"eshu_dp_confluence_links_emitted_total",
		metric.WithDescription("Total Confluence documentation links emitted by bounded result"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ConfluenceLinksEmitted counter: %w", err)
	}

	inst.ConfluenceSyncFailures, err = meter.Int64Counter(
		"eshu_dp_confluence_sync_failures_total",
		metric.WithDescription("Total failed Confluence sync attempts by bounded failure class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ConfluenceSyncFailures counter: %w", err)
	}

	inst.AWSAPICalls, err = meter.Int64Counter(
		"eshu_dp_aws_api_calls_total",
		metric.WithDescription("Total AWS API calls by service, account, region, operation, and result"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSAPICalls counter: %w", err)
	}

	inst.AWSThrottles, err = meter.Int64Counter(
		"eshu_dp_aws_throttle_total",
		metric.WithDescription("Total AWS API throttle responses by service, account, and region"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSThrottles counter: %w", err)
	}

	inst.AWSAssumeRoleFailed, err = meter.Int64Counter(
		"eshu_dp_aws_assumerole_failed_total",
		metric.WithDescription("Total AWS claim credential acquisition failures by account"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSAssumeRoleFailed counter: %w", err)
	}

	inst.AWSBudgetExhausted, err = meter.Int64Counter(
		"eshu_dp_aws_budget_exhausted_total",
		metric.WithDescription("Total AWS service scans that yielded after exhausting the configured API budget by service, account, and region"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSBudgetExhausted counter: %w", err)
	}

	inst.AWSCheckpointEvents, err = meter.Int64Counter(
		"eshu_dp_aws_pagination_checkpoint_events_total",
		metric.WithDescription("Total AWS pagination checkpoint load, save, resume, expiry, completion, and failure events by service, account, region, operation, event kind, and result"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSCheckpointEvents counter: %w", err)
	}

	inst.AWSResourcesEmitted, err = meter.Int64Counter(
		"eshu_dp_aws_resources_emitted_total",
		metric.WithDescription("Total AWS resource facts emitted by service, account, region, and resource type"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSResourcesEmitted counter: %w", err)
	}

	inst.AWSRelationshipsEmitted, err = meter.Int64Counter(
		"eshu_dp_aws_relationships_emitted_total",
		metric.WithDescription("Total AWS relationship facts emitted by service, account, and region"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSRelationshipsEmitted counter: %w", err)
	}

	inst.AWSTagObservationsEmitted, err = meter.Int64Counter(
		"eshu_dp_aws_tag_observations_emitted_total",
		metric.WithDescription("Total AWS tag observation facts emitted by service, account, and region"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSTagObservationsEmitted counter: %w", err)
	}

	inst.AWSFreshnessEvents, err = meter.Int64Counter(
		"eshu_dp_aws_freshness_events_total",
		metric.WithDescription("Total AWS freshness events by bounded kind and action"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSFreshnessEvents counter: %w", err)
	}

	inst.AWSOrgAccessSkipped, err = meter.Int64Counter(
		"eshu_dp_aws_org_access_skipped_total",
		metric.WithDescription("Total AWS Organizations scans skipped because credentials were not org-aware, labeled by service, account, region, and reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSOrgAccessSkipped counter: %w", err)
	}

	inst.AWSScanStatusStaleFence, err = meter.Int64Counter(
		"eshu_dp_aws_scan_status_stale_fence_total",
		metric.WithDescription("Total AWS scan-status mutations rejected by stale fence, labeled by service, account, region, and operation (start, observe, commit)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSScanStatusStaleFence counter: %w", err)
	}

	inst.WorkflowClaimAttemptBudgetExhausted, err = meter.Int64Counter(
		"eshu_dp_workflow_claim_attempt_budget_exhausted_total",
		metric.WithDescription("Total workflow claim failures escalated to terminal because the work item AttemptCount reached the configured retry budget, labeled by collector_kind and source_system"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowClaimAttemptBudgetExhausted counter: %w", err)
	}

	inst.WorkflowClaimRetries, err = meter.Int64Counter(
		"eshu_dp_workflow_claim_retries_total",
		metric.WithDescription("Total retryable workflow claim failures re-queued for another attempt, labeled by collector_kind, source_system, and failure_class"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowClaimRetries counter: %w", err)
	}

	inst.WorkflowClaimProviderThrottles, err = meter.Int64Counter(
		"eshu_dp_workflow_claim_provider_throttle_total",
		metric.WithDescription("Total retryable workflow claim failures classified as provider throttling/rate-limiting, labeled by collector_kind, source_system, and outcome (retry_after_honored, poll_backoff)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowClaimProviderThrottles counter: %w", err)
	}

	inst.CorrelationRuleMatches, err = meter.Int64Counter(
		"eshu_dp_correlation_rule_matches_total",
		metric.WithDescription("Total correlation rule matches by pack and rule"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CorrelationRuleMatches counter: %w", err)
	}

	inst.CorrelationDriftDetected, err = meter.Int64Counter(
		"eshu_dp_correlation_drift_detected_total",
		metric.WithDescription("Total admitted drift candidates by pack, rule, and drift kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CorrelationDriftDetected counter: %w", err)
	}

	inst.CorrelationDriftIntentsEnqueued, err = meter.Int64Counter(
		"eshu_dp_correlation_drift_intents_enqueued_total",
		metric.WithDescription("Total config_state_drift reducer intents enqueued per pack and source (bootstrap_index, ingester_runtime_trigger shared runtime projector trigger, or reducer_catch_up_sweep)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CorrelationDriftIntentsEnqueued counter: %w", err)
	}

	inst.ConfigStateDriftRuntimeTriggerFailures, err = meter.Int64Counter(
		"eshu_dp_config_state_drift_runtime_trigger_failures_total",
		metric.WithDescription("Total config_state_drift runtime delta-trigger failures by outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ConfigStateDriftRuntimeTriggerFailures counter: %w", err)
	}

	inst.ConfigStateDriftRepoReopenOutcomes, err = meter.Int64Counter(
		"eshu_dp_config_state_drift_repo_reopen_outcomes_total",
		metric.WithDescription("Total repository-activation config_state_drift reopen evaluations by bounded outcome (#12217)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ConfigStateDriftRepoReopenOutcomes counter: %w", err)
	}

	inst.CorrelationOrphanDetected, err = meter.Int64Counter(
		"eshu_dp_correlation_orphan_detected_total",
		metric.WithDescription("Total admitted cloud-runtime orphan candidates by pack and rule"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CorrelationOrphanDetected counter: %w", err)
	}

	inst.AWSRelationshipEdges, err = meter.Int64Counter(
		"eshu_dp_aws_relationship_edges_total",
		metric.WithDescription("Total AWS relationship edge projection outcomes by relationship_type and join_mode (arn/bare_id/correlation_anchor/unresolved)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSRelationshipEdges counter: %w", err)
	}

	inst.CrossScopeOwnershipContendedRows, err = meter.Int64Counter(
		"eshu_dp_cross_scope_ownership_contended_rows_total",
		metric.WithDescription("Total #5007 owner-ledger node rows a graphowner batch lost to a higher-order-key cross-scope contributor, by family"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CrossScopeOwnershipContendedRows counter: %w", err)
	}

	inst.LockOnlyGateLockedRows, err = meter.Int64Counter(
		"eshu_dp_lock_only_gate_locked_rows_total",
		metric.WithDescription("Total #5062/#5101 graphowner LockOnlyGate rows written under the per-uid advisory-lock critical section, by family"),
	)
	if err != nil {
		return nil, fmt.Errorf("register LockOnlyGateLockedRows counter: %w", err)
	}

	lockOnlyGateLockWaitBuckets := []float64{0, 0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 5, 10}
	inst.LockOnlyGateLockWaitDuration, err = meter.Float64Histogram(
		"eshu_dp_lock_only_gate_lock_wait_seconds",
		metric.WithDescription("#5062/#5101 graphowner LockOnlyGate advisory-lock acquisition wait per chunk, by family"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(lockOnlyGateLockWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register LockOnlyGateLockWaitDuration histogram: %w", err)
	}

	inst.ReducerInputInvalidFacts, err = meter.Int64Counter(
		"eshu_dp_reducer_input_invalid_facts_total",
		metric.WithDescription("Total reducer facts quarantined during typed payload decode for a missing required identity field (input_invalid), by domain and fact_kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerInputInvalidFacts counter: %w", err)
	}

	reducerInputInvalidFactWriteBatchBuckets := []float64{0, 1, 2, 5, 10, 25, 50, 100, 250, 500}
	inst.ReducerInputInvalidFactWriteBatchSize, err = meter.Float64Histogram(
		"eshu_dp_reducer_input_invalid_fact_write_batch_size",
		metric.WithDescription("Row count of each batched durable write to reducer_input_invalid_facts, one observation per reducer intent that quarantined at least one fact"),
		metric.WithExplicitBucketBoundaries(reducerInputInvalidFactWriteBatchBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerInputInvalidFactWriteBatchSize histogram: %w", err)
	}

	inst.ReducerInputInvalidFactsCommitted, err = meter.Int64Counter(
		"eshu_dp_reducer_input_invalid_facts_committed_total",
		metric.WithDescription("Total rows successfully committed to the durable reducer_input_invalid_facts read surface"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerInputInvalidFactsCommitted counter: %w", err)
	}

	inst.ReducerInputInvalidFactWriteErrors, err = meter.Int64Counter(
		"eshu_dp_reducer_input_invalid_fact_write_errors_total",
		metric.WithDescription("Total failed batched writes to reducer_input_invalid_facts, by reason; the write is best-effort and never fails the owning reducer intent"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerInputInvalidFactWriteErrors counter: %w", err)
	}

	queryDurationBuckets := []float64{0, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
	inst.QueryInputInvalidFactsDuration, err = meter.Float64Histogram(
		"eshu_dp_query_input_invalid_facts_duration_seconds",
		metric.WithDescription("Duration of the bounded reducer_input_invalid_facts read (POST /api/v0/admin/input-invalid-facts/query), regardless of outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(queryDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register QueryInputInvalidFactsDuration histogram: %w", err)
	}

	inst.QueryInputInvalidFactsErrors, err = meter.Int64Counter(
		"eshu_dp_query_input_invalid_facts_errors_total",
		metric.WithDescription("Total failed reducer_input_invalid_facts reads, by reason (timeout/store_error)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register QueryInputInvalidFactsErrors counter: %w", err)
	}

	inst.QueryChangedSincePoisonedLinksDuration, err = meter.Float64Histogram(
		"eshu_dp_query_changed_since_poisoned_links_duration_seconds",
		metric.WithDescription("Duration of the bounded changed_since_scope_cursor poisoned/retrying read (POST /api/v0/admin/changed-since/poisoned-links/query), regardless of outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(queryDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register QueryChangedSincePoisonedLinksDuration histogram: %w", err)
	}

	inst.QueryChangedSincePoisonedLinksErrors, err = meter.Int64Counter(
		"eshu_dp_query_changed_since_poisoned_links_errors_total",
		metric.WithDescription("Total failed changed-since poisoned/retrying-link reads, by reason (timeout/store_error)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register QueryChangedSincePoisonedLinksErrors counter: %w", err)
	}

	inst.RecoveryScopesSkipped, err = meter.Int64Counter(
		"eshu_dp_recovery_scopes_skipped_total",
		metric.WithDescription("Total scopes an operator refinalize considered but did not re-enqueue, by reason (no_recoverable_generation/newest_generation_not_failed/no_active_generation/unknown_scope)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register RecoveryScopesSkipped counter: %w", err)
	}

	inst.QueryScopeGrantInlineCapped, err = meter.Int64Counter(
		"eshu_dp_query_scope_grant_inline_capped_total",
		metric.WithDescription(
			"Total scoped-token reads (infra, and the workload name reads) whose grant set overflowed the SHAPE-A inline-map cap, "+
				"truncating USES and/or DEFINES-collision admission (fail-closed: rows go missing, never extra); label reason carries the read surface",
		),
	)
	if err != nil {
		return nil, fmt.Errorf("register QueryScopeGrantInlineCapped counter: %w", err)
	}

	inst.InfraInventoryReads, err = meter.Int64Counter(
		"eshu_dp_infra_inventory_reads_total",
		metric.WithDescription(
			"Total infra resource aggregate reads by route and serving store; "+
				"source=read_model is the Postgres infra read model, source=graph is a graph-only read "+
				"(scoped tokens, a read model that is not ready because the backfill marker is missing or a "+
				"fence mark exists, or a graph-only category)",
		),
	)
	if err != nil {
		return nil, fmt.Errorf("register InfraInventoryReads counter: %w", err)
	}

	inst.InfraInventoryDerives, err = meter.Int64Counter(
		"eshu_dp_infra_inventory_derives_total",
		metric.WithDescription("Total content-writer derives of the infra read model by outcome (ok, ok_unfenced_session, skipped_not_installed, error)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register InfraInventoryDerives counter: %w", err)
	}

	inst.InfraInventoryBackfillRuns, err = meter.Int64Counter(
		"eshu_dp_infra_inventory_backfill_runs_total",
		metric.WithDescription("Total infra read model backfill attempts by outcome (completed, already_complete, failed)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register InfraInventoryBackfillRuns counter: %w", err)
	}
	inst.PackageManifestBackfillPasses, err = meter.Int64Counter(
		"eshu_dp_package_manifest_backfill_passes_total",
		metric.WithDescription("Package-consumption sidecar repair attempts by outcome: contended, failed, incomplete, ready"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageManifestBackfillPasses counter: %w", err)
	}
	inst.PackageManifestBackfillDuration, err = meter.Float64Histogram(
		"eshu_dp_package_manifest_backfill_duration_seconds",
		metric.WithDescription("Wall time of one package-consumption sidecar repair election and pass, by outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.01, 0.1, 1, 5, 10, 30, 60, 300),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageManifestBackfillDuration histogram: %w", err)
	}
	inst.PackageManifestBackfillLastSuccess, err = meter.Int64Gauge(
		"eshu_dp_package_manifest_backfill_last_success_unixtime",
		metric.WithDescription("Unix second of the last successful elected package-consumption sidecar repair pass"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageManifestBackfillLastSuccess gauge: %w", err)
	}
	inst.PackageManifestBackfillDirtyScopes, err = meter.Int64Gauge(
		"eshu_dp_package_manifest_backfill_dirty_scopes",
		metric.WithDescription("Dirty scopes sampled after each elected pass, capped at 26; 26 means more than one 25-scope pass remains"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageManifestBackfillDirtyScopes gauge: %w", err)
	}
	inst.PackageManifestBackfillCursorUpdated, err = meter.Int64Gauge(
		"eshu_dp_package_manifest_backfill_cursor_updated_unixtime",
		metric.WithDescription("Unix second when the initial package-consumption sidecar backfill cursor last advanced; zero before its first scope"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageManifestBackfillCursorUpdated gauge: %w", err)
	}
	inst.PackageManifestBackfillReady, err = meter.Int64Gauge(
		"eshu_dp_package_manifest_backfill_ready",
		metric.WithDescription("One when package-consumption sidecars are ready after an elected repair pass, zero otherwise"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageManifestBackfillReady gauge: %w", err)
	}
	inst.PackageManifestBackfillPageDuration, err = meter.Float64Histogram(
		"eshu_dp_package_manifest_backfill_page_duration_seconds",
		metric.WithDescription("Begin-to-end time of one package-consumption sidecar scope-rebuild transaction (start or fact page), by outcome: committed, lock_timeout, failed"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageManifestBackfillPageDuration histogram: %w", err)
	}
	inst.PackageManifestBackfillScopeLockWait, err = meter.Float64Histogram(
		"eshu_dp_package_manifest_backfill_scope_lock_wait_seconds",
		metric.WithDescription("Time one package-consumption sidecar scope-rebuild transaction waited for its ingestion_scopes row lock"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0, 0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 5, 10),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageManifestBackfillScopeLockWait histogram: %w", err)
	}
	inst.PackageManifestBackfillScopeRebuilds, err = meter.Int64Counter(
		"eshu_dp_package_manifest_backfill_scope_rebuilds_total",
		metric.WithDescription("Package-consumption sidecar scope rebuilds by phase (initial, dirty_repair) and outcome: cleared, left_dirty, skipped, disappeared, lock_timeout, failed"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageManifestBackfillScopeRebuilds counter: %w", err)
	}
	inst.PackageManifestNonASCIINames, err = meter.Int64Counter(
		"eshu_dp_package_manifest_non_ascii_names_total",
		metric.WithDescription("Manifest dependency rows whose package name holds non-ASCII letters, keyed without Unicode case folding (#9584), by ecosystem"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageManifestNonASCIINames counter: %w", err)
	}

	inst.InfraInventoryReconcile, err = meter.Int64Counter(
		"eshu_dp_infra_inventory_reconcile_total",
		metric.WithDescription("Total repositories checked by the infra read model reconcile, by outcome (match, suspect, repaired, fenced, error)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register InfraInventoryReconcile counter: %w", err)
	}

	inst.InfraInventoryReconcileDuration, err = meter.Float64Histogram(
		"eshu_dp_infra_inventory_reconcile_duration_seconds",
		metric.WithDescription("Wall time of one infra read model reconcile cycle"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.01, 0.1, 1, 5, 10, 30, 60, 300, 900),
	)
	if err != nil {
		return nil, fmt.Errorf("register InfraInventoryReconcileDuration histogram: %w", err)
	}

	inst.InfraInventoryDirtyRepos, err = meter.Int64Gauge(
		"eshu_dp_infra_inventory_dirty_repos",
		metric.WithDescription("Repositories carrying an infra read model fence mark, sampled each reducer reconcile cycle; unscoped infra aggregate reads stay on the graph while above zero"),
	)
	if err != nil {
		return nil, fmt.Errorf("register InfraInventoryDirtyRepos gauge: %w", err)
	}

	inst.InfraInventoryDirtyOldestAge, err = meter.Float64Gauge(
		"eshu_dp_infra_inventory_dirty_oldest_age_seconds",
		metric.WithDescription("Age of the oldest infra read model fence mark, sampled each reducer reconcile cycle"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return nil, fmt.Errorf("register InfraInventoryDirtyOldestAge gauge: %w", err)
	}

	inst.QueryK8sSelectCandidateScanTruncated, err = meter.Int64Counter(
		"eshu_dp_query_k8s_select_candidate_scan_truncated_total",
		metric.WithDescription("Total k8s SELECTS relationship builds whose K8sResource candidate scan was truncated at the repository entity limit, by direction (outgoing/incoming)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register QueryK8sSelectCandidateScanTruncated counter: %w", err)
	}

	inst.QueryOCIRegistryTruthTruncated, err = meter.Int64Counter(
		"eshu_dp_query_oci_registry_truth_truncated_total",
		metric.WithDescription("Total bounded OCI registry-truth reads whose tag-observation or image-by-digest statement hit its row limit and withheld image refs, by reason (tag_observation_row_limit/image_row_limit)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register QueryOCIRegistryTruthTruncated counter: %w", err)
	}

	inst.QueryScopedGrantDenied, err = meter.Int64Counter(
		"eshu_dp_query_scoped_grant_denied_total",
		metric.WithDescription(
			"Total scoped-caller reads decided closed by a #6786 Go-side grant decision (entity/workload context, deployment trace selector), "+
				"by operation and reason (grant_denied: ordinary scoped denial; backend_anchor_mismatch: a returned row's own id/name did not match the request, a backend regression signal)",
		),
	)
	if err != nil {
		return nil, fmt.Errorf("register QueryScopedGrantDenied counter: %w", err)
	}

	inst.QueryImpactScopedPathsWithheld, err = meter.Int64Counter(
		"eshu_dp_query_impact_scoped_paths_withheld_total",
		metric.WithDescription(
			"Total impact traversal paths or answers withheld from a scoped caller because a node is outside the grant, "+
				"by route and reason (ungranted_node, unchecked_over_cap, withheld_sink_class, anchor_ungranted)",
		),
	)
	if err != nil {
		return nil, fmt.Errorf("register QueryImpactScopedPathsWithheld counter: %w", err)
	}

	inst.SupplyChainImpactReadRoute, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_read_route_total",
		metric.WithDescription(
			"Total supply-chain impact list, count, inventory, grouped-inventory and explain read statements by the read model the route function chose "+
				"(route: winners, winners_supplement, supports_grant, supports_image, supports_finding_id, supports_selector, legacy)",
		),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactReadRoute counter: %w", err)
	}

	inst.SupplyChainImpactReadDuration, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_read_duration_seconds",
		metric.WithDescription("Wall time of one supply-chain impact list, count, inventory, grouped-inventory or explain read statement, by route (winners, winners_supplement, supports_grant, supports_image, supports_finding_id, supports_selector, legacy)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 1.5, 2.5, 5, 10),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainImpactReadDuration histogram: %w", err)
	}

	inst.QueryImpactOwnershipCheckDuration, err = meter.Float64Histogram(
		"eshu_dp_query_impact_ownership_check_duration_seconds",
		metric.WithDescription("Wall time of one impact scoped-grant ownership statement chunk, by route, node_label, and outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10),
	)
	if err != nil {
		return nil, fmt.Errorf("register QueryImpactOwnershipCheckDuration histogram: %w", err)
	}

	inst.QueryResourceToCodeTraversalDuration, err = meter.Float64Histogram(
		"eshu_dp_query_resource_to_code_traversal_duration_seconds",
		metric.WithDescription("Wall time of one trace-resource-to-code graph traversal stage (build plus bounded graph run), by route, start node_label, and outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10),
	)
	if err != nil {
		return nil, fmt.Errorf("register QueryResourceToCodeTraversalDuration histogram: %w", err)
	}

	inst.ProjectorInputInvalidFacts, err = meter.Int64Counter(
		"eshu_dp_projector_input_invalid_facts_total",
		metric.WithDescription("Total projector canonical-extractor facts quarantined during typed payload decode for a missing required identity field (input_invalid), by stage and fact_kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ProjectorInputInvalidFacts counter: %w", err)
	}

	inst.GCPRelationshipEdges, err = meter.Int64Counter(
		"eshu_dp_gcp_relationship_edges_total",
		metric.WithDescription("Total GCP relationship edge projection outcomes by relationship_type and join_mode (full_resource_name/unresolved/partial/unsupported/invalid_type/empty_type/unknown_state)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GCPRelationshipEdges counter: %w", err)
	}

	inst.GCPMaterializationFacts, err = meter.Int64Counter(
		"eshu_dp_gcp_materialization_facts_total",
		metric.WithDescription("Total GCP materialization input facts by reducer domain and fact_kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GCPMaterializationFacts counter: %w", err)
	}

	inst.GCPMaterializationGraphWrites, err = meter.Int64Counter(
		"eshu_dp_gcp_materialization_graph_writes_total",
		metric.WithDescription("Total GCP materialization graph writes by reducer domain and kind (node/edge)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GCPMaterializationGraphWrites counter: %w", err)
	}

	inst.GCPFreshnessEvents, err = meter.Int64Counter(
		"eshu_dp_gcp_freshness_events_total",
		metric.WithDescription("Total GCP Cloud Asset Inventory freshness events by bounded kind and action"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GCPFreshnessEvents counter: %w", err)
	}

	gcpFreshnessFanOutBuckets := []float64{1, 2, 4, 8, 16, 32, 64}
	inst.GCPFreshnessFanOut, err = meter.Int64Histogram(
		"eshu_dp_gcp_freshness_fanout_scope_count",
		metric.WithDescription("Number of configured scopes one GCP freshness trigger resolved to (fan-out cardinality)"),
		metric.WithExplicitBucketBoundaries(gcpFreshnessFanOutBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register GCPFreshnessFanOut histogram: %w", err)
	}

	inst.ObservabilityCoverageEdges, err = meter.Int64Counter(
		"eshu_dp_observability_coverage_edges_total",
		metric.WithDescription("Total observability COVERS edge projection outcomes by coverage_signal and resolution_mode (arn/bare_id/correlation_anchor)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ObservabilityCoverageEdges counter: %w", err)
	}

	inst.IncidentRoutingEvidence, err = meter.Int64Counter(
		"eshu_dp_incident_routing_evidence_total",
		metric.WithDescription("Total PagerDuty incident-routing graph evidence projection outcomes by domain, outcome, source class, and slot kind"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IncidentRoutingEvidence counter: %w", err)
	}

	inst.IAMCanAssumeEdges, err = meter.Int64Counter(
		"eshu_dp_iam_can_assume_edges_total",
		metric.WithDescription("Total IAM CAN_ASSUME trust-graph edge projection outcomes by principal_kind (role/user) and resolution_mode (arn)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IAMCanAssumeEdges counter: %w", err)
	}

	inst.AWSCloudImageEdges, err = meter.Int64Counter(
		"eshu_dp_aws_cloud_image_edges_total",
		metric.WithDescription("Total AWS cloud-image (CloudResource -> ContainerImage) edge projection outcomes by resolution_mode (container_image_digest)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSCloudImageEdges counter: %w", err)
	}

	inst.CloudResourceOwnershipLinks, err = meter.Int64Counter(
		"eshu_dp_cloud_resource_ownership_links_total",
		metric.WithDescription("Total derived cloud resource ownership (DERIVED_OWNED_BY) outcomes by resource_type, outcome, and resolution_mode"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CloudResourceOwnershipLinks counter: %w", err)
	}

	inst.TerraformStateCloudEdges, err = meter.Int64Counter(
		"eshu_dp_tfstate_cloud_edges_total",
		metric.WithDescription("Total Terraform state to CloudResource APPLIED_AS edge outcomes by outcome (materialized, unmanaged, ambiguous, skipped)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformStateCloudEdges counter: %w", err)
	}

	inst.TerraformStateCrossStackEdges, err = meter.Int64Counter(
		"eshu_dp_tfstate_cross_stack_edges_total",
		metric.WithDescription("Total Phase 2 cross-stack Terraform edges by edge_type (APPLIED_FROM_MODULE, READS_REMOTE_STATE, READS_CLOUD_RESOURCE) and outcome (materialized, ambiguous, unresolved, skipped)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformStateCrossStackEdges counter: %w", err)
	}

	inst.TerraformStateTagCorrelations, err = meter.Int64Counter(
		"eshu_dp_tfstate_tag_correlations_total",
		metric.WithDescription("Total Phase 2 normalized tag-correlation decisions and bounded lookup truncations by outcome (matched_unambiguous, ambiguous_refused, skipped, truncated)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformStateTagCorrelations counter: %w", err)
	}

	inst.KubernetesLiveObjectRows, err = meter.Int64Counter(
		"eshu_dp_kubernetes_live_objects_rows_total",
		metric.WithDescription("Total kubernetes_live_objects_current row outcomes by outcome (projected, stale_skipped, deleted, pruned, quarantined)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register KubernetesLiveObjectRows counter: %w", err)
	}

	inst.SupplyChainReadModelRows, err = meter.Int64Counter(
		"eshu_dp_supply_chain_read_model_rows_total",
		metric.WithDescription("Total supply-chain read model row outcomes by table (sbom_components_current, security_scanning_alerts_current, cicd_runs_current, cicd_deployments_current) and outcome (projected, stale_skipped, deleted, pruned, quarantined, superseded)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupplyChainReadModelRows counter: %w", err)
	}

	inst.CurrentStateReadModelRows, err = meter.Int64Counter(
		"eshu_dp_current_state_read_model_rows_total",
		metric.WithDescription("Total current-state read model row outcomes by table (work_items_current, vault_inventory_current, gcp_iam_bindings_current) and outcome (projected, stale_skipped, deleted, pruned, quarantined, superseded, skipped, principal_filtered)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CurrentStateReadModelRows counter: %w", err)
	}

	inst.ObservabilityAssetRows, err = meter.Int64Counter(
		"eshu_dp_observability_assets_rows_total",
		metric.WithDescription("Total observability_assets_current row outcomes by outcome (projected, stale_skipped, deleted, pruned, quarantined)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ObservabilityAssetRows counter: %w", err)
	}

	inst.PagerDutyEntityRows, err = meter.Int64Counter(
		"eshu_dp_pagerduty_entities_rows_total",
		metric.WithDescription("Total pagerduty_entities_current row outcomes by outcome (projected, stale_skipped, deleted, pruned, quarantined)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register PagerDutyEntityRows counter: %w", err)
	}

	inst.IncidentsCurrentRows, err = meter.Int64Counter(
		"eshu_dp_incidents_current_rows_total",
		metric.WithDescription("Total incidents_current row outcomes by outcome (projected, stale_skipped, deleted, pruned, quarantined)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IncidentsCurrentRows counter: %w", err)
	}

	inst.ReadModelZeroRefresh, err = meter.Int64Counter(
		"eshu_dp_read_model_zero_refresh_total",
		metric.WithDescription("Total read-model zero-refresh decisions by lane (observability_assets, pagerduty) and outcome (emitted, skipped_no_prior_rows, refreshed, superseded)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReadModelZeroRefresh counter: %w", err)
	}

	inst.DNSRecordMaterializationRecords, err = meter.Int64Counter(
		"eshu_dp_dns_record_materialization_records_total",
		metric.WithDescription("Total multi-cloud DNS record materialization record outcomes by provider (aws, gcp, azure, cloudflare) and outcome (materialized, fingerprinted, skipped_invalid)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DNSRecordMaterializationRecords counter: %w", err)
	}

	inst.DNSRecordMaterializationEdges, err = meter.Int64Counter(
		"eshu_dp_dns_record_materialization_edges_total",
		metric.WithDescription("Total multi-cloud DNS record IN_ZONE and ROUTES_TO resolution outcomes by provider (aws, gcp, azure, cloudflare) and outcome (in_zone, routes_to, zone_unresolved, target_unresolved, target_ambiguous)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DNSRecordMaterializationEdges counter: %w", err)
	}

	inst.TerraformCatalogDeclarationsProjected, err = meter.Int64Counter(
		"eshu_dp_terraform_catalog_declarations_projected_total",
		metric.WithDescription("Total Terraform provider and module catalog declarations projected by closed kind and source_kind (#12225)"),
		metric.WithUnit("{declaration}"),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformCatalogDeclarationsProjected counter: %w", err)
	}

	inst.TerraformCatalogQueryDuration, err = meter.Float64Histogram(
		"eshu_dp_terraform_catalog_query_duration_seconds",
		metric.WithDescription("Postgres read duration behind Terraform provider and module catalog APIs by closed operation and outcome (#12225)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformCatalogQueryDuration histogram: %w", err)
	}

	inst.CloudflareMatchedOrigins, err = meter.Int64Counter(
		"eshu_dp_cloudflare_matched_origins_total",
		metric.WithDescription("Total Cloudflare proxied DNS targets resolved to a unique cross-cloud origin by provider and resolution_mode"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CloudflareMatchedOrigins counter: %w", err)
	}

	inst.CloudflareUnresolvedOriginTargets, err = meter.Int64Counter(
		"eshu_dp_cloudflare_unresolved_origin_targets_total",
		metric.WithDescription("Total Cloudflare proxied DNS targets refused or unresolved by reason (no_matching_origin, ambiguous_origin_match, target_redacted, origin_evidence_truncated)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CloudflareUnresolvedOriginTargets counter: %w", err)
	}

	inst.CloudflareOriginBypassFindings, err = meter.Int64Counter(
		"eshu_dp_cloudflare_origin_bypass_findings_total",
		metric.WithDescription("Total Cloudflare origin-bypass posture evaluations by outcome (protected, bypass_risk, unknown) and reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CloudflareOriginBypassFindings counter: %w", err)
	}

	inst.S3LogsToEdges, err = meter.Int64Counter(
		"eshu_dp_s3_logs_to_edges_total",
		metric.WithDescription("Total S3 LOGS_TO server-access-log edge projection outcomes by resolution_mode (name)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register S3LogsToEdges counter: %w", err)
	}

	inst.S3LogsToSkipped, err = meter.Int64Counter(
		"eshu_dp_s3_logs_to_skipped_total",
		metric.WithDescription("Total s3_bucket_posture facts that named a log target but produced no LOGS_TO edge, by skip_reason (source_unresolved/target_unresolved)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register S3LogsToSkipped counter: %w", err)
	}

	inst.EC2UsesProfileEdges, err = meter.Int64Counter(
		"eshu_dp_ec2_uses_profile_edges_total",
		metric.WithDescription("Total EC2 USES_PROFILE instance-profile edge projection outcomes by resolution_mode (arn)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register EC2UsesProfileEdges counter: %w", err)
	}

	inst.EC2UsesProfileSkipped, err = meter.Int64Counter(
		"eshu_dp_ec2_uses_profile_skipped_total",
		metric.WithDescription("Total ec2_instance_posture facts that named an instance profile but produced no USES_PROFILE edge, by skip_reason (source_unresolved/target_unresolved)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register EC2UsesProfileSkipped counter: %w", err)
	}

	inst.IAMInstanceProfileRoleEdges, err = meter.Int64Counter(
		"eshu_dp_iam_instance_profile_role_edges_total",
		metric.WithDescription("Total IAM instance-profile HAS_ROLE edge projection outcomes by resolution_mode (arn)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IAMInstanceProfileRoleEdges counter: %w", err)
	}

	inst.IAMInstanceProfileRoleSkipped, err = meter.Int64Counter(
		"eshu_dp_iam_instance_profile_role_skipped_total",
		metric.WithDescription("Total IAM instance-profile role_arns that produced no HAS_ROLE edge, by skip_reason (source_unresolved/target_unresolved)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IAMInstanceProfileRoleSkipped counter: %w", err)
	}

	inst.EC2InternetExposureDecisions, err = meter.Int64Counter(
		"eshu_dp_ec2_internet_exposure_decisions_total",
		metric.WithDescription("Total EC2 internet-exposure posture decisions by outcome and reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register EC2InternetExposureDecisions counter: %w", err)
	}

	inst.EC2InternetExposureSkipped, err = meter.Int64Counter(
		"eshu_dp_ec2_internet_exposure_skipped_total",
		metric.WithDescription("Total ec2_instance_posture facts skipped by the EC2 internet-exposure projection by skip_reason (missing_identity/tombstone)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register EC2InternetExposureSkipped counter: %w", err)
	}

	inst.EC2BlockDeviceKMSPostureDecisions, err = meter.Int64Counter(
		"eshu_dp_ec2_block_device_kms_posture_decisions_total",
		metric.WithDescription("Total EC2 block-device KMS posture decisions by outcome and reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register EC2BlockDeviceKMSPostureDecisions counter: %w", err)
	}

	inst.EC2BlockDeviceKMSPostureSkipped, err = meter.Int64Counter(
		"eshu_dp_ec2_block_device_kms_posture_skipped_total",
		metric.WithDescription("Total ec2_instance_posture facts skipped by the EC2 block-device KMS posture projection by skip_reason (source_unresolved/tombstone)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register EC2BlockDeviceKMSPostureSkipped counter: %w", err)
	}

	inst.S3InternetExposureDecisions, err = meter.Int64Counter(
		"eshu_dp_s3_internet_exposure_decisions_total",
		metric.WithDescription("Total S3 internet-exposure posture decisions by outcome and reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register S3InternetExposureDecisions counter: %w", err)
	}

	inst.S3InternetExposureSkipped, err = meter.Int64Counter(
		"eshu_dp_s3_internet_exposure_skipped_total",
		metric.WithDescription("Total s3_bucket_posture facts skipped by the S3 internet-exposure projection by skip_reason (source_unresolved)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register S3InternetExposureSkipped counter: %w", err)
	}

	inst.CorrelationUnmanagedDetected, err = meter.Int64Counter(
		"eshu_dp_correlation_unmanaged_detected_total",
		metric.WithDescription("Total admitted cloud-runtime unmanaged candidates by pack and rule"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CorrelationUnmanagedDetected counter: %w", err)
	}

	inst.DriftUnresolvedModuleCalls, err = meter.Int64Counter(
		"eshu_dp_drift_unresolved_module_calls_total",
		metric.WithDescription("Total Terraform module calls the drift loader could not resolve to a local callee, labeled by reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DriftUnresolvedModuleCalls counter: %w", err)
	}

	inst.DriftAmbiguousOwnerWriteFailed, err = meter.Int64Counter(
		"eshu_dp_drift_ambiguous_owner_write_failed_total",
		metric.WithDescription("Total failed durable writes of an ambiguous-owner terraform_config_state_drift finding, labeled by pack"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DriftAmbiguousOwnerWriteFailed counter: %w", err)
	}

	inst.DriftUnresolvedOwnerWriteFailed, err = meter.Int64Counter(
		"eshu_dp_drift_unresolved_owner_write_failed_total",
		metric.WithDescription("Total failed durable writes of an unresolved-owner terraform_config_state_drift finding, labeled by pack"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DriftUnresolvedOwnerWriteFailed counter: %w", err)
	}

	inst.DriftSchemaUnknownComposite, err = meter.Int64Counter(
		"eshu_dp_drift_schema_unknown_composite_total",
		metric.WithDescription("Total Terraform-state composite attributes the parser skipped before or during composite capture, labeled by resource type and reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DriftSchemaUnknownComposite counter: %w", err)
	}

	inst.WebhookRequests, err = meter.Int64Counter(
		"eshu_dp_webhook_requests_total",
		metric.WithDescription("Total webhook requests by provider, outcome, and reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WebhookRequests counter: %w", err)
	}

	inst.WebhookTriggerDecisions, err = meter.Int64Counter(
		"eshu_dp_webhook_trigger_decisions_total",
		metric.WithDescription("Total normalized webhook trigger decisions by provider, event kind, decision, reason, and status"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WebhookTriggerDecisions counter: %w", err)
	}

	inst.WebhookStoreOperations, err = meter.Int64Counter(
		"eshu_dp_webhook_store_operations_total",
		metric.WithDescription("Total webhook trigger store operations by provider, outcome, and status"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WebhookStoreOperations counter: %w", err)
	}

	inst.WebhookTriggerClaimReaps, err = meter.Int64Counter(
		"eshu_dp_webhook_trigger_claim_reaps_total",
		metric.WithDescription("Total stale webhook trigger claims recovered by outcome (requeued, exhausted, or ignored_decision)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WebhookTriggerClaimReaps counter: %w", err)
	}

	inst.WebhookTriggerIgnoredDecisions, err = meter.Int64Counter(
		"eshu_dp_webhook_trigger_ignored_decisions_total",
		metric.WithDescription("Total webhook triggers actually terminated for a non-accepted decision"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WebhookTriggerIgnoredDecisions counter: %w", err)
	}

	inst.WebhookTriggerStaleClaims, err = meter.Int64Gauge(
		"eshu_dp_webhook_trigger_stale_claims",
		metric.WithDescription("Webhook trigger rows stuck in claimed past the lease window after the reap sweep"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WebhookTriggerStaleClaims gauge: %w", err)
	}

	claimWaitBuckets := []float64{0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 600}
	inst.WebhookTriggerClaimWait, err = meter.Float64Histogram(
		"eshu_dp_webhook_trigger_claim_wait_seconds",
		metric.WithDescription("Seconds an accepted webhook trigger waited between receipt and claim"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(claimWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register WebhookTriggerClaimWait histogram: %w", err)
	}

	inst.CollectorSweepYields, err = meter.Int64Counter(
		"eshu_dp_collector_sweep_yields_total",
		metric.WithDescription("Total scheduled git sweeps that yielded at a repository boundary to a queued webhook trigger"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CollectorSweepYields counter: %w", err)
	}

	// Register histograms with explicit bucket boundaries where specified
	collectorBuckets := []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.CollectorObserveDuration, err = meter.Float64Histogram(
		"eshu_dp_collector_observe_duration_seconds",
		metric.WithDescription("Collector observe cycle duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(collectorBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register CollectorObserveDuration histogram: %w", err)
	}

	workflowClaimWaitBuckets := []float64{0, 0.1, 0.5, 1, 5, 10, 30, 60, 300, 900, 1800, 3600}
	inst.WorkflowClaimWaitDuration, err = meter.Float64Histogram(
		"eshu_dp_workflow_claim_wait_seconds",
		metric.WithDescription("Workflow work item age when a claim starts"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(workflowClaimWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowClaimWaitDuration histogram: %w", err)
	}

	inst.WorkflowFairClaimsTotal, err = meter.Int64Counter(
		"eshu_dp_workflow_fair_claims_total",
		metric.WithDescription("Granted workflow claims by collector kind and claim priority tier"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowFairClaimsTotal counter: %w", err)
	}

	inst.WorkflowClaimPacingEngagedTotal, err = meter.Int64Counter(
		"eshu_dp_workflow_claim_pacing_engaged_total",
		metric.WithDescription("Claim-pacing latch engagements by pacing signal (issue #8470)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowClaimPacingEngagedTotal counter: %w", err)
	}

	inst.WorkflowClaimPacingStuckTotal, err = meter.Int64Counter(
		"eshu_dp_workflow_claim_pacing_stuck_total",
		metric.WithDescription("Claim-pacing verdicts stuck engaged past the engagement bound with depth still above release (issue #8470)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowClaimPacingStuckTotal counter: %w", err)
	}

	inst.WorkflowClaimPacingActive, err = meter.Int64UpDownCounter(
		"eshu_dp_workflow_claim_pacing_active",
		metric.WithDescription("Whether the claim-pacing latch is engaged, by pacing signal (issue #8470)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowClaimPacingActive up-down counter: %w", err)
	}

	inst.WorkflowClaimPacingDelayDuration, err = meter.Float64Histogram(
		"eshu_dp_workflow_claim_pacing_delay_seconds",
		metric.WithDescription("Grant delay carried by a paced claim (issue #8470)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(workflowClaimWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowClaimPacingDelayDuration histogram: %w", err)
	}

	inst.WorkflowClaimPacingDepthPending, err = meter.Int64Gauge(
		"eshu_dp_workflow_claim_pacing_depth_pending",
		metric.WithDescription("Pending work-item depth behind one pacing consult: the claiming family with the domain label, system-wide without it (issue #8472)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowClaimPacingDepthPending gauge: %w", err)
	}

	tfstateClaimWaitBuckets := workflowClaimWaitBuckets
	inst.TerraformStateClaimWaitDuration, err = meter.Float64Histogram(
		"eshu_dp_tfstate_claim_wait_seconds",
		metric.WithDescription("Terraform state collector work item age when a claim starts"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(tfstateClaimWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformStateClaimWaitDuration histogram: %w", err)
	}

	inst.WorkflowClaimLeaseAge, err = meter.Float64Histogram(
		"eshu_dp_workflow_claim_lease_age_seconds",
		metric.WithDescription("Observed heartbeat age in seconds for an active claim at heartbeat time, labeled by collector_kind and source_system"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(workflowClaimWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowClaimLeaseAge histogram: %w", err)
	}

	inst.WorkflowClaimLeaseLost, err = meter.Int64Counter(
		"eshu_dp_workflow_claim_lease_lost_total",
		metric.WithDescription("Background workflow claim heartbeat renewals that failed and canceled the active claim context, labeled by collector_kind, source_system, and outcome (fenced or heartbeat_error) (#12854)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowClaimLeaseLost counter: %w", err)
	}

	inst.GraphWriteBackpressureEngaged, err = meter.Int64Counter(
		"eshu_dp_graph_write_backpressure_engaged_total",
		metric.WithDescription("Graph writes that blocked for an in-flight permit because the write path hit its concurrency ceiling, labeled by operation and gate (canonical or semantic) (issues #3560, #4448)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GraphWriteBackpressureEngaged counter: %w", err)
	}

	inst.GraphWriteBackpressureWaitDuration, err = meter.Float64Histogram(
		"eshu_dp_graph_write_backpressure_wait_seconds",
		metric.WithDescription("Time a graph write blocked waiting for an in-flight permit, labeled by operation and gate (canonical or semantic) (issues #3560, #4448)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(workflowClaimWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register GraphWriteBackpressureWaitDuration histogram: %w", err)
	}

	tfstateSnapshotByteBuckets := []float64{1024, 10240, 102400, 1048576, 10485760, 52428800, 104857600}
	inst.TerraformStateSnapshotBytes, err = meter.Int64Histogram(
		"eshu_dp_tfstate_snapshot_bytes",
		metric.WithDescription("Terraform state snapshot source size in bytes"),
		metric.WithUnit("By"),
		metric.WithExplicitBucketBoundaries(tfstateSnapshotByteBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformStateSnapshotBytes histogram: %w", err)
	}

	repositoryCatalogRowBuckets := []float64{0, 10, 50, 100, 250, 500, 1000, 2500, 5000, 10000}
	inst.RepositoryCatalogLoadRows, err = meter.Int64Histogram(
		"eshu_dp_repository_catalog_load_rows",
		metric.WithDescription("Rows returned by one cross-scope repository catalog load (ListActiveRepositoryFacts), labeled by the calling reducer domain (#9567)"),
		metric.WithExplicitBucketBoundaries(repositoryCatalogRowBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register RepositoryCatalogLoadRows histogram: %w", err)
	}

	repositoryCatalogByteBuckets := []float64{1024, 10240, 102400, 1048576, 10485760, 52428800, 104857600, 268435456}
	inst.RepositoryCatalogLoadBytes, err = meter.Int64Histogram(
		"eshu_dp_repository_catalog_load_payload_bytes",
		metric.WithDescription("Raw payload bytes scanned by one cross-scope repository catalog load (ListActiveRepositoryFacts), labeled by the calling reducer domain (#9567)"),
		metric.WithUnit("By"),
		metric.WithExplicitBucketBoundaries(repositoryCatalogByteBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register RepositoryCatalogLoadBytes histogram: %w", err)
	}

	tfstateParseBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
	inst.TerraformStateParseDuration, err = meter.Float64Histogram(
		"eshu_dp_tfstate_parse_duration_seconds",
		metric.WithDescription("Terraform state parser stream duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(tfstateParseBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformStateParseDuration histogram: %w", err)
	}

	webhookBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
	inst.WebhookRequestDuration, err = meter.Float64Histogram(
		"eshu_dp_webhook_request_duration_seconds",
		metric.WithDescription("Webhook request duration by provider, outcome, and reason"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(webhookBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register WebhookRequestDuration histogram: %w", err)
	}

	inst.WebhookStoreDuration, err = meter.Float64Histogram(
		"eshu_dp_webhook_store_duration_seconds",
		metric.WithDescription("Webhook trigger store operation duration by provider, outcome, and status"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(webhookBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register WebhookStoreDuration histogram: %w", err)
	}

	ociRegistryScanBuckets := []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120}
	inst.OCIRegistryScanDuration, err = meter.Float64Histogram(
		"eshu_dp_oci_registry_scan_duration_seconds",
		metric.WithDescription("OCI registry repository scan duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(ociRegistryScanBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register OCIRegistryScanDuration histogram: %w", err)
	}

	kubernetesLiveListBuckets := []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120}
	inst.KubernetesLiveListDuration, err = meter.Float64Histogram(
		"eshu_dp_kubernetes_list_duration_seconds",
		metric.WithDescription("Kubernetes live resource list duration by resource scope"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(kubernetesLiveListBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register KubernetesLiveListDuration histogram: %w", err)
	}

	dependencyListBuckets := []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
	inst.DependencyListDuration, err = meter.Float64Histogram(
		"eshu_dp_dependency_list_duration_seconds",
		metric.WithDescription("GET /api/v0/dependencies graph read duration by direction (forward or reverse)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(dependencyListBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register DependencyListDuration histogram: %w", err)
	}

	inst.DependencyListErrors, err = meter.Int64Counter(
		"eshu_dp_dependency_list_errors_total",
		metric.WithDescription("Failed GET /api/v0/dependencies graph reads by direction (forward or reverse)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DependencyListErrors counter: %w", err)
	}

	inst.ManifestDependencyListErrors, err = meter.Int64Counter(
		"eshu_dp_manifest_dependency_list_errors_total",
		metric.WithDescription("Failed GET /api/v0/repository/manifest-dependencies store reads"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ManifestDependencyListErrors counter: %w", err)
	}

	inst.ManifestDependencyListDuration, err = meter.Float64Histogram(
		"eshu_dp_manifest_dependency_list_duration_seconds",
		metric.WithDescription("GET /api/v0/repository/manifest-dependencies store read duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(dependencyListBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ManifestDependencyListDuration histogram: %w", err)
	}

	inst.DeploymentConfigQueryErrors, err = meter.Int64Counter(
		"eshu_dp_deployment_config_query_errors_total",
		metric.WithDescription("Failed POST /api/v0/deployment-config/query reads"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeploymentConfigQueryErrors counter: %w", err)
	}

	inst.DeploymentConfigQueryDuration, err = meter.Float64Histogram(
		"eshu_dp_deployment_config_query_duration_seconds",
		metric.WithDescription("POST /api/v0/deployment-config/query store read duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(dependencyListBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeploymentConfigQueryDuration histogram: %w", err)
	}

	// liveActivityQueryBuckets matches the documented file-parse-and-live-query-seconds
	// bucket set (docs/internal/observability/telemetry-coverage.md); the
	// bounded live-activity query's own proof evidence (6.1ms normal shape,
	// 12.3ms pathological shape) sits comfortably inside it.
	liveActivityQueryBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5}
	inst.LiveActivityQueryDuration, err = meter.Float64Histogram(
		"eshu_dp_status_operations_live_activity_query_duration_seconds",
		metric.WithDescription("GET /api/v0/status/operations bounded live-activity Postgres query duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(liveActivityQueryBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register LiveActivityQueryDuration histogram: %w", err)
	}

	inst.LiveActivityQueryErrors, err = meter.Int64Counter(
		"eshu_dp_status_operations_live_activity_query_errors_total",
		metric.WithDescription("Failed GET /api/v0/status/operations bounded live-activity Postgres queries"),
	)
	if err != nil {
		return nil, fmt.Errorf("register LiveActivityQueryErrors counter: %w", err)
	}

	// repositoryFreshnessQueryBuckets matches the documented
	// file-parse-and-live-query-seconds bucket set (docs/internal/observability/telemetry-coverage.md);
	// the #5143 prove-theory-first single-scope composite read measured
	// 2.5ms full shape against a 20k-scope/150k-work-item synthetic corpus,
	// sitting comfortably inside it.
	repositoryFreshnessQueryBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5}
	inst.RepositoryFreshnessQueryDuration, err = meter.Float64Histogram(
		"eshu_dp_repository_freshness_query_duration_seconds",
		metric.WithDescription("GET /api/v0/repositories/{id}/freshness bounded composite Postgres read duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(repositoryFreshnessQueryBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register RepositoryFreshnessQueryDuration histogram: %w", err)
	}

	inst.RepositoryFreshnessQueryErrors, err = meter.Int64Counter(
		"eshu_dp_repository_freshness_query_errors_total",
		metric.WithDescription("Failed GET /api/v0/repositories/{id}/freshness bounded composite Postgres reads"),
	)
	if err != nil {
		return nil, fmt.Errorf("register RepositoryFreshnessQueryErrors counter: %w", err)
	}

	packageRegistryBuckets := []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.PackageRegistryObserveDuration, err = meter.Float64Histogram(
		"eshu_dp_package_registry_observe_duration_seconds",
		metric.WithDescription("Package registry target observation duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(packageRegistryBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageRegistryObserveDuration histogram: %w", err)
	}

	inst.PackageRegistryGenerationLag, err = meter.Float64Histogram(
		"eshu_dp_package_registry_generation_lag_seconds",
		metric.WithDescription("Package registry metadata generation lag from source observation to collector processing"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(collectorBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register PackageRegistryGenerationLag histogram: %w", err)
	}

	vulnerabilityBuckets := []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.VulnerabilityIntelligenceFetchDuration, err = meter.Float64Histogram(
		"eshu_dp_vulnerability_intelligence_fetch_duration_seconds",
		metric.WithDescription("Vulnerability source fetch and normalization duration by source and result"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(vulnerabilityBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register VulnerabilityIntelligenceFetchDuration histogram: %w", err)
	}

	securityAlertBuckets := []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.SecurityAlertFetchDuration, err = meter.Float64Histogram(
		"eshu_dp_security_alert_fetch_duration_seconds",
		metric.WithDescription("Hosted provider security-alert fetch duration by provider and status class"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(securityAlertBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecurityAlertFetchDuration histogram: %w", err)
	}

	cicdRunBuckets := []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.CICDRunFetchDuration, err = meter.Float64Histogram(
		"eshu_dp_ci_cd_run_fetch_duration_seconds",
		metric.WithDescription("Hosted CI/CD run provider fetch duration by provider and status class"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(cicdRunBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register CICDRunFetchDuration histogram: %w", err)
	}

	pagerDutyBuckets := []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.PagerDutyFetchDuration, err = meter.Float64Histogram(
		"eshu_dp_pagerduty_fetch_duration_seconds",
		metric.WithDescription("PagerDuty incident evidence fetch duration by provider and status class"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(pagerDutyBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register PagerDutyFetchDuration histogram: %w", err)
	}

	inst.PagerDutyGenerationLag, err = meter.Float64Histogram(
		"eshu_dp_pagerduty_generation_lag_seconds",
		metric.WithDescription("PagerDuty incident evidence lag from source observation to collector processing"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(collectorBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register PagerDutyGenerationLag histogram: %w", err)
	}

	jiraBuckets := []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.JiraFetchDuration, err = meter.Float64Histogram(
		"eshu_dp_jira_fetch_duration_seconds",
		metric.WithDescription("Jira work-item evidence fetch duration by provider and status class"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(jiraBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register JiraFetchDuration histogram: %w", err)
	}

	grafanaBuckets := []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.GrafanaFetchDuration, err = meter.Float64Histogram(
		"eshu_dp_grafana_fetch_duration_seconds",
		metric.WithDescription("Grafana observed metadata fetch duration by provider and status class"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(grafanaBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register GrafanaFetchDuration histogram: %w", err)
	}

	prometheusMimirBuckets := []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.PrometheusMimirFetchDuration, err = meter.Float64Histogram(
		"eshu_dp_prometheus_mimir_fetch_duration_seconds",
		metric.WithDescription("Prometheus/Mimir observed metadata fetch duration by provider and status class"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(prometheusMimirBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register PrometheusMimirFetchDuration histogram: %w", err)
	}

	lokiBuckets := []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.LokiFetchDuration, err = meter.Float64Histogram(
		"eshu_dp_loki_fetch_duration_seconds",
		metric.WithDescription("Loki observed metadata fetch duration by provider and status class"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(lokiBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register LokiFetchDuration histogram: %w", err)
	}

	tempoBuckets := []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.TempoFetchDuration, err = meter.Float64Histogram(
		"eshu_dp_tempo_fetch_duration_seconds",
		metric.WithDescription("Tempo metadata fetch duration by provider and status class"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(tempoBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register TempoFetchDuration histogram: %w", err)
	}

	scannerWorkerWaitBuckets := []float64{0.001, 0.01, 0.1, 1, 5, 10, 30, 60, 300, 900, 1800, 3600, 21600}
	inst.ScannerWorkerQueueWaitDuration, err = meter.Float64Histogram(
		"eshu_dp_scanner_worker_queue_wait_seconds",
		metric.WithDescription("Scanner-worker work item age when claim processing starts"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(scannerWorkerWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ScannerWorkerQueueWaitDuration histogram: %w", err)
	}

	scannerWorkerScanBuckets := []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 600, 1200}
	inst.ScannerWorkerScanDuration, err = meter.Float64Histogram(
		"eshu_dp_scanner_worker_scan_duration_seconds",
		metric.WithDescription("Scanner-worker analyzer execution duration by analyzer, target kind, and result"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(scannerWorkerScanBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ScannerWorkerScanDuration histogram: %w", err)
	}

	scannerWorkerCountBuckets := []float64{1, 10, 100, 1000, 10000, 100000}
	inst.ScannerWorkerTargetCount, err = meter.Int64Histogram(
		"eshu_dp_scanner_worker_target_count",
		metric.WithDescription("Number of bounded targets processed by one scanner-worker claim"),
		metric.WithExplicitBucketBoundaries(scannerWorkerCountBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ScannerWorkerTargetCount histogram: %w", err)
	}

	inst.ScannerWorkerResultCount, err = meter.Int64Histogram(
		"eshu_dp_scanner_worker_result_count",
		metric.WithDescription("Number of scanner-worker source results emitted by one claim"),
		metric.WithExplicitBucketBoundaries(scannerWorkerCountBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ScannerWorkerResultCount histogram: %w", err)
	}

	scannerWorkerCPUBuckets := []float64{0.01, 0.1, 1, 10, 30, 60, 120, 300, 600, 1800}
	inst.ScannerWorkerCPUSeconds, err = meter.Float64Histogram(
		"eshu_dp_scanner_worker_cpu_seconds",
		metric.WithDescription("Scanner-worker CPU seconds consumed by analyzer, target kind, and result"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(scannerWorkerCPUBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ScannerWorkerCPUSeconds histogram: %w", err)
	}

	scannerWorkerMemoryBuckets := []float64{1048576, 16777216, 67108864, 268435456, 1073741824, 2147483648, 4294967296, 8589934592, 17179869184}
	inst.ScannerWorkerMemoryBytes, err = meter.Int64Histogram(
		"eshu_dp_scanner_worker_memory_bytes",
		metric.WithDescription("Scanner-worker peak memory bytes by analyzer, target kind, and result"),
		metric.WithUnit("By"),
		metric.WithExplicitBucketBoundaries(scannerWorkerMemoryBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ScannerWorkerMemoryBytes histogram: %w", err)
	}

	confluenceFetchBuckets := []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.ConfluenceFetchDuration, err = meter.Float64Histogram(
		"eshu_dp_confluence_fetch_duration_seconds",
		metric.WithDescription("Confluence HTTP GET duration by bounded operation and result"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(confluenceFetchBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ConfluenceFetchDuration histogram: %w", err)
	}

	awsScanBuckets := []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}
	inst.AWSScanDuration, err = meter.Float64Histogram(
		"eshu_dp_aws_scan_duration_seconds",
		metric.WithDescription("AWS service claim scan duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(awsScanBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSScanDuration histogram: %w", err)
	}

	scopeAssignBuckets := []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}
	inst.ScopeAssignDuration, err = meter.Float64Histogram(
		"eshu_dp_scope_assign_duration_seconds",
		metric.WithDescription("Scope assignment duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(scopeAssignBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ScopeAssignDuration histogram: %w", err)
	}

	factEmitBuckets := []float64{0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}
	inst.FactEmitDuration, err = meter.Float64Histogram(
		"eshu_dp_fact_emit_duration_seconds",
		metric.WithDescription("Fact emission duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(factEmitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register FactEmitDuration histogram: %w", err)
	}

	projectorBuckets := []float64{0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120}
	inst.ProjectorRunDuration, err = meter.Float64Histogram(
		"eshu_dp_projector_run_duration_seconds",
		metric.WithDescription("Projector run cycle duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(projectorBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ProjectorRunDuration histogram: %w", err)
	}

	projectorStageBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120}
	inst.ProjectorStageDuration, err = meter.Float64Histogram(
		"eshu_dp_projector_stage_duration_seconds",
		metric.WithDescription("Projector stage duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(projectorStageBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ProjectorStageDuration histogram: %w", err)
	}

	// The top buckets cover the observed stuck-work ages: the QA baseline
	// for #10866 saw a 1,510s supply-chain run and a 36,553s security-alert
	// loop, both beyond the old 900s ceiling, so p99 for bound-setting must
	// resolve above it.
	reducerRunBuckets := []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 900, 1800, 3600}
	inst.ReducerRunDuration, err = meter.Float64Histogram(
		"eshu_dp_reducer_run_duration_seconds",
		metric.WithDescription("Reducer intent execution duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(reducerRunBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerRunDuration histogram: %w", err)
	}

	inst.ReducerHandlerDuration, err = meter.Float64Histogram(
		"eshu_dp_reducer_handler_duration_seconds",
		metric.WithDescription("Reducer handler execution wall time by domain"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(reducerRunBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerHandlerDuration histogram: %w", err)
	}

	reducerWaitBuckets := []float64{0.001, 0.01, 0.1, 1, 5, 10, 30, 60, 300, 900, 1800, 3600, 21600}
	inst.ReducerQueueWaitDuration, err = meter.Float64Histogram(
		"eshu_dp_reducer_queue_wait_seconds",
		metric.WithDescription("Reducer work item time from queue visibility to handler start"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(reducerWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerQueueWaitDuration histogram: %w", err)
	}

	inst.SearchIndexWriteDuration, err = meter.Float64Histogram(
		"eshu_dp_search_index_write_duration_seconds",
		metric.WithDescription("Persisted search index write duration by reducer domain, operation, and result"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(reducerWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register SearchIndexWriteDuration histogram: %w", err)
	}

	inst.GCPMaterializationDuration, err = meter.Float64Histogram(
		"eshu_dp_gcp_materialization_duration_seconds",
		metric.WithDescription("GCP materialization stage duration by reducer domain and write_phase"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(reducerWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register GCPMaterializationDuration histogram: %w", err)
	}

	inst.SearchVectorBuildPhaseDuration, err = meter.Float64Histogram(
		"eshu_dp_search_vector_build_phase_seconds",
		metric.WithDescription("Search vector build sweep phase duration by domain and write_phase (scheduling_wait, query_load, embed_build, write_upsert)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(reducerWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register SearchVectorBuildPhaseDuration histogram: %w", err)
	}

	retentionDurationBuckets := []float64{0.001, 0.01, 0.1, 1, 5, 10, 30, 60, 300, 900}
	inst.GenerationRetentionDuration, err = meter.Float64Histogram(
		"eshu_dp_generation_retention_duration_seconds",
		metric.WithDescription("Generation retention pruning transaction duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(retentionDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register GenerationRetentionDuration histogram: %w", err)
	}

	retentionBatchBuckets := []float64{1, 2, 4, 8, 16, 32, 64, 100}
	inst.GenerationRetentionBatchSize, err = meter.Int64Histogram(
		"eshu_dp_generation_retention_batch_size",
		metric.WithDescription("Superseded generation count selected by one retention pruning batch"),
		metric.WithExplicitBucketBoundaries(retentionBatchBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register GenerationRetentionBatchSize histogram: %w", err)
	}

	retentionAgeBuckets := []float64{3600, 21600, 43200, 86400, 259200, 604800, 1209600, 2592000, 7776000}
	inst.GenerationRetentionOldestEligibleAge, err = meter.Float64Histogram(
		"eshu_dp_generation_retention_oldest_eligible_age_seconds",
		metric.WithDescription("Age of the oldest superseded generation selected by one retention pruning batch"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(retentionAgeBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register GenerationRetentionOldestEligibleAge histogram: %w", err)
	}

	if err := registerGenerationRetentionPhaseInstruments(meter, inst); err != nil {
		return nil, err
	}

	if err := registerGenerationRetentionExpiredReportInstruments(meter, inst); err != nil {
		return nil, err
	}

	if err := registerChangedSinceLinkInstruments(meter, inst); err != nil {
		return nil, err
	}

	if err := registerGraphIDAnchorCensusInstruments(meter, inst); err != nil {
		return nil, err
	}

	if err := registerStatusSummaryWriterInstruments(meter, inst); err != nil {
		return nil, err
	}

	if err := registerStatusSummaryReadInstruments(meter, inst); err != nil {
		return nil, err
	}

	if err := registerEntityContextResolutionInstruments(meter, inst); err != nil {
		return nil, err
	}

	if err := registerLanguageQueryMetadataInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerSecurityAlertQueryInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerPackageManifestDependencyReadInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerTerraformDriftReadInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerDeltaUnionCodeCallJVMInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerInfraSearchKeyInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerOwnGateWakeInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerMaintenanceGateInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerMaintenanceReopenOwedInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerFactIDOwnerConflictInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerReducerWaitingInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerReducerRequeueInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerReducerStaleSweepInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerFanOutReadDurationInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerSupplyChainImpactPassOutcomeInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerCrossScopeCompletionSuppressedInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerAdvisoryCatalogRollupInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerSupplyChainImpactFanOutSiteInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerWorkflowClaimStatsInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerCompletionWakeInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerCrossScopeCompletionInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerReducerAdmissionDepthInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerWorkloadCandidateProbeInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerSupplyChainGraphInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerClaimPlaneInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerSourceConsultInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerActivationDerivedScopeInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerComponentExtensionInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerOCRInstruments(meter, inst); err != nil {
		return nil, err
	}

	if err := registerReconcileParseSkipDecisions(meter, inst); err != nil {
		return nil, err
	}
	if err := registerContentStorePolicyInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerProjectorDeltaBaselineFence(meter, inst); err != nil {
		return nil, err
	}
	if err := registerProjectorDeltaBaseMissingReindex(meter, inst); err != nil {
		return nil, err
	}
	if err := registerCollectorDeltaTouchedRatio(meter, inst); err != nil {
		return nil, err
	}

	if err := registerDeferredBackfillTargeted(meter, inst); err != nil {
		return nil, err
	}

	if err := registerDeferredBackfillBlockInstruments(meter, inst); err != nil {
		return nil, err
	}

	if err := registerSearchDocumentGenerationSuperseded(meter, inst); err != nil {
		return nil, err
	}

	if err := registerRepoDependencyReplayCounters(meter, inst); err != nil {
		return nil, err
	}

	if err := registerCanonicalRepositoryRetirements(meter, inst); err != nil {
		return nil, err
	}
	if err := registerCanonicalFilelessWipeGuard(meter, inst); err != nil {
		return nil, err
	}
	if inst.CanonicalTerraformTracksStateSkipped, err = meter.Int64Counter(
		"eshu_dp_canonical_terraform_tracks_state_skipped_total",
		metric.WithDescription("TerraformStateResource rows skipped by canonical TRACKS_STATE edge emission, by closed reason (resolver_not_wired, blank_backend_uid, no_owner, ambiguous_owner, blank_backend_identity, transient_failure, unresolved_ownership) (#12220)"),
		metric.WithUnit("{row}"),
	); err != nil {
		return nil, fmt.Errorf("register CanonicalTerraformTracksStateSkipped counter: %w", err)
	}
	if err := registerCollectorTerminalFailureAcknowledgements(meter, inst); err != nil {
		return nil, err
	}
	if inst.AdminReplayLedgerOutcomes, err = meter.Int64Counter(
		"eshu_dp_admin_replay_ledger_outcomes_total",
		metric.WithDescription("Admin replay-ledger claim outcomes across ledger-backed mutation routes, by closed operation and outcome (#11779)"),
		metric.WithUnit("{claim}"),
	); err != nil {
		return nil, fmt.Errorf("register AdminReplayLedgerOutcomes counter: %w", err)
	}
	if err := registerCollectorInstanceProjectionRepair(meter, inst); err != nil {
		return nil, err
	}
	if err := registerClaimCommitObserverInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerVulnerabilitySourceStateInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerRuntimeDeclarationQuery(meter, inst); err != nil {
		return nil, err
	}
	if err := registerEcosystemDependencyGraph(meter, inst); err != nil {
		return nil, err
	}
	if err := registerOperatorRepositoryRetirement(meter, inst); err != nil {
		return nil, err
	}
	if err := registerRepositorySelection(meter, inst); err != nil {
		return nil, err
	}
	if err := registerCICDRunWebhookInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerMediaTranscriptEngineInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerSharedProjectionCycle(meter, inst); err != nil {
		return nil, err
	}
	if err := registerCodeReachabilityIdle(meter, inst); err != nil {
		return nil, err
	}
	if err := registerRecoveryDeltaActiveScopes(meter, inst); err != nil {
		return nil, err
	}
	if inst.IngestionSuccessorGuardDecisions, err = meter.Int64Counter(
		"eshu_dp_ingestion_successor_guard_decisions_total",
		metric.WithDescription("Destructive-successor guard decisions per commit (#8750), by kind (full, delta), "+
			"rule (trusted_deletion, no_prior, orphan_fallback, empty, collector_ratio, anchor_missing, file_union_bound, file_union_exact, write_once, non_carried_loader_failure, other) "+
			"and outcome (stored, refused)"),
	); err != nil {
		return nil, fmt.Errorf("register IngestionSuccessorGuardDecisions counter: %w", err)
	}
	if err := registerIngestionGenerationOutcomes(meter, inst); err != nil {
		return nil, err
	}
	if err := registerSuccessorHeldStaleScopes(meter, inst); err != nil {
		return nil, err
	}
	if err := registerNVDCursorLag(meter, inst); err != nil {
		return nil, err
	}
	if err := registerNVDWindowTransport(meter, inst); err != nil {
		return nil, err
	}
	if err := registerGHSACursorLag(meter, inst); err != nil {
		return nil, err
	}
	if err := registerNVDBaseline(meter, inst); err != nil {
		return nil, err
	}
	if err := registerSupplyChainImpactHeadroom(meter, inst); err != nil {
		return nil, err
	}
	if err := registerProjectorDeltaUnion(meter, inst); err != nil {
		return nil, err
	}
	if err := registerCodeCallDeltaScopeUnusable(meter, inst); err != nil {
		return nil, err
	}
	if err := registerConfigArtifactCandidates(meter, inst); err != nil {
		return nil, err
	}
	if err := registerConfigArtifactDeriveInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerIngestionClaimFenceInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerConfigArtifactWalkerInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerConfigArtifactShadowCompareInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerConfigArtifactReadInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerAuthIdentityStoreUnavailable(meter, inst); err != nil {
		return nil, err
	}
	if err := registerActivationObligationInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerRelationshipMaintenanceInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerSupplyChainImpactWinnersInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerSupplyChainImpactWinnersKeyedInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerSupplyChainImpactSupportsInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerSecurityAlertKeyBackfillInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerRelationshipReferenceKeyBackfillInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerFactRecordsDomainFamilyBackfillInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerSupplyChainImpactAssetDirtyTriggerInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerSupplyChainImpactWriteTxStatementInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerAdvisoryGroupProjectionInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerProducerActivationInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerServiceCatalogRuntimeRetrigger(meter, inst); err != nil {
		return nil, err
	}
	if err := registerServiceCatalogRuntimeReadiness(meter, inst); err != nil {
		return nil, err
	}
	if err := registerSecurityAlertReconciliationImpactWait(meter, inst); err != nil {
		return nil, err
	}
	if err := registerSupplyChainImpactAttachmentWait(meter, inst); err != nil {
		return nil, err
	}
	if err := registerRuntimeInvariantInstruments(meter, inst); err != nil {
		return nil, err
	}
	if err := registerQueryReadCacheInstruments(meter, inst); err != nil {
		return nil, err
	}

	canonicalWriteBuckets := []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.CanonicalWriteDuration, err = meter.Float64Histogram(
		"eshu_dp_canonical_write_duration_seconds",
		metric.WithDescription("Canonical graph write duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(canonicalWriteBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register CanonicalWriteDuration histogram: %w", err)
	}

	// Second-scale boundaries, 1 ms to 30 s: a claim is a Postgres round trip
	// (measured mean ~0.4 s in the QA environment) that can stretch under lock contention.
	// The OTEL default set is millisecond-scaled (0, 5, 10 ... 10000) and put
	// every claim in the first non-zero bucket (#7084).
	claimDurationBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}
	inst.QueueClaimDuration, err = meter.Float64Histogram(
		"eshu_dp_queue_claim_duration_seconds",
		metric.WithDescription("Queue work item claim duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(claimDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register QueueClaimDuration histogram: %w", err)
	}

	inst.QueueClaimConflictRetries, err = meter.Int64Counter(
		"eshu_dp_queue_claim_conflict_retries_total",
		metric.WithDescription("Queue claim statements retried after a transient deadlock or serialization failure"),
	)
	if err != nil {
		return nil, fmt.Errorf("register QueueClaimConflictRetries counter: %w", err)
	}

	inst.QueueDeadLetters, err = meter.Int64Counter(
		"eshu_dp_queue_dead_letters_total",
		metric.WithDescription("Work items a projector or reducer Fail path dead-lettered, labeled by queue and failure_class (#7386)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register QueueDeadLetters counter: %w", err)
	}

	inst.SupersededGenerationFence, err = meter.Int64Counter(
		"eshu_dp_superseded_generation_fence_total",
		metric.WithDescription("Projector work stopped by a superseded-generation fence, labeled by failure_class: Ack and Heartbeat refusals and replay skips (#7130)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SupersededGenerationFence counter: %w", err)
	}

	inst.ProjectorZombieHeal, err = meter.Int64Counter(
		"eshu_dp_projector_zombie_heal_total",
		metric.WithDescription("Active-generation heal attempts after a zombie refusal, labeled by outcome (#7209)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ProjectorZombieHeal counter: %w", err)
	}

	// The top buckets reach 300 s so a full-scan planner read (the
	// owned-package reader runs 14 s on the QA replica and 19-129 s on the
	// coordinator, #9422) lands in a finite bucket instead of +Inf.
	postgresBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}
	inst.PostgresQueryDuration, err = meter.Float64Histogram(
		"eshu_dp_postgres_query_duration_seconds",
		metric.WithDescription("Postgres query duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(postgresBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register PostgresQueryDuration histogram: %w", err)
	}

	// Same bounds as postgresBuckets above: the shipped canonical reader
	// measured 15.3 s warm at production scale (#8875 lane 1), so the
	// sensor must resolve slowdowns from seconds to tens of seconds in
	// finite buckets.
	inst.TerraformBackendCanonicalReadDuration, err = meter.Float64Histogram(
		"eshu_dp_terraform_backend_canonical_read_duration_seconds",
		metric.WithDescription("Terraform backend ownership read duration by reader and outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(postgresBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformBackendCanonicalReadDuration histogram: %w", err)
	}

	neo4jQueryBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
	inst.Neo4jQueryDuration, err = meter.Float64Histogram(
		"eshu_dp_neo4j_query_duration_seconds",
		metric.WithDescription("Neo4j query duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(neo4jQueryBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register Neo4jQueryDuration histogram: %w", err)
	}

	relationshipBreakdownWaitBuckets := []float64{0, 0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}
	inst.RelationshipBreakdownPermitWaitDuration, err = meter.Float64Histogram(
		"eshu_dp_relationship_breakdown_permit_wait_seconds",
		metric.WithDescription("Time relationship catalog source-tool breakdown reads wait for a handler-wide graph-read permit"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(relationshipBreakdownWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register RelationshipBreakdownPermitWaitDuration histogram: %w", err)
	}

	inst.RelationshipBreakdownQueued, err = meter.Int64UpDownCounter(
		"eshu_dp_relationship_breakdown_queued",
		metric.WithDescription("Current relationship catalog source-tool breakdown reads waiting for a graph-read permit"),
		metric.WithUnit("{read}"),
	)
	if err != nil {
		return nil, fmt.Errorf("register RelationshipBreakdownQueued up/down counter: %w", err)
	}

	inst.RelationshipBreakdownInFlight, err = meter.Int64UpDownCounter(
		"eshu_dp_relationship_breakdown_in_flight",
		metric.WithDescription("Current relationship catalog source-tool breakdown reads holding a graph-read permit"),
		metric.WithUnit("{read}"),
	)
	if err != nil {
		return nil, fmt.Errorf("register RelationshipBreakdownInFlight up/down counter: %w", err)
	}

	inst.OIDCLoginThrottled, err = meter.Int64Counter(
		"eshu_dp_oidc_login_throttled_total",
		metric.WithDescription("OIDC login requests rejected by per-IP or per-user rate limiter"),
	)
	if err != nil {
		return nil, fmt.Errorf("register OIDCLoginThrottled counter: %w", err)
	}

	inst.AuthSecretSealTotal, err = meter.Int64Counter(
		"eshu_dp_auth_secret_seal_total",
		metric.WithDescription("go/internal/secretcrypto Keyring.Seal calls by operation and result (success, error). Never carries plaintext, ciphertext, or key material."),
	)
	if err != nil {
		return nil, fmt.Errorf("register AuthSecretSealTotal counter: %w", err)
	}

	inst.AuthSecretOpenTotal, err = meter.Int64Counter(
		"eshu_dp_auth_secret_open_total",
		metric.WithDescription("go/internal/secretcrypto Keyring.Open calls by operation and result (success, error). Never carries plaintext, ciphertext, or key material."),
	)
	if err != nil {
		return nil, fmt.Errorf("register AuthSecretOpenTotal counter: %w", err)
	}

	inst.AuthBootstrapCredentialGeneratedTotal, err = meter.Int64Counter(
		"eshu_dp_auth_bootstrap_credential_generated_total",
		metric.WithDescription("IdentitySubjectStore.GenerateBootstrapCredential outcomes by result (generated on a true first insert, already_provisioned on an idempotent conflict)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AuthBootstrapCredentialGeneratedTotal counter: %w", err)
	}

	inst.AuthBootstrapSeedTotal, err = meter.Int64Counter(
		"eshu_dp_auth_bootstrap_seed_total",
		metric.WithDescription("Startup bootstrap identity seeding stage outcome by bounded outcome value (sealed_existing, seeded_env, generated, skipped_sso-only, skipped_disabled, error)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AuthBootstrapSeedTotal counter: %w", err)
	}

	inst.AuthSetupWizardTotal, err = meter.Int64Counter(
		"eshu_dp_auth_setup_wizard_total",
		metric.WithDescription("First-run setup wizard (#4965) outcomes by bounded step_result value (claim_allowed, claim_denied, admin_allowed, admin_denied, mfa_allowed, mfa_denied, error)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AuthSetupWizardTotal counter: %w", err)
	}

	inst.AuthSignInPolicyGuardrailTotal, err = meter.Int64Counter(
		"eshu_dp_auth_sign_in_policy_guardrail_total",
		metric.WithDescription("Tenant sign-in policy require_sso enable attempts by bounded decision value (allowed, denied_no_provider, denied_no_sso_proof)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AuthSignInPolicyGuardrailTotal counter: %w", err)
	}

	inst.AuthRequireSSOLoginGateTotal, err = meter.Int64Counter(
		"eshu_dp_auth_require_sso_login_gate_total",
		metric.WithDescription("Local password login attempts evaluated against tenant require_sso policy by bounded decision value (not_required, allowed_admin, denied_non_admin, policy_read_error_admin_allowed, policy_read_error_fail_closed_non_admin)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register AuthRequireSSOLoginGateTotal counter: %w", err)
	}

	inst.SharedAcceptanceUpsertDuration, err = meter.Float64Histogram(
		"eshu_dp_shared_acceptance_upsert_duration_seconds",
		metric.WithDescription("Shared acceptance upsert duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(claimDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedAcceptanceUpsertDuration histogram: %w", err)
	}

	acceptanceLookupBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}
	inst.SharedAcceptanceLookupDuration, err = meter.Float64Histogram(
		"eshu_dp_shared_acceptance_lookup_duration_seconds",
		metric.WithDescription("Shared acceptance lookup duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(acceptanceLookupBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedAcceptanceLookupDuration histogram: %w", err)
	}

	sharedProjectionWaitBuckets := []float64{0.001, 0.01, 0.1, 1, 5, 10, 30, 60, 300, 900, 1800, 3600, 21600}
	inst.SharedProjectionIntentWaitDuration, err = meter.Float64Histogram(
		"eshu_dp_shared_projection_intent_wait_seconds",
		metric.WithDescription("Shared projection intent age when a partition processes or blocks it"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(sharedProjectionWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedProjectionIntentWaitDuration histogram: %w", err)
	}

	sharedProjectionProcessingBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.SharedProjectionProcessingDuration, err = meter.Float64Histogram(
		"eshu_dp_shared_projection_processing_seconds",
		metric.WithDescription("Shared projection graph-write and completion duration after partition selection"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(sharedProjectionProcessingBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedProjectionProcessingDuration histogram: %w", err)
	}

	inst.SharedProjectionStepDuration, err = meter.Float64Histogram(
		"eshu_dp_shared_projection_step_seconds",
		metric.WithDescription("Shared projection substep duration by write phase"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(sharedProjectionProcessingBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedProjectionStepDuration histogram: %w", err)
	}

	inst.SharedProjectionPartitionProcessingDuration, err = meter.Float64Histogram(
		"eshu_dp_shared_projection_partition_processing_seconds",
		metric.WithDescription("Per-(domain, partition_id) wall time for one ProcessPartitionOnce call "+
			"(lease claim + selection + retract + write + mark_completed). "+
			"Bounded dims: domain is the fixed domain set; partition_id is 0-based ≤ ESHU_SHARED_PROJECTION_PARTITION_COUNT. "+
			"Primary long-pole signal for #3624: identifies which (domain, partition) pair dominates cycle latency."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(sharedProjectionProcessingBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedProjectionPartitionProcessingDuration histogram: %w", err)
	}

	inst.DocumentationDriftGenerationDuration, err = meter.Float64Histogram(
		"eshu_dp_documentation_drift_generation_duration_seconds",
		metric.WithDescription("Duration of documentation drift finding generation"),
		metric.WithUnit("s"),
		// Range not measured; broad 1 ms to 60 s seconds set (#7084).
		metric.WithExplicitBucketBoundaries(sharedProjectionProcessingBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register DocumentationDriftGenerationDuration histogram: %w", err)
	}

	// Collector concurrency instruments
	repoSnapshotBuckets := []float64{0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}
	inst.RepoSnapshotDuration, err = meter.Float64Histogram(
		"eshu_dp_repo_snapshot_duration_seconds",
		metric.WithDescription("Per-repository snapshot duration including discovery, parsing, and materialization"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(repoSnapshotBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register RepoSnapshotDuration histogram: %w", err)
	}

	// Per-stage snapshot buckets reach finer-grained low end than the
	// whole-repo histogram because individual stages (discovery, pre-scan,
	// materialize) routinely complete in well under a second, while parse,
	// SCIP, and value-flow evidence can dominate a slow repository.
	collectorStageBuckets := []float64{0.005, 0.025, 0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120}
	inst.CollectorSnapshotStageDuration, err = meter.Float64Histogram(
		"eshu_dp_collector_snapshot_stage_duration_seconds",
		metric.WithDescription("Per-stage git-collector snapshot duration, labeled by collector_kind and stage"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(collectorStageBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register CollectorSnapshotStageDuration histogram: %w", err)
	}

	fileParseBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5}
	inst.FileParseDuration, err = meter.Float64Histogram(
		"eshu_dp_file_parse_duration_seconds",
		metric.WithDescription("Per-file parse duration"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(fileParseBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register FileParseDuration histogram: %w", err)
	}

	// Same bucket shape as FileParseDuration: pre_scan and parse both run one
	// tree-sitter pass per file, so their per-file cost distributions land in
	// the same range. Sharing the histogram's "language" attribute naming
	// (not the instrument itself) lets an operator pivot language cost across
	// both stages with the same PromQL shape (#4767).
	inst.FilePreScanDuration, err = meter.Float64Histogram(
		"eshu_dp_file_prescan_duration_seconds",
		metric.WithDescription("Per-file pre_scan duration, labeled by language"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(fileParseBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register FilePreScanDuration histogram: %w", err)
	}

	inst.ReposSnapshotted, err = meter.Int64Counter(
		"eshu_dp_repos_snapshotted_total",
		metric.WithDescription("Total repositories snapshotted by status"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReposSnapshotted counter: %w", err)
	}

	inst.FilesParsed, err = meter.Int64Counter(
		"eshu_dp_files_parsed_total",
		metric.WithDescription("Total files parsed by status"),
	)
	if err != nil {
		return nil, fmt.Errorf("register FilesParsed counter: %w", err)
	}

	inst.SCIPSnapshotAttempts, err = meter.Int64Counter(
		"eshu_dp_scip_snapshot_attempts_total",
		metric.WithDescription("Total SCIP snapshot attempts by selected language and result"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SCIPSnapshotAttempts counter: %w", err)
	}

	scipProcessWaitBuckets := []float64{0, 0.01, 0.05, 0.1, 0.5, 1, 5, 10, 30, 60}
	inst.SCIPProcessWaitDuration, err = meter.Float64Histogram(
		"eshu_dp_scip_process_wait_seconds",
		metric.WithDescription("Time spent waiting for a SCIP process slot before launching an external indexer"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(scipProcessWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register SCIPProcessWaitDuration histogram: %w", err)
	}

	// Use wide buckets for fact counts — repos range from 5 to 295k facts
	generationFactBuckets := []float64{10, 50, 100, 500, 1000, 5000, 10000, 50000, 100000, 300000}
	inst.GenerationFactCount, err = meter.Float64Histogram(
		"eshu_dp_generation_fact_count",
		metric.WithDescription("Fact count per scope generation, for identifying outlier repos"),
		metric.WithExplicitBucketBoundaries(generationFactBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register GenerationFactCount histogram: %w", err)
	}

	inst.DiscoveryDirsSkipped, err = meter.Int64Counter(
		"eshu_dp_discovery_dirs_skipped_total",
		metric.WithDescription("Directories pruned during file discovery, labeled by ignored directory name"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DiscoveryDirsSkipped counter: %w", err)
	}

	inst.DiscoveryFilesSkipped, err = meter.Int64Counter(
		"eshu_dp_discovery_files_skipped_total",
		metric.WithDescription("Files skipped during file discovery, labeled by skip reason (extension or hidden)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DiscoveryFilesSkipped counter: %w", err)
	}

	inst.RepositoryBasenameCollision, err = meter.Int64Counter(
		"eshu_dp_repository_basename_collision_total",
		metric.WithDescription("Number of discovered repository paths whose basename collides with another discovered path in the same collector cycle; a heuristic — non-zero is a likely signal of accidental corpus nesting, not proof of duplication"),
	)
	if err != nil {
		return nil, fmt.Errorf("register RepositoryBasenameCollision counter: %w", err)
	}

	inst.LargeRepoClassifications, err = meter.Int64Counter(
		"eshu_dp_large_repo_classifications_total",
		metric.WithDescription("Repositories classified by size tier (small or large)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register LargeRepoClassifications counter: %w", err)
	}

	semWaitBuckets := []float64{0, 0.1, 0.5, 1, 5, 10, 30, 60, 120, 300}
	inst.LargeRepoSemaphoreWait, err = meter.Float64Histogram(
		"eshu_dp_large_repo_semaphore_wait_seconds",
		metric.WithDescription("Time spent waiting for the large-repo semaphore before snapshotting"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(semWaitBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register LargeRepoSemaphoreWait histogram: %w", err)
	}

	batchClaimBuckets := []float64{1, 4, 8, 16, 32, 64, 128}
	inst.BatchClaimSize, err = meter.Int64Histogram(
		"eshu_dp_reducer_batch_claim_size",
		metric.WithDescription("Number of work items claimed per batch claim call"),
		metric.WithExplicitBucketBoundaries(batchClaimBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register BatchClaimSize histogram: %w", err)
	}

	// batchBufferDwellBuckets spans the sub-lease dwell range up to the
	// 60s claim lease: a dwell past the lease means the hold heartbeat is
	// the only thing keeping the claim alive.
	batchBufferDwellBuckets := []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.BatchBufferDepth, err = meter.Int64UpDownCounter(
		"eshu_dp_reducer_batch_buffer_depth",
		metric.WithDescription("Current reducer batch prefetch items claimed and hold-heartbeated but not yet executing"),
	)
	if err != nil {
		return nil, fmt.Errorf("register BatchBufferDepth counter: %w", err)
	}
	inst.BatchBufferDwell, err = meter.Float64Histogram(
		"eshu_dp_reducer_batch_buffer_dwell_seconds",
		metric.WithDescription("Time a prefetched item waits in the batch buffer between claim and worker execution start"),
		metric.WithExplicitBucketBoundaries(batchBufferDwellBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register BatchBufferDwell histogram: %w", err)
	}
	inst.BatchBufferHoldHeartbeatFailed, err = meter.Int64Counter(
		"eshu_dp_reducer_batch_buffer_hold_heartbeat_failed_total",
		metric.WithDescription("Reducer batch prefetch items evicted after their hold heartbeat failed during the buffer dwell"),
	)
	if err != nil {
		return nil, fmt.Errorf("register BatchBufferHoldHeartbeatFailed counter: %w", err)
	}

	// batchClaimFunnelBuckets bounds the batch-claim funnel histograms. A live
	// backlog holds thousands of candidates while a quiet queue holds none,
	// so the set spans the batch-claim-count range up past the 12,327-row
	// ceiling that parked the projector workers (#10480).
	batchClaimFunnelBuckets := []float64{1, 4, 8, 16, 32, 64, 128, 256, 512, 1024, 2048, 4096, 8192, 16384}
	inst.BatchClaimCandidates, err = meter.Int64Histogram(
		"eshu_dp_reducer_batch_claim_candidates",
		metric.WithDescription("Reducer batch-claim candidate rows entering the admission funnel per async snapshot (#10565, #12919)"),
		metric.WithExplicitBucketBoundaries(batchClaimFunnelBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register BatchClaimCandidates histogram: %w", err)
	}
	inst.BatchClaimRepresentatives, err = meter.Int64Histogram(
		"eshu_dp_reducer_batch_claim_representatives",
		metric.WithDescription("Reducer batch-claim conflict-key representatives admitted past the fence per async snapshot (#10565, #12919)"),
		metric.WithExplicitBucketBoundaries(batchClaimFunnelBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register BatchClaimRepresentatives histogram: %w", err)
	}
	inst.BatchClaimDrops, err = meter.Int64Counter(
		"eshu_dp_reducer_batch_claim_drops_total",
		metric.WithDescription("Reducer batch-claim candidates dropped between the funnel stages per async snapshot, by closed reason "+
			"(not_ready, not_representative, projector_drain, semantic_cap, live_lease_fence; over_limit and lock_lost retained in closed set but not emitted asynchronously) (#10565, #12919). "+
			"No repository label"),
	)
	if err != nil {
		return nil, fmt.Errorf("register BatchClaimDrops counter: %w", err)
	}
	inst.ReducerClaimLiveLeaseConflicts, err = meter.Int64Counter(
		"eshu_dp_reducer_claim_live_lease_conflicts_total",
		metric.WithDescription("Reducer claims deferred by a live lease conflict on the conflict key, by closed "+
			"claim_mode (batch, single) and constraint (main, mirror) (#11081). "+
			"No repository label"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReducerClaimLiveLeaseConflicts counter: %w", err)
	}
	inst.ReservedSlotClaims, err = meter.Int64Counter(
		"eshu_dp_reducer_batch_claim_reserved_slot_total",
		metric.WithDescription("Reducer batch-claim reserved search-doc slot outcomes per claim, by closed outcome "+
			"(reserved_used, fallback) (#10581). No repository label"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReservedSlotClaims counter: %w", err)
	}

	neo4jBatchBuckets := []float64{1, 10, 50, 100, 250, 500, 1000}
	inst.Neo4jBatchSize, err = meter.Float64Histogram(
		"eshu_dp_neo4j_batch_size",
		metric.WithDescription("Number of rows per Neo4j UNWIND batch execution"),
		metric.WithExplicitBucketBoundaries(neo4jBatchBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register Neo4jBatchSize histogram: %w", err)
	}

	inst.Neo4jBatchesExecuted, err = meter.Int64Counter(
		"eshu_dp_neo4j_batches_executed_total",
		metric.WithDescription("Total Neo4j UNWIND batch executions"),
	)
	if err != nil {
		return nil, fmt.Errorf("register Neo4jBatchesExecuted counter: %w", err)
	}

	inst.SharedEdgeWriteGroups, err = meter.Int64Counter(
		"eshu_dp_shared_edge_write_groups_total",
		metric.WithDescription("Total grouped shared-edge write transactions by domain and execution mode (group, artifact-sequential)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedEdgeWriteGroups counter: %w", err)
	}

	inst.SharedEdgeRunsOnRetractOmissions, err = meter.Int64Counter(
		"eshu_dp_shared_edge_runs_on_retract_omissions_total",
		metric.WithDescription("Total impossible shared-edge RUNS_ON retracts omitted by bounded source-capability reason and domain"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedEdgeRunsOnRetractOmissions counter: %w", err)
	}

	inst.SharedEdgeUnroutableRows, err = meter.Int64Counter(
		"eshu_dp_shared_edge_unroutable_rows_total",
		metric.WithDescription("Total shared-projection rows a canonical edge write could not route, by domain and bounded reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedEdgeUnroutableRows counter: %w", err)
	}

	inst.SharedEdgeTargetMiss, err = meter.Int64Counter(
		"eshu_dp_shared_edge_target_miss_total",
		metric.WithDescription("Total shared-edge write batches deferred because a runtime target was absent from the graph, by domain"),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedEdgeTargetMiss counter: %w", err)
	}

	inst.DeployableUnitEdgeVerify, err = meter.Int64Counter(
		"eshu_dp_deployable_unit_edge_verify_total",
		metric.WithDescription("Total post-write verification verdicts of admitted CORRELATES_DEPLOYABLE_UNIT edges (#8283), by outcome=present|missing_target|missing_edge|probe_error"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeployableUnitEdgeVerify counter: %w", err)
	}

	inst.RationaleRetractProbeOutcomes, err = meter.Int64Counter(
		"eshu_dp_rationale_retract_probe_outcomes_total",
		metric.WithDescription("Total rationale EXPLAINS retract probe-guard decisions by bounded outcome (skipped, deleted, unsupported, probe_error) and scope (whole_scope, delta_by_file_path)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register RationaleRetractProbeOutcomes counter: %w", err)
	}

	sharedEdgeWriteGroupDurationBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.SharedEdgeWriteGroupDuration, err = meter.Float64Histogram(
		"eshu_dp_shared_edge_write_group_duration_seconds",
		metric.WithDescription("Duration of each grouped shared-edge write transaction by domain and execution mode (group, artifact-sequential)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(sharedEdgeWriteGroupDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedEdgeWriteGroupDuration histogram: %w", err)
	}

	sharedEdgeWriteGroupStatementBuckets := []float64{1, 2, 4, 8, 16, 32, 64, 128}
	inst.SharedEdgeWriteGroupStatementCount, err = meter.Int64Histogram(
		"eshu_dp_shared_edge_write_group_statement_count",
		metric.WithDescription("Number of statements executed in each grouped shared-edge write transaction by domain and execution mode (group, artifact-sequential)"),
		metric.WithExplicitBucketBoundaries(sharedEdgeWriteGroupStatementBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register SharedEdgeWriteGroupStatementCount histogram: %w", err)
	}

	inst.CodeCallEdgeBatches, err = meter.Int64Counter(
		"eshu_dp_code_call_edge_batches_total",
		metric.WithDescription("Total isolated code-call edge batch executions"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CodeCallEdgeBatches counter: %w", err)
	}

	inst.CodeCallEdgeSubmittedRows, err = meter.Int64Counter(
		"eshu_dp_code_call_edge_submitted_rows_total",
		metric.WithDescription("Total code-call edge rows a partition visit's write attempted, by domain (#10938)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CodeCallEdgeSubmittedRows counter: %w", err)
	}

	inst.CodeCallEdgeMatchedRows, err = meter.Int64Counter(
		"eshu_dp_code_call_edge_matched_rows_total",
		metric.WithDescription("Total code-call rows whose MATCH bound and whose MERGE committed, by domain (#10938)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CodeCallEdgeMatchedRows counter: %w", err)
	}

	codeCallBatchBuckets := []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}
	inst.CodeCallEdgeDuration, err = meter.Float64Histogram(
		"eshu_dp_code_call_edge_batch_duration_seconds",
		metric.WithDescription("Duration of each isolated code-call edge batch transaction"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(codeCallBatchBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register CodeCallEdgeDuration histogram: %w", err)
	}

	inst.ProducerManifestTagOutcomes, err = meter.Int64Counter(
		"eshu_dp_producer_manifest_tag_outcomes_total",
		metric.WithDescription("Code-call producer manifest rows by generation-tag outcome, labeled by kind (package|composer|gomod) and outcome (clean|null_tag|dangling_tag|unactivated_tag|manifest_less) (#7760)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register ProducerManifestTagOutcomes counter: %w", err)
	}

	inst.CanonicalAtomicWrites, err = meter.Int64Counter(
		"eshu_dp_canonical_atomic_writes_total",
		metric.WithDescription("Total canonical writes dispatched as a single atomic transaction"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CanonicalAtomicWrites counter: %w", err)
	}

	inst.CanonicalAtomicFallbacks, err = meter.Int64Counter(
		"eshu_dp_canonical_atomic_fallbacks_total",
		metric.WithDescription("Total canonical writes falling back to sequential execution"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CanonicalAtomicFallbacks counter: %w", err)
	}

	inst.GraphOversizedIndexKeysSkipped, err = meter.Int64Counter(
		"eshu_dp_graph_oversized_index_keys_skipped_total",
		metric.WithDescription("Total graph node writes skipped before the backend write because a schema index key exceeded the index key-size bound, by node_label and property"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GraphOversizedIndexKeysSkipped counter: %w", err)
	}

	inst.GraphIndexKeyGuardUnanalyzed, err = meter.Int64Counter(
		"eshu_dp_graph_index_key_guard_unanalyzed_total",
		metric.WithDescription("Total graph write attempts to a schema-indexed label in a shape the oversized-index-key analyzer cannot read, by node_label and reason; the rows are written unguarded"),
	)
	if err != nil {
		return nil, fmt.Errorf("register GraphIndexKeyGuardUnanalyzed counter: %w", err)
	}

	inst.Neo4jDeadlockRetries, err = meter.Int64Counter(
		"eshu_dp_neo4j_deadlock_retries_total",
		metric.WithDescription("Total graph-write retries by write phase and bounded retry reason"),
	)
	if err != nil {
		return nil, fmt.Errorf("register Neo4jDeadlockRetries counter: %w", err)
	}

	// Canonical projection instruments

	canonicalProjectionBuckets := []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
	inst.CanonicalProjectionDuration, err = meter.Float64Histogram(
		"eshu_dp_canonical_projection_duration_seconds",
		metric.WithDescription("Total canonical projection duration per repository"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(canonicalProjectionBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register CanonicalProjectionDuration histogram: %w", err)
	}

	// Evidence discovery instruments (during ingestion)
	inst.EvidenceFactsDiscovered, err = meter.Int64Counter(
		"eshu_dp_evidence_facts_discovered_total",
		metric.WithDescription("Total evidence facts discovered from IaC content during ingestion"),
	)
	if err != nil {
		return nil, fmt.Errorf("register EvidenceFactsDiscovered counter: %w", err)
	}

	// Ingestion-TX lock split instrument (issue #4451, § T8): how long
	// CommitScopeGeneration holds the deferred-maintenance shared advisory
	// barrier for one atomic commit. Low values confirm the per-commit
	// relationship backfill runs after release, not inside the held window.
	inst.IngestionSharedLockHoldDuration, err = meter.Float64Histogram(
		"eshu_dp_ingestion_shared_lock_hold_duration_seconds",
		metric.WithDescription("Duration the ingestion commit holds the deferred-maintenance shared advisory barrier for one atomic scope/generation/fact commit"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5),
	)
	if err != nil {
		return nil, fmt.Errorf("register IngestionSharedLockHoldDuration histogram: %w", err)
	}

	// Deferred bootstrap backfill and reopen instruments
	backfillBuckets := []float64{0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}
	inst.DeferredBackfillDuration, err = meter.Float64Histogram(
		"eshu_dp_deferred_backfill_duration_seconds",
		metric.WithDescription("Duration of corpus-wide deferred backward evidence backfill"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(backfillBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeferredBackfillDuration histogram: %w", err)
	}

	inst.DeferredBackfillBatchDuration, err = meter.Float64Histogram(
		"eshu_dp_deferred_backfill_batch_duration_seconds",
		metric.WithDescription("Wall time of each per-repository-batch transaction inside the deferred backward evidence backfill. Lets an operator watch batch-by-batch backfill progress instead of waiting for the whole pass to return."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(backfillBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeferredBackfillBatchDuration histogram: %w", err)
	}

	inst.DeferredBackfillBatchesCompleted, err = meter.Int64Counter(
		"eshu_dp_deferred_backfill_batches_completed_total",
		metric.WithDescription("Total committed per-repository batches in the deferred backward evidence backfill. Rising during a pass is the operator-visible progress signal for the backfill long pole."),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeferredBackfillBatchesCompleted counter: %w", err)
	}

	inst.DeferredBackfillEvidence, err = meter.Int64Counter(
		"eshu_dp_deferred_backfill_evidence_total",
		metric.WithDescription("Total evidence facts discovered during deferred bootstrap backfill"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeferredBackfillEvidence counter: %w", err)
	}

	inst.DeferredBackfillPartitions, err = meter.Int64Counter(
		"eshu_dp_deferred_backfill_partitions_total",
		metric.WithDescription("Total (scope_id, generation_id) partitions the deferred backfill's per-scope fact load fanned out over. The per-pass increment sizes the fan-out width."),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeferredBackfillPartitions counter: %w", err)
	}

	inst.DeferredBackfillPartitionWorkers, err = meter.Int64Histogram(
		"eshu_dp_deferred_backfill_partition_workers",
		metric.WithDescription("Worker-pool saturation (concurrent worker count) used for the deferred backfill's per-scope fact-load fan-out. Lets an operator confirm the load ran concurrently and was not throttled to one."),
		metric.WithExplicitBucketBoundaries(1, 2, 4, 8, 16, 32),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeferredBackfillPartitionWorkers histogram: %w", err)
	}

	inst.DeferredBackfillPartitionLoadDuration, err = meter.Float64Histogram(
		"eshu_dp_deferred_backfill_partition_load_duration_seconds",
		metric.WithDescription("Wall time of each per-scope (scope_id, generation_id) deferred fact-load query. A long tail isolates the scope whose fact load dominates the pass."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(backfillBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeferredBackfillPartitionLoadDuration histogram: %w", err)
	}

	// The validated corpus averages ~231 facts/task, but the #5096 headline
	// case is a single task loading 16,361 facts; size buckets to keep both
	// resolvable instead of piling everything into the low buckets with a
	// single +Inf overflow for anything large (the OTEL default boundaries
	// top out at 10000).
	deferredBackfillFactCountBuckets := []float64{0, 10, 50, 100, 250, 500, 1000, 2500, 5000, 10000, 25000, 50000, 100000}
	inst.DeferredBackfillPartitionLoadFactCount, err = meter.Int64Histogram(
		"eshu_dp_deferred_backfill_partition_load_fact_count",
		metric.WithDescription("Facts loaded by each per-scope (scope_id, generation_id) deferred fact-load query task. Unattributed like its duration sibling; a long tail isolates the task whose payload size, not only wall time, dominates the pass (issue #5096)."),
		metric.WithUnit("{fact}"),
		metric.WithExplicitBucketBoundaries(deferredBackfillFactCountBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeferredBackfillPartitionLoadFactCount histogram: %w", err)
	}

	inst.DeferredBackfillPartitionsSkipped, err = meter.Int64Counter(
		"eshu_dp_deferred_backfill_partitions_skipped_total",
		metric.WithDescription("Total deferred backfill partitions skipped by the partition memo gate: a matching-fingerprint memo row exists and the partition is not ArgoCD-bearing (issue #3624 Track 1 / B'). A rising skip count with a stable catalog is the operator-visible steady-state signal."),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeferredBackfillPartitionsSkipped counter: %w", err)
	}

	inst.DeferredBackfillPartitionsLoaded, err = meter.Int64Counter(
		"eshu_dp_deferred_backfill_partitions_loaded_total",
		metric.WithDescription("Total deferred backfill partitions loaded despite a partition memo lookup, labeled by reason=memo_miss (no memo row, or the catalog fingerprint changed). ArgoCD-bearing partitions are excluded from the memo on the write side, so they surface here as memo_miss reloads (issue #3624 Track 1 / B')."),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeferredBackfillPartitionsLoaded counter: %w", err)
	}

	inst.DeferredBackfillFanInDuration, err = meter.Float64Histogram(
		"eshu_dp_deferred_backfill_fanin_duration_seconds",
		metric.WithDescription("Wall time of the deferred backfill's fan-in publication phase, which publishes readiness and the partition memo once per (scope, generation) partition after every evidence batch has committed. Separates publication cost from the evidence phase, which DeferredBackfillDuration subsumes into the whole pass; the two scale differently because the fan-in runs one transaction per partition."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(backfillBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeferredBackfillFanInDuration histogram: %w", err)
	}

	inst.DeferredBackfillFanInPublished, err = meter.Int64Counter(
		"eshu_dp_deferred_backfill_fanin_published_total",
		metric.WithDescription("Total (scope, generation) partitions whose backward-evidence readiness row and partition memo the fan-in committed. With eshu_dp_deferred_backfill_fanin_skipped_total this accounts for every partition a pass committed evidence for, so published + skipped short of the pass's partition count means the fan-in was cut short."),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeferredBackfillFanInPublished counter: %w", err)
	}

	inst.DeferredBackfillFanInSkipped, err = meter.Int64Counter(
		"eshu_dp_deferred_backfill_fanin_skipped_total",
		metric.WithDescription("Total partitions the fan-in did not publish, labeled by reason: generation_advanced_since_batch when the under-lock re-read disagrees with the batch, generation_advanced_since_snapshot when the fact-load snapshot does, and unchanged_since_memo when the whole pass did not change the partition's evidence, its scope is still on that generation, and its readiness row already exists (#8082). A generation that advances after that unlocked check can still land in unchanged_since_memo; one that advances before it keeps generation_advanced_since_batch. Sustained non-zero for the two generation reasons means ingestion is outrunning the maintenance pass; unchanged_since_memo is the normal steady state."),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeferredBackfillFanInSkipped counter: %w", err)
	}

	inst.DeploymentMappingReopened, err = meter.Int64Counter(
		"eshu_dp_deployment_mapping_reopened_total",
		metric.WithDescription("Total deployment_mapping work items reopened after deferred backfill"),
	)
	if err != nil {
		return nil, fmt.Errorf("register DeploymentMappingReopened counter: %w", err)
	}

	inst.CodeImportRepoEdgeReopened, err = meter.Int64Counter(
		"eshu_dp_code_import_repo_edge_reopened_total",
		metric.WithDescription("Total code_import_repo_edge work items reopened after deferred backfill"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CodeImportRepoEdgeReopened counter: %w", err)
	}

	inst.ReopenSkippedByPartitionMemo, err = meter.Int64Counter(
		"eshu_dp_reopen_skipped_by_partition_memo_total",
		metric.WithDescription("Total succeeded deployment_mapping/code_import_repo_edge reducer work items whose reopen was skipped because their partition's backward evidence is already committed under the current catalog fingerprint (issue #4770), labeled by domain and reason=catalog_unchanged."),
	)
	if err != nil {
		return nil, fmt.Errorf("register ReopenSkippedByPartitionMemo counter: %w", err)
	}

	inst.MaintenanceReopenParkedByBreaker, err = meter.Int64Counter(
		"eshu_dp_maintenance_reopen_parked_by_breaker_total",
		metric.WithDescription("Total succeeded deployment_mapping/code_import_repo_edge reducer work items the periodic maintenance pass deferred into the durable owed set because the bounded reopen wave had no budget left that pass (#11728), labeled by domain."),
	)
	if err != nil {
		return nil, fmt.Errorf("register MaintenanceReopenParkedByBreaker counter: %w", err)
	}

	inst.CorrelationReopened, err = meter.Int64Counter(
		"eshu_dp_correlation_reopened_total",
		metric.WithDescription("Total additive-correlation reducer work items reopened after deferred maintenance, keyed by domain"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CorrelationReopened counter: %w", err)
	}

	inst.CorrelationReopenSkipped, err = meter.Int64Counter(
		"eshu_dp_correlation_reopen_skipped_total",
		metric.WithDescription("Total succeeded correlation reducer work items the deferred-maintenance reopen left succeeded because their recorded input fingerprint matches their current resolved input (#8283, #10878), labeled by domain and reason=input_unchanged."),
	)
	if err != nil {
		return nil, fmt.Errorf("register CorrelationReopenSkipped counter: %w", err)
	}

	inst.AWSDriftIncrementalChangedKeys, err = meter.Int64Counter(
		"eshu_dp_aws_drift_incremental_changed_keys_total",
		metric.WithDescription("Total ARN keys one aws_cloud_runtime_drift run classified, labeled by mode=delta|full (#10878 AC6)."),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSDriftIncrementalChangedKeys counter: %w", err)
	}

	inst.AWSDriftIncrementalSkipped, err = meter.Int64Counter(
		"eshu_dp_aws_drift_incremental_skipped_total",
		metric.WithDescription("Total aws_cloud_runtime_drift runs that re-derived nothing because the ARN snapshot matched the last success, labeled by reason=input_unchanged (#10878 AC6)."),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSDriftIncrementalSkipped counter: %w", err)
	}

	inst.AWSDriftIncrementalFallbackFull, err = meter.Int64Counter(
		"eshu_dp_aws_drift_incremental_fallback_full_total",
		metric.WithDescription("Total aws_cloud_runtime_drift runs that re-derived the whole generation because the change signal was unreadable, labeled by the closed fallback reason (#10878 AC6)."),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSDriftIncrementalFallbackFull counter: %w", err)
	}

	inst.AWSDriftIncrementalAuditCorrections, err = meter.Int64Counter(
		"eshu_dp_aws_drift_incremental_audit_corrections_total",
		metric.WithDescription("Total admitted candidates a daily aws_cloud_runtime_drift audit found the delta run missed: full-minus-delta on correlation keys (#10878 AC3)."),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSDriftIncrementalAuditCorrections counter: %w", err)
	}

	inst.AWSDriftIncrementalAudits, err = meter.Int64Counter(
		"eshu_dp_aws_drift_incremental_audits_total",
		metric.WithDescription("Total daily aws_cloud_runtime_drift audit_due reconstructions, labeled by the closed outcome clean, correcting, or failed (#11032)."),
	)
	if err != nil {
		return nil, fmt.Errorf("register AWSDriftIncrementalAudits counter: %w", err)
	}

	inst.IaCReachabilityMaterializationDuration, err = meter.Float64Histogram(
		"eshu_dp_iac_reachability_materialization_duration_seconds",
		metric.WithDescription("Duration of corpus-wide IaC reachability materialization"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(backfillBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register IaCReachabilityMaterializationDuration histogram: %w", err)
	}

	inst.IaCReachabilityRows, err = meter.Int64Counter(
		"eshu_dp_iac_reachability_rows_total",
		metric.WithDescription("Total IaC reachability rows materialized by reachability outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IaCReachabilityRows counter: %w", err)
	}

	// Cross-repo resolution instruments
	crossRepoBuckets := []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}
	inst.CrossRepoResolutionDuration, err = meter.Float64Histogram(
		"eshu_dp_cross_repo_resolution_duration_seconds",
		metric.WithDescription("Duration of cross-repo relationship resolution per generation"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(crossRepoBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register CrossRepoResolutionDuration histogram: %w", err)
	}

	inst.CrossRepoEvidenceLoaded, err = meter.Int64Counter(
		"eshu_dp_cross_repo_evidence_loaded_total",
		metric.WithDescription("Total evidence facts loaded for cross-repo resolution"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CrossRepoEvidenceLoaded counter: %w", err)
	}

	inst.CrossRepoEdgesResolved, err = meter.Int64Counter(
		"eshu_dp_cross_repo_edges_resolved_total",
		metric.WithDescription("Total cross-repo edges resolved and routed by relationship type"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CrossRepoEdgesResolved counter: %w", err)
	}

	inst.CrossRepoEdgesDropped, err = meter.Int64Counter(
		"eshu_dp_cross_repo_edges_dropped_total",
		metric.WithDescription("Total cross-repo edges withheld by ownership reason and relationship type"),
	)
	if err != nil {
		return nil, fmt.Errorf("register CrossRepoEdgesDropped counter: %w", err)
	}

	inst.CrossRepoActivationFenced, err = meter.Int64Counter(
		"eshu_dp_cross_repo_activation_fenced_total",
		metric.WithDescription(
			"Total generations whose activation was fenced because durable graph-acceptance intents failed to commit",
		),
	)
	if err != nil {
		return nil, fmt.Errorf("register CrossRepoActivationFenced counter: %w", err)
	}

	inst.FluxCrossRepoURLResolution, err = meter.Int64Counter(
		"eshu_dp_flux_cross_repo_url_resolution_total",
		metric.WithDescription(
			"Total Flux GitRepository spec.url cross-repo resolution attempts by outcome (linked, unresolved, ambiguous, self)",
		),
	)
	if err != nil {
		return nil, fmt.Errorf("register FluxCrossRepoURLResolution counter: %w", err)
	}

	inst.CrossplanePackageResolution, err = meter.Int64Counter(
		"eshu_dp_crossplane_package_resolution_total",
		metric.WithDescription(
			"Total Crossplane package reference resolution attempts to a source repository by outcome (linked, unresolved, ambiguous, self)",
		),
	)
	if err != nil {
		return nil, fmt.Errorf("register CrossplanePackageResolution counter: %w", err)
	}

	inst.TerraformRemoteStateResolution, err = meter.Int64Counter(
		"eshu_dp_terraform_remote_state_resolution_total",
		metric.WithDescription(
			"Total terraform_remote_state read resolution attempts to an owning repository by direction (forward, reverse) and outcome (linked, ambiguous, unresolved)",
		),
	)
	if err != nil {
		return nil, fmt.Errorf("register TerraformRemoteStateResolution counter: %w", err)
	}

	inst.RelationshipGenerationRetractions, err = meter.Int64Counter(
		"eshu_dp_relationship_generation_retractions_total",
		metric.WithDescription(
			"Total rows and items a same-generation relationship rerun retracted, by kind (remote_state_evidence_deleted, remote_state_retract_skipped_stale_index, resolved_pruned, candidates_pruned, intents_pruned, retract_reopened)",
		),
	)
	if err != nil {
		return nil, fmt.Errorf("register RelationshipGenerationRetractions counter: %w", err)
	}

	inst.ArgoCDApplicationSetTemplateSource, err = meter.Int64Counter(
		"eshu_dp_argocd_applicationset_template_source_total",
		metric.WithDescription(
			"Total Argo CD ApplicationSet template sources resolved to a catalog repository by outcome "+
				"(deploy_source, template_source_self_reference, template_source_control_config, skipped_control_repo, skipped_templated_destination); "+
				"skipped_templated_destination is a per-matched-repository extra, not a partition",
		),
	)
	if err != nil {
		return nil, fmt.Errorf("register ArgoCDApplicationSetTemplateSource counter: %w", err)
	}

	inst.RepoDependencyGateDecisions, err = meter.Int64Counter(
		"eshu_dp_repo_dependency_gate_decisions_total",
		metric.WithDescription(
			"Total repo-dependency activation gate decisions labeled by bounded decision (bypassed, deferred_inactive, deferred_error). Increments per key resolved, never per prefetch batch.",
		),
	)
	if err != nil {
		return nil, fmt.Errorf("register RepoDependencyGateDecisions counter: %w", err)
	}

	inst.ContentEntityEmitted, err = meter.Int64Counter(
		"eshu_dp_content_entity_emitted_total",
		metric.WithDescription("Total content_entity facts streamed during collection, broken down by source_file_kind (code, package_manifest, config, other). Use to detect lockfile or config entity explosions without manual SQL."),
	)
	if err != nil {
		return nil, fmt.Errorf("register ContentEntityEmitted counter: %w", err)
	}

	bootstrapPhaseBuckets := []float64{1, 5, 15, 30, 60, 120, 300, 600, 1200, 1800, 3600}
	inst.BootstrapPipelinePhaseDuration, err = meter.Float64Histogram(
		"eshu_dp_bootstrap_pipeline_phase_seconds",
		metric.WithDescription("Wall time of each named bootstrap pipeline phase (collection, projection, relationship_backfill, iac_reachability, config_state_drift, content_index_finalization). Use to find the long pole in a full-corpus run."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(bootstrapPhaseBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register BootstrapPipelinePhaseDuration histogram: %w", err)
	}

	inst.SecretLinesBackfillBatches, err = meter.Int64Counter(
		"eshu_dp_secret_lines_backfill_batches_total",
		metric.WithDescription("Finalizer batches of the hardcoded-secret side table by outcome (committed, retried). Retried batches yielded to a concurrent content writer; zero committed while the state is building means the finalizer is stuck."),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecretLinesBackfillBatches counter: %w", err)
	}

	inst.SecretLinesBackfillFiles, err = meter.Int64Counter(
		"eshu_dp_secret_lines_backfill_files_total",
		metric.WithDescription("content_files rows the finalizer re-derived into the hardcoded-secret side table. Compare against the content_files row count to see finalizer progress."),
	)
	if err != nil {
		return nil, fmt.Errorf("register SecretLinesBackfillFiles counter: %w", err)
	}

	if err := registerSecretLinesRepairInstruments(meter, inst); err != nil {
		return nil, err
	}

	inst.HardcodedSecretReads, err = meter.Int64Counter(
		"eshu_dp_hardcoded_secret_reads_total",
		metric.WithDescription("Hardcoded-secret investigation reads by source (side_table, legacy_scan). legacy_scan means the side table was not published ready and the read paid the full content scan."),
	)
	if err != nil {
		return nil, fmt.Errorf("register HardcodedSecretReads counter: %w", err)
	}

	inst.ContentSearchUnscoped, err = meter.Int64Counter(
		"eshu_dp_content_search_unscoped_total",
		metric.WithDescription("Unscoped file- and entity-content searches by table (content_files, content_entities) and outcome (exact, exhausted, partial). partial means the work budget ended the search before the page was proven complete."),
	)
	if err != nil {
		return nil, fmt.Errorf("register ContentSearchUnscoped counter: %w", err)
	}

	inst.ContentSearchTailCancel, err = meter.Int64Counter(
		"eshu_dp_content_search_tail_cancel_total",
		metric.WithDescription("Trigram tails the server cancelled at their statement timeout inside an unscoped content search, by table."),
	)
	if err != nil {
		return nil, fmt.Errorf("register ContentSearchTailCancel counter: %w", err)
	}

	inst.ContentSearchStepCancel, err = meter.Int64Counter(
		"eshu_dp_content_search_step_cancel_total",
		metric.WithDescription("Key-ordered windows (probe and continuation steps) the server cancelled at their statement timeout inside an unscoped content search, by table. A cancelled window advances nothing."),
	)
	if err != nil {
		return nil, fmt.Errorf("register ContentSearchStepCancel counter: %w", err)
	}

	inst.ContentSearchNoProgress, err = meter.Int64Counter(
		"eshu_dp_content_search_no_progress_total",
		metric.WithDescription("Unscoped content searches, by table, that returned a partial result without advancing the cursor; resuming such a call repeats the identical request."),
	)
	if err != nil {
		return nil, fmt.Errorf("register ContentSearchNoProgress counter: %w", err)
	}

	contentSearchBuckets := []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
	inst.ContentSearchUnscopedDuration, err = meter.Float64Histogram(
		"eshu_dp_content_search_unscoped_duration_seconds",
		metric.WithDescription("SQL wall time of one unscoped content search, by table and outcome."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(contentSearchBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ContentSearchUnscopedDuration histogram: %w", err)
	}

	inst.ContentSearchUnscopedOverrun, err = meter.Float64Histogram(
		"eshu_dp_content_search_unscoped_overrun_seconds",
		metric.WithDescription("How far a cancelled statement ran past its own timeout in one unscoped content search, by table; 0 when none overran."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10),
	)
	if err != nil {
		return nil, fmt.Errorf("register ContentSearchUnscopedOverrun histogram: %w", err)
	}

	// Buckets span 10 ms to 30 s so the approach to the 30 s dispatch
	// deadline stays visible (#10606).
	scopedSearchBuckets := []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}
	inst.ContentSearchScoped, err = meter.Int64Counter(
		"eshu_dp_content_search_scoped_total",
		metric.WithDescription("Scoped file- and entity-content searches by operation, scope class (single, multi), pattern class (trigram, no_trigram, short, wildcard), and outcome (ok, error, context_deadline, context_canceled)."),
	)
	if err != nil {
		return nil, fmt.Errorf("register ContentSearchScoped counter: %w", err)
	}

	inst.ContentSearchScopedDuration, err = meter.Float64Histogram(
		"eshu_dp_content_search_scoped_duration_seconds",
		metric.WithDescription("SQL wall time of one scoped file- or entity-content search, by operation, scope class, pattern class, and outcome."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(scopedSearchBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register ContentSearchScopedDuration histogram: %w", err)
	}

	// Per-collector claimed-service run duration: wide enough for sub-second
	// lightweight collectors and 30-minute heavyweight git snapshots, with fine
	// resolution at the low end so fast no-op cycles are visible.
	claimRunBuckets := []float64{0.1, 0.5, 1, 5, 15, 30, 60, 120, 300, 600, 1200, 1800}
	inst.WorkflowClaimRunDuration, err = meter.Float64Histogram(
		"eshu_dp_workflow_claim_run_duration_seconds",
		metric.WithDescription("Wall time of one claimed-service processing cycle labeled by collector_kind, source_system, and outcome. Use to find the per-collector long pole in a full-corpus run."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(claimRunBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowClaimRunDuration histogram: %w", err)
	}

	inst.WorkflowClaimFactsEmitted, err = meter.Int64Counter(
		"eshu_dp_workflow_claim_facts_emitted_total",
		metric.WithDescription("Total facts emitted per claimed-service run, labeled by collector_kind and source_system. Recorded from CollectedGeneration.FactCount on successful commit only."),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowClaimFactsEmitted counter: %w", err)
	}

	// projector-ack-wait-seconds: shared with the ack-wait signal; remaining
	// lease is also a time-until-forced-expiry measure on the same scale.
	dispatchLeaseBuckets := []float64{1, 2.5, 5, 10, 30, 60, 120, 180, 300, 600}
	inst.WorkflowClaimDispatchLeaseRemaining, err = meter.Float64Histogram(
		"eshu_dp_workflow_claim_dispatch_lease_remaining_seconds",
		metric.WithDescription("Granted lease seconds remaining when a claimed-service run dispatches its satellite, labeled by collector_kind and source_system. Values near zero precede fail-closed deadline expiry (eshu-hq/eshu#9205)."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(dispatchLeaseBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register WorkflowClaimDispatchLeaseRemaining histogram: %w", err)
	}

	inst.ProducerGrantDecisions, err = meter.Int64Counter(
		"eshu_dp_component_producer_grant_decisions_total",
		metric.WithDescription("Producer-grant allow/deny decisions for core-owned fact kinds, labeled by decision, stage (install, readback, activation, emission), closed reason, and core fact_kind. Producer id is span/log only."),
	)
	if err != nil {
		return nil, fmt.Errorf("register ProducerGrantDecisions counter: %w", err)
	}

	pipelineOverlapBuckets := []float64{1, 5, 10, 30, 60, 120, 300, 600, 1800}
	inst.PipelineOverlapDuration, err = meter.Float64Histogram(
		"eshu_dp_pipeline_overlap_seconds",
		metric.WithDescription("Time both collector and projector ran concurrently during bootstrap"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(pipelineOverlapBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register PipelineOverlapDuration histogram: %w", err)
	}

	shutdownDurationBuckets := []float64{0.5, 1, 2.5, 5, 10, 30, 60}
	inst.APIShutdownDuration, err = meter.Float64Histogram(
		"eshu_dp_shutdown_duration_seconds",
		metric.WithDescription("API HTTP server graceful shutdown duration, from signal received to process exit"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(shutdownDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register APIShutdownDuration histogram: %w", err)
	}

	inst.StatusSnapshotReadDuration, err = meter.Float64Histogram(
		"eshu_dp_status_snapshot_read_duration_seconds",
		metric.WithDescription(
			"Duration of each status snapshot read, until the reader returns "+
				"(rows scanned and decoded), labeled by read (closed set of reader "+
				"names) and outcome (error for any query, scan, or decode failure).",
		),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10),
	)
	if err != nil {
		return nil, fmt.Errorf("register StatusSnapshotReadDuration histogram: %w", err)
	}

	inst.OIDCBearerValidationTotal, err = meter.Int64Counter(
		"eshu_dp_oidc_bearer_validation_total",
		metric.WithDescription(
			"IdP bearer-token (Authorization: Bearer <access_token>) validation "+
				"outcomes by bounded outcome: valid, expired, wrong_audience, "+
				"unknown_issuer, bad_signature, malformed, jwks_fetch_failure, "+
				"no_grants.",
		),
	)
	if err != nil {
		return nil, fmt.Errorf("register OIDCBearerValidationTotal counter: %w", err)
	}

	inst.CloudFormationPositionFallbacks, err = meter.Int64Counter(
		"eshu_dp_cloudformation_position_fallback_total",
		metric.WithDescription(
			"Total CloudFormation entities either format adapter's per-entity "+
				"position walk could not resolve — the YAML yaml.v3 Node.Line "+
				"walk (#5328) or the JSON ordered-entry walk (#5348) — by bounded "+
				"cloudformation_section and skip_reason.",
		),
	)
	if err != nil {
		return nil, fmt.Errorf("register CloudFormationPositionFallbacks counter: %w", err)
	}

	inst.IdentityCacheHitTotal, err = meter.Int64Counter(
		"eshu_dp_identity_cache_hit_total",
		metric.WithDescription("Total identity-fact cache hits"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IdentityCacheHitTotal counter: %w", err)
	}

	inst.IdentityCacheMissTotal, err = meter.Int64Counter(
		"eshu_dp_identity_cache_miss_total",
		metric.WithDescription("Total identity-fact cache misses (epoch changed → reload)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IdentityCacheMissTotal counter: %w", err)
	}

	inst.IdentityCacheReloadTotal, err = meter.Int64Counter(
		"eshu_dp_identity_cache_reload_total",
		metric.WithDescription("Total identity-fact load attempts, including the in-flight retry after an epoch move"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IdentityCacheReloadTotal counter: %w", err)
	}

	inst.IdentityCachePassthroughTotal, err = meter.Int64Counter(
		"eshu_dp_identity_cache_passthrough_total",
		metric.WithDescription("Total identity-fact loads that were not cached, by reason: cap_exceeded and size_unknown serve the consistent set uncached; epoch_moved and probe_error discard an unvalidated set"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IdentityCachePassthroughTotal counter: %w", err)
	}

	inst.IdentityCacheFlightWaiterTotal, err = meter.Int64Counter(
		"eshu_dp_identity_cache_flight_waiter_total",
		metric.WithDescription("Identity-fact callers that arrived during an in-flight load, by outcome: "+
			"shared (served the flight's rows), shared_error (served the flight's error), "+
			"stale_epoch (caller's epoch probe differs from the flight's start epoch; retried), "+
			"leader_canceled (flight leader gave up; retried), "+
			"torn_set (flight could not validate its set; retried), "+
			"gave_up_flights (caller waited out 3 flights; sustained churn), "+
			"gave_up_wall (caller waited one heartbeat interval; a slow flight); "+
			"both fail the item retryably after a final epoch probe finds no cache entry "+
			"for the current epoch (a give-up that waited runs its own probe; a caller "+
			"that arrives at the lead decision with its budget spent is covered by the "+
			"probe at the top of that same pass)"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IdentityCacheFlightWaiterTotal counter: %w", err)
	}

	inst.IdentityCacheLoadRetryTotal, err = meter.Int64Counter(
		"eshu_dp_identity_cache_load_retry_total",
		metric.WithDescription("Identity-fact loads discarded and repeated inside one flight because the epoch moved during the paged load"),
	)
	if err != nil {
		return nil, fmt.Errorf("register IdentityCacheLoadRetryTotal counter: %w", err)
	}

	inst.IdentityCacheReloadDuration, err = meter.Float64Histogram(
		"eshu_dp_identity_cache_reload_duration_seconds",
		metric.WithDescription("Duration of identity-fact cache reloads"),
		metric.WithUnit("s"),
		// A reload reads the full identity-fact set, so it runs longer than a claim.
		metric.WithExplicitBucketBoundaries(0.005, 0.025, 0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120),
	)
	if err != nil {
		return nil, fmt.Errorf("register IdentityCacheReloadDuration histogram: %w", err)
	}

	inst.IdentityCacheProbeDuration, err = meter.Float64Histogram(
		"eshu_dp_identity_cache_probe_duration_seconds",
		metric.WithDescription("Duration of identity-fact epoch probe queries"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(claimDurationBuckets...),
	)
	if err != nil {
		return nil, fmt.Errorf("register IdentityCacheProbeDuration histogram: %w", err)
	}

	return inst, nil
}

// RegisterObservableGauges registers observable gauge instruments with their
// callback functions. This is separate from NewInstruments because the observer
// implementations may not be available at instrument creation time.
func RegisterObservableGauges(
	inst *Instruments,
	meter metric.Meter,
	queueObs QueueObserver,
	workerObs WorkerObserver,
) error {
	if inst == nil {
		return errors.New("instruments must not be nil")
	}
	if meter == nil {
		return errors.New("meter is required for observable gauges")
	}

	var err error

	if queueObs != nil {
		inst.QueueDepth, err = meter.Int64ObservableGauge(
			"eshu_dp_queue_depth",
			metric.WithDescription("Current queue depth by queue and status"),
			metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
				depths, err := queueObs.QueueDepths(ctx)
				if err != nil {
					return err
				}
				for queue, statuses := range depths {
					for status, count := range statuses {
						o.Observe(
							count,
							metric.WithAttributes(
								attribute.String("queue", queue),
								attribute.String("status", status),
							),
						)
					}
				}
				return nil
			}),
		)
		if err != nil {
			return fmt.Errorf("register QueueDepth gauge: %w", err)
		}

		inst.QueueOldestAge, err = meter.Float64ObservableGauge(
			"eshu_dp_queue_oldest_age_seconds",
			metric.WithDescription("Age of oldest queue item in seconds"),
			metric.WithUnit("s"),
			metric.WithFloat64Callback(func(ctx context.Context, o metric.Float64Observer) error {
				ages, err := queueObs.QueueOldestAge(ctx)
				if err != nil {
					return err
				}
				for queue, age := range ages {
					o.Observe(
						age,
						metric.WithAttributes(
							attribute.String("queue", queue),
						),
					)
				}
				return nil
			}),
		)
		if err != nil {
			return fmt.Errorf("register QueueOldestAge gauge: %w", err)
		}

		if sourceObs, ok := queueObs.(SourceQueueObserver); ok {
			inst.SourceQueueDepth, err = meter.Int64ObservableGauge(
				"eshu_dp_queue_source_depth",
				metric.WithDescription("Current queue depth by queue, source system, and status"),
				metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
					depths, err := sourceObs.SourceQueueDepths(ctx)
					if err != nil {
						return err
					}
					for queue, sources := range depths {
						for sourceSystem, statuses := range sources {
							for status, count := range statuses {
								o.Observe(
									count,
									metric.WithAttributes(
										attribute.String("queue", queue),
										attribute.String(MetricDimensionSourceSystem, sourceSystem),
										attribute.String(MetricDimensionStatus, status),
									),
								)
							}
						}
					}
					return nil
				}),
			)
			if err != nil {
				return fmt.Errorf("register SourceQueueDepth gauge: %w", err)
			}

			inst.SourceQueueOldestAge, err = meter.Float64ObservableGauge(
				"eshu_dp_queue_source_oldest_age_seconds",
				metric.WithDescription("Age of oldest queue item in seconds by queue and source system"),
				metric.WithUnit("s"),
				metric.WithFloat64Callback(func(ctx context.Context, o metric.Float64Observer) error {
					ages, err := sourceObs.SourceQueueOldestAge(ctx)
					if err != nil {
						return err
					}
					for queue, sources := range ages {
						for sourceSystem, age := range sources {
							o.Observe(
								age,
								metric.WithAttributes(
									attribute.String("queue", queue),
									attribute.String(MetricDimensionSourceSystem, sourceSystem),
								),
							)
						}
					}
					return nil
				}),
			)
			if err != nil {
				return fmt.Errorf("register SourceQueueOldestAge gauge: %w", err)
			}
		}

		if claimObs, ok := queueObs.(ProjectorClaimInvariantObserver); ok {
			if err := registerProjectorClaimInvariantGauges(inst, meter, claimObs); err != nil {
				return err
			}
		}
		if markedObs, ok := queueObs.(ProjectorMarkedWriteObserver); ok {
			if err := registerProjectorMarkedWriteGauges(inst, meter, markedObs); err != nil {
				return err
			}
		}
		if expiredObs, ok := queueObs.(ReducerClaimedExpiredObserver); ok {
			if err := registerReducerClaimedExpiredGauges(inst, meter, expiredObs); err != nil {
				return err
			}
		}
		if orphanObs, ok := queueObs.(ReducerLeaseOrphanObserver); ok {
			if err := registerReducerLeaseOrphanGauges(inst, meter, orphanObs); err != nil {
				return err
			}
		}
		if requeueObs, ok := queueObs.(RequeueReasonObserver); ok {
			if err := registerRequeueReasonGauges(inst, meter, requeueObs); err != nil {
				return err
			}
		}
	}

	if workerObs != nil {
		inst.WorkerPoolActive, err = meter.Int64ObservableGauge(
			"eshu_dp_worker_pool_active",
			metric.WithDescription("Current active worker count per pool"),
			metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
				counts, err := workerObs.ActiveWorkers(ctx)
				if err != nil {
					return err
				}
				for pool, count := range counts {
					o.Observe(
						count,
						metric.WithAttributes(
							attribute.String("pool", pool),
						),
					)
				}
				return nil
			}),
		)
		if err != nil {
			return fmt.Errorf("register WorkerPoolActive gauge: %w", err)
		}
	}

	return nil
}

// registerProjectorClaimInvariantGauges registers the two unlabeled #7115
// projector claim invariant gauges backed by claimObs.
func registerProjectorClaimInvariantGauges(inst *Instruments, meter metric.Meter, claimObs ProjectorClaimInvariantObserver) error {
	var err error
	inst.ProjectorScopesMultipleLiveLeases, err = meter.Int64ObservableGauge(
		"eshu_dp_projector_scopes_multiple_live_leases",
		metric.WithDescription("Projector scopes holding more than one unexpired claimed or running lease; the invariant is zero"),
		metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
			count, err := claimObs.ProjectorScopesWithMultipleLiveLeases(ctx)
			if err != nil {
				return err
			}
			o.Observe(count)
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register ProjectorScopesMultipleLiveLeases gauge: %w", err)
	}
	inst.ProjectorScopesMissingClaimFence, err = meter.Int64ObservableGauge(
		"eshu_dp_projector_scopes_missing_claim_fence",
		metric.WithDescription("Projector scopes with claimable work but no claim fence row, which the claim cannot take; the invariant is zero"),
		metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
			count, err := claimObs.ProjectorScopesMissingClaimFence(ctx)
			if err != nil {
				return err
			}
			o.Observe(count)
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register ProjectorScopesMissingClaimFence gauge: %w", err)
	}
	return nil
}

// registerProjectorMarkedWriteGauges registers the unlabeled #7471 marked-write
// age gauge backed by markedObs.
func registerProjectorMarkedWriteGauges(inst *Instruments, meter metric.Meter, markedObs ProjectorMarkedWriteObserver) error {
	var err error
	inst.ProjectorMarkedWriteOldestAgeSeconds, err = meter.Float64ObservableGauge(
		"eshu_dp_projector_marked_write_oldest_age_seconds",
		metric.WithDescription("Age in seconds of the oldest set projection write marker on a non-terminal generation with open projector work; zero means no marked write is outstanding"),
		metric.WithFloat64Callback(func(ctx context.Context, o metric.Float64Observer) error {
			age, err := markedObs.ProjectorMarkedWriteOldestAge(ctx)
			if err != nil {
				return err
			}
			o.Observe(age)
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register ProjectorMarkedWriteOldestAgeSeconds gauge: %w", err)
	}
	return nil
}

// registerReducerClaimedExpiredGauges registers the #10865 reclaim-backlog
// count and oldest-age gauges backed by expiredObs.
func registerReducerClaimedExpiredGauges(inst *Instruments, meter metric.Meter, expiredObs ReducerClaimedExpiredObserver) error {
	var err error
	inst.ReducerClaimedExpired, err = meter.Int64ObservableGauge(
		"eshu_dp_reducer_claimed_expired",
		metric.WithDescription("Reducer work items sitting on an expired claimed or running lease; the reclaim backlog the claim floats first, zero when none is outstanding"),
		metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
			count, _, err := expiredObs.ReducerClaimedExpiredCounts(ctx)
			if err != nil {
				return err
			}
			o.Observe(count)
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register ReducerClaimedExpired gauge: %w", err)
	}
	inst.ReducerClaimedExpiredOldestAgeSeconds, err = meter.Float64ObservableGauge(
		"eshu_dp_reducer_claimed_expired_oldest_age_seconds",
		metric.WithDescription("Age in seconds of the oldest expired reducer claim lease; zero means no reclaim backlog is outstanding"),
		metric.WithUnit("s"),
		metric.WithFloat64Callback(func(ctx context.Context, o metric.Float64Observer) error {
			_, age, err := expiredObs.ReducerClaimedExpiredCounts(ctx)
			if err != nil {
				return err
			}
			o.Observe(age)
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register ReducerClaimedExpiredOldestAgeSeconds gauge: %w", err)
	}
	return nil
}

// RegisterReducerClaimedExpiredObservableGauges registers the #10865
// reclaim-backlog count and oldest-age gauges backed by expiredObs. The
// reducer serves it from the Postgres gauge snapshot refreshed in the
// background (cmd/reducer), so a scrape never queries Postgres and the
// count-and-age statement runs once per refresh interval, never per claim.
func RegisterReducerClaimedExpiredObservableGauges(inst *Instruments, meter metric.Meter, expiredObs ReducerClaimedExpiredObserver) error {
	if inst == nil {
		return fmt.Errorf("instruments are required")
	}
	if expiredObs == nil {
		return nil
	}
	return registerReducerClaimedExpiredGauges(inst, meter, expiredObs)
}

// registerReducerLeaseOrphanGauges registers the #11081 lease-orphan residue
// gauge backed by orphanObs.
func registerReducerLeaseOrphanGauges(inst *Instruments, meter metric.Meter, orphanObs ReducerLeaseOrphanObserver) error {
	var err error
	inst.ReducerLeaseOrphanRows, err = meter.Int64ObservableGauge(
		"eshu_dp_reducer_lease_orphan_rows",
		metric.WithDescription("Reducer lease-mirror rows with no matching live main row; sustained nonzero means a hold-end leaked its lease clear or version-skewed writers are still active, zero means no residue is outstanding"),
		metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
			count, err := orphanObs.ReducerLeaseOrphanRows(ctx)
			if err != nil {
				return err
			}
			o.Observe(count)
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register ReducerLeaseOrphanRows gauge: %w", err)
	}
	return nil
}

// RegisterReducerLeaseOrphanObservableGauges registers the #11081
// lease-orphan residue gauge backed by orphanObs. The reducer serves it from
// the Postgres gauge snapshot refreshed in the background (cmd/reducer), so
// a scrape never queries Postgres and the orphan count runs once per refresh
// interval, never per claim.
func RegisterReducerLeaseOrphanObservableGauges(inst *Instruments, meter metric.Meter, orphanObs ReducerLeaseOrphanObserver) error {
	if inst == nil {
		return fmt.Errorf("instruments are required")
	}
	if orphanObs == nil {
		return nil
	}
	return registerReducerLeaseOrphanGauges(inst, meter, orphanObs)
}

// RegisterCorpusFenceObservableGauges registers the #8247 completeness-fence
// gauges backed by fenceObs. A single RegisterCallback reads the snapshot
// once per scrape and observes all three gauges, keeping the trio on one
// refresh generation (the poison-liveness idiom). Production serves it from
// the Postgres gauge snapshot refreshed in the background (cmd/reducer), so
// a scrape never queries Postgres and the fence statement runs once per
// refresh interval, never per claim.
func RegisterCorpusFenceObservableGauges(inst *Instruments, meter metric.Meter, fenceObs CorpusFenceObserver) error {
	if inst == nil {
		return errors.New("instruments are required")
	}
	if meter == nil {
		return errors.New("meter is required")
	}
	if fenceObs == nil {
		return nil
	}

	var err error
	inst.CorpusFenceHolders, err = meter.Int64ObservableGauge(
		"eshu_dp_corpus_fence_holders",
		metric.WithDescription("Active scopes holding the global relationship completeness fence (retired-or-pending current relationship generation, or none yet with live resolution work); zero means the fence is open"),
	)
	if err != nil {
		return fmt.Errorf("register CorpusFenceHolders gauge: %w", err)
	}
	inst.CorpusFenceDeferredConsumers, err = meter.Int64ObservableGauge(
		"eshu_dp_corpus_fence_deferred_consumers",
		metric.WithDescription("Correlation consumers deferred on relationship-resolution readiness, by domain (retrying rows in the consumers' non-counting resolution-not-ready classes; includes consumers waiting on their own relationship generation, not only the global fence)"),
	)
	if err != nil {
		return fmt.Errorf("register CorpusFenceDeferredConsumers gauge: %w", err)
	}
	inst.CorpusFenceOldestDeferredAgeSeconds, err = meter.Float64ObservableGauge(
		"eshu_dp_corpus_fence_oldest_deferred_age_seconds",
		metric.WithDescription("Age in seconds of the oldest consumer deferred on relationship-resolution readiness, by domain; includes consumers waiting on their own relationship generation, not only the global fence; absent when no consumer of the domain is deferred"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return fmt.Errorf("register CorpusFenceOldestDeferredAgeSeconds gauge: %w", err)
	}
	if _, err = meter.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		holders, deferred, oldest, err := fenceObs.CorpusFenceCounts(ctx)
		if err != nil {
			return err
		}
		o.ObserveInt64(inst.CorpusFenceHolders, holders)
		for domain, count := range deferred {
			o.ObserveInt64(inst.CorpusFenceDeferredConsumers, count, metric.WithAttributes(attribute.String(MetricDimensionDomain, domain)))
		}
		for domain, age := range oldest {
			o.ObserveFloat64(inst.CorpusFenceOldestDeferredAgeSeconds, age, metric.WithAttributes(attribute.String(MetricDimensionDomain, domain)))
		}
		return nil
	}, inst.CorpusFenceHolders, inst.CorpusFenceDeferredConsumers, inst.CorpusFenceOldestDeferredAgeSeconds); err != nil {
		return fmt.Errorf("register corpus fence gauge callback: %w", err)
	}
	return nil
}

// RegisterAcceptanceObservableGauges registers acceptance-specific observable
// gauges backed by the supplied observer.
func RegisterAcceptanceObservableGauges(inst *Instruments, meter metric.Meter, acceptanceObs AcceptanceObserver) error {
	if inst == nil {
		return errors.New("instruments are required")
	}
	if meter == nil {
		return errors.New("meter is required")
	}
	if acceptanceObs == nil {
		return nil
	}

	var err error
	inst.SharedAcceptanceRows, err = meter.Int64ObservableGauge(
		"eshu_dp_shared_acceptance_rows",
		metric.WithDescription("Current durable shared acceptance row count"),
		metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
			rows, err := acceptanceObs.AcceptanceRowCount(ctx)
			if err != nil {
				return err
			}
			o.Observe(rows)
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register SharedAcceptanceRows gauge: %w", err)
	}

	return nil
}

// RegisterGraphOrphanObservableGauge registers the graph orphan count gauge.
func RegisterGraphOrphanObservableGauge(inst *Instruments, meter metric.Meter, observer GraphOrphanObserver) error {
	if inst == nil {
		return errors.New("instruments are required")
	}
	if meter == nil {
		return errors.New("meter is required")
	}
	if observer == nil {
		return nil
	}

	var err error
	inst.GraphOrphanNodes, err = meter.Int64ObservableGauge(
		"eshu_dp_graph_orphan_nodes",
		metric.WithDescription("Current bounded zero-relationship graph node count by closed node label"),
		metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
			counts, err := observer.GraphOrphanNodeCounts(ctx)
			if err != nil {
				return err
			}
			for label, count := range counts {
				o.Observe(count, metric.WithAttributes(
					attribute.String(MetricDimensionNodeLabel, label),
				))
			}
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register GraphOrphanNodes gauge: %w", err)
	}
	return nil
}

// RegisterActiveGenerationAgeObservableGauge registers the active-generation
// age-bucket gauge. The callback runs read-only on the meter collection
// goroutine and is a no-op when observer is nil so binaries without a liveness
// store skip it. The "stuck" bucket doubles as the wedged-generation alarm
// signal: a non-zero value means active generations are eligible for recovery.
// The "draining" bucket counts generations the recovery sweep skips because a
// blocking domain queue completed work inside the progress window.
func RegisterActiveGenerationAgeObservableGauge(inst *Instruments, meter metric.Meter, observer ActiveGenerationAgeObserver) error {
	if inst == nil {
		return errors.New("instruments are required")
	}
	if meter == nil {
		return errors.New("meter is required")
	}
	if observer == nil {
		return nil
	}

	var err error
	inst.ActiveGenerationsByAge, err = meter.Int64ObservableGauge(
		"eshu_dp_active_generations",
		metric.WithDescription("Current active scope generation count by closed activation-age bucket (fresh, aging, draining, stuck)"),
		metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
			counts, err := observer.ActiveGenerationsByAge(ctx)
			if err != nil {
				return err
			}
			for bucket, count := range counts {
				o.Observe(count, metric.WithAttributes(
					attribute.String(MetricDimensionAgeBucket, bucket),
				))
			}
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register ActiveGenerationsByAge gauge: %w", err)
	}
	return nil
}

// RegisterPoisonLivenessObservableGauges registers the dead-letter/poison-class
// gauges (#4740). The callbacks run read-only on the meter collection goroutine
// and are a no-op when observer is nil so binaries without a poison-liveness
// store skip them. A non-zero PoisonDeadLetterScopes/Items is the alarm signal
// that a scope has permanently wedged: dead_letter is terminal and unclaimable,
// and the generation-liveness sweep does not reach it because the scope has no
// ACTIVE generation at all.
func RegisterPoisonLivenessObservableGauges(inst *Instruments, meter metric.Meter, observer PoisonLivenessObserver) error {
	if inst == nil {
		return errors.New("instruments are required")
	}
	if meter == nil {
		return errors.New("meter is required")
	}
	if observer == nil {
		return nil
	}

	var err error
	inst.PoisonDeadLetterScopes, err = meter.Int64ObservableGauge(
		"eshu_dp_poison_dead_letter_scopes",
		metric.WithDescription("Current count of distinct scopes stuck in the dead-letter/poison class (dead_letter with no newer generation)"),
	)
	if err != nil {
		return fmt.Errorf("register PoisonDeadLetterScopes gauge: %w", err)
	}

	inst.PoisonDeadLetterItems, err = meter.Int64ObservableGauge(
		"eshu_dp_poison_dead_letter_items",
		metric.WithDescription("Current count of fact_work_items rows stuck in the dead-letter/poison class (dead_letter with no newer generation)"),
	)
	if err != nil {
		return fmt.Errorf("register PoisonDeadLetterItems gauge: %w", err)
	}

	inst.PoisonDeadLetterOldestAgeSeconds, err = meter.Float64ObservableGauge(
		"eshu_dp_poison_dead_letter_oldest_age_seconds",
		metric.WithDescription("Age in seconds of the oldest dead-letter/poison-class item, zero when the class is empty"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return fmt.Errorf("register PoisonDeadLetterOldestAgeSeconds gauge: %w", err)
	}

	// Single callback across all three gauges so one meter scrape runs the
	// poison-count query once (not once per gauge), matching the "one query per
	// snapshot" idiom of the sibling active-generation gauge.
	if _, err = meter.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		scopes, items, oldestAgeSeconds, err := observer.PoisonDeadLetterCounts(ctx)
		if err != nil {
			return err
		}
		o.ObserveInt64(inst.PoisonDeadLetterScopes, scopes)
		o.ObserveInt64(inst.PoisonDeadLetterItems, items)
		o.ObserveFloat64(inst.PoisonDeadLetterOldestAgeSeconds, oldestAgeSeconds)
		return nil
	}, inst.PoisonDeadLetterScopes, inst.PoisonDeadLetterItems, inst.PoisonDeadLetterOldestAgeSeconds); err != nil {
		return fmt.Errorf("register poison liveness gauge callback: %w", err)
	}
	return nil
}

// RegisterWorkflowFamilyQueueDepthObservableGauge registers the per-family
// claim-aware collector queue-depth gauge. The callback runs read-only on the
// meter collection goroutine. It is a no-op when observer is nil so binaries
// without a workflow control store skip it.
func RegisterWorkflowFamilyQueueDepthObservableGauge(inst *Instruments, meter metric.Meter, observer WorkflowFamilyQueueDepthObserver) error {
	if inst == nil {
		return errors.New("instruments are required")
	}
	if meter == nil {
		return errors.New("meter is required")
	}
	if observer == nil {
		return nil
	}

	var err error
	inst.WorkflowFamilyQueueDepth, err = meter.Int64ObservableGauge(
		"eshu_dp_workflow_family_queue_depth",
		metric.WithDescription("Outstanding claim-aware collector work-item count by collector_kind, source_system, and status"),
		metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
			depths, err := observer.WorkflowFamilyQueueDepths(ctx)
			if err != nil {
				return err
			}
			for collectorKind, sources := range depths {
				for sourceSystem, statuses := range sources {
					for status, count := range statuses {
						o.Observe(count, metric.WithAttributes(
							AttrCollectorKind(collectorKind),
							AttrSourceSystem(sourceSystem),
							AttrStatus(status),
						))
					}
				}
			}
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register WorkflowFamilyQueueDepth gauge: %w", err)
	}
	return nil
}

// RegisterWorkflowFairnessKeyDepthObservableGauges registers the per-key
// pending-depth gauge and the distinct-key-count gauge from one observer
// callback, so one Postgres read feeds both series. The callback runs
// read-only on the meter collection goroutine. It is a no-op when observer
// is nil so binaries without a workflow control store skip it. The depth
// gauge carries at most WorkflowFairnessTopKeys key series per collector
// family; the observer enforces that bound in SQL.
func RegisterWorkflowFairnessKeyDepthObservableGauges(inst *Instruments, meter metric.Meter, observer WorkflowFairnessKeyDepthObserver) error {
	if inst == nil {
		return errors.New("instruments are required")
	}
	if meter == nil {
		return errors.New("meter is required")
	}
	if observer == nil {
		return nil
	}

	var err error
	inst.WorkflowFairnessKeyDepth, err = meter.Int64ObservableGauge(
		"eshu_dp_workflow_fairness_key_depth",
		metric.WithDescription("Pending workflow work-item depth for the top fairness keys per collector family"),
		metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
			depths, err := observer.WorkflowFairnessKeyDepths(ctx)
			if err != nil {
				return err
			}
			for collectorKind, instances := range depths {
				for instanceID, family := range instances {
					top := family.Top
					if len(top) > WorkflowFairnessTopKeys {
						top = top[:WorkflowFairnessTopKeys]
					}
					for _, key := range top {
						o.Observe(key.Pending, metric.WithAttributes(
							AttrCollectorKind(collectorKind),
							AttrCollectorInstanceID(instanceID),
							AttrFairnessKey(key.Key),
						))
					}
				}
			}
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register WorkflowFairnessKeyDepth gauge: %w", err)
	}
	inst.WorkflowFairnessKeyCount, err = meter.Int64ObservableGauge(
		"eshu_dp_workflow_fairness_key_count",
		metric.WithDescription("Distinct pending fairness-key count per collector family"),
		metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
			depths, err := observer.WorkflowFairnessKeyDepths(ctx)
			if err != nil {
				return err
			}
			for collectorKind, instances := range depths {
				for instanceID, family := range instances {
					o.Observe(family.DistinctKeys, metric.WithAttributes(
						AttrCollectorKind(collectorKind),
						AttrCollectorInstanceID(instanceID),
					))
				}
			}
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register WorkflowFairnessKeyCount gauge: %w", err)
	}
	return nil
}

// RegisterAWSClaimConcurrencyGauge registers the AWS active-claim gauge.
func RegisterAWSClaimConcurrencyGauge(
	inst *Instruments,
	meter metric.Meter,
	observer AWSClaimConcurrencyObserver,
) error {
	if inst == nil {
		return errors.New("instruments are required")
	}
	if meter == nil {
		return errors.New("meter is required")
	}
	if observer == nil {
		return nil
	}

	var err error
	inst.AWSClaimConcurrency, err = meter.Int64ObservableGauge(
		"eshu_dp_aws_claim_concurrency",
		metric.WithDescription("Current active AWS collector claims by account"),
		metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
			counts, err := observer.AWSClaimConcurrency(ctx)
			if err != nil {
				return err
			}
			for account, count := range counts {
				o.Observe(count, metric.WithAttributes(AttrAccount(account)))
			}
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register AWSClaimConcurrency gauge: %w", err)
	}
	return nil
}

// AttrScopeID returns a scope_id attribute for metric recording.
func AttrScopeID(v string) attribute.KeyValue {
	return attribute.String(LogKeyScopeID, v)
}

// AttrScopeKind returns a scope_kind attribute for metric recording.
func AttrScopeKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionScopeKind, v)
}

// AttrSource returns a source attribute for metric recording.
func AttrSource(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionSource, v)
}

// AttrSourceClass returns a source_class attribute for metric recording.
func AttrSourceClass(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionSourceClass, v)
}

// AttrSourceSystem returns a source_system attribute for metric recording.
func AttrSourceSystem(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionSourceSystem, v)
}

// AttrFieldClass returns a field_class attribute for redaction metrics. Callers
// MUST pass a bounded FieldClass* value naming the redacted field shape, never
// the redacted content.
func AttrFieldClass(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionFieldClass, v)
}

// AttrGenerationID returns a generation_id attribute for span or structured log
// recording. generation_id is NOT a metric dimension label (removed per #3943);
// use bounded alternatives like scope_kind for metric labels.
func AttrGenerationID(v string) attribute.KeyValue {
	return attribute.String(LogKeyGenerationID, v)
}

// AttrCollectorKind returns a collector_kind attribute for metric recording.
func AttrCollectorKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionCollectorKind, v)
}

// AttrCollectorInstanceID returns a collector_instance_id attribute for
// metric recording. Callers MUST pass an operator-configured instance id,
// never a row-derived identifier.
func AttrCollectorInstanceID(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionCollectorInstanceID, v)
}

// AttrClaimPriority returns a claim_priority attribute for metric recording.
// Callers MUST pass the scheduler target-class rank (0-4), never a raw
// target class string or row data.
func AttrClaimPriority(v int) attribute.KeyValue {
	return attribute.Int(MetricDimensionClaimPriority, v)
}

// AttrFairnessKey returns a fairness_key attribute for span or structured
// log recording. It is NOT a general metric label: raw keys embed account
// and provider identifiers. The bounded top-N depth gauge is the only
// metric that carries key values, capped at WorkflowFairnessTopKeys series
// per collector family at the emission site.
func AttrFairnessKey(v string) attribute.KeyValue {
	return attribute.String(LogKeyFairnessKey, v)
}

// AttrAnalyzer returns an analyzer attribute for scanner-worker metrics.
func AttrAnalyzer(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionAnalyzer, v)
}

// AttrTargetKind returns a target_kind attribute for scanner-worker metrics.
func AttrTargetKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionTargetKind, v)
}

// AttrLimitKind returns a limit_kind attribute for scanner-worker metrics.
func AttrLimitKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionLimitKind, v)
}

// AttrPacingSignal returns a pacing_signal attribute for claim-pacing
// metric recording (#8470). Callers MUST pass a closed
// workflow.ClaimPacingSignal value ("domain" or "global"), never raw depth
// numbers, thresholds, or timestamps.
func AttrPacingSignal(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionPacingSignal, v)
}

// AttrDomain returns a domain attribute for metric recording.
func AttrDomain(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionDomain, v)
}

type repositoryCatalogDomainKey struct{}

// ContextWithRepositoryCatalogDomain returns a context that names the reducer
// domain loading the cross-scope repository catalog. The fact store reads it
// to label eshu_dp_repository_catalog_load_* and folds any value outside its
// closed consumer set to "unknown" (#9567).
func ContextWithRepositoryCatalogDomain(ctx context.Context, domain string) context.Context {
	return context.WithValue(ctx, repositoryCatalogDomainKey{}, domain)
}

// RepositoryCatalogDomain returns the domain set by
// ContextWithRepositoryCatalogDomain, or an empty string when none was set.
func RepositoryCatalogDomain(ctx context.Context) string {
	domain, _ := ctx.Value(repositoryCatalogDomainKey{}).(string)
	return domain
}

// AttrExecutionMode returns an execution_mode attribute for shared-edge
// write metrics. The value is a closed set — "group" for atomic grouped
// execution, "artifact-sequential" for the post-commit evidence-artifact
// phase — so the grouped-write instruments keep covering the whole
// repo_dependency write instead of silently dropping the artifact phase
// (#6184 owner finding on PR #6730).
func AttrExecutionMode(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionExecutionMode, v)
}

// AttrPartitionKey returns a partition_key attribute for metric recording.
func AttrPartitionKey(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionPartitionKey, v)
}

// AttrPartitionID returns a partition_id attribute for per-(domain, partition)
// shared-projection histograms. The value is the 0-based partition slot, which
// is bounded by ESHU_SHARED_PROJECTION_PARTITION_COUNT (operator-configured,
// ≤64 by convention). Never use raw intent, scope, or generation identifiers
// here.
func AttrPartitionID(v int) attribute.KeyValue {
	return attribute.Int(MetricDimensionPartitionID, v)
}

// AttrRunner returns a runner attribute for metric recording.
func AttrRunner(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionRunner, v)
}

// AttrLookupResult returns a lookup_result attribute for metric recording.
func AttrLookupResult(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionLookupResult, v)
}

// AttrErrorType returns an error_type attribute for metric recording.
func AttrErrorType(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionErrorType, v)
}

// AttrRepoSizeTier returns a repo_size_tier attribute for metric recording.
func AttrRepoSizeTier(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionRepoSizeTier, v)
}

// AttrSkipReason returns a skip_reason attribute for discovery skip metrics.
func AttrSkipReason(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionSkipReason, v)
}

// AttrNodeType returns a node_type attribute for canonical write metrics.
func AttrNodeType(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionNodeType, v)
}

// AttrEdgeType returns an edge_type attribute for canonical write metrics.
func AttrEdgeType(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionEdgeType, v)
}

// AttrRelationshipType returns a relationship_type attribute for the AWS
// relationship edge projection counter.
func AttrRelationshipType(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionRelationshipType, v)
}

// AttrJoinMode returns a join_mode attribute for the AWS relationship edge
// projection counter (arn / bare_id / correlation_anchor / unresolved).
func AttrJoinMode(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionJoinMode, v)
}

// AttrOwnershipFamily returns a family attribute shared by two graphowner
// signal groups: the #5007 cross-scope ownership contention counter
// (cloud_resource / ec2_instance / kubernetes_workload) and the #5101
// lock-only gate locked-rows counter and lock-wait histogram (rds_posture /
// ec2_internet_exposure / ec2_block_device_kms_posture / s3_internet_exposure
// / ec2_instance_identity / indirect_exposure / cloudflare_node_properties). See MetricDimensionOwnershipFamily.
func AttrOwnershipFamily(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionOwnershipFamily, v)
}

// AttrCoverageSignal returns a coverage_signal attribute for the observability
// coverage correlation counter (alarm / composite_alarm / dashboard / log_group
// / trace_sampling).
func AttrCoverageSignal(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionCoverageSignal, v)
}

// AttrResolutionMode returns a resolution_mode attribute for the observability
// coverage COVERS edge projection counter (arn / bare_id / correlation_anchor).
func AttrResolutionMode(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionResolutionMode, v)
}

// AttrPrincipalKind returns a principal_kind attribute for the IAM CAN_ASSUME
// edge projection counter (role / user).
func AttrPrincipalKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionPrincipalKind, v)
}

// AttrEndpointKind returns an endpoint_kind attribute for the security-group
// endpoint node materialization counter (cidr_block / prefix_list).
func AttrEndpointKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionEndpointKind, v)
}

// AttrDriftKind returns a drift_kind attribute for drift-classification
// counters such as the live Kubernetes correlation counter (in_sync /
// image_drift / missing_source / stale_source / unknown).
func AttrDriftKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionDriftKind, v)
}

// AttrWritePhase returns a write_phase attribute for canonical phase metrics.
func AttrWritePhase(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionWritePhase, v)
}

// Closed bounded outcome values for ConfigStateDriftRepoReopenOutcomes (#12217).
const (
	ConfigStateDriftRepoReopenOutcomeNonTFSkip        = "non_tf_skip"
	ConfigStateDriftRepoReopenOutcomeNonTFCleared     = "non_tf_cleared"
	ConfigStateDriftRepoReopenOutcomeUnchanged        = "unchanged"
	ConfigStateDriftRepoReopenOutcomeReopened         = "reopened"
	ConfigStateDriftRepoReopenOutcomeNoActiveTargets  = "no_active_targets"
	ConfigStateDriftRepoReopenOutcomeAmbiguousSkipped = "ambiguous_skipped"
	ConfigStateDriftRepoReopenOutcomeUnownedSkipped   = "unowned_skipped"
	ConfigStateDriftRepoReopenOutcomeSuperseded       = "superseded"
	ConfigStateDriftRepoReopenOutcomeError            = "error"
)

// RecordConfigStateDriftRepoReopenOutcome records one repository-activation
// config_state_drift reopen outcome sample under the bounded outcome label.
func RecordConfigStateDriftRepoReopenOutcome(ctx context.Context, inst *Instruments, outcome string) {
	if inst == nil || inst.ConfigStateDriftRepoReopenOutcomes == nil {
		return
	}
	inst.ConfigStateDriftRepoReopenOutcomes.Add(ctx, 1, metric.WithAttributes(AttrOutcome(outcome)))
}

// AttrOutcome returns an outcome attribute for metric recording.
func AttrOutcome(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionOutcome, v)
}

// AttrStatement returns a statement attribute for metric recording. Callers
// MUST pass a bounded SupplyChainImpactWriteTxStatement* value naming the
// write-transaction statement group, never raw SQL.
func AttrStatement(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionStatement, v)
}

// AttrTable returns a table attribute naming the content table an unscoped
// search walked (content_files or content_entities).
func AttrTable(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionTable, v)
}

// AttrRead returns a read attribute naming the status snapshot reader.
func AttrRead(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionRead, v)
}

// AttrNodeLabel returns a node_label attribute naming a closed-set graph label.
func AttrNodeLabel(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionNodeLabel, v)
}

// AttrProperty returns a property attribute naming a closed-set graph property.
func AttrProperty(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionProperty, v)
}

// AttrGuardrail returns a guardrail attribute for metric recording.
func AttrGuardrail(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionGuardrail, v)
}

// AttrPolicyID returns a policy_id attribute for bounded policy counters.
func AttrPolicyID(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionPolicyID, v)
}

// AttrEvidenceClass returns an evidence_class attribute for search and
// evaluation metrics. The value must be a bounded evidence family.
func AttrEvidenceClass(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionEvidenceClass, v)
}

// AttrBackendKind returns a backend_kind attribute for metric recording.
func AttrBackendKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionBackendKind, v)
}

// AttrConfidence returns a confidence attribute for reducer read-model metrics.
func AttrConfidence(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionConfidence, v)
}

// AttrRiskType returns a risk_type attribute for posture-observation metrics.
func AttrRiskType(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionRiskType, v)
}

// AttrSeverity returns a severity attribute for posture-observation metrics.
func AttrSeverity(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionSeverity, v)
}

// AttrResult returns a result attribute for metric recording.
func AttrResult(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionResult, v)
}

// AttrReason returns a reason attribute for metric recording.
func AttrReason(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionReason, v)
}

// Closed reason values of eshu_dp_reducer_batch_claim_drops_total (#10565
// box 6). A candidate leaves the funnel under exactly one reason, in fence
// order: the readiness gate, the conflict-key representative fence, the
// projector-drain and semantic admission gates, the live-lease fence, the
// batch-limit trim, and the lock-time race.
const (
	// BatchClaimDropNotReady is a candidate failing the readiness gate.
	BatchClaimDropNotReady = "not_ready"
	// BatchClaimDropNotRepresentative is a ready candidate shadowed by its
	// conflict key's representative (same_rn != 1).
	BatchClaimDropNotRepresentative = "not_representative"
	// BatchClaimDropProjectorDrain is a representative gated on projector
	// drain for its scope.
	BatchClaimDropProjectorDrain = "projector_drain"
	// BatchClaimDropSemanticCap is a representative gated on a semantic
	// admission cap.
	BatchClaimDropSemanticCap = "semantic_cap"
	// BatchClaimDropLiveLeaseFence is a representative fenced by a live
	// claimed/running holder on its conflict key.
	BatchClaimDropLiveLeaseFence = "live_lease_fence"
	// BatchClaimDropOverLimit is retained in the closed reason set (#10565),
	// no longer emitted asynchronously without a batch limit (#12919).
	BatchClaimDropOverLimit = "over_limit"
	// BatchClaimDropLockLost is retained in the closed reason set (#10565),
	// no longer emitted asynchronously without an admitted batch (#12919).
	BatchClaimDropLockLost = "lock_lost"
)

// Closed claim_mode values of eshu_dp_reducer_claim_live_lease_conflicts_total
// (#11081). The deferring claim runs under exactly one mode: the batch claim
// path or the single claim path.
const (
	// LiveLeaseConflictClaimModeBatch is a ReducerQueue.ClaimBatch deferral.
	LiveLeaseConflictClaimModeBatch = "batch"
	// LiveLeaseConflictClaimModeSingle is a ReducerQueue.Claim deferral.
	LiveLeaseConflictClaimModeSingle = "single"
)

// LiveLeaseConflictClaimModes pins the closed claim_mode set above. Adding a
// mode here without a deferring claim path (or vice versa) must fail loudly.
func LiveLeaseConflictClaimModes() []string {
	return []string{
		LiveLeaseConflictClaimModeBatch,
		LiveLeaseConflictClaimModeSingle,
	}
}

// Closed constraint values of eshu_dp_reducer_claim_live_lease_conflicts_total
// (#11081). The rejecting unique index is exactly one of the main-table
// live-lease fence or its lease-mirror twin.
const (
	// LiveLeaseConflictConstraintMain is the main-table live-lease index
	// (fact_work_items_reducer_live_lease_uniq): genuine contention.
	LiveLeaseConflictConstraintMain = "main"
	// LiveLeaseConflictConstraintMirror is the lease-mirror index
	// (fact_work_item_leases_live_lease_uniq): leftover residue or a
	// same-key race through version-skewed writers.
	LiveLeaseConflictConstraintMirror = "mirror"
)

// LiveLeaseConflictConstraints pins the closed constraint set above.
func LiveLeaseConflictConstraints() []string {
	return []string{
		LiveLeaseConflictConstraintMain,
		LiveLeaseConflictConstraintMirror,
	}
}

// AttrClaimMode returns a claim_mode attribute for metric recording.
func AttrClaimMode(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionClaimMode, v)
}

// AttrConstraint returns a constraint attribute for metric recording.
func AttrConstraint(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionConstraint, v)
}

// Closed outcome values of eshu_dp_reducer_batch_claim_reserved_slot_total
// (#10581). A non-empty batch claim lands under exactly one outcome: the
// reserved search-doc slot engaged (the batch admitted at least one
// eshu_search_document row) or it fell back (the batch admitted none —
// either no search-doc row was ready or the queue held none). Empty batches
// record nothing.
const (
	// ReservedSlotOutcomeUsed is a batch that admitted at least one
	// eshu_search_document row through the #10568 reserved slot.
	ReservedSlotOutcomeUsed = "reserved_used"
	// ReservedSlotOutcomeFallback is a non-empty batch that admitted no
	// eshu_search_document row: the reserved slot fell back to the rest
	// arm (no ready search-doc row or none in the queue).
	ReservedSlotOutcomeFallback = "fallback"
)

// ReservedSlotClaimOutcomes returns a copy of the closed reserved-slot
// outcome set.
func ReservedSlotClaimOutcomes() []string {
	return []string{
		ReservedSlotOutcomeUsed,
		ReservedSlotOutcomeFallback,
	}
}

// BatchClaimDropReasons returns a copy of the closed batch-claim drop reason
// set, in fence order.
func BatchClaimDropReasons() []string {
	return []string{
		BatchClaimDropNotReady,
		BatchClaimDropNotRepresentative,
		BatchClaimDropProjectorDrain,
		BatchClaimDropSemanticCap,
		BatchClaimDropLiveLeaseFence,
		BatchClaimDropOverLimit,
		BatchClaimDropLockLost,
	}
}

// AttrBranch returns a branch attribute for the supply-chain impact
// active-evidence statement instruments (#8880).
func AttrBranch(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionBranch, v)
}

// AttrQuotaKind returns a quota_kind attribute for claim-quota metrics.
// The value must come from the closed contract.QuotaKind* set so the
// label space stays bounded.
func AttrQuotaKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionQuotaKind, v)
}

// AttrMCPMethod returns an mcp_method attribute for
// eshu_dp_mcp_transport_auth_denied_total. v must be a bounded JSON-RPC
// method name or one of "sse", "other", "unknown".
func AttrMCPMethod(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionMCPMethod, v)
}

// AttrMCPTransportAuthDenyReason returns the reason attribute for
// eshu_dp_mcp_transport_auth_denied_total. It emits the same "reason" wire
// label AttrReason does, and exists as its own helper because this counter's
// vocabulary is closed and documented on
// MetricDimensionMCPTransportAuthDenyReason: v must be "unauthenticated",
// "session_principal_mismatch", or "route_policy". Going through this helper
// rather than the general reason attribute means a reader who follows the
// contract constant lands on the producer.
func AttrMCPTransportAuthDenyReason(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionMCPTransportAuthDenyReason, v)
}

// AttrKind returns a kind attribute for metric recording.
func AttrKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionKind, v)
}

// AttrAction returns an action attribute for metric recording.
func AttrAction(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionAction, v)
}

// AuthPathNotApplicable is the auth_path value for a producer of
// eshu_dp_gcp_freshness_events_total that is not the hop that authenticated
// the provider's push: the coordinator's handoff loop (no request to
// authenticate) and the webhook intake host, whose caller is the satellite
// presenting the intake bearer, not the provider (#9814). Only the in-tree
// webhook listener observes the provider auth and stamps "shared_token",
// "oidc", or "none".
const AuthPathNotApplicable = "n/a"

// AttrAuthPath returns an auth_path attribute for eshu_dp_gcp_freshness_events_total
// producers. v must be one of "shared_token", "oidc", "none", or
// AuthPathNotApplicable — every producer of that counter must set this
// attribute so all series share one label set.
func AttrAuthPath(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionAuthPath, v)
}

// AttrProvider returns a provider attribute for metric recording.
func AttrProvider(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionProvider, v)
}

// AttrProviderKind returns a provider_kind attribute for metric recording.
func AttrProviderKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionProviderKind, v)
}

// AttrProviderProfileClass returns a provider_profile_class attribute for
// semantic extraction metric recording.
func AttrProviderProfileClass(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionProviderProfileClass, v)
}

// AttrEventKind returns an event_kind attribute for webhook listener metrics.
func AttrEventKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionEventKind, v)
}

// AttrDecision returns a bounded-decision attribute for metric recording
// (webhook listener, repo-dependency activation gate, and other
// decision-classification call sites).
func AttrDecision(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionDecision, v)
}

// AttrStatus returns a status attribute for metric recording.
func AttrStatus(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionStatus, v)
}

// AttrFailureClass returns a failure_class attribute for metric recording.
func AttrFailureClass(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionFailureClass, v)
}

// Advisory-group watermark-wait attempt buckets for the attempt dimension.
// The set is closed: raw attempt numbers never reach a label.
const (
	// AttemptBucketFirst is a verdict produced on the first attempt.
	AttemptBucketFirst = "1"
	// AttemptBucketSecond is a verdict produced on the second attempt.
	AttemptBucketSecond = "2"
	// AttemptBucketLater is a verdict produced on the third or later attempt.
	AttemptBucketLater = "3plus"
)

// AttemptBucketForCount maps a reducer attempt count to the closed attempt
// bucket. Non-positive counts (hand-built intents without a claim) fold to
// the first bucket.
func AttemptBucketForCount(attempt int) string {
	switch {
	case attempt <= 1:
		return AttemptBucketFirst
	case attempt == 2:
		return AttemptBucketSecond
	default:
		return AttemptBucketLater
	}
}

// AttrAttempt returns an attempt attribute for metric recording. v must be
// one of the AttemptBucket* constants, never a raw attempt number.
func AttrAttempt(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionAttempt, v)
}

// AttrOrigin returns an origin attribute for metric recording. v must be
// one of the closed advisory-origin values ("nvd", "ghsa", "other"),
// never a raw advisory or group id.
func AttrOrigin(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionOrigin, v)
}

// AttrOperation returns an operation attribute for metric recording.
func AttrOperation(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionOperation, v)
}

// AttrScopeClass returns a scope_class attribute for scoped content-search
// recording. v must be "single" or "multi", never a repo id.
func AttrScopeClass(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionScopeClass, v)
}

// AttrPatternClass returns a pattern_class attribute for scoped
// content-search recording. v must be one of the closed pattern classes
// (trigram, no_trigram, short, wildcard), never the pattern text.
func AttrPatternClass(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionPatternClass, v)
}

// AttrGate returns a gate attribute for graph-write backpressure metric
// recording. v must be one of the closed gate-class values ("canonical" or
// "semantic"; see graphbackpressure.CanonicalGateName and
// graphbackpressure.SemanticGateName), never a raw operation or statement name
// (issue #4448).
func AttrGate(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionGate, v)
}

// AttrResourceScope returns a resource_scope attribute for Kubernetes live
// metrics. The value must be a bounded resource family, never namespace or
// object names.
func AttrResourceScope(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionResourceScope, v)
}

// AttrFactKind returns a fact_kind attribute for metric recording.
func AttrFactKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionFactKind, v)
}

// Bounded source_file_kind values for ContentEntityEmitted. Producers MUST
// use exactly these constants; the metric must stay low-cardinality.
const (
	// SourceFileKindCode represents an ordinary source file parsed by the
	// language engine (no artifact_type set by the parser and no
	// dependency-manifest metadata).
	SourceFileKindCode = "code"
	// SourceFileKindPackageManifest represents a dependency manifest or
	// lockfile entity (go.mod, package-lock.json, Cargo.lock, requirements.txt,
	// pom.xml, *.csproj, etc.). The git parser does NOT set artifact_type for
	// these files; the manifest signal lives in entity metadata instead. A
	// manifest dependency entity is emitted with entity_type "Variable" and
	// metadata config_kind "dependency" (the exact pair admitted by
	// ExtractPackageManifestDependencies in
	// go/internal/reducer/packages/correlation/consumption.go). This is the bucket
	// that surfaces a lockfile content_entity explosion (issue #3676).
	SourceFileKindPackageManifest = "package_manifest"
	// SourceFileKindConfig represents an infra or config artifact. Classified
	// from the artifact_type tokens the git parser actually emits via
	// inferArtifactType / persistedArtifactType (internal/parser:
	// templated_detection.go): Dockerfile, docker-compose, Terraform HCL and
	// templates, Helm/Go/Jinja templated YAML, GitHub Actions workflows,
	// Ansible files, and nginx/apache/generic config families.
	SourceFileKindConfig = "config"
	// SourceFileKindOther represents any other artifact_type value returned by
	// the parser that does not map to code, manifest, or config.
	SourceFileKindOther = "other"
)

// SourceFileKinds returns the bounded, ordered set of source_file_kind label
// values. Producers MUST iterate this set (rather than dynamic map keys) when
// emitting per-kind metrics or log fields so the dimension space stays
// statically bounded and a stray classification can never leak a new label.
func SourceFileKinds() []string {
	return []string{
		SourceFileKindCode,
		SourceFileKindPackageManifest,
		SourceFileKindConfig,
		SourceFileKindOther,
	}
}

// ConfigKindDependency is the entity-metadata config_kind value the git
// dependency parsers set on a package-manifest dependency entity. It is the
// exact value the reducer's extractPackageManifestDependencies admits, so the
// telemetry classifier keys on the same signal as supply-chain truth.
const ConfigKindDependency = "dependency"

// EntityTypeVariable is the content-entity type the git dependency parsers emit
// for manifest dependency rows (they land in the parser "variables" bucket,
// labeled "Variable"). The reducer requires entity_type == "Variable" before
// admitting a package-manifest dependency, so the classifier requires it too.
const EntityTypeVariable = "Variable"

// ContentEntitySourceFileKind classifies a content entity into one of the
// bounded SourceFileKind* constants so eshu_dp_content_entity_emitted_total
// stays low-cardinality. It mirrors the real parser/reducer data path:
//
//   - package_manifest: entity_type "Variable" AND config_kind "dependency"
//     (the dependency-manifest signal the git parsers set in entity metadata;
//     artifact_type is empty for these files, so it can NOT be used). This is
//     the exact pair the reducer admits as a package-manifest dependency.
//   - config: a non-empty artifact_type emitted by inferArtifactType /
//     persistedArtifactType for IaC/config/templated files.
//   - code: no artifact_type and no manifest metadata (ordinary source).
//   - other: a non-empty artifact_type that is not a known config token.
//
// Callers MUST use this function rather than deriving the label themselves.
func ContentEntitySourceFileKind(entityType, artifactType, configKind string) string {
	// Manifest detection comes first: dependency entities carry no
	// artifact_type, so the metadata signal is the only reliable one.
	if entityType == EntityTypeVariable && configKind == ConfigKindDependency {
		return SourceFileKindPackageManifest
	}
	if artifactType == "" {
		return SourceFileKindCode
	}
	if isConfigArtifactType(artifactType) {
		return SourceFileKindConfig
	}
	return SourceFileKindOther
}

// isConfigArtifactType reports whether artifactType is one of the config/infra
// tokens the git parser actually emits. The set is aligned with the switch arms
// of inferArtifactType and persistedArtifactType in
// internal/parser/content/infer.go; tokens those functions never produce
// (terraform, helm_chart, argocd, kustomize, cloudformation, bare "ansible")
// are intentionally absent because they would be dead labels.
func isConfigArtifactType(artifactType string) bool {
	switch artifactType {
	// Container / orchestration config.
	case "dockerfile", "docker_compose", "github_actions_workflow":
		return true
	// Terraform HCL and Terraform templates.
	case "terraform_hcl", "terraform_template_text":
		return true
	// Persisted templated-YAML buckets (persistedArtifactType). A plain
	// (untemplated) YAML document persists with an empty artifact_type and is
	// intentionally classified as code, not config.
	case "helm_helper_tpl", "go_template_yaml", "jinja_yaml":
		return true
	// Jinja/text/YAML templates from inferArtifactType.
	case "yaml_template", "jinja_text_template", "text_template":
		return true
	// Web-server and generic config families (inferArtifactType).
	case "nginx_config", "nginx_config_template",
		"apache_config", "apache_config_template",
		"generic_config", "generic_config_template":
		return true
	// Ansible family (ansibleArtifactType).
	case "ansible_inventory", "ansible_vars", "ansible_playbook",
		"ansible_role", "ansible_task_entrypoint":
		return true
	default:
		return false
	}
}

// AttrSourceFileKind returns a source_file_kind attribute for metric
// recording. The value MUST be a SourceFileKind* constant.
func AttrSourceFileKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionSourceFileKind, v)
}

// Bounded bootstrap_phase values for BootstrapPipelinePhaseDuration. Producers
// MUST use exactly these constants.
const (
	// BootstrapPhaseCollection is the concurrent collector + fact-emission
	// phase (drainCollector).
	BootstrapPhaseCollection = "collection"
	// BootstrapPhaseProjection is the source-local projector drain phase
	// (drainProjectorPipelined).
	BootstrapPhaseProjection = "projection"
	// BootstrapPhaseRelationshipBackfill is the deferred relationship
	// evidence backfill phase (BackfillAllRelationshipEvidence).
	BootstrapPhaseRelationshipBackfill = "relationship_backfill"
	// BootstrapPhaseRelationshipBackfillPostDrain is the covering deferred
	// relationship backfill that re-runs after the source-local projector
	// drains. Projector Ack activates each scope's new generation while the
	// first backfill's snapshot may already have passed, so without this
	// pass a generation activated mid-run keeps no backward-evidence phase
	// for the rest of the run (#6184).
	BootstrapPhaseRelationshipBackfillPostDrain = "relationship_backfill_post_drain"
	// BootstrapPhaseIaCReachability is the IaC reachability materialization
	// phase (MaterializeIaCReachability).
	BootstrapPhaseIaCReachability = "iac_reachability"
	// BootstrapPhaseDeploymentReopen is the deployment_mapping work-item reopen
	// phase (ReopenDeploymentMappingWorkItems). It runs after IaC reachability
	// and before config-state drift; without its own phase it would be an
	// unaccounted gap that could not be flagged as a long pole.
	BootstrapPhaseDeploymentReopen = "deployment_reopen"
	// BootstrapPhaseCodeImportReopen is the code_import_repo_edge work-item reopen
	// phase (ReopenCodeImportRepoEdgeWorkItems). It runs alongside the
	// deployment_mapping reopen so a code-import projection that resolved no owner
	// before the cross-scope package-registry facts landed is replayed once they
	// exist; without its own phase its duration would be an unaccounted gap.
	BootstrapPhaseCodeImportReopen = "code_import_repo_edge_reopen"
	// BootstrapPhaseConfigStateDrift is the config-state drift intent
	// enqueue phase (EnqueueConfigStateDriftIntents).
	BootstrapPhaseConfigStateDrift = "config_state_drift"
	// BootstrapPhaseContentIndexFinalization is the post-drain exact content
	// substring index build, validation, and ANALYZE phase.
	BootstrapPhaseContentIndexFinalization = "content_index_finalization"
	// BootstrapPhaseSecretLinesFinalization is the post-drain rebuild of the
	// hardcoded-secret side table for content written under the deferred
	// bulk-load session (#7125). It runs concurrently with content index
	// finalization.
	BootstrapPhaseSecretLinesFinalization = "secret_lines_finalization"
)

// AttrBootstrapPhase returns a bootstrap_phase attribute for metric recording.
// The value MUST be a BootstrapPhase* constant.
func AttrBootstrapPhase(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionBootstrapPhase, v)
}

// AttrStatusClass returns a status_class attribute for metric recording.
func AttrStatusClass(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionStatusClass, v)
}

// AttrRoute returns a route attribute for metric recording. The value is the
// matched low-cardinality route pattern (e.g. "GET /api/v0/iac/resources"),
// never a concrete request path with identifiers.
func AttrRoute(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionRoute, v)
}

// AttrService returns a service attribute for cloud-provider metrics.
func AttrService(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionService, v)
}

// AttrErrorClass returns an error_class attribute for metrics keyed by a
// decoded aws_warning error class.
func AttrErrorClass(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionErrorClass, v)
}

// AttrAccount returns an account attribute for cloud-provider metrics.
func AttrAccount(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionAccount, v)
}

// AttrRegion returns a region attribute for cloud-provider metrics.
func AttrRegion(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionRegion, v)
}

// AttrMediaFamily returns a media_family attribute for metric recording.
func AttrMediaFamily(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionMediaFamily, v)
}

// AttrArtifactFamily returns an artifact_family attribute for metric recording.
func AttrArtifactFamily(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionArtifactFamily, v)
}

// AttrSafeLocatorHash returns a safe_locator_hash attribute for Terraform-state
// metrics. The value is the scope-level hash; raw locators must never be used.
func AttrSafeLocatorHash(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionSafeLocatorHash, v)
}

// AttrWarningKind returns a warning_kind attribute for Terraform-state warning
// metrics.
func AttrWarningKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionWarningKind, v)
}

// AttrResourceType returns a resource_type attribute for Terraform-resource
// counters such as eshu_dp_drift_schema_unknown_composite_total. The label is
// bounded by the schema bundle, so cardinality stays under the operator-
// visible cap; high-cardinality companions (attribute_key, source path) stay
// in the structured log.
func AttrResourceType(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionResourceType, v)
}

// AttrBudgetState returns a budget_state attribute for semantic extraction
// metrics.
func AttrBudgetState(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionBudgetState, v)
}

// AttrBudgetReason returns a budget_reason attribute for semantic extraction
// metrics.
func AttrBudgetReason(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionBudgetReason, v)
}

// AttrCompositeSkipReason returns a reason attribute for
// eshu_dp_drift_schema_unknown_composite_total. The value must come from the
// closed enum in terraformstate (CompositeCaptureSkipReason* constants) so
// cardinality stays bounded.
func AttrCompositeSkipReason(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionCompositeSkipReason, v)
}

// RegisterTfstateSchemaResolverEntries registers the
// eshu_dp_tfstate_schema_resolver_entries observable gauge. The supplied
// counter is invoked on every scrape and must report the number of Terraform
// resource types currently held in memory by the collector's provider-schema
// resolver. Operators read this gauge to size the collector pod for the
// startup-loaded schema footprint; the resolver is loaded once at startup and
// held for the process lifetime, so the value is stable per process.
//
// A nil meter or nil counter returns nil without registering anything; the
// caller is responsible for skipping the call when the runtime resolver does
// not implement SchemaResolverEntryCounter.
func RegisterTfstateSchemaResolverEntries(meter metric.Meter, counter func() int) error {
	if meter == nil || counter == nil {
		return nil
	}
	_, err := meter.Int64ObservableGauge(
		"eshu_dp_tfstate_schema_resolver_entries",
		metric.WithDescription("Number of Terraform resource types covered by the loaded provider-schema resolver in the collector process"),
		metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
			o.Observe(int64(counter()))
			return nil
		}),
	)
	return err
}

// RecordGOMEMLIMIT registers eshu_dp_gomemlimit_bytes, which reports the Go
// runtime's effective soft memory limit at each collection. It reads the live
// limit (runtime/debug.SetMemoryLimit(-1)), so it covers a limit from the
// GOMEMLIMIT environment variable, from runtime.ConfigureMemoryLimit's cgroup
// detection, or from a later change; it reports 0 when no limit is set.
// NewProviders registers it for every runtime; call it directly only on a
// meter that does not come from NewProviders, such as a test reader. Before
// #9567 the gauge recorded ConfigureMemoryLimit's return value, which is 0
// when the limit came from the environment, and only five runtimes registered
// it.
func RecordGOMEMLIMIT(meter metric.Meter) error {
	if meter == nil {
		return nil
	}
	_, err := meter.Int64ObservableGauge(
		"eshu_dp_gomemlimit_bytes",
		metric.WithDescription("Effective Go runtime memory limit (GOMEMLIMIT) in bytes; 0 when no limit is set"),
		metric.WithUnit("By"),
		metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
			limit := debug.SetMemoryLimit(-1)
			if limit == math.MaxInt64 {
				limit = 0
			}
			o.Observe(limit)
			return nil
		}),
	)
	return err
}

// RegisterEdgesBySourceToolObservableGauge registers the extraction-provenance
// edge count gauge. The callback runs read-only on the meter collection
// goroutine and is a no-op when observer is nil so binaries without a graph
// read port skip it. The source_tool label is validated with isValidTool; any
// value failing validation (or any value when isValidTool is nil) is coerced
// to "unknown" so the time series set stays closed even if the graph holds a
// stale or unrecognised token.
func RegisterEdgesBySourceToolObservableGauge(inst *Instruments, meter metric.Meter, observer EdgesBySourceToolObserver, isValidTool func(string) bool) error {
	if inst == nil {
		return errors.New("instruments are required")
	}
	if meter == nil {
		return errors.New("meter is required")
	}
	if observer == nil {
		return nil
	}

	var err error
	inst.EdgesBySourceTool, err = meter.Int64ObservableGauge(
		"eshu_dp_edges_by_source_tool",
		metric.WithDescription("Current exact graph edge count by closed source_tool label, summed across the Tier-2 relationship types that carry source_tool (relationship-type-index answered, no row sampling)"),
		metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
			counts, err := observer.EdgesBySourceTool(ctx)
			if err != nil {
				return err
			}
			// Coalesce before observing: multiple out-of-vocabulary tokens (or a
			// real "unknown" plus a stale token) all coerce to source_tool="unknown",
			// and an observable gauge must emit exactly one observation per distinct
			// label set per callback — duplicate sets corrupt the series.
			coalesced := make(map[string]int64, len(counts))
			for tool, count := range counts {
				label := tool
				if isValidTool == nil || !isValidTool(tool) {
					label = "unknown"
				}
				coalesced[label] += count
			}
			for label, count := range coalesced {
				o.Observe(count, metric.WithAttributes(AttrSourceTool(label)))
			}
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register EdgesBySourceTool gauge: %w", err)
	}
	return nil
}

// RegisterFilesByLanguageObservableGauge registers the extraction-provenance
// file count gauge. The callback runs read-only on the meter collection
// goroutine and is a no-op when observer is nil so binaries without a graph
// read port skip it. The language label is bounded by the parser registry
// (set at ingest time); empty strings are skipped.
func RegisterFilesByLanguageObservableGauge(inst *Instruments, meter metric.Meter, observer FilesByLanguageObserver) error {
	if inst == nil {
		return errors.New("instruments are required")
	}
	if meter == nil {
		return errors.New("meter is required")
	}
	if observer == nil {
		return nil
	}

	var err error
	inst.FilesByLanguage, err = meter.Int64ObservableGauge(
		"eshu_dp_files_by_language",
		metric.WithDescription("Current exact File node count by language (File-label-anchored group; ESHU_GRAPH_COUNT_LIMIT bounds the returned language groups, not the rows counted)"),
		metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
			counts, err := observer.FilesByLanguage(ctx)
			if err != nil {
				return err
			}
			for lang, count := range counts {
				if lang == "" {
					continue
				}
				o.Observe(count, metric.WithAttributes(AttrLanguage(lang)))
			}
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register FilesByLanguage gauge: %w", err)
	}
	return nil
}

// registerVulnerabilitySourceStateInstruments registers the #9420
// host-owned vulnerability source-state counters on inst. The stale-write and
// write-failure counters are labelled by status (freshness_state) and result
// (terminal_status) only; the #10008 clamp counter and the #10037 refused-commit
// counter are labelled by source only. The names are literals so
// scripts/verify-telemetry-coverage.sh can find them; they equal
// contract.MetricVulnerabilitySourceStateStaleWritesSkipped,
// contract.MetricVulnerabilitySourceStateWriteFailures,
// contract.MetricVulnerabilitySourceStateLastSuccessClamped, and
// contract.MetricVulnerabilitySourceStateRefusedCommits.
func registerVulnerabilitySourceStateInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.VulnerabilitySourceStateStaleWritesSkipped, err = meter.Int64Counter(
		"eshu_dp_vulnerability_source_state_stale_writes_skipped_total",
		metric.WithDescription("Vulnerability source-state writes the monotonic upsert skipped because a newer claim attempt already owns the row, by status (freshness_state) and result (terminal_status) (#9420)"),
	); err != nil {
		return fmt.Errorf("register VulnerabilitySourceStateStaleWritesSkipped counter: %w", err)
	}
	if inst.VulnerabilitySourceStateWriteFailures, err = meter.Int64Counter(
		"eshu_dp_vulnerability_source_state_write_failures_total",
		metric.WithDescription("Vulnerability source-state writes that failed in the store, by status (freshness_state) and result (terminal_status) (#9420)"),
	); err != nil {
		return fmt.Errorf("register VulnerabilitySourceStateWriteFailures counter: %w", err)
	}
	if inst.VulnerabilitySourceStateLastSuccessClamped, err = meter.Int64Counter(
		"eshu_dp_vulnerability_source_state_last_success_clamped_total",
		metric.WithDescription("Vulnerability source-state success rows whose extension-reported observed time was later than the host's processing time and was recorded as the processing time, by source (#10008)"),
	); err != nil {
		return fmt.Errorf("register VulnerabilitySourceStateLastSuccessClamped counter: %w", err)
	}
	if inst.VulnerabilitySourceStateRefusedCommits, err = meter.Int64Counter(
		"eshu_dp_vulnerability_source_state_refused_commits_total",
		metric.WithDescription("Claims whose generation the committer refused, so the source keeps its last success, by source (#10037)"),
	); err != nil {
		return fmt.Errorf("register VulnerabilitySourceStateRefusedCommits counter: %w", err)
	}
	return nil
}

// registerClaimCommitObserverInstruments registers the ClaimedService
// post-commit observer failure counter (#9420) on inst.
func registerClaimCommitObserverInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.WorkflowClaimCommitObserverFailures, err = meter.Int64Counter(
		"eshu_dp_workflow_claim_commit_observer_failures_total",
		metric.WithDescription("ClaimedService post-commit observer hook errors after a durable commit or unchanged resolution; non-fatal to the claim, labeled by collector_kind and source_system (#9420)"),
	); err != nil {
		return fmt.Errorf("register WorkflowClaimCommitObserverFailures counter: %w", err)
	}
	return nil
}

// ingestionCommitPinSlackBuckets bound the #9376 pin slack histogram
// (registered in instruments_ingestion_claim_fence.go). It lives here so the
// telemetry coverage gate checks it against the documented bucket set. The
// default lease is 60 s with a re-pin every 20 s and a 5 s refusal margin, so
// healthy slack sits between 40 s and 60 s; samples under 5 s are refusals.
var ingestionCommitPinSlackBuckets = []float64{0, 1, 2.5, 5, 10, 20, 30, 40, 50, 60, 120}

// advisoryGroupWatermarkWaitBuckets span the #11075 winners-watermark wait
// split (registered in instruments_advisory_group_projection.go) from seconds
// to days. Pre-claim queue residency reaches day-scale tails under backlog
// (phase 1 measured up to ~8.2 d), while the post-claim deferral bound under
// test is 30 minutes. It lives here so the telemetry coverage gate checks it
// against the documented bucket set.
var advisoryGroupWatermarkWaitBuckets = []float64{1, 5, 15, 30, 60, 120, 300, 600, 1800, 3600, 10800, 21600, 43200, 86400, 259200, 604800, 1209600}

// advisoryCatalogRollupDurationBuckets span the #11492 advisory catalog rollup
// maintainer pass duration histogram (registered in
// instruments_advisory_group_projection.go) from 10ms dirty drains up to 300s
// full sweeps. It lives here so the telemetry coverage gate checks it against
// the documented bucket set.
var advisoryCatalogRollupDurationBuckets = []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}

// Closed operation attribute values for eshu_dp_admin_replay_ledger_outcomes_total (#11779).
const (
	AdminReplayLedgerOperationReplay             = "replay"
	AdminReplayLedgerOperationReopen             = "reopen"
	AdminReplayLedgerOperationRecoverGenerations = "recover_generations"
	AdminReplayLedgerOperationAcknowledge        = "acknowledge"
	AdminReplayLedgerOperationBackfill           = "backfill"
	AdminReplayLedgerOperationDeadLetter         = "dead_letter"
	AdminReplayLedgerOperationSkip               = "skip"
	AdminReplayLedgerOperationReindex            = "reindex"
)

// Closed outcome attribute values for eshu_dp_admin_replay_ledger_outcomes_total (#11779).
const (
	AdminReplayLedgerOutcomeClaimed    = "claimed"
	AdminReplayLedgerOutcomeDuplicate  = "duplicate"
	AdminReplayLedgerOutcomeInProgress = "in_progress"
	AdminReplayLedgerOutcomeKeyReuse   = "key_reuse"
)

// RecordAdminReplayLedgerOutcome increments the shared admin replay-ledger
// outcome counter by 1 for a closed operation and outcome. Nil Instruments or
// an unregistered counter is a no-op.
func (i *Instruments) RecordAdminReplayLedgerOutcome(ctx context.Context, operation, outcome string) {
	if i == nil || i.AdminReplayLedgerOutcomes == nil {
		return
	}
	i.AdminReplayLedgerOutcomes.Add(
		ctx,
		1,
		metric.WithAttributes(AttrOperation(operation), AttrOutcome(outcome)),
	)
}

// RecordTerraformStateCloudEdgeOutcome adds count to the TerraformStateCloudEdges
// counter for a closed outcome (materialized, unmanaged, ambiguous, skipped).
func (i *Instruments) RecordTerraformStateCloudEdgeOutcome(ctx context.Context, outcome string, count int64) {
	if i == nil || i.TerraformStateCloudEdges == nil || count <= 0 {
		return
	}
	i.TerraformStateCloudEdges.Add(ctx, count, metric.WithAttributes(AttrOutcome(outcome)))
}

// RecordKubernetesLiveObjectRows adds count to KubernetesLiveObjectRows for a
// bounded outcome (projected, stale_skipped, deleted, pruned, quarantined).
func (i *Instruments) RecordKubernetesLiveObjectRows(ctx context.Context, outcome string, count int64) {
	if i == nil || i.KubernetesLiveObjectRows == nil || count <= 0 {
		return
	}
	i.KubernetesLiveObjectRows.Add(ctx, count, metric.WithAttributes(AttrOutcome(outcome)))
}

// RecordSupplyChainReadModelRows adds count to SupplyChainReadModelRows for a
// bounded table and outcome (projected, stale_skipped, deleted, pruned,
// quarantined, superseded).
func (i *Instruments) RecordSupplyChainReadModelRows(ctx context.Context, table, outcome string, count int64) {
	if i == nil || i.SupplyChainReadModelRows == nil || count <= 0 {
		return
	}
	i.SupplyChainReadModelRows.Add(ctx, count, metric.WithAttributes(AttrTable(table), AttrOutcome(outcome)))
}

// RecordCurrentStateReadModelRows adds count to CurrentStateReadModelRows for
// a bounded table and outcome (projected, stale_skipped, deleted, pruned,
// quarantined, superseded, skipped, principal_filtered).
func (i *Instruments) RecordCurrentStateReadModelRows(ctx context.Context, table, outcome string, count int64) {
	if i == nil || i.CurrentStateReadModelRows == nil || count <= 0 {
		return
	}
	i.CurrentStateReadModelRows.Add(ctx, count, metric.WithAttributes(AttrTable(table), AttrOutcome(outcome)))
}

// RecordObservabilityAssetRows adds count to ObservabilityAssetRows for a
// bounded outcome (projected, stale_skipped, deleted, pruned, quarantined).
func (i *Instruments) RecordObservabilityAssetRows(ctx context.Context, outcome string, count int64) {
	if i == nil || i.ObservabilityAssetRows == nil || count <= 0 {
		return
	}
	i.ObservabilityAssetRows.Add(ctx, count, metric.WithAttributes(AttrOutcome(outcome)))
}

// RecordPagerDutyEntityRows adds count to PagerDutyEntityRows for a bounded
// outcome (projected, stale_skipped, deleted, pruned, quarantined).
func (i *Instruments) RecordPagerDutyEntityRows(ctx context.Context, outcome string, count int64) {
	if i == nil || i.PagerDutyEntityRows == nil || count <= 0 {
		return
	}
	i.PagerDutyEntityRows.Add(ctx, count, metric.WithAttributes(AttrOutcome(outcome)))
}

// Read-model zero-refresh lanes and outcomes (#12436). Both value sets are
// closed.
const (
	// ReadModelZeroRefreshLaneObservabilityAssets is the
	// observability_assets_current lane (observability_coverage_correlation).
	ReadModelZeroRefreshLaneObservabilityAssets = "observability_assets"
	// ReadModelZeroRefreshLanePagerDuty is the pagerduty_entities_current and
	// incidents_current lane (incident_routing_materialization).
	ReadModelZeroRefreshLanePagerDuty = "pagerduty"
	// ReadModelZeroRefreshOutcomeEmitted means the projector enqueued a
	// zero-refresh intent for a complete generation with zero lane facts.
	ReadModelZeroRefreshOutcomeEmitted = "emitted"
	// ReadModelZeroRefreshOutcomeSkippedNoPriorRows means the reducer probe
	// found no prior read-model rows, so the intent acked as a no-op.
	ReadModelZeroRefreshOutcomeSkippedNoPriorRows = "skipped_no_prior_rows"
	// ReadModelZeroRefreshOutcomeRefreshed means the fenced read-model prune
	// and the graph retract both succeeded. It is recorded once, only after
	// both writes land, never on error.
	ReadModelZeroRefreshOutcomeRefreshed = "refreshed"
	// ReadModelZeroRefreshOutcomeSuperseded means a newer generation was active
	// (probe or fenced write), so the intent acked with no graph or prune write.
	ReadModelZeroRefreshOutcomeSuperseded = "superseded"
)

// RecordReadModelZeroRefresh adds one to ReadModelZeroRefresh for a bounded
// lane and outcome. A nil receiver or unregistered counter is a no-op.
func (i *Instruments) RecordReadModelZeroRefresh(ctx context.Context, lane, outcome string) {
	if i == nil || i.ReadModelZeroRefresh == nil {
		return
	}
	i.ReadModelZeroRefresh.Add(ctx, 1, metric.WithAttributes(
		attribute.String("lane", lane),
		AttrOutcome(outcome),
	))
}

// RecordIncidentsCurrentRows adds count to IncidentsCurrentRows for a bounded
// outcome (projected, stale_skipped, deleted, pruned, quarantined).
func (i *Instruments) RecordIncidentsCurrentRows(ctx context.Context, outcome string, count int64) {
	if i == nil || i.IncidentsCurrentRows == nil || count <= 0 {
		return
	}
	i.IncidentsCurrentRows.Add(ctx, count, metric.WithAttributes(AttrOutcome(outcome)))
}

// RecordDNSRecordMaterializationRecordOutcome adds count to DNSRecordMaterializationRecords
// for a bounded provider (aws, gcp, azure, cloudflare) and outcome (materialized, fingerprinted, skipped_invalid).
func (i *Instruments) RecordDNSRecordMaterializationRecordOutcome(ctx context.Context, provider, outcome string, count int64) {
	if i == nil || i.DNSRecordMaterializationRecords == nil || count <= 0 {
		return
	}
	i.DNSRecordMaterializationRecords.Add(ctx, count, metric.WithAttributes(AttrProvider(provider), AttrOutcome(outcome)))
}

// RecordDNSRecordMaterializationEdgeOutcome adds count to DNSRecordMaterializationEdges
// for a bounded provider (aws, gcp, azure, cloudflare) and outcome (in_zone, routes_to,
// zone_unresolved, target_unresolved, target_ambiguous).
func (i *Instruments) RecordDNSRecordMaterializationEdgeOutcome(ctx context.Context, provider, outcome string, count int64) {
	if i == nil || i.DNSRecordMaterializationEdges == nil || count <= 0 {
		return
	}
	i.DNSRecordMaterializationEdges.Add(ctx, count, metric.WithAttributes(AttrProvider(provider), AttrOutcome(outcome)))
}

// RecordCloudflareMatchedOrigin adds count to CloudflareMatchedOrigins for a
// resolved origin provider (aws, gcp) and resolution mode (hostname_exact, ip_unique).
func (i *Instruments) RecordCloudflareMatchedOrigin(ctx context.Context, provider, resolutionMode string, count int64) {
	if i == nil || i.CloudflareMatchedOrigins == nil || count <= 0 {
		return
	}
	i.CloudflareMatchedOrigins.Add(ctx, count, metric.WithAttributes(AttrProvider(provider), AttrResolutionMode(resolutionMode)))
}

// RecordCloudflareUnresolvedOriginTarget adds count to
// CloudflareUnresolvedOriginTargets for a closed reason.
func (i *Instruments) RecordCloudflareUnresolvedOriginTarget(ctx context.Context, reason string, count int64) {
	if i == nil || i.CloudflareUnresolvedOriginTargets == nil || count <= 0 {
		return
	}
	i.CloudflareUnresolvedOriginTargets.Add(ctx, count, metric.WithAttributes(AttrReason(reason)))
}

// RecordCloudflareOriginBypassFinding adds count to
// CloudflareOriginBypassFindings for an outcome (protected, bypass_risk, unknown) and reason.
func (i *Instruments) RecordCloudflareOriginBypassFinding(ctx context.Context, outcome, reason string, count int64) {
	if i == nil || i.CloudflareOriginBypassFindings == nil || count <= 0 {
		return
	}
	i.CloudflareOriginBypassFindings.Add(ctx, count, metric.WithAttributes(AttrOutcome(outcome), AttrReason(reason)))
}
