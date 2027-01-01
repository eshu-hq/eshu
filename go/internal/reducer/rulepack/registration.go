// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"fmt"

	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// RegisterDomains adds every pack's manifest domain and worker lane to the
// reducer domain catalog. Call it once at startup, before any consumer reads
// the catalog (claim-domain config, lane assignment, registry build). Unknown
// lanes, colliding domains, and malformed identifiers fail closed, so an
// unknown domain is still rejected everywhere else.
//
// Registration is all or nothing: when any pack fails, the registrations this
// call already made are rolled back, the error is returned, and undo is nil.
// On success the returned undo removes what this call registered (a domain that
// was already registered to the same lane is left alone); production never
// calls it, and tests use it to restore the process-wide catalog.
func RegisterDomains(packs []CompiledPack) (undo func(), err error) {
	var undos []func()
	rollback := func() {
		for i := len(undos) - 1; i >= 0; i-- {
			undos[i]()
		}
	}
	for _, p := range packs {
		register := contractdomain.RegisterRulePackDomain
		if p.Source == SourceEmbedded {
			register = contractdomain.RegisterEmbeddedRulePackDomain
		}
		one, err := register(p.Domain, p.WorkerLane)
		if err != nil {
			rollback()
			return nil, fmt.Errorf("register rule pack %q: %w", p.Pack.Metadata.Name, err)
		}
		undos = append(undos, one)
	}
	return rollback, nil
}

// DomainDefinition returns the reducer domain definition for the pack.
func (p CompiledPack) DomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  p.Domain,
		Summary: "declarative rule pack " + p.Pack.Metadata.Name + ": " + p.Pack.Metadata.Description,
		Ownership: reducercontract.OwnershipShape{
			CrossSource: true, CrossScope: true, CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: string(p.Domain),
			SourceLayers:  []truth.Layer{truth.LayerObservedResource},
		},
	}
}
