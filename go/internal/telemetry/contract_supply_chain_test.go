// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"slices"
	"testing"

	"go.opentelemetry.io/otel/metric/noop"
)

func TestSupplyChainImpactWinnersSurvivingInstrumentsRegister(t *testing.T) {
	t.Parallel()

	inst, err := NewInstruments(noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	if inst.SupplyChainImpactWinnersContractVersion == nil ||
		inst.SupplyChainImpactWinnersFullResweeps == nil ||
		inst.SupplyChainImpactWinnersKeysPerSweep == nil {
		t.Fatal("surviving winners instruments were not registered")
	}
}

func TestVulnerabilitySuppressionMutationTelemetryContract(t *testing.T) {
	t.Parallel()

	if got, want := SpanAttrVulnerabilitySuppressionMutationOutcome, "eshu.mutation.outcome"; got != want {
		t.Fatalf("outcome attribute = %q, want %q", got, want)
	}
	got := VulnerabilitySuppressionMutationOutcomes()
	want := []string{"created", "unchanged", "rejected", "store_error"}
	if !slices.Equal(got, want) {
		t.Fatalf("mutation outcomes = %#v, want %#v", got, want)
	}
	got[0] = "mutated"
	if slices.Equal(got, VulnerabilitySuppressionMutationOutcomes()) {
		t.Fatal("VulnerabilitySuppressionMutationOutcomes returned shared storage")
	}
}
