// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry //nolint:filelength // Consolidated instrument registrations for the nvd domain (#13610); the registry is reviewed as one table per domain, mirroring instruments.go.

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// --- Consolidated from instruments_ghsa_window_cursor.go (issue #13610). ---

// Closed GHSA window advance outcomes (eshu-hq/eshu#10037), the outcome
// label set of eshu_dp_ghsa_window_advance_total. The extension host's
// commit policy records exactly one per GHSA window claim decision.
const (
	// GHSAWindowOutcomeAdvanced: the window proved coverage to its end
	// and the cursor writer is armed to the window end.
	GHSAWindowOutcomeAdvanced = "advanced"
	// GHSAWindowOutcomePrefix: the window proved coverage only to a
	// prefix (a budget or refusal cut) and the cursor writer is armed to
	// that prefix; the next window starts at the cut.
	GHSAWindowOutcomePrefix = "prefix"
	// GHSAWindowOutcomeHeld: the host could not arm the cursor writer
	// (no covered_through, a cache replay, or an unarmed host), so the
	// claim failed retryable and nothing committed.
	GHSAWindowOutcomeHeld = "held"
	// GHSAWindowOutcomeNoProgress: covered_through did not pass the
	// window start, so the claim failed retryable with
	// ghsa_window_no_progress and nothing committed.
	GHSAWindowOutcomeNoProgress = "no_progress"
	// GHSAWindowOutcomeOther counts an outcome outside this set.
	GHSAWindowOutcomeOther = "other"
)

var ghsaWindowOutcomes = [...]string{
	GHSAWindowOutcomeAdvanced,
	GHSAWindowOutcomePrefix,
	GHSAWindowOutcomeHeld,
	GHSAWindowOutcomeNoProgress,
	GHSAWindowOutcomeOther,
}

// GHSAWindowOutcomes returns the closed, ordered GHSA window outcome set.
func GHSAWindowOutcomes() []string {
	return slices.Clone(ghsaWindowOutcomes[:])
}

// GHSAWindowOutcome maps outcome onto the closed set.
func GHSAWindowOutcome(outcome string) string {
	if slices.Contains(ghsaWindowOutcomes[:], outcome) {
		return outcome
	}
	return GHSAWindowOutcomeOther
}

// RecordGHSAWindowAdvance counts one GHSA window commit-policy outcome.
// Nil instruments skip the metric. Labels are the closed advisory type
// and outcome only: no scope, window, or cursor value ever becomes a
// label. The caller records an armed advance's cursor position through
// GHSACursorLags so the lag gauge moves with the same decision.
func (inst *Instruments) RecordGHSAWindowAdvance(ctx context.Context, advisoryType, outcome string) {
	if inst == nil || inst.GHSAWindowAdvances == nil {
		return
	}
	inst.GHSAWindowAdvances.Add(ctx, 1, metric.WithAttributes(
		attribute.String(MetricDimensionAdvisoryType, advisoryType),
		AttrOutcome(GHSAWindowOutcome(outcome)),
	))
}

// GHSACursorLagTracker records the latest committed cursor position per
// advisory type. It is process-local by design, following
// NVDCursorLagTracker: it feeds the cursor-lag gauge and adds no Postgres
// read or write to the commit path. Lag is the scrape clock minus the
// cursor, so a stream whose claims keep failing or holding shows a
// growing value while a healthy stream stays near its refresh interval.
// A series exists only while a position is recorded; an absent series
// means no GHSA window has committed in this process yet.
type GHSACursorLagTracker struct {
	mu        sync.Mutex
	positions map[string]int64
}

// NewGHSACursorLagTracker returns an empty tracker.
func NewGHSACursorLagTracker() *GHSACursorLagTracker {
	return &GHSACursorLagTracker{positions: make(map[string]int64)}
}

// RecordCursorPosition stores the latest cursor for one advisory type. A
// nil tracker or a blank type records nothing. Positions keep the max
// per type, mirroring the store's compare-and-advance: concurrent claims
// can record in either order, and a stale out-of-order record must not
// move a series backward.
func (t *GHSACursorLagTracker) RecordCursorPosition(advisoryType string, cursorUnixMicro int64) {
	if t == nil || advisoryType == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if cursorUnixMicro > t.positions[advisoryType] {
		t.positions[advisoryType] = cursorUnixMicro
	}
}

// LagSecondsByAdvisoryType returns, per advisory type, the lag in seconds
// at now (now minus cursor, floored at zero). A nil tracker reports
// nothing.
func (t *GHSACursorLagTracker) LagSecondsByAdvisoryType(now time.Time) map[string]float64 {
	lags := make(map[string]float64)
	if t == nil {
		return lags
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for advisoryType, cursorUnixMicro := range t.positions {
		lag := float64(now.UTC().UnixMicro()-cursorUnixMicro) / 1e6
		if lag < 0 {
			lag = 0
		}
		lags[advisoryType] = lag
	}
	return lags
}

// registerGHSACursorLag registers the GHSA cursor-lag gauge and the
// window-advance counter (#10037). The gauge callback reads
// process-local state only, so a scrape adds no query. Labels stay
// advisory-type and outcome only: no scope, window, advisory, or clock
// value ever becomes a label.
func registerGHSACursorLag(meter metric.Meter, inst *Instruments) error {
	inst.GHSACursorLags = NewGHSACursorLagTracker()
	var err error
	inst.GHSACursorLagSeconds, err = meter.Float64ObservableGauge(
		"eshu_dp_ghsa_cursor_lag_seconds",
		metric.WithDescription("GHSA rolling-window lag in seconds per advisory type (scrape clock minus the latest committed covered-through cursor). A value growing past the anchor refresh interval plus one hour means the stream is stuck: check eshu_dp_ghsa_window_advance_total for held or no_progress outcomes. Process-local: a series exists only while a position is recorded in this process"),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			for advisoryType, lag := range inst.GHSACursorLags.LagSecondsByAdvisoryType(time.Now().UTC()) {
				o.Observe(lag, metric.WithAttributes(attribute.String(MetricDimensionAdvisoryType, advisoryType)))
			}
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register GHSACursorLagSeconds gauge: %w", err)
	}
	inst.GHSAWindowAdvances, err = meter.Int64Counter(
		"eshu_dp_ghsa_window_advance_total",
		metric.WithDescription("Total GHSA window commit-policy outcomes per advisory type: advanced (cursor armed to the window end), prefix (armed to a covered prefix; the next window starts at the cut), held (host could not arm the writer or a cache replay arrived; claim failed retryable, nothing committed), no_progress (covered_through did not pass the window start; claim failed retryable, nothing committed)"),
	)
	if err != nil {
		return fmt.Errorf("register GHSAWindowAdvances counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_nvd_baseline.go (issue #13610). ---

// Closed NVD baseline outcomes (eshu-hq/eshu#10728). The advance set is
// the outcome label of eshu_dp_nvd_baseline_advance_total, recorded once
// per decided baseline generation by the host commit policy; the plan set
// is the outcome label of eshu_dp_nvd_baseline_plans_total, recorded once
// per plan call by the coordinator derivation; the trip set is the
// transition label of eshu_dp_nvd_baseline_trip_transitions_total.
const (
	// NVDBaselineOutcomeAdvanced: the commit policy accepted the verdict and
	// armed the checkpoint writer. It is recorded at the decision, before the
	// commit transaction runs, so the writer can still refuse a seed rollback
	// (counted on the seed rotation counter's rollback direction) and a failed
	// commit leaves the checkpoint where it was; the committed-chunk INFO line
	// is the signal that the advance landed.
	NVDBaselineOutcomeAdvanced = "advanced"
	// NVDBaselineOutcomeHeld: no verdict or a hold verdict — facts commit,
	// the checkpoint holds, the next plan replays the chunk.
	NVDBaselineOutcomeHeld = "held"
	// NVDBaselineOutcomeNotCovered: the stamped identity covers nothing new
	// (blank or malformed seed sha, an advance behind the chunk start, or
	// an incomplete advance that does not move past it) — facts commit,
	// the checkpoint holds.
	NVDBaselineOutcomeNotCovered = "not_covered"
	// NVDBaselineOutcomeRefused: the generation would have armed the window
	// cursor writer — the claim fails retryable and nothing commits.
	NVDBaselineOutcomeRefused = "refused"
	// NVDBaselineOutcomePlanned: the derivation minted a chunk this tick.
	NVDBaselineOutcomePlanned = "planned"
	// NVDBaselineOutcomeComplete: every seed year reads complete.
	NVDBaselineOutcomeComplete = "complete"
	// NVDBaselineOutcomeOther counts an outcome outside this set.
	NVDBaselineOutcomeOther = "other"
)

// NVDBaselineTripTransitions is the closed transition set of the baseline
// trip line (eshu-hq/eshu#10728, ruling decision 3).
const (
	// NVDBaselineTripOpened: the rate latch opened the trip.
	NVDBaselineTripOpened = "opened"
	// NVDBaselineTripPaged: the oldest-dirty age paged the operator.
	NVDBaselineTripPaged = "paged"
	// NVDBaselineTripEligible: six quiet hourly samples since the trip opened
	// marked the lane safe to re-enable.
	NVDBaselineTripEligible = "eligible"
	// NVDBaselineTripClosed: the operator closed the trip on re-enable.
	NVDBaselineTripClosed = "closed"
	// NVDBaselineTripCloseRefused: the operator tried to close the trip
	// before six quiet hourly samples had followed it opening
	// (eshu-hq/eshu#10760); the trip stays open.
	NVDBaselineTripCloseRefused = "close_refused"
)

// NVDBaselineSeedRotationDirections is the closed direction set of
// eshu_dp_nvd_baseline_seed_rotations_total (eshu-hq/eshu#10810).
const (
	// NVDBaselineSeedRotationForward: the committed chunk read a newer seed
	// than the stored one, so the lane resumed across the rotation.
	NVDBaselineSeedRotationForward = "forward"
	// NVDBaselineSeedRotationRollback: the candidate read an older seed than
	// the stored one, so the commit transaction refused it and the whole
	// generation rolled back.
	NVDBaselineSeedRotationRollback = "rollback"
)

var nvdBaselineSeedRotationDirections = [...]string{
	NVDBaselineSeedRotationForward,
	NVDBaselineSeedRotationRollback,
}

// NVDBaselineSeedRotationDirectionSet returns the closed, ordered direction set.
func NVDBaselineSeedRotationDirectionSet() []string {
	return slices.Clone(nvdBaselineSeedRotationDirections[:])
}

var nvdBaselineOutcomes = [...]string{
	NVDBaselineOutcomeAdvanced,
	NVDBaselineOutcomeHeld,
	NVDBaselineOutcomeNotCovered,
	NVDBaselineOutcomeRefused,
	NVDBaselineOutcomePlanned,
	NVDBaselineOutcomeComplete,
	NVDBaselineOutcomeOther,
}

var nvdBaselineTripTransitions = [...]string{
	NVDBaselineTripOpened,
	NVDBaselineTripPaged,
	NVDBaselineTripEligible,
	NVDBaselineTripClosed,
	NVDBaselineTripCloseRefused,
}

// NVDBaselineOutcomes returns the closed, ordered baseline outcome set.
func NVDBaselineOutcomes() []string {
	return slices.Clone(nvdBaselineOutcomes[:])
}

// NVDBaselineOutcome maps outcome onto the closed set.
func NVDBaselineOutcome(outcome string) string {
	if slices.Contains(nvdBaselineOutcomes[:], outcome) {
		return outcome
	}
	return NVDBaselineOutcomeOther
}

// NVDBaselineTripTransitions returns the closed trip transition set.
func NVDBaselineTripTransitions() []string {
	return slices.Clone(nvdBaselineTripTransitions[:])
}

// RecordNVDBaselineAdvance counts one baseline commit-policy decision.
// Labels stay outcome-only: no run, year, scope, stamp, or sha ever
// becomes a label. Nil instruments or a nil meter skip the signal.
func (inst *Instruments) RecordNVDBaselineAdvance(ctx context.Context, outcome string) {
	if inst == nil || inst.NVDBaselineAdvances == nil {
		return
	}
	inst.NVDBaselineAdvances.Add(ctx, 1, metric.WithAttributes(AttrOutcome(NVDBaselineOutcome(outcome))))
}

// RecordNVDBaselinePlan counts one baseline derivation verdict per plan
// call: planned, held (any hold reason), or complete. Labels stay
// outcome-only; the hold reason rides the span, never a label. Nil
// instruments or a nil meter skip the signal.
func (inst *Instruments) RecordNVDBaselinePlan(ctx context.Context, outcome string) {
	if inst == nil || inst.NVDBaselinePlans == nil {
		return
	}
	inst.NVDBaselinePlans.Add(ctx, 1, metric.WithAttributes(AttrOutcome(NVDBaselineOutcome(outcome))))
}

// RecordNVDBaselineTripTransition counts one trip-line transition:
// opened, paged, eligible, closed, or close_refused (an early close the
// trip line refused). Labels stay transition-only; the
// rate and age ride the span, never a label. Nil instruments or a nil
// meter skip the signal.
func (inst *Instruments) RecordNVDBaselineTripTransition(ctx context.Context, transition string) {
	if inst == nil || inst.NVDBaselineTripTransitions == nil {
		return
	}
	if !slices.Contains(nvdBaselineTripTransitions[:], transition) {
		transition = NVDBaselineOutcomeOther
	}
	inst.NVDBaselineTripTransitions.Add(ctx, 1, metric.WithAttributes(
		attribute.String("transition", transition),
	))
}

// RecordNVDBaselineSeedRotation counts one seed rotation seen by the baseline
// checkpoint commit: forward or rollback. A direction outside the closed set
// is dropped, so a typo never mints a label. Nil instruments or a nil counter
// skip the signal.
func (inst *Instruments) RecordNVDBaselineSeedRotation(ctx context.Context, direction string) {
	if inst == nil || inst.NVDBaselineSeedRotations == nil {
		return
	}
	if !slices.Contains(nvdBaselineSeedRotationDirections[:], direction) {
		return
	}
	inst.NVDBaselineSeedRotations.Add(ctx, 1, metric.WithAttributes(attribute.String("direction", direction)))
}

// RecordNVDBaselineSettlementEviction counts one chunk settlement the host's
// bounded post-commit stash dropped at capacity (#10746). The counter
// carries no label, so a work item or run id can never become a label value.
// Nil instruments or a nil counter skip the signal.
func (inst *Instruments) RecordNVDBaselineSettlementEviction(ctx context.Context) {
	if inst == nil || inst.NVDBaselineSettlementEvictions == nil {
		return
	}
	inst.NVDBaselineSettlementEvictions.Add(ctx, 1)
}

// RecordNVDBaselineProgress records the latest run-wide baseline progress
// planned from the stored checkpoints: years replayed whole of the years the
// run covers, and records done of the records the started years hold. Values,
// never labels, carry the figures; negative inputs clamp to zero. Nil
// instruments or nil gauges skip the signal.
func (inst *Instruments) RecordNVDBaselineProgress(ctx context.Context, yearsComplete, yearsTotal, recordsDone, recordsTotal int64) {
	if inst == nil {
		return
	}
	record := func(gauge metric.Int64Gauge, value int64) {
		if gauge == nil {
			return
		}
		if value < 0 {
			value = 0
		}
		gauge.Record(ctx, value)
	}
	record(inst.NVDBaselineYearsComplete, yearsComplete)
	record(inst.NVDBaselineYearsTotal, yearsTotal)
	record(inst.NVDBaselineRecordsDone, recordsDone)
	record(inst.NVDBaselineRecordsTotal, recordsTotal)
}

// nvdBaselinePlanHoldReasons is the closed reason set of
// eshu_dp_nvd_baseline_plan_holds_total (eshu-hq/eshu#10814). The
// coordinator's NVDBaselineHold* constants carry the same strings, and a
// parity test there keeps the two sets equal and in the same order.
var nvdBaselinePlanHoldReasons = [...]string{
	"baseline_chunk_in_flight",
	"baseline_projection_in_flight",
	"baseline_reducer_in_flight",
	"baseline_pace_wait",
	"baseline_retry_wait",
	"baseline_paused",
	"baseline_trip_open",
	"baseline_trip_unloaded",
	"baseline_trip_stale",
	"baseline_drain_unloaded",
	"baseline_downstream_failed",
	"baseline_config_error",
}

// nvdBaselineChunkCycleBuckets are the explicit boundaries of
// eshu_dp_nvd_baseline_chunk_cycle_seconds, in seconds. A chunk's
// plan-to-drained time runs from minutes (the 5 minute pace floor) to hours
// (a slow reducer drain), so the set resolves one minute to one day; the
// default OTEL set is sized for milliseconds and would put every cycle in
// one bucket (#7084).
var nvdBaselineChunkCycleBuckets = []float64{
	60, 120, 300, 600, 900, 1200, 1800, 2700, 3600, 5400, 7200, 14400, 28800, 86400,
}

// NVDBaselinePlanHoldReasons returns the closed, ordered plan hold reason set.
func NVDBaselinePlanHoldReasons() []string {
	return slices.Clone(nvdBaselinePlanHoldReasons[:])
}

// The closed reason set of eshu_dp_nvd_baseline_held_years (eshu-hq/eshu#10814,
// arbiter ruling item 5): the stored states in which the planner holds one
// year while other years keep minting. Each value is the planner's hold reason
// without the baseline_ prefix, and a parity test in the coordinator package
// keeps the two spellings tied together.
const (
	// NVDBaselineHeldYearDownstreamFailed: the year's last chunk dead-lettered
	// in the projector or reducer, or its scope's newest generation failed with
	// nothing active or pending. The year releases its slot until a replay.
	NVDBaselineHeldYearDownstreamFailed = "downstream_failed"
	// NVDBaselineHeldYearDrainUnloaded: the drain probe could not prove the
	// year's last chunk, so the year keeps its slot and does not plan.
	NVDBaselineHeldYearDrainUnloaded = "drain_unloaded"
	// NVDBaselineHeldYearRetryWait: the year's last claim did not advance its
	// checkpoint and the retry wait has not passed. The year releases its slot.
	NVDBaselineHeldYearRetryWait = "retry_wait"
)

var nvdBaselineHeldYearReasons = [...]string{
	NVDBaselineHeldYearDownstreamFailed,
	NVDBaselineHeldYearDrainUnloaded,
	NVDBaselineHeldYearRetryWait,
}

// NVDBaselineHeldYearReasons returns the closed, ordered reason set of the
// held-years gauge.
func NVDBaselineHeldYearReasons() []string {
	return slices.Clone(nvdBaselineHeldYearReasons[:])
}

// RecordNVDBaselineHeldYears records the latest count of baseline years the
// planner holds for one closed reason (eshu-hq/eshu#10814). The planner calls
// it for every reason on every plan, zero included, so a year that recovered
// clears from the gauge. The label is reason-only: no run, year, or scope ever
// becomes a label. A reason outside the closed set is dropped instead of
// collapsed to another value, and a negative count clamps to zero. Nil
// instruments or a nil gauge skip the signal.
func (inst *Instruments) RecordNVDBaselineHeldYears(ctx context.Context, reason string, years int64) {
	if inst == nil || inst.NVDBaselineHeldYears == nil || !slices.Contains(nvdBaselineHeldYearReasons[:], reason) {
		return
	}
	if years < 0 {
		years = 0
	}
	inst.NVDBaselineHeldYears.Record(ctx, years, metric.WithAttributes(attribute.String("reason", reason)))
}

// RecordNVDBaselinePlanHold counts one plan call that minted no baseline
// chunk because the lane held, under its closed hold reason
// (eshu-hq/eshu#10814). A hold that other years' chunks overrode (some year
// planned while another waited) is not a hold of the plan and is not counted
// here; eshu_dp_nvd_baseline_held_years and the plan span carry the failed,
// unprovable, and retry-wait year counts. The label is reason-only: no run,
// year, or scope ever becomes a label, and a value outside the closed set
// records as other. Nil instruments or a nil counter skip the signal.
func (inst *Instruments) RecordNVDBaselinePlanHold(ctx context.Context, reason string) {
	if inst == nil || inst.NVDBaselinePlanHolds == nil {
		return
	}
	if !slices.Contains(nvdBaselinePlanHoldReasons[:], reason) {
		reason = NVDBaselineOutcomeOther
	}
	inst.NVDBaselinePlanHolds.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

// RecordNVDBaselinePaceInterval records the latest pace interval the planner
// applied, in seconds: the run-wide chunk interval, one chunk per interval per
// max_in_flight_years slot. A plan that held before the pace was known
// (an open, unloaded, or stale trip) passes zero, and a non-positive value
// records nothing, so the gauge keeps the last interval the planner really
// applied instead of a value it never used. Nil instruments or a nil gauge
// skip the signal.
func (inst *Instruments) RecordNVDBaselinePaceInterval(ctx context.Context, seconds float64) {
	if inst == nil || inst.NVDBaselinePaceInterval == nil || seconds <= 0 {
		return
	}
	inst.NVDBaselinePaceInterval.Record(ctx, seconds)
}

// RecordNVDBaselineChunkCycle records one committed chunk's plan-to-drained
// time in seconds: from the plan that minted it to the last of its collector
// claim, generation activation, and reducer item settling. A non-positive
// sample records nothing. The histogram carries no label. Nil instruments or
// a nil histogram skip the signal.
func (inst *Instruments) RecordNVDBaselineChunkCycle(ctx context.Context, seconds float64) {
	if inst == nil || inst.NVDBaselineChunkCycle == nil || seconds <= 0 {
		return
	}
	inst.NVDBaselineChunkCycle.Record(ctx, seconds)
}

// RecordNVDBaselineDirtySample records the latest trip-line probe: the
// trailing-hour NVD-proxy dirty rate, the trailing-hour GHSA-proxy dirty
// rate (#11078, reported beside the ruled rate), and the oldest pending
// dirty age in seconds. Values, never labels, carry the figures. Nil
// instruments or nil gauges skip the signal.
func (inst *Instruments) RecordNVDBaselineDirtySample(ctx context.Context, proxyRowsPerHour, ghsaRowsPerHour int64, oldestDirtyAgeSeconds float64) {
	if inst == nil {
		return
	}
	if inst.NVDBaselineDirtyProxyRate != nil {
		inst.NVDBaselineDirtyProxyRate.Record(ctx, float64(proxyRowsPerHour))
	}
	if inst.NVDBaselineGHSAProxyRate != nil {
		inst.NVDBaselineGHSAProxyRate.Record(ctx, float64(ghsaRowsPerHour))
	}
	if inst.NVDBaselineOldestDirtyAge != nil {
		age := oldestDirtyAgeSeconds
		if age < 0 {
			age = 0
		}
		inst.NVDBaselineOldestDirtyAge.Record(ctx, age)
	}
}

// registerNVDBaseline registers the NVD baseline signals (#10728): the
// commit-policy advance counter, the plan verdict counter, the plan-row
// counter (#10828), the trip-line transition counter, the seed-rotation and
// settlement-eviction counters, and the dirty-probe and progress gauges.
// Labels stay closed and bounded: no scope, stamp, sha, or run value ever
// becomes a label.
func registerNVDBaseline(meter metric.Meter, inst *Instruments) error {
	var err error
	inst.NVDBaselineAdvances, err = meter.Int64Counter(
		"eshu_dp_nvd_baseline_advance_total",
		metric.WithDescription("Total NVD baseline commit-policy outcomes: advanced (checkpoint armed to the committed chunk end in the generation commit transaction), held (no verdict or hold verdict; facts commit, checkpoint holds), not_covered (stamped identity covers nothing new; facts commit, checkpoint holds), refused (the generation would have armed the window cursor writer; claim failed retryable, nothing committed)"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineAdvances counter: %w", err)
	}
	inst.NVDBaselinePlans, err = meter.Int64Counter(
		"eshu_dp_nvd_baseline_plans_total",
		metric.WithDescription("Total NVD baseline derivation verdicts per plan call: planned (one chunk minted), held (a claimed or draining chunk, a pace or retry wait, an open, never loaded, or stale trip latch, an unprovable or failed drain, or invalid baseline config isolated to a hold; the hold reason rides the plan span), complete (every seed year reads complete)"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselinePlans counter: %w", err)
	}
	inst.NVDBaselinePlanRows, err = meter.Int64Counter(
		"eshu_dp_nvd_baseline_plan_rows_total",
		metric.WithDescription("Total per-year NVD baseline plan rows the guarded workflow admission handled: recorded (the chunk's work item was inserted and its plan row written in the same transaction), not_inserted (a plan was handed to the admission for a chunk whose work item the open-target guard, a terminal-run skip, or the insert dropped; no row is written)"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselinePlanRows counter: %w", err)
	}
	inst.NVDBaselineTripTransitions, err = meter.Int64Counter(
		"eshu_dp_nvd_baseline_trip_transitions_total",
		metric.WithDescription("Total NVD baseline trip-line transitions: opened (>15k NVD-proxy dirty rows/h in 2 consecutive hourly samples), paged (oldest dirty row past 96h; a page, never an auto-flip), eligible (oldest dirty under 48h for 6 hourly samples since the trip opened), closed (operator re-enabled), close_refused (operator tried to re-enable before six quiet hourly samples; the trip stays open)"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineTripTransitions counter: %w", err)
	}
	inst.NVDBaselineDirtyProxyRate, err = meter.Float64Gauge(
		"eshu_dp_nvd_baseline_dirty_proxy_rows_per_hour",
		metric.WithDescription("Latest sampled NVD-proxy dirty rate in rows/h (dirty-log rows whose advisory_id starts with CVE- captured in the trailing hour)"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineDirtyProxyRate gauge: %w", err)
	}
	inst.NVDBaselineGHSAProxyRate, err = meter.Float64Gauge(
		"eshu_dp_nvd_baseline_ghsa_proxy_rows_per_hour",
		metric.WithDescription("Latest sampled GHSA-proxy dirty rate in rows/h (dirty-log rows whose advisory_id starts with GHSA- captured in the trailing hour: the GHSA leg of the inflow split, reported beside the ruled rate, never folded into the trip)"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineGHSAProxyRate gauge: %w", err)
	}
	inst.NVDBaselineOldestDirtyAge, err = meter.Float64Gauge(
		"eshu_dp_nvd_baseline_oldest_dirty_age_seconds",
		metric.WithDescription("Latest sampled oldest pending dirty age in seconds (the whole winners dirty-log backlog, not only NVD-proxy rows)"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineOldestDirtyAge gauge: %w", err)
	}
	inst.NVDBaselineSeedRotations, err = meter.Int64Counter(
		"eshu_dp_nvd_baseline_seed_rotations_total",
		metric.WithDescription("Total NVD baseline seed rotations seen in the checkpoint commit transaction: forward (the chunk read a newer seed than the stored one; the lane resumes) and rollback (the chunk read an older seed; the commit refuses and the whole generation rolls back with class nvd_baseline_seed_rollback)"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineSeedRotations counter: %w", err)
	}
	inst.NVDBaselineSettlementEvictions, err = meter.Int64Counter(
		"eshu_dp_nvd_baseline_settlement_evictions_total",
		metric.WithDescription("Total NVD baseline chunk settlements the extension host's bounded post-commit stash dropped at capacity: the chunk's commit is unaffected, but when it had committed, its forward-rotation count and committed-chunk log line are lost, so a rise means those signals may undercount; the WARN names the dropped work item"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineSettlementEvictions counter: %w", err)
	}
	inst.NVDBaselineYearsComplete, err = meter.Int64Gauge(
		"eshu_dp_nvd_baseline_years_complete",
		metric.WithDescription("Latest planned count of baseline years replayed whole in the run"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineYearsComplete gauge: %w", err)
	}
	inst.NVDBaselineYearsTotal, err = meter.Int64Gauge(
		"eshu_dp_nvd_baseline_years_total",
		metric.WithDescription("Latest planned count of years the baseline run covers, first year 2002 through the configured last_year"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineYearsTotal gauge: %w", err)
	}
	inst.NVDBaselineRecordsDone, err = meter.Int64Gauge(
		"eshu_dp_nvd_baseline_records_done",
		metric.WithDescription("Latest planned sum of records committed across the baseline run's started years; 0 until the collector reports its record counts"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineRecordsDone gauge: %w", err)
	}
	inst.NVDBaselineRecordsTotal, err = meter.Int64Gauge(
		"eshu_dp_nvd_baseline_records_total",
		metric.WithDescription("Latest planned sum of records the baseline run's started years hold; 0 until the collector reports its record counts"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineRecordsTotal gauge: %w", err)
	}
	inst.NVDBaselinePlanHolds, err = meter.Int64Counter(
		"eshu_dp_nvd_baseline_plan_holds_total",
		metric.WithDescription("Total plan calls that minted no NVD baseline chunk because the lane held, by closed reason: baseline_chunk_in_flight (a claimed chunk or the in-flight year bound), baseline_projection_in_flight and baseline_reducer_in_flight (the prior chunk has not finished projecting or reducing), baseline_pace_wait and baseline_retry_wait (the pace interval or the retry wait has not passed), baseline_paused (operator pause control active in vulnerability_nvd_baseline_controls; loader holds strictly at its checkpoint until resumed), baseline_trip_open, baseline_trip_unloaded, and baseline_trip_stale (the trip latch is open, never loaded, or its last sample is older than 90 minutes or dated more than 2 minutes ahead), baseline_drain_unloaded (the drain probe failed or never ran), baseline_downstream_failed (a terminally failed projector or reducer item; other years keep planning, so eshu_dp_nvd_baseline_held_years carries the count), baseline_config_error (invalid baseline config)"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselinePlanHolds counter: %w", err)
	}
	inst.NVDBaselinePaceInterval, err = meter.Float64Gauge(
		"eshu_dp_nvd_baseline_pace_interval_seconds",
		metric.WithDescription("Latest NVD baseline pace interval the planner applied, in seconds: max(floor, 30 minutes / 2^quiet-hour streak), one chunk per interval per max_in_flight_years slot across the whole run; not updated while the lane holds before the pace is known"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselinePaceInterval gauge: %w", err)
	}
	inst.NVDBaselineHeldYears, err = meter.Int64Gauge(
		"eshu_dp_nvd_baseline_held_years",
		metric.WithDescription("Latest count of NVD baseline years the planner holds by stored state, by closed reason: downstream_failed (the year's last chunk dead-lettered in the projector or reducer, or its scope's newest generation failed; it releases its slot until a replay), drain_unloaded (the drain probe could not prove the year's last chunk; it keeps its slot), retry_wait (the year's last claim did not advance its checkpoint and under 30 minutes have passed; it releases its slot). Recorded every plan including zero, so a recovered year clears; skipped for a disabled derivation or a config-error plan, which compute no year counts"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineHeldYears gauge: %w", err)
	}
	inst.NVDBaselineChunkCycle, err = meter.Float64Histogram(
		"eshu_dp_nvd_baseline_chunk_cycle_seconds",
		metric.WithDescription("Seconds from planning an NVD baseline chunk to its drain: collector claim closed, generation active, and supply-chain impact reducer item done, recorded when the year's next chunk plans"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(nvdBaselineChunkCycleBuckets...),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineChunkCycle histogram: %w", err)
	}
	if err := registerNVDBaselineService(meter, inst); err != nil {
		return err
	}
	return registerNVDBaselineTripLatch(meter, inst)
}

// --- Consolidated from instruments_nvd_baseline_latch.go (issue #13610). ---

// Closed outcome set of the durable NVD baseline trip latch
// (eshu-hq/eshu#10768): the outcome label of
// eshu_dp_nvd_baseline_trip_latch_total. The coordinator's
// NVDBaselineTripLatchOutcome values carry the same strings, and a parity
// test there keeps the two sets equal.
const (
	// NVDBaselineTripLatchLoaded: the stored latch was read.
	NVDBaselineTripLatchLoaded = "loaded"
	// NVDBaselineTripLatchAbsent: the run has no latch row yet; planning
	// holds until the first hourly sample writes one.
	NVDBaselineTripLatchAbsent = "absent"
	// NVDBaselineTripLatchReadFailed: the latch could not be read; planning
	// holds (fail closed).
	NVDBaselineTripLatchReadFailed = "read_failed"
	// NVDBaselineTripLatchApplied: an hourly sample was folded and saved.
	NVDBaselineTripLatchApplied = "applied"
	// NVDBaselineTripLatchAppliedAfterGap: a sample was saved after a missed
	// hour broke the hot and quiet streaks.
	NVDBaselineTripLatchAppliedAfterGap = "applied_after_gap"
	// NVDBaselineTripLatchStale: a replayed sample at or before the stored
	// sample time changed nothing.
	NVDBaselineTripLatchStale = "stale"
	// NVDBaselineTripLatchTooSoon: a sample inside the minimum spacing
	// changed nothing.
	NVDBaselineTripLatchTooSoon = "too_soon"
	// NVDBaselineTripLatchLostRace: another writer moved the latch first, so
	// this sample was dropped.
	NVDBaselineTripLatchLostRace = "lost_race"
	// NVDBaselineTripLatchWriteFailed: saving the latch failed. It also
	// records the two caller refusals made before any store access (a zero
	// sample time or a zero now), so a write_failed point can be a caller
	// clock bug and not a database error.
	NVDBaselineTripLatchWriteFailed = "write_failed"
	// NVDBaselineTripLatchFutureSample: a sample dated past the database
	// clock plus the skew allowance was refused and nothing was saved.
	NVDBaselineTripLatchFutureSample = "future_sample"
	// NVDBaselineTripLatchStoredAhead: the stored sample time is past the
	// database clock plus the skew allowance, so the latch is deaf until the
	// row is deleted; the fold refuses and writes nothing.
	NVDBaselineTripLatchStoredAhead = "stored_ahead"
)

var nvdBaselineTripLatchOutcomes = [...]string{
	NVDBaselineTripLatchLoaded,
	NVDBaselineTripLatchAbsent,
	NVDBaselineTripLatchReadFailed,
	NVDBaselineTripLatchApplied,
	NVDBaselineTripLatchAppliedAfterGap,
	NVDBaselineTripLatchStale,
	NVDBaselineTripLatchTooSoon,
	NVDBaselineTripLatchLostRace,
	NVDBaselineTripLatchWriteFailed,
	NVDBaselineTripLatchFutureSample,
	NVDBaselineTripLatchStoredAhead,
}

// NVDBaselineTripLatchOutcomes returns the closed, ordered latch outcome set.
func NVDBaselineTripLatchOutcomes() []string {
	return slices.Clone(nvdBaselineTripLatchOutcomes[:])
}

// RecordNVDBaselineTripLatch counts one durable-latch load or save outcome.
// A load that could not prove the trip shut (absent, read_failed) is the
// signal that distinguishes a held lane with an unreadable latch from a held
// lane with a real open trip. Labels stay outcome-only; no run id ever
// becomes a label. A value outside the closed set records as other. Nil
// instruments or a nil meter skip the signal.
func (inst *Instruments) RecordNVDBaselineTripLatch(ctx context.Context, outcome string) {
	if inst == nil || inst.NVDBaselineTripLatchOutcomes == nil {
		return
	}
	if !slices.Contains(nvdBaselineTripLatchOutcomes[:], outcome) {
		outcome = NVDBaselineOutcomeOther
	}
	inst.NVDBaselineTripLatchOutcomes.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}

// registerNVDBaselineTripLatch registers the durable-latch outcome counter
// (#10768).
func registerNVDBaselineTripLatch(meter metric.Meter, inst *Instruments) error {
	var err error
	inst.NVDBaselineTripLatchOutcomes, err = meter.Int64Counter(
		"eshu_dp_nvd_baseline_trip_latch_total",
		metric.WithDescription("Total durable NVD baseline trip latch outcomes: loaded, absent (no row yet; planning holds until the first hourly sample), read_failed (planning holds, fail closed), applied and applied_after_gap (an hourly sample saved; a missed hour restarts the hot and quiet streaks), stale and too_soon (a replayed or re-sampled hour changed nothing), lost_race (another writer moved the latch first; the sample was dropped), write_failed (the save failed, or the caller passed a zero sample time or zero now and nothing reached the store), future_sample (a sample dated past the database clock plus the skew allowance was refused, nothing saved), stored_ahead (the stored sample time is past the clock plus the skew allowance, so the latch is deaf until its row is deleted)"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineTripLatchOutcomes counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_nvd_baseline_plan_rows.go (issue #13610). ---

// Closed plan-row outcomes (eshu-hq/eshu#10828): the outcome label of
// eshu_dp_nvd_baseline_plan_rows_total, counted once per guarded admission by
// the workflow store after the commit.
const (
	// NVDBaselinePlanRowRecorded: the admission inserted the chunk's work item
	// and wrote its per-year plan row in the same transaction.
	NVDBaselinePlanRowRecorded = "recorded"
	// NVDBaselinePlanRowNotInserted: the admission was handed a plan for a
	// chunk whose work item it did not insert, because the open-target guard,
	// the terminal-run skip, or the insert dropped it. No plan row is written:
	// a row without its work item would read as a chunk in flight that does
	// not exist.
	NVDBaselinePlanRowNotInserted = "not_inserted"
)

var nvdBaselinePlanRowOutcomes = [...]string{
	NVDBaselinePlanRowRecorded,
	NVDBaselinePlanRowNotInserted,
}

// NVDBaselinePlanRowOutcomes returns the closed, ordered plan-row outcome set.
func NVDBaselinePlanRowOutcomes() []string {
	return slices.Clone(nvdBaselinePlanRowOutcomes[:])
}

// RecordNVDBaselinePlanRows counts the plan rows one guarded admission wrote
// (recorded) and the plans it was handed for chunks it did not insert
// (not_inserted). Each count is added whole, so one admission is one call, and
// a zero or negative count adds no series. Labels stay outcome-only: no run,
// year, or scope becomes a label. Nil instruments or a nil counter skip the
// signal.
func (inst *Instruments) RecordNVDBaselinePlanRows(ctx context.Context, recorded, notInserted int64) {
	if inst == nil || inst.NVDBaselinePlanRows == nil {
		return
	}
	if recorded > 0 {
		inst.NVDBaselinePlanRows.Add(ctx, recorded, metric.WithAttributes(AttrOutcome(NVDBaselinePlanRowRecorded)))
	}
	if notInserted > 0 {
		inst.NVDBaselinePlanRows.Add(ctx, notInserted, metric.WithAttributes(AttrOutcome(NVDBaselinePlanRowNotInserted)))
	}
}

// --- Consolidated from instruments_nvd_baseline_service.go (issue #13610). ---

// Closed NVD baseline drain phases a chunk can wait in (eshu-hq/eshu#10746):
// every planner drain phase but drained. The not-done age gauge reports the
// oldest waiting chunk's age under its phase, so the operator sees how long
// the pipeline's head has waited and where it waits.
const (
	// NVDBaselineDrainPhaseClaimOpen: the chunk's collector claim is not
	// closed.
	NVDBaselineDrainPhaseClaimOpen = "claim_open"
	// NVDBaselineDrainPhaseProjecting: the chunk committed but its
	// generation is not active yet.
	NVDBaselineDrainPhaseProjecting = "projecting"
	// NVDBaselineDrainPhaseReducing: the generation is active but its
	// supply-chain impact reducer item has not succeeded.
	NVDBaselineDrainPhaseReducing = "reducing"
	// NVDBaselineDrainPhaseFailed: the chunk's projector or reducer item
	// failed terminally, or its scope has no active or pending generation
	// and its newest generation failed.
	NVDBaselineDrainPhaseFailed = "failed"
)

// nvdBaselineDrainNotDonePhases is the ordered, closed set of phases the
// not-done age gauge can report. A parity test in the coordinator keeps it
// equal to the planner's non-drained phases.
var nvdBaselineDrainNotDonePhases = [...]string{
	NVDBaselineDrainPhaseClaimOpen,
	NVDBaselineDrainPhaseProjecting,
	NVDBaselineDrainPhaseReducing,
	NVDBaselineDrainPhaseFailed,
}

// NVDBaselineDrainNotDonePhases returns the ordered, closed set of drain
// phases the not-done age gauge reports.
func NVDBaselineDrainNotDonePhases() []string {
	return slices.Clone(nvdBaselineDrainNotDonePhases[:])
}

// RecordNVDBaselineETA records the estimated seconds until the baseline run
// commits its remaining records at the sampler's trailing six-hour rate
// (eshu-hq/eshu#10746): remaining records over that rate, started years
// only. A non-positive value records nothing, so a run with no computable
// rate keeps its last estimate instead of a zero no history produced. Nil
// instruments or a nil gauge skip the signal.
func (inst *Instruments) RecordNVDBaselineETA(ctx context.Context, seconds float64) {
	if inst == nil || inst.NVDBaselineETA == nil || seconds <= 0 {
		return
	}
	inst.NVDBaselineETA.Record(ctx, seconds)
}

// RecordNVDBaselineOldestNotDoneAge records the age in seconds of the run's
// oldest not-done chunk next to the phase it waits in (eshu-hq/eshu#10746).
// A phase outside the closed set counts as other, so a renamed planner
// phase never becomes an unbounded label. A negative age records as zero.
// Nil instruments or a nil gauge skip the signal.
func (inst *Instruments) RecordNVDBaselineOldestNotDoneAge(ctx context.Context, phase string, ageSeconds float64) {
	if inst == nil || inst.NVDBaselineOldestNotDoneAge == nil {
		return
	}
	if !slices.Contains(nvdBaselineDrainNotDonePhases[:], phase) {
		phase = NVDBaselineOutcomeOther
	}
	if ageSeconds < 0 {
		ageSeconds = 0
	}
	inst.NVDBaselineOldestNotDoneAge.Record(ctx, ageSeconds, metric.WithAttributes(attribute.String("phase", phase)))
}

// RecordNVDBaselineDrainProbeTimeouts counts the drain probe reads that hit
// their statement timeout or context deadline on one plan tick
// (eshu-hq/eshu#10746): the years the service could not prove drained. A
// non-positive count records nothing. Nil instruments or a nil counter skip
// the signal.
func (inst *Instruments) RecordNVDBaselineDrainProbeTimeouts(ctx context.Context, count int) {
	if inst == nil || inst.NVDBaselineDrainProbeTimeouts == nil || count <= 0 {
		return
	}
	inst.NVDBaselineDrainProbeTimeouts.Add(ctx, int64(count))
}

// Closed operator control transition actions for the NVD baseline pause/resume
// controls row (eshu-hq/eshu#10829).
const (
	// NVDBaselineControlActionPaused: an operator paused the baseline run.
	NVDBaselineControlActionPaused = "paused"
	// NVDBaselineControlActionResumed: an operator resumed a paused baseline run.
	NVDBaselineControlActionResumed = "resumed"
)

var nvdBaselineControlActions = [...]string{
	NVDBaselineControlActionPaused,
	NVDBaselineControlActionResumed,
}

// RecordNVDBaselinePaused records whether the operator pause control is
// active (1 while paused, 0 while running; #10829). Unlabeled so no run id
// reaches a metric label. Nil instruments or a nil gauge skip the signal.
func (inst *Instruments) RecordNVDBaselinePaused(ctx context.Context, paused bool) {
	if inst == nil || inst.NVDBaselinePaused == nil {
		return
	}
	var value int64
	if paused {
		value = 1
	}
	inst.NVDBaselinePaused.Record(ctx, value)
}

// RecordNVDBaselineControlTransition counts one applied operator pause or
// resume transition (#10829). A value outside the closed action set maps to
// other. Nil instruments or a nil counter skip the signal.
func (inst *Instruments) RecordNVDBaselineControlTransition(ctx context.Context, action string) {
	if inst == nil || inst.NVDBaselineControlTransitions == nil {
		return
	}
	if !slices.Contains(nvdBaselineControlActions[:], action) {
		action = NVDBaselineOutcomeOther
	}
	inst.NVDBaselineControlTransitions.Add(ctx, 1, metric.WithAttributes(attribute.String("action", action)))
}

// registerNVDBaselineService registers the #10746/#10829 service-side baseline
// signals: the run-completion ETA gauge, the oldest not-done chunk age gauge
// by phase, the drain probe timeout counter, the operator pause state gauge,
// and the operator pause/resume transition counter. Labels stay closed and
// bounded: no scope, stamp, year, or run value ever becomes a label.
func registerNVDBaselineService(meter metric.Meter, inst *Instruments) error {
	var err error
	inst.NVDBaselineETA, err = meter.Float64Gauge(
		"eshu_dp_nvd_baseline_eta_seconds",
		metric.WithDescription("Estimated seconds until the NVD baseline run commits its remaining records at the sampler's trailing six-hour rate (remaining records over that rate, started years only)"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineETA gauge: %w", err)
	}
	inst.NVDBaselineOldestNotDoneAge, err = meter.Float64Gauge(
		"eshu_dp_nvd_baseline_oldest_not_done_age_seconds",
		metric.WithDescription("Age in seconds of the NVD baseline run's oldest not-done chunk by drain phase (the commit time of the generation the chunk waits on)"),
		metric.WithUnit("s"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineOldestNotDoneAge gauge: %w", err)
	}
	inst.NVDBaselineDrainProbeTimeouts, err = meter.Int64Counter(
		"eshu_dp_nvd_baseline_drain_probe_timeouts_total",
		metric.WithDescription("Total NVD baseline drain probe reads that hit their statement timeout or context deadline, by plan tick: the years the service could not prove drained and the planner holds as baseline_drain_unloaded"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineDrainProbeTimeouts counter: %w", err)
	}
	inst.NVDBaselinePaused, err = meter.Int64Gauge(
		"eshu_dp_nvd_baseline_paused",
		metric.WithDescription("Whether the NVD baseline operator pause control is active (1 while paused and holding at the checkpoint under baseline_paused, 0 while running)"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselinePaused gauge: %w", err)
	}
	inst.NVDBaselineControlTransitions, err = meter.Int64Counter(
		"eshu_dp_nvd_baseline_control_transitions_total",
		metric.WithDescription("Total applied NVD baseline operator pause/resume control transitions, labeled by closed action (paused, resumed)"),
	)
	if err != nil {
		return fmt.Errorf("register NVDBaselineControlTransitions counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_nvd_window_cursor.go (issue #13610). ---

// NVDCursorLagTracker records the latest server-stamped cursor position per
// cursor key (the collector instance id in production). It is process-local
// by design, following SuccessorHoldTracker: it feeds the cursor-lag gauge
// and adds no Postgres read or write to the commit path. Both operands are
// server timestamps (the committed head and the cursor clamped to it), so a
// fast local clock fabricates no lag and a slow one hides none. A series
// exists only while a position is recorded; an absent series means no
// rolling window has committed in this process yet. The recording call site
// is the extension host's post-commit claim hook (#9877, #10716).
//
// Each position also carries the transport of the record that last moved its
// cursor (#10716): on the feed path the head is the feed horizon rather than
// the server clock, so the same gauge reads differently per transport and the
// label keeps the two apart.
type NVDCursorLagTracker struct {
	mu        sync.Mutex
	positions map[nvdCursorKey]nvdCursorPosition
}

type nvdCursorKey struct {
	source string
	key    string
}

type nvdCursorPosition struct {
	cursorUnixMicro int64
	headUnixMicro   int64
	transport       string
}

// NVDLagSeries identifies one cursor-lag series: the source and the closed
// transport that served the record that last moved the cursor.
type NVDLagSeries struct {
	Source    string
	Transport string
}

// NewNVDCursorLagTracker returns an empty tracker.
func NewNVDCursorLagTracker() *NVDCursorLagTracker {
	return &NVDCursorLagTracker{positions: make(map[nvdCursorKey]nvdCursorPosition)}
}

// RecordCursorPosition stores the latest server-stamped position for key. A
// nil tracker or a blank key records nothing. Positions keep the max per
// key, mirroring the planner's compare-and-advance: concurrent claims can
// record in either order, and a stale out-of-order record must not move a
// series backward. The transport follows the record that moved the cursor,
// so a stale record from the other transport cannot relabel the series. A
// negative lag still floors at zero in the gauge.
func (t *NVDCursorLagTracker) RecordCursorPosition(source, transport, key string, cursorUnixMicro, headUnixMicro int64) {
	if t == nil || key == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	id := nvdCursorKey{source: source, key: key}
	current, seen := t.positions[id]
	if !seen || cursorUnixMicro > current.cursorUnixMicro {
		current.cursorUnixMicro = cursorUnixMicro
		current.transport = NVDTransport(transport)
	}
	if headUnixMicro > current.headUnixMicro {
		current.headUnixMicro = headUnixMicro
	}
	t.positions[id] = current
}

// LagSeconds returns, per series, the maximum lag in seconds across its
// recorded positions (head minus cursor, floored at zero). A nil tracker
// reports nothing.
func (t *NVDCursorLagTracker) LagSeconds() map[NVDLagSeries]float64 {
	lags := make(map[NVDLagSeries]float64)
	if t == nil {
		return lags
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, position := range t.positions {
		lag := float64(position.headUnixMicro-position.cursorUnixMicro) / 1e6
		if lag < 0 {
			lag = 0
		}
		series := NVDLagSeries{Source: id.source, Transport: position.transport}
		if current, ok := lags[series]; !ok || lag > current {
			lags[series] = lag
		}
	}
	return lags
}

// NVDFeedAgeTracker records the newest NVD 2.0 feed generation time the host
// has seen per source and reports its age at scrape time (#10716). It is
// process-local and follows NVDCursorLagTracker: no query, and a series
// exists only after a feed time was recorded in this process. The age is
// computed when the gauge is read, not when the feed was, so a feed NVD
// stopped regenerating reads older at every scrape instead of freezing at the
// last claim's value.
type NVDFeedAgeTracker struct {
	mu        sync.Mutex
	now       func() time.Time
	feedTimes map[string]int64
}

// NewNVDFeedAgeTracker returns an empty tracker reading now for ages. A nil
// now reads the wall clock; tests inject a fixed clock.
func NewNVDFeedAgeTracker(now func() time.Time) *NVDFeedAgeTracker {
	if now == nil {
		now = time.Now
	}
	return &NVDFeedAgeTracker{now: now, feedTimes: make(map[string]int64)}
}

// RecordFeedTime stores the newest feed generation time for source. A nil
// tracker, a blank source, or a non-positive time records nothing. The newest
// time wins, so a replayed or out-of-order claim cannot make the feed look
// fresher or older than the newest read. A time ahead of the tracker's clock
// is recorded as now: stored verbatim, one bogus future time would win the
// slot and the age would read zero until the clock caught up with it, hiding
// a feed that stopped regenerating. A clamped time ages from the moment it
// was read.
func (t *NVDFeedAgeTracker) RecordFeedTime(source string, feedUnixMicro int64) {
	if t == nil || source == "" || feedUnixMicro <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if now := t.now().UnixMicro(); feedUnixMicro > now {
		feedUnixMicro = now
	}
	if feedUnixMicro > t.feedTimes[source] {
		t.feedTimes[source] = feedUnixMicro
	}
}

// AgeSecondsBySource returns the age in seconds of each source's newest feed
// time (now minus the feed time). Recording already clamps a future time to
// the clock, so the zero floor only matters if the clock itself steps back. A
// nil tracker reports nothing.
func (t *NVDFeedAgeTracker) AgeSecondsBySource() map[string]float64 {
	ages := make(map[string]float64)
	if t == nil {
		return ages
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	for source, feedUnixMicro := range t.feedTimes {
		age := now.Sub(time.UnixMicro(feedUnixMicro)).Seconds()
		if age < 0 {
			age = 0
		}
		ages[source] = age
	}
	return ages
}

// registerNVDCursorLag registers the NVD cursor-lag gauge and the time
// anomaly counter (#9877). The gauge callback reads process-local state
// only, so a scrape adds no query. Labels are the closed source and
// transport sets: no scope, window, CVE, or clock value ever becomes a label.
func registerNVDCursorLag(meter metric.Meter, inst *Instruments) error {
	inst.NVDCursorLags = NewNVDCursorLagTracker()
	var err error
	inst.NVDCursorLagSeconds, err = meter.Float64ObservableGauge(
		"eshu_dp_vulnerability_nvd_cursor_lag_seconds",
		metric.WithDescription("NVD rolling-window lag in seconds per source and transport (stored head minus cursor, both server-stamped). On the feed transport the head is the feed horizon, not the server clock. Rising lag with flat clock skew means the planner or claims are behind. Process-local: max across this process's recorded positions; a series exists only while a position is recorded"),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			for series, lag := range inst.NVDCursorLags.LagSeconds() {
				o.Observe(lag, metric.WithAttributes(
					attribute.String(MetricDimensionSource, series.Source),
					attribute.String(MetricDimensionTransport, series.Transport),
				))
			}
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register NVDCursorLagSeconds gauge: %w", err)
	}
	inst.NVDTimeAnomalies, err = meter.Int64Counter(
		"eshu_dp_vulnerability_nvd_time_anomalies_total",
		metric.WithDescription("Total NVD unreliable-time observations per source: unknown head, clock skew past the 5-minute budget, or record timestamps past head plus budget. The reason rides the span, never a label"),
	)
	if err != nil {
		return fmt.Errorf("register NVDTimeAnomalies counter: %w", err)
	}
	return nil
}

// registerNVDWindowTransport registers the NVD window claim instruments and
// the NVD 2.0 feed signals (eshu-hq/eshu#10716). The extension host emits all
// of them after a claim's commit or failure, because the extracted satellite
// has no telemetry handle: it stamps what happened into the snapshot payload
// or a failure class and the host counts it. Labels are the closed transport,
// outcome, and guard-class sets; never a scope, window, CVE, URL, or feed
// file name.
func registerNVDWindowTransport(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.NVDWindowClaims, err = meter.Int64Counter(
		"eshu_dp_vulnerability_nvd_window_claims_total",
		metric.WithDescription("Total NVD window claim outcomes by transport (api, feed, unknown) and outcome (committed, refused, failed_retryable, failed_terminal). Emitted by the extension host once per claim at its final outcome: a commit, a refusal, a failed attempt, a failed commit, or a failed attempt-row write. A claim that fails before the satellite runs, or is rejected for an identity mismatch, is not counted"),
	); err != nil {
		return fmt.Errorf("register NVDWindowClaims counter: %w", err)
	}
	if inst.NVDWindowCursorAdvances, err = meter.Int64Counter(
		"eshu_dp_vulnerability_nvd_window_cursor_advance_total",
		metric.WithDescription("Total committed NVD windows by transport and cursor verdict: advanced means the commit transaction armed the cursor compare-and-advance, held means the facts committed and the satellite's verdict held the cursor"),
	); err != nil {
		return fmt.Errorf("register NVDWindowCursorAdvances counter: %w", err)
	}
	if inst.NVDWindowClaimDuration, err = meter.Float64Histogram(
		"eshu_dp_vulnerability_nvd_window_claim_duration_seconds",
		metric.WithDescription("Wall time of one NVD window claim on the extension host, claim start to commit or failure, by transport and outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(1, 2.5, 5, 10, 30, 60, 120, 300, 600, 900),
	); err != nil {
		return fmt.Errorf("register NVDWindowClaimDuration histogram: %w", err)
	}
	inst.NVDFeedAges = NewNVDFeedAgeTracker(nil)
	if inst.NVDFeedAgeSeconds, err = meter.Float64ObservableGauge(
		"eshu_dp_vulnerability_nvd_feed_age_seconds",
		metric.WithDescription("Age in seconds of the newest NVD 2.0 feed meta time the satellite stamped on a completed window claim, now minus that time, per source. The host records the stamp from any served window, so a feed NVD stopped regenerating reads older at every scrape instead of freezing at the last claim. A time ahead of the host clock is clamped to now. Computed at scrape time. Process-local: a series exists only after a feed time was recorded in this process"),
		metric.WithUnit("s"),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			for source, age := range inst.NVDFeedAges.AgeSecondsBySource() {
				o.Observe(age, metric.WithAttributes(attribute.String(MetricDimensionSource, source)))
			}
			return nil
		}),
	); err != nil {
		return fmt.Errorf("register NVDFeedAgeSeconds gauge: %w", err)
	}
	if inst.NVDFeedGuardTrips, err = meter.Int64Counter(
		"eshu_dp_vulnerability_nvd_feed_guard_trips_total",
		metric.WithDescription("Total NVD feed guard trips by closed failure class (nvd_feed_year_stale, nvd_feed_group_oversize, nvd_feed_probe_failed, other). Each trip routed its window to the API walk, so any value above zero is worth a look"),
	); err != nil {
		return fmt.Errorf("register NVDFeedGuardTrips counter: %w", err)
	}
	if inst.NVDFeedDeadlineShort, err = meter.Int64Counter(
		"eshu_dp_vulnerability_nvd_feed_deadline_short_total",
		metric.WithDescription("Total NVD window claims routed to the API walk because under 150 seconds of claim deadline remained for the feed path"),
	); err != nil {
		return fmt.Errorf("register NVDFeedDeadlineShort counter: %w", err)
	}
	if inst.NVDFeedSHA256Mismatch, err = meter.Int64Counter(
		"eshu_dp_vulnerability_nvd_feed_sha256_mismatch_total",
		metric.WithDescription("Total NVD claims that failed retryable because the feed body served for a selected window did not match the digest in its feed meta file. A mismatch while only probing the feed counts as a probe-failed guard trip instead"),
	); err != nil {
		return fmt.Errorf("register NVDFeedSHA256Mismatch counter: %w", err)
	}
	if inst.NVDFeedMetaUnavailable, err = meter.Int64Counter(
		"eshu_dp_vulnerability_nvd_feed_meta_unavailable_total",
		metric.WithDescription("Total NVD window claims that found the feed meta file missing or failing and ran the API walk instead. A sustained rate means the feed is gone"),
	); err != nil {
		return fmt.Errorf("register NVDFeedMetaUnavailable counter: %w", err)
	}
	return nil
}
