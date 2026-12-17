// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	producerreadiness "github.com/eshu-hq/eshu/go/internal/storage/postgres/readiness/producer"
)

// TestBuildReducerSupplyChainSecurityHandlersWiresTheImpactProducerReadiness
// guards the #8827 wire. A nil securityalert.ImpactProducerReadiness means "no
// fence": every handler logic test stays green while production silently
// goes back to spending a counting attempt on a wait for supply_chain_impact.
func TestBuildReducerSupplyChainSecurityHandlersWiresTheImpactProducerReadiness(t *testing.T) {
	t.Parallel()

	handlers := buildReducerSupplyChainSecurityHandlers(nil, postgres.FactStore{}, nil, endpointPresenceWirings{}, nil)
	if handlers.SecurityAlertImpactProducerReadiness == nil {
		t.Fatal("SecurityAlertImpactProducerReadiness is nil: the reconciliation impact fence would ship inert")
	}
	if _, ok := handlers.SecurityAlertImpactProducerReadiness.(producerreadiness.ImpactStore); !ok {
		t.Fatalf("SecurityAlertImpactProducerReadiness = %T, want producerreadiness.ImpactStore", handlers.SecurityAlertImpactProducerReadiness)
	}
}

// TestReducerFactStoreOffersTheSecurityAlertPartitionRead guards the #12962
// wire. The reconciliation handler type-asserts its factload.FactLoader to the
// indexed partition read; a fact store that stops offering it keeps every
// handler test green while each partition silently goes back to reading the
// whole generation's trigger kinds.
func TestReducerFactStoreOffersTheSecurityAlertPartitionRead(t *testing.T) {
	t.Parallel()

	var loader factload.FactLoader = newReducerFactStore(nil, nil, nil, nil)
	if _, ok := loader.(interface {
		ListSecurityAlertPartitionFacts(context.Context, string, string, []string) ([]facts.Envelope, error)
	}); !ok {
		t.Fatalf("reducer fact store %T does not offer ListSecurityAlertPartitionFacts", loader)
	}
}
