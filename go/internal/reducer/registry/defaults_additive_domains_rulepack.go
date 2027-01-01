// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
)

// appendRulePackDomains registers every compiled rule pack through ONE loop:
// the domain, summary, and truth contract come from the pack's manifest, and
// the handler is the shared rulepack.Handler. There is no per-domain wiring
// code. A pack is skipped when a dependency its outputs need is not wired,
// matching the other additive domains, so the runtime never registers a domain
// whose intents it would silently drop.
func appendRulePackDomains(definitions []DomainDefinition, handlers DefaultHandlers) []DomainDefinition {
	if handlers.RulePackFactReader == nil || handlers.AdmissionDecisionWriter == nil {
		return definitions
	}
	for _, compiled := range handlers.RulePacks {
		if !rulePackWritersWired(compiled.Pack, handlers) {
			continue
		}
		def := compiled.DomainDefinition()
		def.Handler = rulepack.Handler{
			Pack:                 compiled,
			Reader:               handlers.RulePackFactReader,
			Nodes:                handlers.RulePackNodeWriter,
			Edges:                handlers.RulePackEdgeWriter,
			Properties:           handlers.RulePackPropertyWriter,
			AdmissionWriter:      handlers.AdmissionDecisionWriter,
			ReadinessLookup:      handlers.ReadinessLookup,
			PriorGenerationCheck: handlers.PriorGenerationCheck,
			PhasePublisher:       handlers.RulePackPhasePublisher,
			Tracer:               handlers.Tracer,
			Instruments:          handlers.Instruments,
		}
		definitions = append(definitions, def)
	}
	return definitions
}

// rulePackWritersWired reports whether the writer port for every output kind
// the pack declares is present.
func rulePackWritersWired(p pack.Pack, handlers DefaultHandlers) bool {
	for _, o := range p.Outputs {
		switch o.Kind {
		case pack.OutputNode:
			if handlers.RulePackNodeWriter == nil {
				return false
			}
		case pack.OutputEdge:
			if handlers.RulePackEdgeWriter == nil {
				return false
			}
		case pack.OutputNodeProperties:
			if handlers.RulePackPropertyWriter == nil {
				return false
			}
		case pack.OutputFinding:
			// Findings are admission-only; no graph writer is needed.
		}
	}
	return true
}
