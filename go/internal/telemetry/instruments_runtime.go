// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry //nolint:filelength // Consolidated instrument registrations for the runtime domain (#13610); the registry is reviewed as one table per domain, mirroring instruments.go.

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// --- Consolidated from instruments_activation_obligation.go (issue #13610). ---

// activationObligationMaintenanceBuckets span a no-op or targeted callback
// (milliseconds) to a whole-corpus control-arm pass (minutes).
var activationObligationMaintenanceBuckets = []float64{0.001, 0.01, 0.05, 0.1, 0.5, 1, 5, 10, 30, 60, 300}

// activationObligationAgeBuckets span an obligation claimed right after its
// Ack to one that waited hours for a consumer.
var activationObligationAgeBuckets = []float64{0.1, 1, 5, 15, 30, 60, 300, 900, 3600, 14400, 86400}

// registerActivationObligationInstruments registers the #7584 activation
// obligation consumer's counters, gauges and histograms on inst. Labels are
// closed sets (status, outcome, reason); no scope or generation id is ever a
// label, the consumer's per-obligation log line carries them.
func registerActivationObligationInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ActivationObligations, err = meter.Int64Gauge(
		"eshu_dp_activation_obligations",
		metric.WithDescription("Activation obligation rows by status (pending, leased, completed, obsolete, inapplicable), sampled once per consumer cycle"),
	); err != nil {
		return fmt.Errorf("register ActivationObligations gauge: %w", err)
	}
	if inst.ActivationObligationOldestOpenAge, err = meter.Float64Gauge(
		"eshu_dp_activation_obligation_oldest_open_age_seconds",
		metric.WithDescription("Age of the oldest pending or leased activation obligation, sampled once per consumer cycle"),
		metric.WithUnit("s"),
	); err != nil {
		return fmt.Errorf("register ActivationObligationOldestOpenAge gauge: %w", err)
	}
	if inst.ActivationObligationClaimAge, err = meter.Float64Histogram(
		"eshu_dp_activation_obligation_claim_age_seconds",
		metric.WithDescription("Age of an activation obligation when a consumer claimed it"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(activationObligationAgeBuckets...),
	); err != nil {
		return fmt.Errorf("register ActivationObligationClaimAge histogram: %w", err)
	}
	if inst.ActivationObligationFinalizes, err = meter.Int64Counter(
		"eshu_dp_activation_obligation_finalize_total",
		metric.WithDescription("Activation obligation finalize attempts by outcome (completed, phase_not_ready, work_pending, obsolete, inapplicable, not_owner, missing, lease_lost, error)"),
	); err != nil {
		return fmt.Errorf("register ActivationObligationFinalizes counter: %w", err)
	}
	if inst.ActivationObligationWoken, err = meter.Int64Counter(
		"eshu_dp_activation_obligation_woken_total",
		metric.WithDescription("deployment_mapping rows made visible by committed activation obligation wakes"),
	); err != nil {
		return fmt.Errorf("register ActivationObligationWoken counter: %w", err)
	}
	if inst.ActivationObligationMaintenanceDuration, err = meter.Float64Histogram(
		"eshu_dp_activation_obligation_maintenance_duration_seconds",
		metric.WithDescription("Activation maintenance callback duration by outcome (success, error); the count is the callback count"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(activationObligationMaintenanceBuckets...),
	); err != nil {
		return fmt.Errorf("register ActivationObligationMaintenanceDuration histogram: %w", err)
	}
	if inst.ActivationObligationCatchUpInserted, err = meter.Int64Counter(
		"eshu_dp_activation_obligation_catch_up_inserted_total",
		metric.WithDescription("Activation obligations owed by catch-up to already-active generations missing their phase"),
	); err != nil {
		return fmt.Errorf("register ActivationObligationCatchUpInserted counter: %w", err)
	}
	if inst.ActivationObligationPruned, err = meter.Int64Counter(
		"eshu_dp_activation_obligation_pruned_total",
		metric.WithDescription("Finished activation obligations deleted by the bounded prune"),
	); err != nil {
		return fmt.Errorf("register ActivationObligationPruned counter: %w", err)
	}
	if inst.ActivationObligationFailures, err = meter.Int64Counter(
		"eshu_dp_activation_obligation_failures_total",
		metric.WithDescription("Activation obligation consumer step failures by reason (claim, finalize, finalize_lock_timeout, maintenance, maintenance_timeout, catalog_changed, no_memo_baseline, closure_too_deep, fact_load_budget_exceeded, catch_up, prune, stats); the four hold reasons are held refusals, not errors, and finalize_lock_timeout is lock contention logged at Warn"),
	); err != nil {
		return fmt.Errorf("register ActivationObligationFailures counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_completion_wake.go (issue #13610). ---

// Completion-wake outcomes (#8294), recorded on the existing outcome
// dimension. The value set is closed.
const (
	// CompletionWakeOutcomeReopened means the wake transaction reopened at
	// least one succeeded item or flagged at least one in-flight item for
	// replay after its ACK.
	CompletionWakeOutcomeReopened = "reopened"
	// CompletionWakeOutcomeNoop means the wake transaction ran and matched
	// nobody: every overlapping item's recorded input still holds.
	CompletionWakeOutcomeNoop = "noop"
	// CompletionWakeOutcomeContention means the wake transaction hit
	// lock_timeout (55P03) or deadlock (40P01) and rolled back (#11875).
	CompletionWakeOutcomeContention = "contention"
	// CompletionWakeOutcomeError means the wake transaction failed for a
	// non-contention reason and rolled back; the resolution item retries.
	CompletionWakeOutcomeError = "error"
)

// registerCompletionWakeInstruments registers the #8294 completion-wake
// counter on inst. One increment per wake transaction, never per row: the
// only label is the closed outcome set, with no scope or work-item id. The
// reopened row count rides eshu_dp_correlation_reopened_total alongside the
// maintenance reopen.
func registerCompletionWakeInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ReducerCompletionWake, err = meter.Int64Counter(
		"eshu_dp_reducer_completion_wake_total",
		metric.WithDescription("Completion-driven deployable_unit_correlation wake transactions after resolved-relationship resolution by outcome (reopened, noop, contention, error)"),
	); err != nil {
		return fmt.Errorf("register ReducerCompletionWake counter: %w", err)
	}
	return nil
}

// registerCrossScopeCompletionInstruments registers the #10972 skipped-marker
// counter on inst. One add per committed completion fan-out, by the producer
// domain on the existing domain dimension (a closed set from the crossscope
// dependency catalog), never a scope or work-item id.
func registerCrossScopeCompletionInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.CrossScopeCompletionMarkersSkipped, err = meter.Int64Counter(
		"eshu_dp_cross_scope_completion_markers_skipped_total",
		metric.WithDescription("Census of manifest markers in an eligible state at an active generation, added once per committed cross-scope completion fan-out for a producer that feeds supply_chain_impact, by producer domain; an upper bound on the re-pends avoided, not a measured saving"),
	); err != nil {
		return fmt.Errorf("register CrossScopeCompletionMarkersSkipped counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_cross_scope_completion_suppressed.go (issue #13610). ---

// registerCrossScopeCompletionSuppressedInstruments registers the counter of
// producer passes whose acknowledgement skips the cross-scope completion event
// because the pass wrote nothing a consumer reads (#10972 PR-4), labeled by
// producer domain only. ci_cd_run_correlation is the one domain that counts it
// today; a pass with a pending completion-owed marker still emits, so the
// counter can overstate suppression by the rare commit-then-crash retries.
func registerCrossScopeCompletionSuppressedInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.CrossScopeCompletionSuppressed, err = meter.Int64Counter(
		"eshu_dp_cross_scope_completion_suppressed_total",
		metric.WithDescription("Producer passes whose acknowledgement adds no cross-scope completion event because the pass changed nothing a consumer reads, by producer domain"),
	); err != nil {
		return fmt.Errorf("register CrossScopeCompletionSuppressed counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_maintenance_reopen_owed.go (issue #13610). ---

// registerMaintenanceReopenOwedInstruments registers the #11728 owed-set
// signals for the periodic deferred-maintenance reopen. All three carry only
// the domain label (deployment_mapping, code_import_repo_edge) and are
// recorded once per committed pass, never per row.
//
// The owed set is the durable record of replays the bounded reopen wave
// deferred. eshu_dp_maintenance_reopen_owed_partitions and
// eshu_dp_maintenance_reopen_owed_oldest_age_seconds are recorded every
// pass, zero included, so a flat-nonzero size or a rising oldest age shows a
// debt that is not draining. eshu_dp_maintenance_reopen_owed_replayed_total
// counts owed partitions the wave admitted and reopened that an earlier pass
// left owed. The whole pass also owes every partition its fan-in may publish
// before any memo row commits (#11728 F2); a partition that is a gate miss of
// the same pass is a normal replay and is not counted.
func registerMaintenanceReopenOwedInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.MaintenanceReopenOwedReplayed, err = meter.Int64Counter(
		"eshu_dp_maintenance_reopen_owed_replayed_total",
		metric.WithDescription("Owed deferred-maintenance reopen partitions left by an earlier pass that the bounded reopen wave admitted and replayed, by domain"),
	); err != nil {
		return fmt.Errorf("register MaintenanceReopenOwedReplayed counter: %w", err)
	}
	if inst.MaintenanceReopenOwedPartitions, err = meter.Int64Gauge(
		"eshu_dp_maintenance_reopen_owed_partitions",
		metric.WithDescription("Partitions still owed a deferred-maintenance reopen after the last committed pass, by domain"),
	); err != nil {
		return fmt.Errorf("register MaintenanceReopenOwedPartitions gauge: %w", err)
	}
	if inst.MaintenanceReopenOwedOldestAgeSecs, err = meter.Float64Gauge(
		"eshu_dp_maintenance_reopen_owed_oldest_age_seconds",
		metric.WithDescription("Age in seconds of the oldest partition still owed a deferred-maintenance reopen after the last committed pass, 0 when none, by domain"),
		metric.WithUnit("s"),
	); err != nil {
		return fmt.Errorf("register MaintenanceReopenOwedOldestAgeSecs gauge: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_operator_retirement.go (issue #13610). ---

// registerOperatorRepositoryRetirement registers the operator-driven
// repository retirement purge counter (#7766), the trigger outcome counter
// (#8602), the derived scope counters (#10054), and the retirement runner
// claim/heartbeat/stage counters (#10822) on inst.
func registerOperatorRepositoryRetirement(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.OperatorRepositoryRetirementsPurged, err = meter.Int64Counter(
		"eshu_dp_repository_retirements_purged_total",
		metric.WithDescription("Operator-driven repository retirements the purge completed and tombstoned, by repository purged"),
		metric.WithUnit("{retirement}"),
	); err != nil {
		return fmt.Errorf("register OperatorRepositoryRetirementsPurged counter: %w", err)
	}
	if inst.OperatorRepositoryRetirements, err = meter.Int64Counter(
		"eshu_dp_repository_retirements_total",
		metric.WithDescription("Operator-driven repository retirement trigger outcomes"),
		metric.WithUnit("{retirement}"),
	); err != nil {
		return fmt.Errorf("register OperatorRepositoryRetirements counter: %w", err)
	}
	if inst.DerivedScopesPurged, err = meter.Int64Counter(
		"eshu_dp_repository_retirement_derived_scopes_purged_total",
		metric.WithDescription("Derived scopes a committed repository retirement purge removed with their repository"),
		metric.WithUnit("{scope}"),
	); err != nil {
		return fmt.Errorf("register DerivedScopesPurged counter: %w", err)
	}
	if inst.DerivedScopeCommitsRefused, err = meter.Int64Counter(
		"eshu_dp_repository_retirement_derived_commits_refused_total",
		metric.WithDescription("Derived scope commits refused because the parent repository has an open tombstone, by closed outcome"),
		metric.WithUnit("{commit}"),
	); err != nil {
		return fmt.Errorf("register DerivedScopeCommitsRefused counter: %w", err)
	}
	if inst.RepositoryRetirementRunnerClaims, err = meter.Int64Counter(
		"eshu_dp_repository_retirement_runner_claims_total",
		metric.WithDescription("Repository retirement runner claim cycles, by closed outcome claimed, empty, or error"),
		metric.WithUnit("{claim}"),
	); err != nil {
		return fmt.Errorf("register RepositoryRetirementRunnerClaims counter: %w", err)
	}
	if inst.RepositoryRetirementRunnerHeartbeats, err = meter.Int64Counter(
		"eshu_dp_repository_retirement_runner_heartbeats_total",
		metric.WithDescription("Repository retirement runner lease heartbeats, by closed outcome renewed, lease_lost, or error"),
		metric.WithUnit("{heartbeat}"),
	); err != nil {
		return fmt.Errorf("register RepositoryRetirementRunnerHeartbeats counter: %w", err)
	}
	if inst.RepositoryRetirementRunnerStages, err = meter.Int64Counter(
		"eshu_dp_repository_retirement_runner_stages_total",
		metric.WithDescription("Repository retirement runner stage executions, by bounded stage and closed outcome advanced, parked, failed, or error"),
		metric.WithUnit("{stage}"),
	); err != nil {
		return fmt.Errorf("register RepositoryRetirementRunnerStages counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_own_gate_wake.go (issue #13610). ---

// MetricDimensionSite labels eshu_dp_reducer_own_gate_wake_total with where
// the #7597 own-gate wake ran. The value set is closed: OwnGateWakeSiteActivation
// or OwnGateWakeSiteFail.
const MetricDimensionSite = "site"

// Own-gate wake sites (#7597).
const (
	// OwnGateWakeSiteActivation is the wake inside a relationship-generation
	// activation transaction.
	OwnGateWakeSiteActivation = "activation"
	// OwnGateWakeSiteFail is the check a consumer's own counting dead letter
	// runs after its Fail commits.
	OwnGateWakeSiteFail = "fail"
)

// Own-gate wake outcomes (#7597), recorded on the existing outcome dimension.
const (
	// OwnGateWakeOutcomeReopened means the wake statement reopened at least one
	// dead-lettered own-gate consumer.
	OwnGateWakeOutcomeReopened = "reopened"
	// OwnGateWakeOutcomeNoop means the wake statement ran and reopened nobody.
	OwnGateWakeOutcomeNoop = "noop"
	// OwnGateWakeOutcomeError means the wake (or, at activation, its in-flight
	// lock) failed. At activation the transaction rolled back; at a Fail the
	// dead letter stayed committed and the error was logged, not returned.
	OwnGateWakeOutcomeError = "error"
)

// AttrOwnGateWakeSite returns a site attribute. v must be one of the
// OwnGateWakeSite* constants.
func AttrOwnGateWakeSite(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionSite, v)
}

// registerOwnGateWakeInstruments registers the #7597 own-gate wake counter on
// inst. One increment per wake statement, never per row: labels are the
// closed site and outcome sets, with no scope or work-item id.
func registerOwnGateWakeInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ReducerOwnGateWake, err = meter.Int64Counter(
		"eshu_dp_reducer_own_gate_wake_total",
		metric.WithDescription("Own-gate consumer wake statements by site (activation: inside a relationship-generation activation; fail: after a consumer's own counting dead letter) and outcome (reopened, noop, error)"),
	); err != nil {
		return fmt.Errorf("register ReducerOwnGateWake counter: %w", err)
	}
	return nil
}

// registerOwnGateWake appends the own-gate wake site metric dimension (#7597).
func registerOwnGateWake() {
	metricDimensionKeys = append(metricDimensionKeys, MetricDimensionSite)
}

// --- Consolidated from instruments_repository_retirement.go (issue #13610). ---

// Closed outcome values for eshu_dp_canonical_repository_retirements_total
// (#7324). The canonical writer records one of them only when its
// path-conflict retirement statement deleted a Repository node.
const (
	// RepositoryRetirementOutcomeClean means the retired Repository carried
	// no relationships, so the retirement dropped nothing.
	RepositoryRetirementOutcomeClean = "clean"
	// RepositoryRetirementOutcomeDroppedRelationships means the backend
	// reported at least one relationship deleted with the retired node. The
	// count covers both directions, including the retired node's own
	// projector edges; direction and type are not attributed.
	RepositoryRetirementOutcomeDroppedRelationships = "dropped_relationships"
)

// registerCanonicalRepositoryRetirements registers the path-conflict
// Repository retirement counter (#7324), the retired-relationship split
// counter (#7324 item: per-direction/per-type split), and the Repository
// stub-creation counter (#7446) on inst.
func registerCanonicalRepositoryRetirements(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.CanonicalRepositoryRetirements, err = meter.Int64Counter(
		"eshu_dp_canonical_repository_retirements_total",
		metric.WithDescription("Different-id Repository nodes the canonical writer retired at a re-projected path, by outcome (clean, dropped_relationships)"),
	); err != nil {
		return fmt.Errorf("register CanonicalRepositoryRetirements counter: %w", err)
	}
	if inst.CanonicalRepositoryRetiredRelationships, err = meter.Int64Counter(
		"eshu_dp_canonical_repository_retired_relationships_total",
		metric.WithDescription("Relationships the canonical writer's path-conflict retirement dropped with the retired Repository, by closed direction (incoming, outgoing) and owner class (reducer, projector, other)"),
	); err != nil {
		return fmt.Errorf("register CanonicalRepositoryRetiredRelationships counter: %w", err)
	}
	if inst.CanonicalRepositoryStubsCreated, err = meter.Int64Counter(
		"eshu_dp_canonical_repository_stubs_created_total",
		metric.WithDescription("Repository nodes a shared-edge writer MERGE-created by id because no node held that id, by writer (repo_dependency, submodule_pin)"),
	); err != nil {
		return fmt.Errorf("register CanonicalRepositoryStubsCreated counter: %w", err)
	}
	return nil
}

// Closed writer values for eshu_dp_canonical_repository_stubs_created_total
// (#7446): the shared-edge writers whose upsert MERGEs a Repository by id.
const (
	// RepositoryStubWriterRepoDependency is the repo_dependency domain's
	// upserts (DEPENDS_ON and the typed repository relationships).
	RepositoryStubWriterRepoDependency = "repo_dependency"
	// RepositoryStubWriterSubmodulePin is the PINS_SUBMODULE edge upsert.
	RepositoryStubWriterSubmodulePin = "submodule_pin"
)

// AttrWriter returns a writer attribute naming the closed shared-edge writer
// that recorded a Repository stub creation.
func AttrWriter(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionWriter, v)
}

// Closed direction values for
// eshu_dp_canonical_repository_retired_relationships_total (#7324 item:
// per-direction split): the dropped edge's direction from the retired node.
const (
	// RetiredRelationshipDirectionIncoming means the retired node is the
	// edge's end node.
	RetiredRelationshipDirectionIncoming = "incoming"
	// RetiredRelationshipDirectionOutgoing means the retired node is the
	// edge's start node.
	RetiredRelationshipDirectionOutgoing = "outgoing"
)

// Closed owner-class values for
// eshu_dp_canonical_repository_retired_relationships_total (#7324 item:
// per-type split), derived from the dropped edge's evidence_source. The raw
// relationship type never becomes a label: its open-ended set would blow up
// the series count, so it stays in the log's capped per-type map.
const (
	// RetiredRelationshipClassProjector means the edge's evidence_source
	// starts with projector/ (the retired node's own projector edges).
	RetiredRelationshipClassProjector = "projector"
	// RetiredRelationshipClassReducer means the edge carries a present
	// evidence_source outside projector/ (reducer, resolver, and other
	// writers' edges, which nothing re-arms).
	RetiredRelationshipClassReducer = "reducer"
	// RetiredRelationshipClassOther means the edge carries no
	// evidence_source.
	RetiredRelationshipClassOther = "other"
)

// AttrDirection returns a direction attribute naming the closed direction
// of a dropped edge from the retired Repository.
func AttrDirection(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionDirection, v)
}

// AttrEdgeClass returns an edge-class attribute naming the closed owner
// family of a dropped edge.
func AttrEdgeClass(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionEdgeClass, v)
}

// --- Consolidated from instruments_runtime_invariant.go (issue #13610). ---

// MetricDimensionInvariant labels
// eshu_dp_runtime_invariant_violations_total with the closed assertion name
// that failed (issue #12388). The value space is the typed Name constants in
// go/internal/contract/invariant/names.go, never row data: no ID, path, token, or
// count reaches this label.
const MetricDimensionInvariant = "invariant"

// AttrInvariant returns an invariant attribute naming the failed assertion.
// v must be one of the closed Name constants in
// go/internal/contract/invariant/names.go, in string form.
func AttrInvariant(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionInvariant, v)
}

// registerRuntimeInvariant appends the invariant metric dimension key
// (issue #12388).
func registerRuntimeInvariant() {
	metricDimensionKeys = append(metricDimensionKeys, MetricDimensionInvariant)
}

// registerRuntimeInvariantInstruments registers the runtime invariant
// violation counter of #12388 on inst. The counter stays at zero while every
// Always/Never assertion holds; each increment names one failed assertion.
func registerRuntimeInvariantInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.InvariantViolations, err = meter.Int64Counter(
		"eshu_dp_runtime_invariant_violations_total",
		metric.WithDescription("Core data-platform invariant violations caught by go/internal/contract/invariant Always/Never assertions, by assertion name; registered under the frozen eshu_dp_ prefix required by the telemetry contract."),
	); err != nil {
		return fmt.Errorf("register InvariantViolations counter: %w", err)
	}
	return nil
}

// RecordInvariantViolation counts one failed invariant assertion named name.
// A nil Instruments or an unregistered counter records nothing, so lanes
// without a built registry keep running without this signal.
func RecordInvariantViolation(ctx context.Context, inst *Instruments, name string) {
	if inst == nil || inst.InvariantViolations == nil {
		return
	}
	inst.InvariantViolations.Add(ctx, 1, metric.WithAttributes(AttrInvariant(name)))
}

// InvariantReporter returns a production violation callback for
// invariant.SetViolationReporter that counts every reported name on inst.
// Each runtime main wires one line:
//
//	invariant.SetViolationReporter(telemetry.InvariantReporter(instruments))
//
// The returned function never panics; with a nil inst (or a nil counter) it
// records nothing, leaving the invariant package's structured log as the
// only signal. The context is Background: the violation carries no request
// scope, only the assertion name.
func InvariantReporter(inst *Instruments) func(name string, attrs ...any) {
	return func(name string, attrs ...any) {
		RecordInvariantViolation(context.Background(), inst, name)
	}
}

// --- Consolidated from instruments_status_summary.go (issue #13610). ---

// SpanReducerStatusSummaryPass wraps one pass of the reducer's periodic
// status summary writer (#7009): the advisory try-lock, the active-work
// statement at the database clock, and the guarded single-row upsert.
const SpanReducerStatusSummaryPass = "reducer.status_summary.pass"

// MetricDimensionModelKey labels the status summary writer metrics with the
// read model the writer maintains. The value set is closed: one key per
// model (active_work_summary today).
const MetricDimensionModelKey = "model_key"

// statusSummaryWriterPassBuckets span a lock skip (sub-millisecond) to a pass
// at its two-interval deadline. The #7009 fixture measured 300-440 ms alone
// and 600-640 ms beside the claim loop, and the QA read replica about
// 1.0 s; a pass above the writer interval (10 s by default) is an overrun.
var statusSummaryWriterPassBuckets = []float64{0.001, 0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20, 30}

// AttrModelKey returns a model_key attribute naming a status summary model.
func AttrModelKey(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionModelKey, v)
}

// registerStatusSummaryWriterInstruments registers the status summary
// writer's pass counter and duration histogram, overrun counter, and up gauge
// on inst.
func registerStatusSummaryWriterInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.StatusSummaryWriterPasses, err = meter.Int64Counter(
		"eshu_dp_status_summary_writer_passes_total",
		metric.WithDescription("Status summary writer passes by model_key and outcome (ok, skipped_lock, skipped_missing_table, rejected_guard, error)"),
	); err != nil {
		return fmt.Errorf("register StatusSummaryWriterPasses counter: %w", err)
	}
	if inst.StatusSummaryWriterPassDuration, err = meter.Float64Histogram(
		"eshu_dp_status_summary_writer_pass_duration_seconds",
		metric.WithDescription("Duration of one status summary writer pass transaction by model_key and outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(statusSummaryWriterPassBuckets...),
	); err != nil {
		return fmt.Errorf("register StatusSummaryWriterPassDuration histogram: %w", err)
	}
	if inst.StatusSummaryWriterOverruns, err = meter.Int64Counter(
		"eshu_dp_status_summary_writer_overrun_total",
		metric.WithDescription("Status summary writer passes that took longer than the writer interval, by model_key"),
	); err != nil {
		return fmt.Errorf("register StatusSummaryWriterOverruns counter: %w", err)
	}
	if inst.StatusSummaryWriterUp, err = meter.Int64Gauge(
		"eshu_dp_status_summary_writer_up",
		metric.WithDescription("1 while this reducer's status summary writer loop runs, 0 after it stops, by model_key"),
	); err != nil {
		return fmt.Errorf("register StatusSummaryWriterUp gauge: %w", err)
	}
	return nil
}

// statusSummaryReadAgeBuckets cover a fresh row (the writer interval, 10 s by
// default) up to the stale_after bound (33 s by default) and past it, so a
// row served near the bound is visible before it starts falling back.
var statusSummaryReadAgeBuckets = []float64{0.5, 1, 2, 5, 10, 15, 20, 25, 33, 45, 60}

// AttrSummarySource returns a source attribute naming where a status
// summary answer came from: model, live, live_fallback, or, on the runtime
// /metrics scrape, last_row or zero.
func AttrSummarySource(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionSource, v)
}

// AttrSummaryReason returns a reason attribute from the closed set that
// explains a status summary source: fresh, flag_off, missing, not_installed,
// version, row_count, stale, decode.
func AttrSummaryReason(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionReason, v)
}

// registerStatusSummaryReadInstruments registers the status reader's read
// counter and served-age histogram on inst.
func registerStatusSummaryReadInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.StatusSummaryReads, err = meter.Int64Counter(
		"eshu_dp_status_summary_read_total",
		metric.WithDescription("Status snapshot reads of the active-work summary by model_key, source (model, live, live_fallback), and reason (fresh, flag_off, missing, not_installed, version, row_count, stale, decode)"),
	); err != nil {
		return fmt.Errorf("register StatusSummaryReads counter: %w", err)
	}
	if inst.StatusSummaryReadAge, err = meter.Float64Histogram(
		"eshu_dp_status_summary_read_age_seconds",
		metric.WithDescription("Age of the stored status summary row at the moment a status read served it, by model_key; recorded only when source is model"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(statusSummaryReadAgeBuckets...),
	); err != nil {
		return fmt.Errorf("register StatusSummaryReadAge histogram: %w", err)
	}
	if inst.StatusSummaryScrapes, err = meter.Int64Counter(
		"eshu_dp_status_summary_scrape_total",
		metric.WithDescription("Runtime /metrics scrapes of the active-work summary by model_key, source (model: a fresh stored row; last_row: the newest row this process can decode, now stale; zero: the empty summary because the process can decode no row), and reason (fresh, missing, not_installed, version, row_count, stale, decode)"),
	); err != nil {
		return fmt.Errorf("register StatusSummaryScrapes counter: %w", err)
	}
	return nil
}
