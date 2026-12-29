// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package producer

import (
	"reflect"
	"testing"

	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
)

// TestProducerUsesLayer0DomainPort pins the Wave 1A inversion: the producer
// domains the readiness store embeds resolve to the identical Layer 0
// definitions.
func TestProducerUsesLayer0DomainPort(t *testing.T) {
	t.Parallel()

	if contractdomain.DomainSupplyChainImpact != "supply_chain_impact" {
		t.Fatalf("DomainSupplyChainImpact = %q", contractdomain.DomainSupplyChainImpact)
	}
	if contractdomain.DomainSBOMAttestationAttachment != "sbom_attestation_attachment" {
		t.Fatalf("DomainSBOMAttestationAttachment = %q", contractdomain.DomainSBOMAttestationAttachment)
	}
}

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "ImpactStore", want: reflect.TypeOf((*ImpactStore)(nil)).Elem()},
		{name: "Store", want: reflect.TypeOf((*Store)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		ImpactProducerStateQuery,
		RuntimeProducerStatesQuery,
		RunsOnIntentStatesQuery,
		RuntimeProducerAndRunsOnStatesQuery,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
