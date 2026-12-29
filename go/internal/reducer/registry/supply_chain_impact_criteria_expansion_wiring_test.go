// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// TestSupplyChainImpactRegistrationEnablesCriteriaExpansionBound pins the
// #11087 production wiring: the registered handler carries the provenance
// bound on criteria-to-CVE transitive expansion. Drop the line and every
// logic test stays green while production reverts to unbounded fan-out, so
// the wiring needs its own test. Rollback is the same one line in reverse:
// nil restores the prior semantics.
func TestSupplyChainImpactRegistrationEnablesCriteriaExpansionBound(t *testing.T) {
	t.Parallel()

	definitions := appendSupplyChainCorrelationAdditiveDomains(nil, DefaultHandlers{
		FactLoader: &stubSupplyChainImpactFactLoader{},
		SupplyChainSecurityHandlers: SupplyChainSecurityHandlers{
			SupplyChainImpactWriter:             &recordingSupplyChainImpactWriter{},
			SupplyChainImpactFencingTokenIssuer: fixedSupplyChainImpactFencingTokenIssuer{token: 1},
		},
	})

	for _, definition := range definitions {
		if definition.Domain != reducercontract.DomainSupplyChainImpact {
			continue
		}
		handler, ok := definition.Handler.(supplychaincore.SupplyChainImpactHandler)
		if !ok {
			t.Fatalf("handler for %s = %T, want supplychaincore.SupplyChainImpactHandler", definition.Domain, definition.Handler)
		}
		if handler.CriteriaExpansionBound == nil {
			t.Fatal("CriteriaExpansionBound is nil on the registered handler: production would run the unbounded criteria fan-out")
		}
		return
	}
	t.Fatalf("no %s registration found", reducercontract.DomainSupplyChainImpact)
}

func TestSupplyChainImpactRegistrationWiresStage2B1FlagsAndDefaultsFalse(t *testing.T) {
	t.Parallel()

	findHandler := func(dh DefaultHandlers) supplychaincore.SupplyChainImpactHandler {
		t.Helper()
		definitions := appendSupplyChainCorrelationAdditiveDomains(nil, dh)
		for _, def := range definitions {
			if def.Domain == reducercontract.DomainSupplyChainImpact {
				h, ok := def.Handler.(supplychaincore.SupplyChainImpactHandler)
				if !ok {
					t.Fatalf("handler type = %T, want SupplyChainImpactHandler", def.Handler)
				}
				return h
			}
		}
		t.Fatalf("no %s registration found", reducercontract.DomainSupplyChainImpact)
		return supplychaincore.SupplyChainImpactHandler{}
	}

	def := findHandler(DefaultHandlers{
		FactLoader: &stubSupplyChainImpactFactLoader{},
		SupplyChainSecurityHandlers: SupplyChainSecurityHandlers{
			SupplyChainImpactWriter:             &recordingSupplyChainImpactWriter{},
			SupplyChainImpactFencingTokenIssuer: fixedSupplyChainImpactFencingTokenIssuer{token: 1},
		},
	})
	if def.AssetIndexBackfillEnabled || def.AssetOwnedEvaluationEnabled || def.VulnIntelCutoverEnabled {
		t.Fatalf("Stage 2B-1 handler flags must default false, got %+v", def)
	}

	wired := findHandler(DefaultHandlers{
		FactLoader: &stubSupplyChainImpactFactLoader{},
		SupplyChainSecurityHandlers: SupplyChainSecurityHandlers{
			SupplyChainImpactWriter:                      &recordingSupplyChainImpactWriter{},
			SupplyChainImpactFencingTokenIssuer:          fixedSupplyChainImpactFencingTokenIssuer{token: 1},
			SupplyChainImpactAssetIndexBackfillEnabled:   true,
			SupplyChainImpactAssetOwnedEvaluationEnabled: true,
			SupplyChainImpactVulnIntelCutoverEnabled:     true,
		},
	})
	if !wired.AssetIndexBackfillEnabled || !wired.AssetOwnedEvaluationEnabled || !wired.VulnIntelCutoverEnabled {
		t.Fatalf("Stage 2B-1 flags not forwarded: %+v", wired)
	}
}
