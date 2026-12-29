// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"maps"
	"math"
	"slices"
	"sort"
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
)

// forbiddenReplayLabelKeys blocks high-cardinality identity/URL keys from ever
// entering core's cumulative MeterProvider via replayed satellite telemetry.
var forbiddenReplayLabelKeys = map[string]struct{}{
	"scope_id":      {},
	"work_item_id":  {},
	"generation_id": {},
	"instance_id":   {},
	"source_run_id": {},
	"repository_id": {},
	"url":           {},
	"file_path":     {},
}

// TelemetryReplayer replays validated sdkcollector.Result.Telemetry counter
// and histogram deltas from short-lived stdio satellites into core's
// cumulative OTEL MeterProvider with strict prefix, label, and closed
// cardinality bounds. It is safe for concurrent use and never fails a claim.
type TelemetryReplayer struct {
	meter              metric.Meter
	maxInstruments     int
	maxSeriesPerMetric int
	maxTotalSeries     int

	mu          sync.Mutex
	counters    map[string]metric.Float64Counter
	histograms  map[string]metric.Float64Histogram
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
	return &TelemetryReplayer{
		meter:              meter,
		maxInstruments:     defaultCap(maxInstruments, DefaultMaxReplayedInstruments),
		maxSeriesPerMetric: defaultCap(maxSeriesPerMetric, DefaultMaxReplayedSeriesPerMetric),
		maxTotalSeries:     defaultCap(maxTotalSeries, DefaultMaxReplayedTotalSeries),
		counters:           make(map[string]metric.Float64Counter),
		histograms:         make(map[string]metric.Float64Histogram),
		seenSeries:         make(map[string]map[string]struct{}),
	}
}

// Replay ingests a validated collector Telemetry snapshot into the cumulative
// MeterProvider. Invalid snapshots, non-eshu_dp_* metric names, forbidden or
// sensitive labels, and series beyond configured cardinality caps are skipped
// silently so replay errors never fail a collector claim.
func (r *TelemetryReplayer) Replay(ctx context.Context, tel *sdkcollector.Telemetry) {
	if r == nil || tel == nil || r.meter == nil {
		return
	}
	if err := tel.Validate(); err != nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	for _, c := range tel.Counters {
		r.replayCounter(ctx, c)
	}
	for _, h := range tel.Histograms {
		r.replayHistogram(ctx, h)
	}
}

func (r *TelemetryReplayer) replayCounter(ctx context.Context, c sdkcollector.CounterDelta) {
	if !isReplayableMetricName(c.Name) || !isReplayableLabels(c.Labels) {
		return
	}
	if c.Value <= 0 || math.IsNaN(c.Value) || math.IsInf(c.Value, 0) {
		return
	}
	counter, ok := r.admitCounter(c.Name, c.Unit, c.Labels)
	if !ok {
		return
	}
	counter.Add(ctx, c.Value, metric.WithAttributes(labelsToAttributes(c.Labels)...))
}

func (r *TelemetryReplayer) replayHistogram(ctx context.Context, h sdkcollector.HistogramDelta) {
	if !isReplayableMetricName(h.Name) || !isReplayableLabels(h.Labels) {
		return
	}
	if h.Count == 0 {
		return
	}
	if strings.HasSuffix(h.Name, "_seconds") && len(h.Bounds) == 0 {
		return
	}
	hist, ok := r.admitHistogram(h.Name, h.Unit, h.Bounds, h.Labels)
	if !ok {
		return
	}
	recordHistogramDelta(ctx, hist, h, labelsToAttributes(h.Labels))
}

func (r *TelemetryReplayer) admitCounter(name, unit string, labels map[string]string) (metric.Float64Counter, bool) {
	seriesKey := canonicalTelemetryLabelsKey(labels)

	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.admitSeriesLocked(name, seriesKey) {
		return nil, false
	}
	if existing, ok := r.counters[name]; ok {
		return existing, true
	}
	if len(r.counters)+len(r.histograms) >= r.maxInstruments {
		return nil, false
	}
	var opts []metric.Float64CounterOption
	if unit != "" {
		opts = append(opts, metric.WithUnit(unit))
	}
	inst, err := r.meter.Float64Counter(name, opts...)
	if err != nil {
		return nil, false
	}
	r.counters[name] = inst
	return inst, true
}

func (r *TelemetryReplayer) admitHistogram(name, unit string, bounds []float64, labels map[string]string) (metric.Float64Histogram, bool) {
	seriesKey := canonicalTelemetryLabelsKey(labels)

	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.admitSeriesLocked(name, seriesKey) {
		return nil, false
	}
	if existing, ok := r.histograms[name]; ok {
		return existing, true
	}
	if len(r.counters)+len(r.histograms) >= r.maxInstruments {
		return nil, false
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
		return nil, false
	}
	r.histograms[name] = inst
	return inst, true
}

func (r *TelemetryReplayer) admitSeriesLocked(metricName, labelKey string) bool {
	perMetric := r.seenSeries[metricName]
	if perMetric != nil {
		if _, seen := perMetric[labelKey]; seen {
			return true
		}
		if len(perMetric) >= r.maxSeriesPerMetric {
			return false
		}
	}
	if r.totalSeries >= r.maxTotalSeries {
		return false
	}
	if perMetric == nil {
		if len(r.seenSeries) >= r.maxInstruments {
			return false
		}
		perMetric = make(map[string]struct{})
		r.seenSeries[metricName] = perMetric
	}
	perMetric[labelKey] = struct{}{}
	r.totalSeries++
	return true
}

func isReplayableMetricName(name string) bool {
	return strings.HasPrefix(name, replayedMetricPrefix) && len(name) > len(replayedMetricPrefix)
}

func isReplayableLabels(labels map[string]string) bool {
	if len(labels) > sdkcollector.MaxTelemetryLabels {
		return false
	}
	for k := range labels {
		if _, forbidden := forbiddenReplayLabelKeys[k]; forbidden {
			return false
		}
		if sdkcollector.IsSensitiveKeyName(k) {
			return false
		}
	}
	return true
}

func labelsToAttributes(labels map[string]string) []attribute.KeyValue {
	if len(labels) == 0 {
		return nil
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	attrs := make([]attribute.KeyValue, 0, len(keys))
	for _, k := range keys {
		attrs = append(attrs, attribute.String(k, labels[k]))
	}
	return attrs
}

func recordHistogramDelta(
	ctx context.Context,
	hist metric.Float64Histogram,
	h sdkcollector.HistogramDelta,
	attrs []attribute.KeyValue,
) {
	attrOpt := metric.WithAttributes(attrs...)

	// When every observation landed in a single bucket (or the histogram has
	// no explicit bounds) and the mean fits that bucket, replaying the mean
	// preserves bucket counts, total count, and sum simultaneously.
	if bucketIdx, single := singleOccupiedBucket(h.BucketCounts); single {
		mean := h.Sum / float64(h.Count)
		if !math.IsNaN(mean) && !math.IsInf(mean, 0) && valueFitsBucket(h.Bounds, bucketIdx, mean) {
			n := min(h.Count, maxHistogramReplayObservations)
			for range n {
				hist.Record(ctx, mean, attrOpt)
			}
			return
		}
	}

	var recorded uint64
	for i, count := range h.BucketCounts {
		if count == 0 {
			continue
		}
		sample := bucketRepresentativeValue(h.Bounds, i)
		for range count {
			if recorded >= maxHistogramReplayObservations {
				return
			}
			hist.Record(ctx, sample, attrOpt)
			recorded++
		}
	}
}

func singleOccupiedBucket(bucketCounts []uint64) (int, bool) {
	found := -1
	for i, count := range bucketCounts {
		if count == 0 {
			continue
		}
		if found >= 0 {
			return -1, false
		}
		found = i
	}
	return found, found >= 0
}

func valueFitsBucket(bounds []float64, bucketIdx int, v float64) bool {
	if len(bounds) == 0 {
		return true
	}
	if bucketIdx == 0 {
		return v <= bounds[0]
	}
	if bucketIdx == len(bounds) {
		return v > bounds[len(bounds)-1]
	}
	return v > bounds[bucketIdx-1] && v <= bounds[bucketIdx]
}

func bucketRepresentativeValue(bounds []float64, bucketIdx int) float64 {
	if len(bounds) == 0 {
		return 0
	}
	if bucketIdx == 0 {
		b0 := bounds[0]
		if b0 > 0 {
			return b0 / 2
		}
		return b0
	}
	if bucketIdx >= len(bounds) {
		last := bounds[len(bounds)-1]
		switch {
		case last > 0:
			next := last * 1.5
			if !math.IsInf(next, 0) && next > last {
				return next
			}
			return math.Nextafter(last, math.Inf(1))
		case last < 0:
			return 0
		default:
			return 1
		}
	}
	lo, hi := bounds[bucketIdx-1], bounds[bucketIdx]
	mid := lo + (hi-lo)/2
	if mid > lo && mid <= hi {
		return mid
	}
	return hi
}

// mergeTelemetryDeltas combines validated Telemetry deltas from multiple
// collector-sdk/v1alpha3 pages into one bounded Telemetry snapshot so
// non-final page metrics are never dropped on reassembly.
func mergeTelemetryDeltas(dst, src *sdkcollector.Telemetry) *sdkcollector.Telemetry {
	if src == nil {
		return dst
	}
	if dst == nil {
		dst = &sdkcollector.Telemetry{}
	}

	counterIdx := make(map[string]int, len(dst.Counters))
	for i, c := range dst.Counters {
		counterIdx[canonicalTelemetrySeriesKey(c.Name, c.Labels)] = i
	}
	histIdx := make(map[string]int, len(dst.Histograms))
	for i, h := range dst.Histograms {
		histIdx[canonicalTelemetrySeriesKey(h.Name, h.Labels)] = i
	}

	for _, c := range src.Counters {
		if math.IsNaN(c.Value) || math.IsInf(c.Value, 0) || c.Value < 0 {
			continue
		}
		key := canonicalTelemetrySeriesKey(c.Name, c.Labels)
		if idx, exists := counterIdx[key]; exists {
			sum := dst.Counters[idx].Value + c.Value
			if !math.IsInf(sum, 0) && !math.IsNaN(sum) {
				dst.Counters[idx].Value = sum
			}
			continue
		}
		if len(dst.Counters)+len(dst.Histograms) >= sdkcollector.MaxTelemetrySeries {
			continue
		}
		counterIdx[key] = len(dst.Counters)
		dst.Counters = append(dst.Counters, sdkcollector.CounterDelta{
			Name:   c.Name,
			Unit:   c.Unit,
			Labels: maps.Clone(c.Labels),
			Value:  c.Value,
		})
	}

	for _, h := range src.Histograms {
		key := canonicalTelemetrySeriesKey(h.Name, h.Labels)
		if idx, exists := histIdx[key]; exists {
			existing := &dst.Histograms[idx]
			if !slices.Equal(existing.Bounds, h.Bounds) || len(existing.BucketCounts) != len(h.BucketCounts) {
				continue
			}
			if h.Count > math.MaxUint64-existing.Count {
				continue
			}
			sum := existing.Sum + h.Sum
			if math.IsInf(sum, 0) || math.IsNaN(sum) {
				continue
			}
			existing.Count += h.Count
			existing.Sum = sum
			for i := range existing.BucketCounts {
				existing.BucketCounts[i] += h.BucketCounts[i]
			}
			continue
		}
		if len(dst.Counters)+len(dst.Histograms) >= sdkcollector.MaxTelemetrySeries {
			continue
		}
		histIdx[key] = len(dst.Histograms)
		dst.Histograms = append(dst.Histograms, sdkcollector.HistogramDelta{
			Name:         h.Name,
			Unit:         h.Unit,
			Labels:       maps.Clone(h.Labels),
			Bounds:       slices.Clone(h.Bounds),
			BucketCounts: slices.Clone(h.BucketCounts),
			Count:        h.Count,
			Sum:          h.Sum,
		})
	}

	if len(dst.Counters) == 0 && len(dst.Histograms) == 0 {
		return nil
	}
	sort.Slice(dst.Counters, func(i, j int) bool {
		return canonicalTelemetrySeriesKey(dst.Counters[i].Name, dst.Counters[i].Labels) <
			canonicalTelemetrySeriesKey(dst.Counters[j].Name, dst.Counters[j].Labels)
	})
	sort.Slice(dst.Histograms, func(i, j int) bool {
		return canonicalTelemetrySeriesKey(dst.Histograms[i].Name, dst.Histograms[i].Labels) <
			canonicalTelemetrySeriesKey(dst.Histograms[j].Name, dst.Histograms[j].Labels)
	})
	return dst
}

func canonicalTelemetrySeriesKey(name string, labels map[string]string) string {
	if len(labels) == 0 {
		return name
	}
	return name + "\x00" + canonicalTelemetryLabelsKey(labels)
}

func canonicalTelemetryLabelsKey(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte('\x00')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(labels[k])
	}
	return b.String()
}
