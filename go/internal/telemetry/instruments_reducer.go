// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry //nolint:filelength // Consolidated instrument registrations for the reducer domain (#13610); the registry is reviewed as one table per domain, mirroring instruments.go.

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// --- Consolidated from instruments_claim_plane.go (issue #13610). ---

// claimPlaneRequestBuckets are second-scale boundaries for one claim-plane
// HTTP round trip (#8875). They resolve a healthy in-cluster call (a few
// milliseconds) and end at the 10 s client timeout, so a timeout lands in
// the last finite bucket instead of +Inf.
var claimPlaneRequestBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// registerClaimPlaneInstruments registers the #8875 collector claim-store
// instruments on inst. Request metrics carry only the closed protocol
// operation set and the closed claimplane.ClaimPlaneOutcome set; the selection
// counter carries only backend_kind (postgres, claim_plane). No item, claim,
// scope, or instance id is a label.
func registerClaimPlaneInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.WorkflowClaimPlaneRequests, err = meter.Int64Counter(
		"eshu_dp_workflow_claim_plane_requests_total",
		metric.WithDescription("Collector requests to the workflow claim plane by protocol operation and outcome (ok, rejected, not_found, paced, pacing_signal_unknown, invalid, server_error, timeout, canceled, transport_error, decode_error, request_error)"),
	); err != nil {
		return fmt.Errorf("register WorkflowClaimPlaneRequests counter: %w", err)
	}
	if inst.WorkflowClaimPlaneRequestDuration, err = meter.Float64Histogram(
		"eshu_dp_workflow_claim_plane_request_duration_seconds",
		metric.WithDescription("Round-trip duration of one collector request to the workflow claim plane by protocol operation and outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(claimPlaneRequestBuckets...),
	); err != nil {
		return fmt.Errorf("register WorkflowClaimPlaneRequestDuration histogram: %w", err)
	}
	if inst.WorkflowControlStoreSelections, err = meter.Int64Counter(
		"eshu_dp_workflow_control_store_selections_total",
		metric.WithDescription("Workflow claim store a collector selected at startup by backend_kind (postgres, claim_plane); one increment per process start"),
	); err != nil {
		return fmt.Errorf("register WorkflowControlStoreSelections counter: %w", err)
	}
	if inst.WorkflowUnclaimedRetired, err = meter.Int64Counter(
		"eshu_dp_workflow_unclaimed_retired_total",
		metric.WithDescription("Workflow work items the sanctioned never-claimed retirement moved to failed_terminal by collector kind and instance; one increment per call with a nonzero retired count, by that count — zero-count calls tick nothing"),
	); err != nil {
		return fmt.Errorf("register WorkflowUnclaimedRetired counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_deferred_backfill_block.go (issue #13610). ---

// registerDeferredBackfillBlockInstruments registers the per-block duration
// histogram of the whole deferred maintenance pass (#8082) on inst.
//
// eshu_dp_deferred_backfill_block_duration_seconds{block}: one sample per block
// per pass. The block label is the closed nine-value set of
// DeferredBackfillBlock* (catalog_load, params_build, partition_list,
// memo_gate, fact_load, discover, write_batches, fanin, reopen) and is the only
// label: no scope, repository, or reopen-domain value. The reopen block
// records once per domain call. A block that fails records no sample; its span
// carries the error. The buckets reach 300 s because the pass has taken 62 to
// 99 s with one block at 39 s.
func registerDeferredBackfillBlockInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.DeferredBackfillBlockDuration, err = meter.Float64Histogram(
		"eshu_dp_deferred_backfill_block_duration_seconds",
		metric.WithDescription("Wall time of one block of the whole deferred relationship maintenance pass, labeled by block (catalog_load, params_build, partition_list, memo_gate, fact_load, discover, write_batches, fanin, reopen). One sample per block per pass; reopen records once per domain call. Splits eshu_dp_deferred_backfill_duration_seconds, which covers only the whole pass, so an operator can name the block that owns a slow pass. A failed block records no sample."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.01, 0.05, 0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300),
	); err != nil {
		return fmt.Errorf("register DeferredBackfillBlockDuration histogram: %w", err)
	}
	if inst.ArgoCDManifestScopeIndexLookups, err = meter.Int64Counter(
		"eshu_dp_argocd_manifest_scope_index_lookups_total",
		metric.WithDescription("Partitions resolved via argocd_manifest_scope_index versus conservative unindexed decisions, labeled by operation (bearing_probe, generator_config, coverage_audit) and result (index_hit, conservative_unindexed)."),
	); err != nil {
		return fmt.Errorf("register ArgoCDManifestScopeIndexLookups counter: %w", err)
	}
	if inst.ArgoCDManifestScopeProbeDuration, err = meter.Float64Histogram(
		"eshu_dp_argocd_manifest_scope_probe_duration_seconds",
		metric.WithDescription("Wall time of ArgoCD manifest scope probes, generator config loads, and parity audits, labeled by operation (bearing_probe, generator_config, parity_audit) and outcome (success, timeout, error)."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300),
	); err != nil {
		return fmt.Errorf("register ArgoCDManifestScopeProbeDuration histogram: %w", err)
	}
	if inst.ArgoCDManifestScopeParityDrift, err = meter.Int64Counter(
		"eshu_dp_argocd_manifest_scope_parity_drift_total",
		metric.WithDescription("Discrepancies detected by backstop parity verification between argocd_manifest_scope_index and fact_records, labeled by direction (index_only, legacy_only)."),
	); err != nil {
		return fmt.Errorf("register ArgoCDManifestScopeParityDrift counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_deferred_backfill_targeted.go (issue #13610). ---

// registerDeferredBackfillTargeted registers the partition-scoped deferred
// maintenance instruments (#7584) on inst. Labels are closed sets:
//
//   - eshu_dp_deferred_backfill_targeted_duration_seconds{outcome}: one sample
//     per pass; outcome is "completed", a refusal reason ("catalog_changed",
//     "no_memo_baseline", "closure_too_deep", "fact_load_budget_exceeded"), or "error".
//   - eshu_dp_deferred_backfill_targeted_outcomes_total{outcome}: one count per
//     owed partition ("published", "not_active", "inapplicable", "retry"), never
//     per pass (pass-level refusal/error outcomes ride the duration histogram).
//   - eshu_dp_deferred_backfill_targeted_reopened_total{domain}: work items the
//     pass reopened, by reducer domain (deployment_mapping,
//     code_import_repo_edge, and each cross-scope correlation domain).
//   - eshu_dp_deferred_backfill_targeted_inbound_rows_total and
//     eshu_dp_deferred_backfill_targeted_inbound_bytes_total: the anchor-scoped
//     inbound facts the pass's closure streamed across all partitions, in total
//     rows and raw payload bytes (#9781, #12941). The inbound byte budget bounds
//     each individual partition rather than the cumulative pass total.
func registerDeferredBackfillTargeted(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.DeferredBackfillTargetedDuration, err = meter.Float64Histogram(
		"eshu_dp_deferred_backfill_targeted_duration_seconds",
		metric.WithDescription("Wall time of one partition-scoped deferred relationship maintenance pass, by pass outcome (completed, catalog_changed, no_memo_baseline, closure_too_deep, fact_load_budget_exceeded, error)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120),
	); err != nil {
		return fmt.Errorf("register DeferredBackfillTargetedDuration histogram: %w", err)
	}
	if inst.DeferredBackfillTargetedOutcomes, err = meter.Int64Counter(
		"eshu_dp_deferred_backfill_targeted_outcomes_total",
		metric.WithDescription("Partition-scoped deferred maintenance owed-partition results: one per owed partition (published, not_active, inapplicable, retry), never per pass"),
	); err != nil {
		return fmt.Errorf("register DeferredBackfillTargetedOutcomes counter: %w", err)
	}
	if inst.DeferredBackfillTargetedReopened, err = meter.Int64Counter(
		"eshu_dp_deferred_backfill_targeted_reopened_total",
		metric.WithDescription("Succeeded reducer work items the partition-scoped deferred maintenance pass reopened, by domain"),
	); err != nil {
		return fmt.Errorf("register DeferredBackfillTargetedReopened counter: %w", err)
	}
	if inst.DeferredBackfillTargetedInboundRows, err = meter.Int64Counter(
		"eshu_dp_deferred_backfill_targeted_inbound_rows_total",
		metric.WithDescription("Anchor-scoped inbound fact rows the partition-scoped deferred maintenance pass's closure streamed across all partitions and rounds; the inbound byte budget bounds each partition"),
	); err != nil {
		return fmt.Errorf("register DeferredBackfillTargetedInboundRows counter: %w", err)
	}
	if inst.DeferredBackfillTargetedInboundBytes, err = meter.Int64Counter(
		"eshu_dp_deferred_backfill_targeted_inbound_bytes_total",
		metric.WithDescription("Raw payload bytes of the anchor-scoped inbound facts the partition-scoped deferred maintenance pass's closure streamed across all partitions and rounds; the inbound byte budget bounds each partition"),
		metric.WithUnit("By"),
	); err != nil {
		return fmt.Errorf("register DeferredBackfillTargetedInboundBytes counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_maintgate.go (issue #13610). ---

// MetricDimensionLoop labels eshu_dp_reducer_maintenance_gate_pauses_total
// with the maintenance loop that was paused. Values are the closed loop
// names passed to maintgate.Gate.Acquire by cmd/reducer.
const MetricDimensionLoop = "loop"

// Maintenance gate pause reasons (#12922), recorded on MetricDimensionReason.
const (
	// MaintenanceGatePauseConcurrencyLimit means all gate slots were held.
	MaintenanceGatePauseConcurrencyLimit = "concurrency_limit"
	// MaintenanceGatePauseIndexBuild means an index build was active.
	MaintenanceGatePauseIndexBuild = "index_build"
	// MaintenanceGatePauseReplayLag means replica replay lag was too high.
	MaintenanceGatePauseReplayLag = "replay_lag"
	// MaintenanceGatePauseProbeError means the health probe failed closed.
	MaintenanceGatePauseProbeError = "probe_error"
)

// AttrLoop returns a loop attribute for maintenance-gate pause recording.
func AttrLoop(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionLoop, v)
}

// RecordMaintenanceGatePause counts one maintgate pause by loop and reason.
// It is nil-safe so gates constructed without instruments keep working.
func (inst *Instruments) RecordMaintenanceGatePause(ctx context.Context, loop, reason string) {
	if inst == nil || inst.ReducerMaintenanceGatePauses == nil {
		return
	}
	switch loop {
	case "package_manifest_backfill", "argocd_manifest_scope_index", "relationship_maintenance_backstop", "search_document_sweeper", "config_state_drift_catchup_sweeper", "secret_lines_repair", "cloud_resource_origin_backfill", "changed_since_link", "infra_inventory_reconcile", "config_artifact_walker", "graph_orphan_sweep", "code_value_flow_stale_cleanup", "search_vector_build", "collector_evidence_summary", "content_search_index_finalize", "iac_reachability":
	default:
		return
	}
	switch reason {
	case MaintenanceGatePauseConcurrencyLimit, MaintenanceGatePauseIndexBuild,
		MaintenanceGatePauseReplayLag, MaintenanceGatePauseProbeError:
	default:
		return
	}
	inst.ReducerMaintenanceGatePauses.Add(ctx, 1, metric.WithAttributes(
		AttrLoop(loop),
		attribute.String(MetricDimensionReason, reason),
	))
}

func registerMaintenanceGateInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ReducerMaintenanceGatePauses, err = meter.Int64Counter(
		"eshu_dp_reducer_maintenance_gate_pauses_total",
		metric.WithDescription("Reducer maintenance gate pauses by loop and reason (concurrency_limit, index_build, replay_lag, probe_error); alert on a sustained probe_error rate"),
	); err != nil {
		return fmt.Errorf("register ReducerMaintenanceGatePauses counter: %w", err)
	}
	return nil
}

func registerMaintenanceGate() {
	metricDimensionKeys = append(metricDimensionKeys, MetricDimensionLoop)
}

// --- Consolidated from instruments_reducer_admission_depth.go (issue #13610). ---

// Reducer admission depth signals (#11233), recorded on the operation
// dimension of eshu_dp_reducer_admission_depth_reads_total. The value set is
// closed: one per depth query the ingester admission gate consults.
const (
	// ReducerAdmissionDepthSignalQueue is the reducer total of the queue
	// observer's QueueDepths, the high-water signal.
	ReducerAdmissionDepthSignalQueue = "queue_depth"
	// ReducerAdmissionDepthSignalGraphWriteTimeout is the retrying
	// graph_write_timeout depth, the graph-write-pressure signal.
	ReducerAdmissionDepthSignalGraphWriteTimeout = "graph_write_timeout_depth"
)

// Reducer admission depth read outcomes (#11233), recorded on the outcome
// dimension. The value set is closed.
const (
	// ReducerAdmissionDepthReadRead means this decision issued the read and
	// it succeeded.
	ReducerAdmissionDepthReadRead = "read"
	// ReducerAdmissionDepthReadShared means this decision joined a read
	// another decision had in flight and it succeeded.
	ReducerAdmissionDepthReadShared = "shared"
	// ReducerAdmissionDepthReadHeld means this decision used the held depth
	// because it was inside the window; no SQL ran.
	ReducerAdmissionDepthReadHeld = "held"
	// ReducerAdmissionDepthReadError means the read this decision issued or
	// joined failed; the error reached the caller and nothing was held.
	ReducerAdmissionDepthReadError = "error"
	// ReducerAdmissionDepthReadCancelled means the caller's context ended
	// while it waited; the shared read went on for any other waiter.
	ReducerAdmissionDepthReadCancelled = "cancelled"
)

// registerReducerAdmissionDepthInstruments registers the #11233 shared
// queue-depth read instruments of the ingester reducer admission gate.
//
// eshu_dp_reducer_admission_depth_reads_total{operation,outcome}: one
// increment per signal per admission decision. read counts the successful
// statements a decision started; held and shared are decisions served
// without starting one. error counts once per waiter of a failed statement,
// and a starter that leaves records cancelled while its statement runs on
// for the joiners, so statements started lie between read and read plus
// error plus cancelled.
//
// eshu_dp_reducer_admission_depth_age_seconds: the age of the oldest depth a
// decision used, from the start of its read. Admitting decisions stay at or
// under one poll interval; deferring decisions can reach the backoff.
//
// eshu_dp_reducer_admission_read_backoff_seconds: the current read interval
// while the gate defers; 0 while it admits. It grows from the poll interval
// to the cap (10 s, or half the max wait when smaller) and resets on the
// first decision whose global gates pass.
func registerReducerAdmissionDepthInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ReducerAdmissionDepthReads, err = meter.Int64Counter(
		"eshu_dp_reducer_admission_depth_reads_total",
		metric.WithDescription("Ingester reducer admission depth lookups per decision by operation (queue_depth, graph_write_timeout_depth) and outcome (read, shared, held, error, cancelled); read counts successful statements a decision started; error and cancelled count once per waiter"),
	); err != nil {
		return fmt.Errorf("register ReducerAdmissionDepthReads counter: %w", err)
	}
	if inst.ReducerAdmissionDepthAge, err = meter.Float64Histogram(
		"eshu_dp_reducer_admission_depth_age_seconds",
		metric.WithDescription("Age of the oldest queue depth an ingester reducer admission decision used, from the start of its read"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.01, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 20, 30),
	); err != nil {
		return fmt.Errorf("register ReducerAdmissionDepthAge histogram: %w", err)
	}
	if inst.ReducerAdmissionReadBackoff, err = meter.Float64Gauge(
		"eshu_dp_reducer_admission_read_backoff_seconds",
		metric.WithDescription("Current interval between ingester reducer admission depth reads while the gate defers; 0 while it admits"),
		metric.WithUnit("s"),
	); err != nil {
		return fmt.Errorf("register ReducerAdmissionReadBackoff gauge: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_reducer_batch_occupancy.go (issue #13610). ---

// MetricDimensionWorker labels per-worker instruments with the numeric worker
// index ("0", "1", ...). The value space is the configured pool size
// (ESHU_REDUCER_WORKERS, 8 in the #10480 report), a closed set chosen by the
// operator like collector_instance_id — never an intent, scope, or
// generation id.
const MetricDimensionWorker = "worker"

// AttrWorker returns a worker attribute. v must be a pool index within the
// configured worker count.
func AttrWorker(v int) attribute.KeyValue {
	return attribute.String(MetricDimensionWorker, strconv.Itoa(v))
}

// BatchWorkerOccupancy is one reducer batch-claim worker's current execution
// state as seen by the occupancy tracker. Busy is false while the worker is
// idle between handoffs; Domain and IntentID name the in-flight execution,
// and ExecutionAgeSeconds is zero while idle. IntentID never reaches a metric
// label: it is unbounded operator data, so it belongs on spans and logs only,
// matching the fairness_key discipline.
type BatchWorkerOccupancy struct {
	// Worker is the pool index (0-based, bounded by the configured count).
	Worker int
	// Busy reports whether the worker is inside an execution.
	Busy bool
	// Domain is the in-flight intent's domain (closed reducer domain set).
	Domain string
	// IntentID is the in-flight intent's id, for logs and spans only.
	IntentID string
	// ExecutionAgeSeconds is the in-flight execution's age, zero while idle.
	ExecutionAgeSeconds float64
}

// BatchWorkerOccupancyObserver provides per-worker execution state for the
// reducer batch-claim occupancy gauge (#10480).
type BatchWorkerOccupancyObserver interface {
	// BatchWorkerOccupancy returns the current per-worker execution state.
	// Implementations must never key or label by raw intent, scope, or
	// generation identifiers beyond the struct fields; the gauge observes
	// the closed worker and domain labels only.
	BatchWorkerOccupancy(ctx context.Context) ([]BatchWorkerOccupancy, error)
}

// RegisterReducerBatchWorkerOccupancyGauge registers the
// eshu_dp_reducer_batch_worker_execution_age_seconds gauge backed by obs. One
// callback reads the snapshot once per scrape and observes the gauge once per
// busy worker (the poison-liveness idiom), keeping the series on one refresh
// generation. Only busy workers are observed: an absent worker series means
// idle, and the value is the execution age in seconds. Labels are the closed
// queue, worker, and domain sets — no intent id, which is unbounded. A nil
// observer registers nothing and reports success, so lanes without a batch
// pool keep today's instruments byte-identical.
func RegisterReducerBatchWorkerOccupancyGauge(inst *Instruments, meter metric.Meter, obs BatchWorkerOccupancyObserver) error {
	if inst == nil {
		return errors.New("instruments are required")
	}
	if meter == nil {
		return errors.New("meter is required")
	}
	if obs == nil {
		return nil
	}

	var err error
	inst.ReducerBatchWorkerExecutionAge, err = meter.Float64ObservableGauge(
		"eshu_dp_reducer_batch_worker_execution_age_seconds",
		metric.WithDescription("Age in seconds of each busy reducer batch-claim worker's current execution, by worker index and domain; absent while the worker is idle"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return fmt.Errorf("register ReducerBatchWorkerExecutionAge gauge: %w", err)
	}
	if _, err = meter.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		snapshot, err := obs.BatchWorkerOccupancy(ctx)
		if err != nil {
			return fmt.Errorf("observe reducer batch worker occupancy: %w", err)
		}
		for _, worker := range snapshot {
			if !worker.Busy {
				continue
			}
			age := worker.ExecutionAgeSeconds
			if age < 0 {
				age = 0
			}
			o.ObserveFloat64(inst.ReducerBatchWorkerExecutionAge, age,
				metric.WithAttributes(
					attribute.String("queue", "reducer"),
					AttrWorker(worker.Worker),
					AttrDomain(worker.Domain),
				),
			)
		}
		return nil
	}, inst.ReducerBatchWorkerExecutionAge); err != nil {
		return fmt.Errorf("register ReducerBatchWorkerExecutionAge callback: %w", err)
	}
	return nil
}

// registerReducerBatchWorkerOccupancy appends the worker dimension key used
// by the #10480 batch-claim occupancy gauge.
func registerReducerBatchWorkerOccupancy() {
	metricDimensionKeys = append(metricDimensionKeys, MetricDimensionWorker)
}

// --- Consolidated from instruments_reducer_handler_timeout.go (issue #13610). ---

// HandlerTimeoutBounds provides the configured per-domain handler bounds for
// the timeout gauge (#10866). Implementations read operator configuration
// (never live queue or graph state): the gauge value changes only on
// redeploy, so the callback must be cheap and infallible under load.
type HandlerTimeoutBounds interface {
	// HandlerTimeoutBounds returns the bound in seconds per domain for every
	// known domain. Zero means unbounded.
	HandlerTimeoutBounds(ctx context.Context) (map[string]float64, error)
}

// RegisterReducerHandlerTimeoutGauge registers the
// eshu_dp_reducer_handler_timeout_seconds gauge backed by bounds. One
// callback reads the bounds once per scrape and observes the gauge once per
// known domain, so the series set is the closed domain set with no
// per-intent cardinality. A nil observer registers nothing and reports
// success, so lanes without a configured reducer service keep today's
// instruments byte-identical.
func RegisterReducerHandlerTimeoutGauge(inst *Instruments, meter metric.Meter, bounds HandlerTimeoutBounds) error {
	if inst == nil {
		return errors.New("instruments are required")
	}
	if meter == nil {
		return errors.New("meter is required")
	}
	if bounds == nil {
		return nil
	}

	var err error
	inst.ReducerHandlerTimeoutSeconds, err = meter.Float64ObservableGauge(
		"eshu_dp_reducer_handler_timeout_seconds",
		metric.WithDescription("Configured per-domain reducer handler bound in seconds; zero means unbounded"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return fmt.Errorf("register ReducerHandlerTimeoutSeconds gauge: %w", err)
	}
	if _, err = meter.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		configured, err := bounds.HandlerTimeoutBounds(ctx)
		if err != nil {
			return fmt.Errorf("observe reducer handler timeout bounds: %w", err)
		}
		for domain, bound := range configured {
			if bound < 0 {
				bound = 0
			}
			o.ObserveFloat64(inst.ReducerHandlerTimeoutSeconds, bound,
				metric.WithAttributes(
					attribute.String(MetricDimensionDomain, domain),
				),
			)
		}
		return nil
	}, inst.ReducerHandlerTimeoutSeconds); err != nil {
		return fmt.Errorf("register ReducerHandlerTimeoutSeconds callback: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_reducer_requeue.go (issue #13610). ---

// RequeueReasonObserver is the optional queue-observer surface for the
// #11615 per-reason queue signals. RequeueReasonDepths reports live queue
// depth by stage, status, and requeue reason (NULL reads as
// legacy_unclassified); RequeueReasonOldestAge reports the oldest
// outstanding-item age in seconds by requeue reason. The store implements it
// over the same active-rows CTE that powers queue depth and age, so the
// reason breakdown costs no new scan beyond the existing poll's GROUP BY.
type RequeueReasonObserver interface {
	RequeueReasonDepths(ctx context.Context) (map[string]map[string]map[string]int64, error)
	RequeueReasonOldestAge(ctx context.Context) (map[string]float64, error)
}

// registerReducerRequeueInstruments registers the #11615 requeue counter on
// inst: one add per actually-transitioned row, labeled by closed-vocabulary
// reason only (never domain, scope, or work-item id).
func registerReducerRequeueInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	inst.ReducerRequeueTotal, err = meter.Int64Counter(
		"eshu_dp_reducer_requeue_total",
		metric.WithDescription("Reducer queue rows returned to an outstanding state, by closed-vocabulary requeue reason. Every requeue writer emits its actually-transitioned row count; claimed or running rows newly flagged for replay-debt count at schedule time, and the database ACK-trigger conversion they later cause is never double-counted."),
	)
	if err != nil {
		return fmt.Errorf("register ReducerRequeueTotal counter: %w", err)
	}
	return nil
}

// registerRequeueReasonGauges registers the live per-reason depth and age
// gauges on the same poll that already powers queue depth and age. The
// legacy_unclassified series is the rollout-ramp proof: it must trend to ~0
// for reducer rows as the fleet rolls, and any plateau is a missed writer.
func registerRequeueReasonGauges(inst *Instruments, meter metric.Meter, obs RequeueReasonObserver) error {
	var err error
	inst.RequeueReasonDepth, err = meter.Int64ObservableGauge(
		"eshu_dp_reducer_requeue_depth",
		metric.WithDescription("Live reducer queue depth by stage, status, and requeue reason; NULL reasons read as legacy_unclassified"),
		metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
			depths, err := obs.RequeueReasonDepths(ctx)
			if err != nil {
				return fmt.Errorf("requeue reason depths: %w", err)
			}
			for stage, statuses := range depths {
				for status, reasons := range statuses {
					for reason, count := range reasons {
						o.Observe(
							count,
							metric.WithAttributes(
								attribute.String("queue", stage),
								attribute.String(MetricDimensionStatus, status),
								attribute.String(MetricDimensionReason, reason),
							),
						)
					}
				}
			}
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register RequeueReasonDepth gauge: %w", err)
	}
	inst.RequeueReasonOldestAge, err = meter.Float64ObservableGauge(
		"eshu_dp_reducer_requeue_oldest_age_seconds",
		metric.WithDescription("Age in seconds of the oldest outstanding reducer queue item by requeue reason; NULL reasons read as legacy_unclassified"),
		metric.WithUnit("s"),
		metric.WithFloat64Callback(func(ctx context.Context, o metric.Float64Observer) error {
			ages, err := obs.RequeueReasonOldestAge(ctx)
			if err != nil {
				return fmt.Errorf("requeue reason oldest age: %w", err)
			}
			for reason, age := range ages {
				o.Observe(
					age,
					metric.WithAttributes(
						attribute.String(MetricDimensionReason, reason),
					),
				)
			}
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register RequeueReasonOldestAge gauge: %w", err)
	}
	return nil
}

// RecordReducerRequeue counts actually-transitioned requeue rows under one
// closed-vocabulary reason. Nil instruments or an unregistered counter are a
// safe no-op so existing construction sites keep working. Callers in a
// caller-owned transaction must accumulate and emit after commit; a
// rolled-back transaction must not count. Count the rows that transitioned
// (RowsAffected where matched equals transitioned, RETURNING-derived counts
// for the CASE writers), never the rows merely matched.
func RecordReducerRequeue(ctx context.Context, inst *Instruments, reason RequeueReason, count int64) {
	if inst == nil || inst.ReducerRequeueTotal == nil {
		return
	}
	if count <= 0 {
		return
	}
	inst.ReducerRequeueTotal.Add(ctx, count, metric.WithAttributes(AttrRequeueReason(reason)))
}

// --- Consolidated from instruments_reducer_stale_sweep.go (issue #13610). ---

// registerReducerStaleSweepInstruments registers the #10863 periodic
// stale-generation sweep signals on inst: rows terminalized per cycle
// (the cleanup volume an operator watches after claim-time supersession
// moved out of the claim), one pass count per cycle, and cycle duration,
// both by the closed outcome set (ok, failed) on the existing outcome
// dimension. No scope, domain, or work-item label: the sweep is a
// whole-queue maintenance statement.
func registerReducerStaleSweepInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ReducerStaleSweptRows, err = meter.Int64Counter(
		"eshu_dp_reducer_stale_generation_swept_rows_total",
		metric.WithDescription("Reducer fact_work_items rows terminalized as superseded by the periodic stale-generation sweep"),
	); err != nil {
		return fmt.Errorf("register ReducerStaleSweptRows counter: %w", err)
	}
	if inst.ReducerStaleSweepPasses, err = meter.Int64Counter(
		"eshu_dp_reducer_stale_generation_sweep_passes_total",
		metric.WithDescription("Periodic reducer stale-generation sweep cycles by outcome (ok, failed)"),
	); err != nil {
		return fmt.Errorf("register ReducerStaleSweepPasses counter: %w", err)
	}
	if inst.ReducerStaleSweepDuration, err = meter.Float64Histogram(
		"eshu_dp_reducer_stale_generation_sweep_duration_seconds",
		metric.WithDescription("Periodic reducer stale-generation sweep cycle duration in seconds by outcome (ok, failed)"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30),
	); err != nil {
		return fmt.Errorf("register ReducerStaleSweepDuration histogram: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_reducer_waiting.go (issue #13610). ---

// MetricDimensionWaitingWakeSite labels eshu_dp_reducer_waiting_wake_total
// with where the #10876 waiting wake ran. The value set is closed:
// in-tx provider saves, the audit, the #11104 exact-phase wake inside and
// after the phase publish, the #11228 projector Ack re-wake after its
// commit, the #11250 winners, relationship-activation, and coarse-phase
// post-commit re-wakes, and the #11256 park rendezvous. On eshu_dp_reducer_waiting_fallback_resolved_total it carries the
// reason's registered wake site from the waiting registry instead (in_tx,
// completion_event, audit, or unregistered), also a closed set (#11228).
const MetricDimensionWaitingWakeSite = "wake_site"

// Waiting wake sites (#10876).
const (
	// WaitingWakeSiteInTx is a wake inside a providing save's transaction.
	WaitingWakeSiteInTx = "in_tx"
	// WaitingWakeSiteAudit is the 5-minute slow audit reopening a wait whose
	// provider already committed.
	WaitingWakeSiteAudit = "audit"
	// WaitingWakeSitePhaseExactInTx is the exact-key phase_committed wake
	// inside the phase publish's transaction (#11104): it reopens waits on
	// one generation's own (keyspace, phase) row, today the cross-repo
	// backward-evidence deferral.
	WaitingWakeSitePhaseExactInTx = "phase_exact_in_tx"
	// WaitingWakeSitePhaseExactPostCommit is the exact-key re-wake after the
	// phase publish committed (#11104), covering a waiter that parked inside
	// the publisher's open window.
	WaitingWakeSitePhaseExactPostCommit = "phase_exact_post_commit"
	// WaitingWakeSiteParkRendezvous is a generation-activation wait that
	// found an activation of its provider scope in flight while parking
	// (#11256). The park stood behind that activation's commit before its
	// satisfaction check, so the activation's wake could not miss it. Outcomes
	// are WaitingWakeOutcomeWaited, WaitingWakeOutcomeTimeout and
	// WaitingWakeOutcomeError; an uncontended park records nothing.
	WaitingWakeSiteParkRendezvous = "park_rendezvous"
	// WaitingWakeSiteAckPostCommit is the projector Ack's re-wake after its
	// transaction committed (#11228), covering a waiter that parked inside
	// the Ack's open window: the generation_active, producer-terminal, and
	// terminal-generation wakes run again on the pool connection.
	WaitingWakeSiteAckPostCommit = "ack_post_commit"
	// WaitingWakeSiteWinnersPostCommit is the winners-watermark re-wake after
	// a keyed, sharded, or full winners resweep commits (#11250).
	WaitingWakeSiteWinnersPostCommit = "winners_post_commit"
	// WaitingWakeSiteRelationshipPostCommit is the coarse and narrowed
	// relationship_generation_active re-wake after activateWithConsumerWake
	// commits (#11250).
	WaitingWakeSiteRelationshipPostCommit = "relationship_post_commit"
	// WaitingWakeSitePhaseCoarsePostCommit is the coarse {scope_id,
	// generation_id} phase_committed re-wake after a tx-backed phase publish
	// commits (#11250).
	WaitingWakeSitePhaseCoarsePostCommit = "phase_coarse_post_commit"
)

// Waiting wake outcomes (#10876), recorded on the existing outcome dimension.
const (
	// WaitingWakeOutcomeReopened means the wake statement reopened at least
	// one parked queue row.
	WaitingWakeOutcomeReopened = "reopened"
	// WaitingWakeOutcomeNoop means the wake statement ran and reopened nobody.
	WaitingWakeOutcomeNoop = "noop"
	// WaitingWakeOutcomeError means the wake statement failed; the providing
	// save rolls back (in-tx), the post-commit caller logs and keeps the
	// committed outcome (#11016), or the audit logs and retries next cycle. On
	// the park_rendezvous site it means a rendezvous statement failed; the park
	// proceeds to its satisfaction check and the audit bounds a missed wake.
	WaitingWakeOutcomeError = "error"
	// WaitingWakeOutcomeWaited means a parking wait stood behind an in-flight
	// activation of its provider scope and proceeded after it committed.
	WaitingWakeOutcomeWaited = "waited"
	// WaitingWakeOutcomeTimeout means the park stopped waiting for the
	// activation at its bound and parked as before; the audit and the backstop
	// bound the wake.
	WaitingWakeOutcomeTimeout = "timeout"
)

// Outcomes of eshu_dp_reducer_waiting_fallback_resolved_total (#11228), the
// count of parked waits a fallback resolved instead of a wake. The
// audit-reopened outcome reuses WaitingWakeOutcomeReopened.
const (
	// WaitingAuditOutcomeReconciled labels a wait whose queue row had
	// already left the parked state through another path (a completion
	// fanout, a replay, a supersede sweep, a wake on a sibling key, or the
	// backstop claim counted earlier as WaitingResolvedOutcomeBackstop), so
	// the audit only dropped its wait row.
	WaitingAuditOutcomeReconciled = "reconciled"
	// WaitingResolvedOutcomeBackstop labels a wait the reducer claimed at
	// its 10-minute backstop with its wait row still present: no wake and
	// no audit reopened it in time.
	WaitingResolvedOutcomeBackstop = "backstop"
)

// Reasons on eshu_dp_reducer_waiting_reconcile_skipped_total (closed set,
// #12621).
const (
	// WaitingReconcileSkipRowUnavailable means the wait row's lock was not
	// free: a re-park, a wake, or another auditor holds it, or it is already
	// gone.
	WaitingReconcileSkipRowUnavailable = "wait_row_unavailable"
	// WaitingReconcileSkipRowParked means the queue row, re-read under the
	// wait row's lock, is parked again: a re-park adopted the wait row.
	WaitingReconcileSkipRowParked = "queue_row_parked"
)

// AttrWaitingWakeSite returns a wake_site attribute. v must be one of the
// WaitingWakeSite* constants.
func AttrWaitingWakeSite(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionWaitingWakeSite, v)
}

// registerReducerWaitingInstruments registers the #10876 waiting set-aside
// signals on inst: one counter per wake statement by site and outcome, one
// counter for audit reopens that an earlier pass should have caught
// (missed wakes), one counter of waits a fallback (the audit or the
// backstop) resolved instead of a wake, by reason, the reason's registered
// wake site, and outcome (#11228), one counter of audit reconciles skipped to
// protect a wait row (#12621), and two gauges the audit records per reason
// (failure_class): parked-wait count and oldest-wait age in seconds. The
// gauges have no callback: the audit is the only writer and it already
// holds the database handle the counts come from.
func registerReducerWaitingInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ReducerWaitingWake, err = meter.Int64Counter(
		"eshu_dp_reducer_waiting_wake_total",
		metric.WithDescription("Reducer waiting-set-aside wake statements by site (in_tx: inside a providing save's transaction; audit: the 5-minute slow audit; phase_exact_in_tx and phase_exact_post_commit: the exact-phase wake inside and after the phase publish; ack_post_commit: the projector Ack re-wake after its commit; winners_post_commit, relationship_post_commit, and phase_coarse_post_commit: the post-commit re-wakes for winners resweeps, relationship activations, and tx-backed coarse phase publishes; park_rendezvous: a generation-activation wait that stood behind an in-flight activation of its provider while parking) and outcome (reopened, noop, error; waited, timeout, error for park_rendezvous)"),
	); err != nil {
		return fmt.Errorf("register ReducerWaitingWake counter: %w", err)
	}
	if inst.ReducerWaitingMissedWake, err = meter.Int64Counter(
		"eshu_dp_reducer_waiting_missed_wake_total",
		metric.WithDescription("Reducer waits the audit reopened a full audit interval after they parked, meaning an earlier pass should have caught them"),
	); err != nil {
		return fmt.Errorf("register ReducerWaitingMissedWake counter: %w", err)
	}
	if inst.ReducerWaitingKeyBounded, err = meter.Int64Counter(
		"eshu_dp_reducer_waiting_key_bounded_total",
		metric.WithDescription("Narrowed corpus waits whose key could not carry the full blocking or read scope set inside the reducer_waiting_items primary-key btree row limit, by reason (cut: parked with a sorted prefix; unrepresentable: nothing parked and the queue's 10-minute backstop retries; index_row_rejected: Postgres still rejected the park INSERT with SQLSTATE 54000 and Fail logged it and returned nil). A parked wait still wakes on its retained scopes and the retried handler re-checks the full fence"),
	); err != nil {
		return fmt.Errorf("register ReducerWaitingKeyBounded counter: %w", err)
	}
	if inst.ReducerWaitingParkDeadlockRetries, err = meter.Int64Counter(
		"eshu_dp_reducer_waiting_park_deadlock_retries_total",
		metric.WithDescription("Atomic waiting-park attempts Postgres aborted with a deadlock (SQLSTATE 40P01) that ReducerQueue.Fail is about to retry, by phase (park_transaction: the whole park transaction re-runs; recheck: only the post-commit satisfaction re-check re-runs) and failure_class (deadlock). Bounded by the shared claim-conflict attempt bound with jittered backoff"),
	); err != nil {
		return fmt.Errorf("register ReducerWaitingParkDeadlockRetries counter: %w", err)
	}
	if inst.ReducerWaitingFallbackResolved, err = meter.Int64Counter(
		"eshu_dp_reducer_waiting_fallback_resolved_total",
		metric.WithDescription("Parked reducer waits a fallback resolved instead of a wake, by reason (failure_class), the reason's registered wake site (wake_site: in_tx, completion_event, audit, or unregistered) and outcome (reopened: the slow audit reopened a satisfied wait; backstop: the reducer claimed the row at its 10-minute backstop with its wait row still present; reconciled: the queue row had already left the parked state and the audit dropped its wait row). A reopened or backstop count on a reason whose wake_site is not audit is a lost wake"),
	); err != nil {
		return fmt.Errorf("register ReducerWaitingFallbackResolved counter: %w", err)
	}
	if inst.ReducerWaitingReconcileSkipped, err = meter.Int64Counter(
		"eshu_dp_reducer_waiting_reconcile_skipped_total",
		metric.WithDescription("Wait-row reconciles the waiting audit skipped for a later pass instead of deleting, by failure_class and reason (wait_row_unavailable: a re-park, wake, or other auditor holds the wait row or it is already gone; queue_row_parked: the queue row re-read under the wait row's lock is parked again)"),
	); err != nil {
		return fmt.Errorf("register ReducerWaitingReconcileSkipped counter: %w", err)
	}
	if inst.ReducerWaitingCount, err = meter.Int64Gauge(
		"eshu_dp_reducer_waiting_items",
		metric.WithDescription("Parked reducer waits by reason (failure_class), recorded by the waiting audit each cycle"),
	); err != nil {
		return fmt.Errorf("register ReducerWaitingCount gauge: %w", err)
	}
	if inst.ReducerWaitingOldestAge, err = meter.Int64Gauge(
		"eshu_dp_reducer_waiting_oldest_age_seconds",
		metric.WithDescription("Age in seconds of the oldest parked reducer wait by reason (failure_class), recorded by the waiting audit each cycle"),
	); err != nil {
		return fmt.Errorf("register ReducerWaitingOldestAge gauge: %w", err)
	}
	return nil
}

// registerReducerWaiting appends the waiting wake-site dimension (#10876).
// reason is already in the root registry.
func registerReducerWaiting() {
	metricDimensionKeys = append(metricDimensionKeys, MetricDimensionWaitingWakeSite)
}

// --- Consolidated from instruments_relationship_maintenance.go (issue #13610). ---

// MetricDimensionTriggerKind labels incremental relationship maintenance trigger
// duration histograms with the closed trigger_kind enum.
const MetricDimensionTriggerKind = "trigger_kind"

// Closed label values for Option 2A relationship maintenance telemetry (#11942 Stage 2B).
const (
	RelationshipIncrementalTriggerKindObligation         = "obligation"
	RelationshipIncrementalTriggerKindProducerActivation = "producer_activation"
	RelationshipIncrementalTriggerKindCompletionWake     = "completion_wake"
	RelationshipIncrementalTriggerKindBackstop           = "backstop"

	RelationshipMaintenanceOutcomeSuccess   = "success"
	RelationshipMaintenanceOutcomeSkipped   = "skipped"
	RelationshipMaintenanceOutcomeError     = "error"
	RelationshipMaintenanceOutcomeContended = "contended"
	RelationshipMaintenanceOutcomeLeaseLost = "lease_lost"

	RelationshipBackstopDriftReasonMissingPhase       = "missing_phase"
	RelationshipBackstopDriftReasonReopenOwed         = "reopen_owed"
	RelationshipBackstopDriftReasonMemoStale          = "memo_stale"
	RelationshipBackstopDriftReasonArgoCDStale        = "argocd_stale"
	RelationshipBackstopDriftReasonCorrelationChanged = "correlation_changed"
)

var relationshipMaintenanceDurationBuckets = []float64{
	0.001, 0.01, 0.05, 0.1, 0.5, 1, 5, 10, 30, 60, 300,
}

func registerRelationshipMaintenanceInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.RelationshipIncrementalTriggerDuration, err = meter.Float64Histogram(
		"eshu_dp_relationship_incremental_trigger_duration_seconds",
		metric.WithDescription("Duration of incremental relationship maintenance triggers, labeled by trigger_kind (obligation, producer_activation, completion_wake, backstop) and outcome (success, skipped, error)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(relationshipMaintenanceDurationBuckets...),
	); err != nil {
		return fmt.Errorf("register RelationshipIncrementalTriggerDuration histogram: %w", err)
	}
	if inst.RelationshipBackstopDrift, err = meter.Int64Counter(
		"eshu_dp_relationship_backstop_drift_total",
		metric.WithDescription("Drifted partitions or changed correlation domains repaired by the sharded relationship backstop, labeled by closed reason (missing_phase, reopen_owed, memo_stale, argocd_stale, correlation_changed)"),
	); err != nil {
		return fmt.Errorf("register RelationshipBackstopDrift counter: %w", err)
	}
	if inst.RelationshipBackstopShardDuration, err = meter.Float64Histogram(
		"eshu_dp_relationship_backstop_shard_duration_seconds",
		metric.WithDescription("Wall time of one sharded relationship backstop shard tick, labeled by outcome (success, contended, lease_lost, error)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(relationshipMaintenanceDurationBuckets...),
	); err != nil {
		return fmt.Errorf("register RelationshipBackstopShardDuration histogram: %w", err)
	}
	return nil
}

// RecordRelationshipIncrementalTrigger records one incremental relationship
// maintenance trigger execution (obligation, producer_activation,
// completion_wake, or backstop). Nil-safe.
func (i *Instruments) RecordRelationshipIncrementalTrigger(
	ctx context.Context,
	triggerKind string,
	outcome string,
	duration time.Duration,
) {
	if i == nil || i.RelationshipIncrementalTriggerDuration == nil {
		return
	}
	i.RelationshipIncrementalTriggerDuration.Record(
		ctx,
		duration.Seconds(),
		metric.WithAttributes(
			attribute.String(MetricDimensionTriggerKind, triggerKind),
			attribute.String(MetricDimensionOutcome, outcome),
		),
	)
}

// RecordRelationshipBackstopDrift records drifted partitions or correlation
// repairs observed by the sharded relationship backstop. Nil-safe.
func (i *Instruments) RecordRelationshipBackstopDrift(
	ctx context.Context,
	reason string,
	count int64,
) {
	if i == nil || i.RelationshipBackstopDrift == nil || count <= 0 {
		return
	}
	i.RelationshipBackstopDrift.Add(
		ctx,
		count,
		metric.WithAttributes(attribute.String(MetricDimensionReason, reason)),
	)
}

// RecordRelationshipBackstopShard records one sharded backstop tick duration
// and closed outcome (success, contended, lease_lost, error). Nil-safe.
func (i *Instruments) RecordRelationshipBackstopShard(
	ctx context.Context,
	outcome string,
	duration time.Duration,
) {
	if i == nil || i.RelationshipBackstopShardDuration == nil {
		return
	}
	i.RelationshipBackstopShardDuration.Record(
		ctx,
		duration.Seconds(),
		metric.WithAttributes(attribute.String(MetricDimensionOutcome, outcome)),
	)
}

// --- Consolidated from instruments_shared_projection_cycle.go (issue #13610). ---

// Closed outcome values for
// eshu_dp_shared_projection_partition_visits_total (#7724). Every
// (domain, partition) cell records exactly one outcome per cycle, so the
// counter is the issue's idle-claim-attempt signal: every outcome except
// backoff_skipped is one partition lease claim attempt.
const (
	// SharedProjectionVisitOutcomeVisited means the lease was acquired and
	// the visit completed without error. Error visits record the error
	// outcome instead (they hold backoff and retry next cycle); lease
	// losses record lease_held.
	SharedProjectionVisitOutcomeVisited = "visited"
	// SharedProjectionVisitOutcomeBackoffSkipped means per-partition
	// backoff skipped the cell: no lease claim, no selection.
	SharedProjectionVisitOutcomeBackoffSkipped = "backoff_skipped"
	// SharedProjectionVisitOutcomeLeaseHeld means the lease claim lost
	// to another owner.
	SharedProjectionVisitOutcomeLeaseHeld = "lease_held"
	// SharedProjectionVisitOutcomeError means the visit failed (claim,
	// selection, write, or completion error) and holds backoff.
	SharedProjectionVisitOutcomeError = "error"
)

// Closed kind values for the eshu_dp_shared_projection_prefetch_*
// instruments (#7724). They mirror sharedintent.PrefetchKind; the worker
// maps that type onto these labels explicitly.
const (
	// SharedProjectionPrefetchKindAcceptance is the accepted-generation
	// prefetch over shared_projection_acceptance, re-queried fresh every
	// widen round and never cached.
	SharedProjectionPrefetchKindAcceptance = "acceptance"
	// SharedProjectionPrefetchKindReadiness is the graph-projection-phase
	// readiness prefetch over graph_projection_phase_state, served
	// through the cross-round cache except for the #7121 drain re-read.
	SharedProjectionPrefetchKindReadiness = "readiness"
)

// sharedProjectionPrefetchBuckets bounds the #7724 prefetch store-time
// histogram, shared with the bucket audit table so a future retune
// cannot drift one without the other.
var sharedProjectionPrefetchBuckets = []float64{0.0001, 0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}

// registerSharedProjectionCycle registers the #7724 shared-projection
// visit/backoff/prefetch instruments on inst. Labels are closed bounded
// sets: domain (the fixed sharedProjectionDomains list), outcome (the
// four visit outcomes above), kind (acceptance, readiness), and
// partition_id (the 0-based slot). No intent, scope, generation, key, or
// owner value ever rides a label.
func registerSharedProjectionCycle(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SharedProjectionPartitionVisits, err = meter.Int64Counter(
		"eshu_dp_shared_projection_partition_visits_total",
		metric.WithDescription("Shared-projection partition visits by domain and outcome (visited, backoff_skipped, lease_held, error); every non-skipped visit is one lease claim attempt"),
	); err != nil {
		return fmt.Errorf("register SharedProjectionPartitionVisits counter: %w", err)
	}
	if inst.SharedProjectionPartitionBackoff, err = meter.Float64Gauge(
		"eshu_dp_shared_projection_partition_backoff_seconds",
		metric.WithDescription("Current per-partition backoff delay by domain and partition_id; 0 means full cadence"),
	); err != nil {
		return fmt.Errorf("register SharedProjectionPartitionBackoff gauge: %w", err)
	}
	if inst.SharedProjectionCycleBackoff, err = meter.Float64Gauge(
		"eshu_dp_shared_projection_cycle_backoff_seconds",
		metric.WithDescription("Current global shared-projection cycle backoff interval, sampled every cycle"),
	); err != nil {
		return fmt.Errorf("register SharedProjectionCycleBackoff gauge: %w", err)
	}
	if inst.SharedProjectionPartitionsAtMaxBackoff, err = meter.Int64Gauge(
		"eshu_dp_shared_projection_partitions_at_max_backoff",
		metric.WithDescription("Partitions pinned at T_max backoff, sampled every cycle"),
	); err != nil {
		return fmt.Errorf("register SharedProjectionPartitionsAtMaxBackoff gauge: %w", err)
	}
	if inst.SharedProjectionPrefetchKeys, err = meter.Int64Counter(
		"eshu_dp_shared_projection_prefetch_keys_total",
		metric.WithDescription("Distinct prefetch keys submitted to the store by domain and kind (acceptance, readiness); readiness counts only queried keys, cache hits are separate"),
	); err != nil {
		return fmt.Errorf("register SharedProjectionPrefetchKeys counter: %w", err)
	}
	if inst.SharedProjectionPrefetchQueries, err = meter.Int64Counter(
		"eshu_dp_shared_projection_prefetch_queries_total",
		metric.WithDescription("Prefetch SQL queries issued by domain and kind; batched prefetches issue at most ceil(keys/1000)"),
	); err != nil {
		return fmt.Errorf("register SharedProjectionPrefetchQueries counter: %w", err)
	}
	if inst.SharedProjectionPrefetchRows, err = meter.Int64Counter(
		"eshu_dp_shared_projection_prefetch_rows_total",
		metric.WithDescription("Prefetch rows returned by domain and kind (found keys)"),
	); err != nil {
		return fmt.Errorf("register SharedProjectionPrefetchRows counter: %w", err)
	}
	if inst.SharedProjectionPrefetchCacheHits, err = meter.Int64Counter(
		"eshu_dp_shared_projection_prefetch_cache_hits_total",
		metric.WithDescription("Readiness answers served from the cross-round cache by domain and kind; acceptance never records hits"),
	); err != nil {
		return fmt.Errorf("register SharedProjectionPrefetchCacheHits counter: %w", err)
	}
	if inst.SharedProjectionPrefetchDuration, err = meter.Float64Histogram(
		"eshu_dp_shared_projection_prefetch_seconds",
		metric.WithDescription("Prefetch store time by domain and kind"),
		metric.WithExplicitBucketBoundaries(sharedProjectionPrefetchBuckets...),
	); err != nil {
		return fmt.Errorf("register SharedProjectionPrefetchDuration histogram: %w", err)
	}
	if inst.SharedProjectionSelectionRounds, err = meter.Int64Counter(
		"eshu_dp_shared_projection_selection_rounds_total",
		metric.WithDescription("Selection widen rounds run by domain"),
	); err != nil {
		return fmt.Errorf("register SharedProjectionSelectionRounds counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_workflow_claim_stats.go (issue #13610). ---

// AttrWorkflowStatsAnalyzeSite returns a site attribute for the
// post-admission stats ANALYZE counter. v must be one of the
// contract.WorkflowStatsAnalyzeSite* constants.
func AttrWorkflowStatsAnalyzeSite(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionSite, v)
}

// registerWorkflowClaimStatsInstruments registers the #9871 post-admission
// stats ANALYZE counter on inst: one increment per admission that reached
// the statistics gate with rows admitted, labeled by closed site and
// outcome sets, with no scope, run, or work-item id.
func registerWorkflowClaimStatsInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.WorkflowWorkItemsStatsAnalyze, err = meter.Int64Counter(
		"eshu_dp_workflow_work_items_stats_analyze_total",
		metric.WithDescription("Post-admission ANALYZE (SKIP_LOCKED) on workflow_work_items by admission site (enqueue, guarded, scanner) and outcome (analyzed, skipped, failed)"),
	); err != nil {
		return fmt.Errorf("register WorkflowWorkItemsStatsAnalyze counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_workload_candidate_probe.go (issue #13610). ---

// Workload candidate-probe outcomes (#9986), recorded on the outcome
// dimension of eshu_dp_reducer_workload_candidate_probe_total. The value set
// is closed.
const (
	// WorkloadCandidateProbeOutcomeMayHold means the probe found a repository
	// identity joined to a file fact whose parsed payload holds a value the
	// workload extraction reads, so the bulk-load pre-gate evaluates the
	// own-generation gate before the load and may shed it. The corpus-wide
	// fence does not shed on the fused production loader (#9986).
	WorkloadCandidateProbeOutcomeMayHold = "may_hold"
	// WorkloadCandidateProbeOutcomeNoCandidates means the probe found no such
	// pair; the loader takes the normal load, then the post-load gates.
	WorkloadCandidateProbeOutcomeNoCandidates = "no_candidates"
	// WorkloadCandidateProbeOutcomeError means the probe statement failed and
	// the loader fell back to the full bulk load. A steady error rate means
	// the bulk-load shed is not firing at all.
	WorkloadCandidateProbeOutcomeError = "error"
)

// Workload candidate-probe error cause classes (#9986), recorded on the
// cause_class dimension. The value set is closed; none accompanies every
// non-error outcome.
const (
	// WorkloadCandidateProbeCauseNone accompanies may_hold and no_candidates.
	WorkloadCandidateProbeCauseNone = "none"
	// WorkloadCandidateProbeCauseCanceled means the caller's context was
	// canceled mid-probe (shutdown or lease loss).
	WorkloadCandidateProbeCauseCanceled = "canceled"
	// WorkloadCandidateProbeCauseDeadline means the probe exceeded a deadline.
	WorkloadCandidateProbeCauseDeadline = "deadline"
	// WorkloadCandidateProbeCauseSQLInvalid means PostgreSQL rejected the
	// statement itself (SQLSTATE class 42: syntax error or access rule).
	// This is the #9986 failure shape and never self-heals.
	WorkloadCandidateProbeCauseSQLInvalid = "sql_invalid"
	// WorkloadCandidateProbeCauseConnection means a connection-class
	// failure: SQLSTATE class 08, or a client-side failure that carries no
	// SQLSTATE (a refused or timed-out dial, a reset connection, a dropped or
	// closed pooled connection). A caller context cancel or deadline is
	// classed canceled or deadline instead.
	WorkloadCandidateProbeCauseConnection = "connection"
	// WorkloadCandidateProbeCauseResource means a server resource or
	// operator-intervention failure (SQLSTATE classes 53 and 57).
	WorkloadCandidateProbeCauseResource = "resource"
	// WorkloadCandidateProbeCauseOther is every other probe failure.
	WorkloadCandidateProbeCauseOther = "other"
)

// registerWorkloadCandidateProbeInstruments registers the #9986 probe-outcome
// counter on inst. One increment per probe call, labeled only by the closed
// outcome and cause_class sets, with no scope or generation label.
func registerWorkloadCandidateProbeInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ReducerWorkloadCandidateProbe, err = meter.Int64Counter(
		"eshu_dp_reducer_workload_candidate_probe_total",
		metric.WithDescription("Workload bulk-load pre-gate candidate-precondition probe calls by outcome (may_hold, no_candidates, error) and error cause_class"),
	); err != nil {
		return fmt.Errorf("register ReducerWorkloadCandidateProbe counter: %w", err)
	}
	return nil
}
