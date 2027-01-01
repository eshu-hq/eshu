// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"maps"
	"math"
	"slices"
	"sort"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/runtime/replay"
)

func hasNegativeOrInvalidBounds(bounds []float64) bool {
	for i, b := range bounds {
		if math.IsNaN(b) || math.IsInf(b, 0) || b < 0 || (i > 0 && b <= bounds[i-1]) {
			return true
		}
	}
	return false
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
		if math.IsNaN(h.Sum) || math.IsInf(h.Sum, 0) || h.Sum < 0 || hasNegativeOrInvalidBounds(h.Bounds) {
			continue
		}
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
	return name + "\x00" + replay.LabelsKey(labels)
}
