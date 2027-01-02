// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"errors"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	"github.com/eshu-hq/eshu/go/internal/runtime/replay"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	// MeterName is the OTEL meter scope for the reducer extension host.
	MeterName = "eshu/reducer/extensionhost"
	// ReducerTelemetryMeterName is the OTEL meter scope used when replaying
	// validated plugin terminal telemetry into core's MeterProvider.
	ReducerTelemetryMeterName = "eshu/extensionhost/reducer-telemetry"

	metricRuns           = "eshu_dp_reducer_extension_runs_total"
	metricGrantDecisions = "eshu_dp_reducer_extension_grant_decisions_total"
	metricIntents        = "eshu_dp_reducer_extension_intents_total"
	metricRunDuration    = "eshu_dp_reducer_extension_run_duration_seconds"
)

// runDurationBuckets are second-scale boundaries for one reducer extension
// claim, from launch to final commit or refusal. The OTEL default set is sized
// for milliseconds and cannot resolve sub-5-second claims.
var runDurationBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}

// Closed run outcomes for the runs counter.
const (
	outcomeComplete        = "complete"
	outcomeRetryableState  = "plugin_retryable"
	outcomeTerminalState   = "plugin_terminal"
	outcomeGrantDenied     = "grant_denied"
	outcomeLaunchFailed    = "launch_failed"
	outcomeTimeout         = "timeout"
	outcomeStdoutLimit     = "stdout_limit"
	outcomeProtocol        = "protocol_violation"
	outcomeAdmissionRefuse = "admission_refused"
	outcomeCollision       = "intent_collision"
	outcomeWriteFailed     = "write_failed"
	outcomeConfig          = "config_error"
	outcomeBuiltinDomain   = "builtin_domain"
)

// Closed intent outcomes for the intents counter.
const (
	intentCommitted         = "committed"
	intentUnroutedCore      = "admitted_unrouted_core"
	intentUnroutedNamespace = "admitted_unrouted_namespaced"
)

// instruments holds the host's operator metrics. Every label is a closed set:
// no producer id, retraction key, scope, or label name ever becomes a metric
// label. Retraction keys and names live in logs and spans only.
type instruments struct {
	runs      metric.Int64Counter
	decisions metric.Int64Counter
	intents   metric.Int64Counter
	duration  metric.Float64Histogram
}

func newInstruments(meter metric.Meter) (instruments, error) {
	var in instruments
	var err error
	if in.runs, err = meter.Int64Counter(metricRuns,
		metric.WithDescription("Reducer extension claims by closed outcome (complete, plugin_retryable, plugin_terminal, grant_denied, launch_failed, timeout, stdout_limit, protocol_violation, admission_refused, intent_collision, write_failed, config_error, builtin_domain).")); err != nil {
		return in, err
	}
	if in.decisions, err = meter.Int64Counter(metricGrantDecisions,
		metric.WithDescription("Reducer extension grant gate decisions by stage (install, activation, emission), decision (allow, deny), closed reason, and surface kind (label, edge_type, finding_kind).")); err != nil {
		return in, err
	}
	if in.intents, err = meter.Int64Counter(metricIntents,
		metric.WithDescription("Reducer extension intents by type (node_intent, edge_intent, finding_intent) and outcome (committed, admitted_unrouted_core, admitted_unrouted_namespaced). A refused claim commits nothing, so it appears in the runs counter only.")); err != nil {
		return in, err
	}
	in.duration, err = meter.Float64Histogram(metricRunDuration,
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(runDurationBuckets...),
		metric.WithDescription("Wall time of one reducer extension claim from launch to final commit or refusal."))
	return in, err
}

// NewTelemetryReplayer creates the reducer host's replayer with default closed
// cardinality caps. A nil meter selects the global OTEL MeterProvider under
// ReducerTelemetryMeterName.
func NewTelemetryReplayer(meter metric.Meter) *replay.Replayer {
	if meter == nil {
		meter = otel.GetMeterProvider().Meter(ReducerTelemetryMeterName)
	}
	drops, _ := meter.Int64Counter("eshu_dp_extensionhost_reducer_telemetry_drops_total",
		metric.WithDescription("Dropped or truncated reducer plugin terminal telemetry deltas during extension-host cumulative replay, by closed reason (invalid_snapshot, series_cap, instrument_cap, forbidden_label, bounds_mismatch, negative_value, count_truncated)"))
	return replay.New(meter, replay.Options{MeterName: ReducerTelemetryMeterName, Drops: drops})
}

// collectorTelemetry converts the reducer SDK's Telemetry into the collector
// shape the shared replayer consumes. The two types are field-for-field
// copies, so the conversion is exact.
func collectorTelemetry(tel *reducer.Telemetry) *sdkcollector.Telemetry {
	if tel == nil {
		return nil
	}
	out := &sdkcollector.Telemetry{
		Counters:   make([]sdkcollector.CounterDelta, len(tel.Counters)),
		Histograms: make([]sdkcollector.HistogramDelta, len(tel.Histograms)),
	}
	for i, c := range tel.Counters {
		out.Counters[i] = sdkcollector.CounterDelta(c)
	}
	for i, h := range tel.Histograms {
		out.Histograms[i] = sdkcollector.HistogramDelta(h)
	}
	return out
}

func (i instruments) recordDecision(ctx context.Context, d Decision) {
	decision := "deny"
	if d.Allowed {
		decision = "allow"
	}
	i.decisions.Add(ctx, 1, metric.WithAttributes(
		attribute.String("stage", string(d.Stage)),
		attribute.String("decision", decision),
		attribute.String("reason", string(d.Reason)),
		attribute.String("surface", surfaceKind(d.Surface)),
	))
}

func surfaceKind(s reducercontract.ReducerSurface) string {
	if s.Valid() {
		return string(s)
	}
	return "unknown"
}

func (i instruments) recordIntents(ctx context.Context, plan *writePlan) {
	add := func(intentType reducer.IntentType, outcome string, n int) {
		if n > 0 {
			i.intents.Add(ctx, int64(n), metric.WithAttributes(
				attribute.String("intent_type", string(intentType)), attribute.String("outcome", outcome)))
		}
	}
	for _, b := range plan.NodeUpserts {
		add(reducer.IntentNode, intentCommitted, len(b.Rows))
	}
	for _, b := range plan.NodeRetracts {
		add(reducer.IntentNode, intentCommitted, len(b.Rows))
	}
	for _, b := range plan.EdgeUpserts {
		add(reducer.IntentEdge, intentCommitted, len(b.Rows))
	}
	for _, b := range plan.EdgeRetracts {
		add(reducer.IntentEdge, intentCommitted, len(b.Rows))
	}
	for key, n := range plan.Unrouted {
		outcome := intentUnroutedCore
		if key.Class == SurfaceNamespaced {
			outcome = intentUnroutedNamespace
		}
		add(key.IntentType, outcome, n)
	}
}

// runOutcome maps a run error to its closed outcome label.
func runOutcome(err error) string {
	var failed *PluginFailedError
	switch {
	case err == nil:
		return outcomeComplete
	case errors.As(err, &failed):
		if failed.State == reducer.StateRetryable {
			return outcomeRetryableState
		}
		return outcomeTerminalState
	case errors.Is(err, ErrBuiltinDomain):
		return outcomeBuiltinDomain
	case errors.Is(err, ErrGrantDenied):
		return outcomeGrantDenied
	case errors.Is(err, ErrExecutionTimeout):
		return outcomeTimeout
	case errors.Is(err, ErrStdoutLimit):
		return outcomeStdoutLimit
	case errors.Is(err, ErrLaunch):
		return outcomeLaunchFailed
	case errors.Is(err, ErrProtocol):
		return outcomeProtocol
	case errors.Is(err, ErrIntentCollision):
		return outcomeCollision
	case errors.Is(err, ErrAdmission):
		return outcomeAdmissionRefuse
	case errors.Is(err, ErrWrite):
		return outcomeWriteFailed
	default:
		return outcomeConfig
	}
}
