// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"math"
	"slices"
	"strings"
	"sync"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	// CollectorTelemetryMeterName is the OTEL meter scope used when replaying
	// validated satellite Result.Telemetry deltas into core's MeterProvider.
	CollectorTelemetryMeterName = "eshu/extensionhost/collector-telemetry"

	replayedMetricPrefix = "eshu_dp_"

	// DefaultMaxReplayedInstruments caps distinct metric instrument names
	// registered by one TelemetryReplayer over the lifetime of a process.
	DefaultMaxReplayedInstruments = 256
	// DefaultMaxReplayedSeriesPerMetric caps distinct label combinations per
	// replayed metric name to guarantee bounded Prometheus/OTLP cardinality.
	DefaultMaxReplayedSeriesPerMetric = 128
	// DefaultMaxReplayedTotalSeries caps total distinct replayed series across
	// all metrics for one TelemetryReplayer.
	DefaultMaxReplayedTotalSeries = 2048

	maxHistogramReplayObservations uint64 = 4096

	// Closed drop/truncation reasons for
	// eshu_dp_extensionhost_collector_telemetry_drops_total{reason}.
	telemetryDropReasonInvalidSnapshot = "invalid_snapshot"
	telemetryDropReasonSeriesCap       = "series_cap"
	telemetryDropReasonInstrumentCap   = "instrument_cap"
	telemetryDropReasonForbiddenLabel  = "forbidden_label"
	telemetryDropReasonBoundsMismatch  = "bounds_mismatch"
	telemetryDropReasonNegativeValue   = "negative_value"
	telemetryDropReasonCountTruncated  = "count_truncated"
)

type registeredHistogram struct {
	inst   metric.Float64Histogram
	bounds []float64
}

// TelemetryReplayer replays validated sdkcollector.Result.Telemetry counter
// and histogram deltas from short-lived stdio satellites into core's
// cumulative OTEL MeterProvider with strict prefix, label, bounds, and closed
// cardinality limits. Dropped or truncated observations increment the bounded
// eshu_dp_extensionhost_collector_telemetry_drops_total{reason} counter.
//
// Histogram replay approximation: single-bucket deltas replay the exact mean
// (preserving bucket counts, total count, and sum); multi-bucket deltas replay
// deterministic per-bucket representative values and cap each delta at 4096
// replayed observations (recording count_truncated when capped). It is safe
// for concurrent use and never fails a claim.
type TelemetryReplayer struct {
	meter              metric.Meter
	drops              metric.Int64Counter
	maxInstruments     int
	maxSeriesPerMetric int
	maxTotalSeries     int

	mu          sync.Mutex
	counters    map[string]metric.Float64Counter
	histograms  map[string]registeredHistogram
	seenSeries  map[string]map[string]struct{}
	totalSeries int
}

// NewTelemetryReplayer creates a TelemetryReplayer with default closed
// cardinality caps. When meter is nil, it uses the global OTEL MeterProvider
// under CollectorTelemetryMeterName.
func NewTelemetryReplayer(meter metric.Meter) *TelemetryReplayer {
	return NewTelemetryReplayerWithCaps(
		meter,
		DefaultMaxReplayedInstruments,
		DefaultMaxReplayedSeriesPerMetric,
		DefaultMaxReplayedTotalSeries,
	)
}

func defaultCap(v, fallback int) int {
	if v <= 0 {
		return fallback
	}
	return v
}

// NewTelemetryReplayerWithCaps creates a TelemetryReplayer with explicit
// instrument and series caps. Non-positive caps fall back to defaults.
func NewTelemetryReplayerWithCaps(meter metric.Meter, maxInstruments, maxSeriesPerMetric, maxTotalSeries int) *TelemetryReplayer {
	if meter == nil {
		meter = otel.GetMeterProvider().Meter(CollectorTelemetryMeterName)
	}
	drops, _ := meter.Int64Counter(
		"eshu_dp_extensionhost_collector_telemetry_drops_total",
		metric.WithDescription("Dropped or truncated satellite Result.Telemetry counter/histogram deltas during extension-host cumulative replay, by closed reason (invalid_snapshot, series_cap, instrument_cap, forbidden_label, bounds_mismatch, negative_value, count_truncated)"),
	)
	return &TelemetryReplayer{
		meter:              meter,
		drops:              drops,
		maxInstruments:     defaultCap(maxInstruments, DefaultMaxReplayedInstruments),
		maxSeriesPerMetric: defaultCap(maxSeriesPerMetric, DefaultMaxReplayedSeriesPerMetric),
		maxTotalSeries:     defaultCap(maxTotalSeries, DefaultMaxReplayedTotalSeries),
		counters:           make(map[string]metric.Float64Counter),
		histograms:         make(map[string]registeredHistogram),
		seenSeries:         make(map[string]map[string]struct{}),
	}
}

// Replay ingests a validated collector Telemetry snapshot into the cumulative
// MeterProvider. Invalid snapshots, non-eshu_dp_* metric names, forbidden or
// sensitive labels, negative values/bounds, mismatched histogram bounds, and
// series beyond configured cardinality caps are dropped and counted on
// eshu_dp_extensionhost_collector_telemetry_drops_total{reason} so replay
// errors never fail a collector claim.
func (r *TelemetryReplayer) Replay(ctx context.Context, tel *sdkcollector.Telemetry) {
	if r == nil || tel == nil || r.meter == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := tel.Validate(); err != nil {
		r.recordDrop(ctx, telemetryDropReasonInvalidSnapshot)
		return
	}

	for _, c := range tel.Counters {
		r.replayCounter(ctx, c)
	}
	for _, h := range tel.Histograms {
		r.replayHistogram(ctx, h)
	}
}

func (r *TelemetryReplayer) recordDrop(ctx context.Context, reason string) {
	if r == nil || r.drops == nil || reason == "" {
		return
	}
	r.drops.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

func (r *TelemetryReplayer) replayCounter(ctx context.Context, c sdkcollector.CounterDelta) {
	if !isReplayableMetricName(c.Name) {
		r.recordDrop(ctx, telemetryDropReasonInvalidSnapshot)
		return
	}
	if !isReplayableLabels(c.Labels) {
		r.recordDrop(ctx, telemetryDropReasonForbiddenLabel)
		return
	}
	if math.IsNaN(c.Value) || math.IsInf(c.Value, 0) {
		r.recordDrop(ctx, telemetryDropReasonInvalidSnapshot)
		return
	}
	if c.Value < 0 {
		r.recordDrop(ctx, telemetryDropReasonNegativeValue)
		return
	}
	if c.Value == 0 {
		return
	}
	counter, dropReason := r.admitCounter(c.Name, c.Unit, c.Labels)
	if dropReason != "" {
		r.recordDrop(ctx, dropReason)
		return
	}
	counter.Add(ctx, c.Value, metric.WithAttributes(labelsToAttributes(c.Labels)...))
}

func (r *TelemetryReplayer) replayHistogram(ctx context.Context, h sdkcollector.HistogramDelta) {
	if !isReplayableMetricName(h.Name) {
		r.recordDrop(ctx, telemetryDropReasonInvalidSnapshot)
		return
	}
	if !isReplayableLabels(h.Labels) {
		r.recordDrop(ctx, telemetryDropReasonForbiddenLabel)
		return
	}
	if math.IsNaN(h.Sum) || math.IsInf(h.Sum, 0) || len(h.BucketCounts) != len(h.Bounds)+1 {
		r.recordDrop(ctx, telemetryDropReasonInvalidSnapshot)
		return
	}
	if h.Sum < 0 {
		r.recordDrop(ctx, telemetryDropReasonNegativeValue)
		return
	}
	for i, b := range h.Bounds {
		if math.IsNaN(b) || math.IsInf(b, 0) || (i > 0 && b <= h.Bounds[i-1]) {
			r.recordDrop(ctx, telemetryDropReasonInvalidSnapshot)
			return
		}
		if b < 0 {
			r.recordDrop(ctx, telemetryDropReasonNegativeValue)
			return
		}
	}
	if strings.HasSuffix(h.Name, "_seconds") && len(h.Bounds) == 0 {
		r.recordDrop(ctx, telemetryDropReasonInvalidSnapshot)
		return
	}
	if h.Count == 0 {
		return
	}
	hist, dropReason := r.admitHistogram(h.Name, h.Unit, h.Bounds, h.Labels)
	if dropReason != "" {
		r.recordDrop(ctx, dropReason)
		return
	}
	truncated, negative := recordHistogramDelta(ctx, hist, h, labelsToAttributes(h.Labels))
	if negative {
		r.recordDrop(ctx, telemetryDropReasonNegativeValue)
	}
	if truncated {
		r.recordDrop(ctx, telemetryDropReasonCountTruncated)
	}
}

func (r *TelemetryReplayer) admitCounter(name, unit string, labels map[string]string) (metric.Float64Counter, string) {
	seriesKey := canonicalTelemetryLabelsKey(labels)

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, isHist := r.histograms[name]; isHist {
		return nil, telemetryDropReasonInvalidSnapshot
	}
	if existing, ok := r.counters[name]; ok {
		if !r.admitSeriesLocked(name, seriesKey) {
			return nil, telemetryDropReasonSeriesCap
		}
		return existing, ""
	}
	if len(r.counters)+len(r.histograms) >= r.maxInstruments {
		return nil, telemetryDropReasonInstrumentCap
	}
	if !r.canAdmitSeriesLocked(name, seriesKey) {
		return nil, telemetryDropReasonSeriesCap
	}
	var opts []metric.Float64CounterOption
	if unit != "" {
		opts = append(opts, metric.WithUnit(unit))
	}
	inst, err := r.meter.Float64Counter(name, opts...)
	if err != nil {
		return nil, telemetryDropReasonInvalidSnapshot
	}
	r.counters[name] = inst
	r.commitSeriesLocked(name, seriesKey)
	return inst, ""
}

func (r *TelemetryReplayer) admitHistogram(name, unit string, bounds []float64, labels map[string]string) (metric.Float64Histogram, string) {
	seriesKey := canonicalTelemetryLabelsKey(labels)

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, isCounter := r.counters[name]; isCounter {
		return nil, telemetryDropReasonInvalidSnapshot
	}
	if existing, ok := r.histograms[name]; ok {
		if !slices.Equal(existing.bounds, bounds) {
			return nil, telemetryDropReasonBoundsMismatch
		}
		if !r.admitSeriesLocked(name, seriesKey) {
			return nil, telemetryDropReasonSeriesCap
		}
		return existing.inst, ""
	}
	if len(r.counters)+len(r.histograms) >= r.maxInstruments {
		return nil, telemetryDropReasonInstrumentCap
	}
	if !r.canAdmitSeriesLocked(name, seriesKey) {
		return nil, telemetryDropReasonSeriesCap
	}
	var (
		inst metric.Float64Histogram
		err  error
	)
	if unit != "" {
		inst, err = r.meter.Float64Histogram(name, metric.WithExplicitBucketBoundaries(bounds...), metric.WithUnit(unit))
	} else {
		inst, err = r.meter.Float64Histogram(name, metric.WithExplicitBucketBoundaries(bounds...))
	}
	if err != nil {
		return nil, telemetryDropReasonInvalidSnapshot
	}
	r.histograms[name] = registeredHistogram{
		inst:   inst,
		bounds: slices.Clone(bounds),
	}
	r.commitSeriesLocked(name, seriesKey)
	return inst, ""
}

func (r *TelemetryReplayer) canAdmitSeriesLocked(metricName, labelKey string) bool {
	if perMetric := r.seenSeries[metricName]; perMetric != nil {
		if _, seen := perMetric[labelKey]; seen {
			return true
		}
		if len(perMetric) >= r.maxSeriesPerMetric {
			return false
		}
	}
	return r.totalSeries < r.maxTotalSeries
}

func (r *TelemetryReplayer) commitSeriesLocked(metricName, labelKey string) {
	perMetric := r.seenSeries[metricName]
	if perMetric != nil {
		if _, seen := perMetric[labelKey]; seen {
			return
		}
	} else {
		perMetric = make(map[string]struct{})
		r.seenSeries[metricName] = perMetric
	}
	perMetric[labelKey] = struct{}{}
	r.totalSeries++
}

func (r *TelemetryReplayer) admitSeriesLocked(metricName, labelKey string) bool {
	if !r.canAdmitSeriesLocked(metricName, labelKey) {
		return false
	}
	r.commitSeriesLocked(metricName, labelKey)
	return true
}

func recordHistogramDelta(
	ctx context.Context,
	hist metric.Float64Histogram,
	h sdkcollector.HistogramDelta,
	attrs []attribute.KeyValue,
) (truncated bool, negative bool) {
	attrOpt := metric.WithAttributes(attrs...)

	// When every observation landed in a single bucket (or the histogram has
	// no explicit bounds) and the non-negative mean fits that bucket,
	// replaying the mean preserves bucket counts, total count, and sum.
	if bucketIdx, single := singleOccupiedBucket(h.BucketCounts); single {
		mean := h.Sum / float64(h.Count)
		if mean >= 0 && !math.IsNaN(mean) && !math.IsInf(mean, 0) && valueFitsBucket(h.Bounds, bucketIdx, mean) {
			n := min(h.Count, maxHistogramReplayObservations)
			for range n {
				hist.Record(ctx, mean, attrOpt)
			}
			return h.Count > maxHistogramReplayObservations, false
		}
	}

	var recorded uint64
	for i, count := range h.BucketCounts {
		if count == 0 {
			continue
		}
		sample := bucketRepresentativeValue(h.Bounds, i)
		if sample < 0 || math.IsNaN(sample) || math.IsInf(sample, 0) {
			return false, true
		}
		for range count {
			if recorded >= maxHistogramReplayObservations {
				return true, false
			}
			hist.Record(ctx, sample, attrOpt)
			recorded++
		}
	}
	return false, false
}
