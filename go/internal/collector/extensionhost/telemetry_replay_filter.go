// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"maps"
	"math"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"go.opentelemetry.io/otel/attribute"
)

// forbiddenReplayLabelKeySubstrings blocks high-cardinality identity, location,
// tenancy, and principal label key classes from entering core's cumulative
// MeterProvider via replayed satellite telemetry.
var forbiddenReplayLabelKeySubstrings = []string{
	"path",
	"url",
	"uri",
	"endpoint",
	"host",
	"repo",
	"account",
	"tenant",
	"scope",
	"instance",
	"email",
	"user",
	"work_item",
	"generation",
	"source_run",
}

var (
	embeddedIPv4Pattern = regexp.MustCompile(`(?:^|[^0-9.])(?:25[0-5]|2[0-4]\d|1?\d?\d)(?:\.(?:25[0-5]|2[0-4]\d|1?\d?\d)){3}(?:$|[^0-9.])`)
	hostnameLabelRE     = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	alphaTLDRE          = regexp.MustCompile(`^[a-z]{2,24}$`)
)

var commonTwoLabelHostTLDs = map[string]struct{}{
	"ai": {}, "app": {}, "arpa": {}, "au": {}, "biz": {}, "ca": {},
	"cloud": {}, "cluster": {}, "co": {}, "com": {}, "corp": {}, "de": {},
	"dev": {}, "edu": {}, "eu": {}, "example": {}, "fr": {}, "gg": {},
	"gov": {}, "home": {}, "info": {}, "int": {}, "internal": {},
	"invalid": {}, "io": {}, "jp": {}, "lan": {}, "local": {},
	"localhost": {}, "me": {}, "mil": {}, "net": {}, "online": {},
	"org": {}, "sh": {}, "site": {}, "svc": {}, "tech": {}, "test": {},
	"tv": {}, "uk": {}, "us": {}, "xyz": {},
}

func isReplayableMetricName(name string) bool {
	return strings.HasPrefix(name, replayedMetricPrefix) && len(name) > len(replayedMetricPrefix)
}

func isReplayableLabels(labels map[string]string) bool {
	if len(labels) > sdkcollector.MaxTelemetryLabels {
		return false
	}
	for k, v := range labels {
		if isForbiddenLabelKey(k) || isForbiddenLabelValue(v) {
			return false
		}
	}
	return true
}

func isForbiddenLabelKey(key string) bool {
	if sdkcollector.IsSensitiveKeyName(key) {
		return true
	}
	lower := strings.ToLower(key)
	for _, sub := range forbiddenReplayLabelKeySubstrings {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

func isForbiddenLabelValue(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	if strings.Contains(trimmed, "://") {
		return true
	}
	if _, err := netip.ParseAddr(trimmed); err == nil {
		return true
	}
	if _, err := netip.ParseAddrPort(trimmed); err == nil {
		return true
	}
	if embeddedIPv4Pattern.MatchString(trimmed) {
		return true
	}
	// Reject email-like values (local@host.tld).
	if _, domain, hasAt := strings.Cut(trimmed, "@"); hasAt && looksLikeHostname(domain) {
		return true
	}
	// Check both the full value and any host prefix before a slash (e.g. github.com/org/repo).
	if looksLikeHostname(trimmed) {
		return true
	}
	if firstSeg, _, hasSlash := strings.Cut(trimmed, "/"); hasSlash && looksLikeHostname(firstSeg) {
		return true
	}
	return false
}

func looksLikeHostname(raw string) bool {
	s := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
	if s == "" || strings.ContainsAny(s, " \t\r\n/_+") {
		return false
	}
	// Strip optional :port suffix.
	if host, port, hasColon := strings.Cut(s, ":"); hasColon {
		if port == "" || strings.Contains(port, ":") {
			return false
		}
		if _, err := strconv.Atoi(port); err != nil {
			return false
		}
		s = host
	}
	if !strings.Contains(s, ".") {
		return false
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return false
	}
	for _, label := range parts {
		if !hostnameLabelRE.MatchString(label) {
			return false
		}
	}
	tld := parts[len(parts)-1]
	if !alphaTLDRE.MatchString(tld) {
		return false
	}
	if len(parts) >= 3 {
		return true
	}
	_, known := commonTwoLabelHostTLDs[tld]
	return known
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
