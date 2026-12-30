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

// TestOSAdvisoryJoinStatsSeparateLoadedFromJoined pins the #9848 operator
// signal at the builder: an OS advisory fact with no installed row of its
// vendor is counted not_joined, one with a row is counted joined, and a
// registry advisory is not counted at all.
func TestOSAdvisoryJoinStatsSeparateLoadedFromJoined(t *testing.T) {
	t.Parallel()

	debian := testutil.ConvertedOSVFixture(t, "file-debian-cve-2023-38039", false)
	tests := []struct {
		name      string
		envelopes []facts.Envelope
		want      map[evaluate.OsAdvisoryJoinKey]int
	}{
		// Live tags (#9806 PR-2b-1 activation): the debian ranges are tagged
		// and the bookworm host is listed, so the joined cell reads
		// release_matched. The rpm rows stay untagged: ALSA/RLSA facts
		// carry no release tags.
		{"debian advisory with a debian row", append(append([]facts.Envelope{}, debian...), testutil.DebianCurl("12", "7.88.1-10+deb12u2").Envelope()), map[evaluate.OsAdvisoryJoinKey]int{{Vendor: "debian", Outcome: evaluate.OsAdvisoryJoinOutcomeJoined, Release: evaluate.OsAdvisoryReleaseMatched}: 1}},
		{"alma advisory with an alma row", append(append([]facts.Envelope{}, testutil.ConvertedOSVFixture(t, "file-alsa-2021-4511", false)...), testutil.AlmaCurl("8", "7.61.1-18.el8").Envelope()), map[evaluate.OsAdvisoryJoinKey]int{{Vendor: "alma", Outcome: evaluate.OsAdvisoryJoinOutcomeJoined, Release: evaluate.OsAdvisoryReleaseUntagged}: 1, {Vendor: "alma", Outcome: evaluate.OsAdvisoryJoinOutcomeNotJoined, Release: ""}: 3}},
		{"alma advisory with only a rocky row", append(append([]facts.Envelope{}, testutil.ConvertedOSVFixture(t, "file-alsa-2021-4511", false)...), testutil.RockyCurl("8", "7.61.1-18.el8").Envelope()), map[evaluate.OsAdvisoryJoinKey]int{{Vendor: "alma", Outcome: evaluate.OsAdvisoryJoinOutcomeNotJoined, Release: ""}: 4}},
		{"rocky advisory with a rocky row", append(append([]facts.Envelope{}, testutil.ConvertedOSVFixture(t, "file-rlsa-2021-1610", false)...), testutil.RockyCurl("8", "0:7.61.1-16.el8").Envelope()), map[evaluate.OsAdvisoryJoinKey]int{{Vendor: "rocky", Outcome: evaluate.OsAdvisoryJoinOutcomeJoined, Release: evaluate.OsAdvisoryReleaseUntagged}: 1}},
		{"rocky advisory with no row", testutil.ConvertedOSVFixture(t, "file-rlsa-2021-1610", false), map[evaluate.OsAdvisoryJoinKey]int{{Vendor: "rocky", Outcome: evaluate.OsAdvisoryJoinOutcomeNotJoined, Release: ""}: 1}},
		{"debian advisory with only an ubuntu row", append(append([]facts.Envelope{}, debian...), testutil.UbuntuCurl("22.04", "7.88.1-10+deb12u2").Envelope()), map[evaluate.OsAdvisoryJoinKey]int{{Vendor: "debian", Outcome: evaluate.OsAdvisoryJoinOutcomeNotJoined, Release: ""}: 1}},
		{"debian advisory with no row", debian, map[evaluate.OsAdvisoryJoinKey]int{{Vendor: "debian", Outcome: evaluate.OsAdvisoryJoinOutcomeNotJoined, Release: ""}: 1}},
		{"npm advisory", testutil.ConvertedOSVFixture(t, "file-ghsa-35jh-r3h4-6jhm", false), nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, _, stats, err := evaluate.BuildSupplyChainImpactFindingsAndExclusions(tc.envelopes)
			if err != nil {
				t.Fatalf("build findings: %v", err)
			}
			if !maps.Equal(stats.OsAdvisoryJoins, tc.want) {
				t.Fatalf("osAdvisoryJoins = %v, want %v", stats.OsAdvisoryJoins, tc.want)
			}
		})
	}
}

// TestEmitOSAdvisoryJoinsCarriesOnlySourceAndOutcome pins the counter's
// closed label set: source (debian, ubuntu, alpine, alma, rocky, other) and outcome
// (joined, not_joined), one point per non-zero cell.
func TestEmitOSAdvisoryJoinsCarriesOnlySourceAndOutcome(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	handler := SupplyChainImpactHandler{Instruments: inst}
	handler.emitOSAdvisoryJoins(context.Background(), map[evaluate.OsAdvisoryJoinKey]int{
		{Vendor: "debian", Outcome: evaluate.OsAdvisoryJoinOutcomeNotJoined, Release: ""}:                             3,
		{Vendor: "alpine", Outcome: evaluate.OsAdvisoryJoinOutcomeJoined, Release: evaluate.OsAdvisoryReleaseMatched}: 2,
		{Vendor: "ubuntu", Outcome: evaluate.OsAdvisoryJoinOutcomeJoined, Release: evaluate.OsAdvisoryReleaseMatched}: 0,
	})

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	got := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_os_advisory_joins_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric data = %T, want Sum[int64]", m.Data)
			}
			for _, point := range sum.DataPoints {
				if point.Attributes.Len() != 2 {
					t.Fatalf("data point labels = %v, want only source and outcome", point.Attributes)
				}
				source, _ := point.Attributes.Value(attribute.Key(telemetry.MetricDimensionSource))
				outcome, _ := point.Attributes.Value(attribute.Key(telemetry.MetricDimensionOutcome))
				got[source.AsString()+"/"+outcome.AsString()] += point.Value
			}
		}
	}
	want := map[string]int64{"debian/not_joined": 3, "alpine/joined": 2}
	if !maps.Equal(got, want) {
		t.Fatalf("points = %v, want %v", got, want)
	}
}

// TestRecordBuildStatsWritesOSAdvisorySubSignals pins the success-log
// sub-signals: considered and joined are written even when zero, beside the
// existing negated-products count.
func TestRecordBuildStatsWritesOSAdvisorySubSignals(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name                string
		stats               evaluate.SupplyChainImpactBuildStats
		wantConsidered      float64
		wantJoined          float64
		wantJoinedViaSource float64
	}{
		{"no os advisory", evaluate.SupplyChainImpactBuildStats{}, 0, 0, 0},
		{"loaded none joined", evaluate.SupplyChainImpactBuildStats{OsAdvisoryJoins: map[evaluate.OsAdvisoryJoinKey]int{{Vendor: "debian", Outcome: evaluate.OsAdvisoryJoinOutcomeNotJoined, Release: ""}: 4}}, 4, 0, 0},
		{"mixed", evaluate.SupplyChainImpactBuildStats{NegatedProductsExcluded: 2, OsAdvisoryJoins: map[evaluate.OsAdvisoryJoinKey]int{
			{Vendor: "debian", Outcome: evaluate.OsAdvisoryJoinOutcomeNotJoined, Release: ""}:                             1,
			{Vendor: "alpine", Outcome: evaluate.OsAdvisoryJoinOutcomeJoined, Release: evaluate.OsAdvisoryReleaseMatched}: 3,
		}}, 4, 3, 0},
		{"source joined", evaluate.SupplyChainImpactBuildStats{OsAdvisoryJoins: map[evaluate.OsAdvisoryJoinKey]int{
			{Vendor: "debian", Outcome: evaluate.OsAdvisoryJoinOutcomeJoined, Release: evaluate.OsAdvisoryReleaseMatched}: 1,
		}, OsAdvisoriesJoinedViaSource: 1}, 1, 1, 1},
	} {
		subSignals := map[string]float64{}
		SupplyChainImpactHandler{}.recordBuildStats(context.Background(), tc.stats, subSignals)
		if got, ok := subSignals[evaluate.OsAdvisoriesConsideredSubSignal]; !ok || got != tc.wantConsidered {
			t.Errorf("%s: %s = %v (present %v), want %v", tc.name, evaluate.OsAdvisoriesConsideredSubSignal, got, ok, tc.wantConsidered)
		}
		if got, ok := subSignals[evaluate.OsAdvisoriesJoinedSubSignal]; !ok || got != tc.wantJoined {
			t.Errorf("%s: %s = %v (present %v), want %v", tc.name, evaluate.OsAdvisoriesJoinedSubSignal, got, ok, tc.wantJoined)
		}
		if got, ok := subSignals[evaluate.OsAdvisoriesJoinedViaSourceSubSignal]; !ok || got != tc.wantJoinedViaSource {
			t.Errorf("%s: %s = %v (present %v), want %v", tc.name, evaluate.OsAdvisoriesJoinedViaSourceSubSignal, got, ok, tc.wantJoinedViaSource)
		}
		if got := subSignals[evaluate.NegatedProductsExcludedSubSignal]; got != float64(tc.stats.NegatedProductsExcluded) {
			t.Errorf("%s: %s = %v, want %d", tc.name, evaluate.NegatedProductsExcludedSubSignal, got, tc.stats.NegatedProductsExcluded)
		}
	}
}
