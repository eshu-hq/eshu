// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"maps"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func upstreamGroupCells(t *testing.T, envelopes []facts.Envelope) (map[string]int64, map[string]float64, evaluate.SupplyChainImpactBuildStats) {
	t.Helper()

	_, _, stats, err := evaluate.BuildSupplyChainImpactFindingsAndExclusions(envelopes)
	if err != nil {
		t.Fatalf("buildSupplyChainImpactFindingsAndExclusions() error = %v", err)
	}
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	subSignals := map[string]float64{}
	SupplyChainImpactHandler{Instruments: inst}.recordBuildStats(context.Background(), stats, subSignals)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	cells := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok || m.Name != "eshu_dp_supply_chain_impact_os_advisory_upstream_groups_total" {
				continue
			}
			for _, point := range sum.DataPoints {
				if point.Attributes.Len() != 2 {
					t.Fatalf("upstream group labels = %v, want only source and result", point.Attributes)
				}
				source, _ := point.Attributes.Value(attribute.Key(telemetry.MetricDimensionSource))
				result, _ := point.Attributes.Value(attribute.Key(telemetry.MetricDimensionResult))
				cells[source.AsString()+"/"+result.AsString()] += point.Value
			}
		}
	}
	return cells, subSignals, stats
}

// TestOSAdvisoryUpstreamGroupCounter pins the #9914 signal: one point per
// examined vulnerability.cve record, labeled only by the closed source set and
// the grouped/ungrouped result, with the same split on the success log. A
// record that is not an OS vendor record and has no upstream list is not
// examined, so a plain NVD fleet adds no series.
func TestOSAdvisoryUpstreamGroupCounter(t *testing.T) {
	t.Parallel()

	withUpstream := func(key string) []facts.Envelope {
		return testutil.ConvertedOSVFixture(t, key, false)
	}
	var envelopes []facts.Envelope
	envelopes = append(envelopes, withUpstream("built-signal-dsa")...)
	envelopes = append(envelopes, withUpstream("built-signal-dla")...)
	envelopes = append(envelopes, withUpstream("built-signal-debian-cve")...)
	envelopes = append(envelopes, withUpstream("built-signal-usn")...)
	envelopes = append(envelopes, withUpstream("built-signal-alpine")...)
	envelopes = append(envelopes, withUpstream("built-signal-some-other")...)
	envelopes = append(envelopes, testutil.NVDCVEFact("CVE-2024-0001"), testutil.NVDCVEFact("CVE-2024-0006"))

	cells, subSignals, _ := upstreamGroupCells(t, envelopes)
	want := map[string]int64{
		"debian/grouped":   2, // DSA-9998-1, DLA-9999-1
		"debian/ungrouped": 1, // DEBIAN-CVE-2024-0002 names only itself
		"ubuntu/grouped":   1,
		"alpine/ungrouped": 1, // no upstream list reached the reducer
		"other/grouped":    1,
	}
	if !maps.Equal(cells, want) {
		t.Fatalf("upstream group points = %v, want %v", cells, want)
	}
	if got := subSignals[evaluate.OsAdvisoriesGroupedSubSignal]; got != 4 {
		t.Errorf("%s = %v, want 4", evaluate.OsAdvisoriesGroupedSubSignal, got)
	}
	if got := subSignals[evaluate.OsAdvisoriesUngroupedSubSignal]; got != 2 {
		t.Errorf("%s = %v, want 2", evaluate.OsAdvisoriesUngroupedSubSignal, got)
	}
}

// TestOSAdvisoryUpstreamGroupCounterPlantedRed is the planted RED for the
// signal: the same fleet converted from records that carry no upstream list
// (the shape stored before the producer wrote one) reads zero grouped.
func TestOSAdvisoryUpstreamGroupCounterPlantedRed(t *testing.T) {
	t.Parallel()

	var envelopes []facts.Envelope
	envelopes = append(envelopes, testutil.ConvertedOSVFixture(t, "built-signal-dsa-noupstream", false)...)
	envelopes = append(envelopes, testutil.ConvertedOSVFixture(t, "built-signal-alpine-noupstream", false)...)

	cells, subSignals, _ := upstreamGroupCells(t, envelopes)
	if want := map[string]int64{"debian/ungrouped": 1, "alpine/ungrouped": 1}; !maps.Equal(cells, want) {
		t.Fatalf("upstream group points = %v, want %v", cells, want)
	}
	if subSignals[evaluate.OsAdvisoriesGroupedSubSignal] != 0 || subSignals[evaluate.OsAdvisoriesUngroupedSubSignal] != 2 {
		t.Fatalf("sub-signals grouped/ungrouped = %v/%v, want 0/2", subSignals[evaluate.OsAdvisoriesGroupedSubSignal], subSignals[evaluate.OsAdvisoriesUngroupedSubSignal])
	}
}

// TestOSAdvisoryJoinCensusCountsEachFactOnce: a bulletin filed under several
// CVEs is still one loaded advisory fact, so the considered and joined counts
// of the join counter do not multiply by the bundle size.
func TestOSAdvisoryJoinCensusCountsEachFactOnce(t *testing.T) {
	t.Parallel()

	envelopes := append(testutil.ConvertedOSVFixture(t, "built-census-usn", false), testutil.UbuntuCurl("22.04", "7.81.0-1ubuntu1.1").Envelope())
	_, _, stats := upstreamGroupCells(t, envelopes)
	if got := stats.OsAdvisoriesConsidered(); got != 1 {
		t.Errorf("osAdvisoriesConsidered = %d, want the bundle's 1 affected fact", got)
	}
	if got := stats.OsAdvisoriesJoined(); got != 1 {
		t.Errorf("osAdvisoriesJoined = %d, want 1", got)
	}
}
