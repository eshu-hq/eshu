// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack/bundled"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
)

// wave0BRulePackDomains are the six AWS domains Wave 0B moved off bespoke
// writers and onto embedded correlation-pack/v1 packs.
var wave0BRulePackDomains = []reducercontract.Domain{
	reducercontract.DomainIAMCanAssumeMaterialization,
	reducercontract.DomainRDSPostureMaterialization,
	reducercontract.DomainEC2InstanceIdentityMaterialization,
	reducercontract.DomainS3InternetExposureMaterialization,
	reducercontract.DomainSecurityGroupCidrMaterialization,
	reducercontract.DomainSecurityGroupRuleMaterialization,
}

func loadWave0BRulePacks(t *testing.T) []rulepack.CompiledPack {
	t.Helper()
	packs, err := rulepack.LoadEmbedded(bundled.FS)
	if err != nil {
		t.Fatalf("LoadEmbedded(bundled.FS): %v", err)
	}
	undo, err := rulepack.RegisterDomains(packs)
	if err != nil {
		t.Fatalf("RegisterDomains: %v", err)
	}
	t.Cleanup(undo)
	return packs
}

func wave0BRulePackHandlers(packs []rulepack.CompiledPack, publisher *recordingGraphProjectionPhasePublisher) DefaultHandlers {
	return DefaultHandlers{
		FactLoader:              &stubFactLoader{},
		RulePacks:               packs,
		RulePackFactReader:      stubReader{},
		RulePackNodeWriter:      stubNodes{},
		RulePackEdgeWriter:      stubEdges{},
		RulePackPropertyWriter:  stubProps{},
		AdmissionDecisionWriter: stubAdmission{},
		RulePackPhasePublisher:  publisher,
		ReadinessLookup:         readyLookup(true, true),
	}
}

// TestWave0BRulePackDomainsRegisterThroughSharedHandler proves the six migrated
// domains register only through appendRulePackDomains, each as rulepack.Handler
// with the shared PhasePublisher. The retired per-domain writer gates must not
// bring them back when RulePacks is empty.
func TestWave0BRulePackDomainsRegisterThroughSharedHandler(t *testing.T) {
	packs := loadWave0BRulePacks(t)
	publisher := &recordingGraphProjectionPhasePublisher{}
	defs := implementedDefaultDomainDefinitions(wave0BRulePackHandlers(packs, publisher))

	found := make(map[reducercontract.Domain]DomainDefinition, len(wave0BRulePackDomains))
	for _, def := range defs {
		found[def.Domain] = def
	}
	for _, domain := range wave0BRulePackDomains {
		def, ok := found[domain]
		if !ok {
			t.Errorf("%s not registered after wiring bundled packs and generic writers", domain)
			continue
		}
		handler, ok := def.Handler.(rulepack.Handler)
		if !ok {
			t.Errorf("%s handler type = %T, want rulepack.Handler", domain, def.Handler)
			continue
		}
		if handler.PhasePublisher != publisher {
			t.Errorf("%s handler PhasePublisher was not wired from RulePackPhasePublisher", domain)
		}
		if handler.Reader == nil {
			t.Errorf("%s handler Reader was not wired", domain)
		}
		if !def.Ownership.CanonicalWrite {
			t.Errorf("%s must declare CanonicalWrite ownership", domain)
		}
	}

	withoutPacks := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:      &stubFactLoader{},
		ReadinessLookup: readyLookup(true, true),
	})
	for _, def := range withoutPacks {
		for _, domain := range wave0BRulePackDomains {
			if def.Domain == domain {
				t.Errorf("%s registered without compiled rule packs; Wave 0B retired the bespoke writer gates", domain)
			}
		}
	}
}

// TestSecurityGroupCidrNoLongerRegistersFromBespokeEndpointWriter proves
// appendSecurityGroupEndpointDomain is now a no-op: CIDR nodes come from the
// security_group_cidr pack, not a dedicated endpoint writer.
func TestSecurityGroupCidrNoLongerRegistersFromBespokeEndpointWriter(t *testing.T) {
	defs := appendSecurityGroupEndpointDomain(nil, DefaultHandlers{
		FactLoader: &stubFactLoader{},
	})
	if len(defs) != 0 {
		t.Fatalf("appendSecurityGroupEndpointDomain registered %d definitions, want 0 after Wave 0B", len(defs))
	}
}
