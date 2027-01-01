// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

const (
	componentTypeCollector = "collector"
	componentTypeRulePack  = "rule-pack"
	componentTypeReducer   = "reducer"
	correlationDSLSchema   = "correlation-dsl"
)

func (v *indexVerifier) validateComponentType(prefix, componentID string, entry Entry) {
	switch strings.TrimSpace(entry.ComponentType) {
	case "", componentTypeCollector, componentTypeRulePack:
		return
	case componentTypeReducer:
		v.add(
			IssueReservedComponentType,
			prefix+".componentType",
			componentID,
			"componentType \"reducer\" is reserved; Tier-3 reducer plugins stay gated behind ADR-007 Decision Gate 3",
		)
	default:
		v.add(
			IssueUnsupportedComponentType,
			prefix+".componentType",
			componentID,
			fmt.Sprintf("unsupported componentType %q", entry.ComponentType),
		)
	}
}

func (v *indexVerifier) validateRulePack(prefix, componentID string, entry Entry) {
	if !component.PublisherNamespaceGranted(entry.ComponentID, entry.Publisher) {
		v.add(
			IssueUngrantedNamespace,
			prefix+".componentId",
			componentID,
			"rule-pack componentId must sit in the publisher namespace; index membership is discovery-only and never a runtime trust grant",
		)
	}
	if len(entry.CollectorKinds) > 0 {
		v.add(
			IssueUnsupportedComponentType,
			prefix+".collectorKinds",
			componentID,
			"collectorKinds is collector-only and must be empty for rule-pack entries",
		)
	}
	if len(entry.EmittedFacts) > 0 {
		v.add(
			IssueUnsupportedComponentType,
			prefix+".emittedFacts",
			componentID,
			"emittedFacts is collector-only and must be empty for rule-pack entries",
		)
	}
	if len(entry.ConsumedFacts) == 0 {
		v.add(IssueMissingMetadata, prefix+".consumedFacts", componentID, "at least one consumed fact kind is required")
	}
	for i, fact := range entry.ConsumedFacts {
		field := fmt.Sprintf("%s.consumedFacts[%d].kind", prefix, i)
		kind := strings.TrimSpace(fact.Kind)
		if kind == "" {
			v.add(IssueMissingMetadata, field, componentID, "consumed fact kind is required")
			continue
		}
		if kind != fact.Kind || !identifierPattern.MatchString(kind) {
			v.add(IssueUnsupportedFactKind, field, componentID, "consumed fact kind must be a canonical identifier")
		}
		if len(fact.SchemaVersions) == 0 {
			v.add(IssueMissingMetadata, fmt.Sprintf("%s.consumedFacts[%d].schemaVersions", prefix, i), componentID, "at least one schema version is required")
		}
		for j, version := range fact.SchemaVersions {
			if strings.TrimSpace(version) == "" {
				v.add(
					IssueMissingMetadata,
					fmt.Sprintf("%s.consumedFacts[%d].schemaVersions[%d]", prefix, i, j),
					componentID,
					"schema version must not be blank",
				)
			}
		}
	}
	if len(entry.EmittedGraph.Nodes)+len(entry.EmittedGraph.Edges)+len(entry.EmittedGraph.Findings) == 0 {
		v.add(IssueMissingMetadata, prefix+".emittedGraph", componentID, "emittedGraph must declare at least one node, edge, or finding")
	}
	v.validateEmittedGraphLabels(prefix+".emittedGraph.nodes", componentID, entry.EmittedGraph.Nodes)
	v.validateEmittedGraphLabels(prefix+".emittedGraph.edges", componentID, entry.EmittedGraph.Edges)
	v.validateEmittedGraphLabels(prefix+".emittedGraph.findings", componentID, entry.EmittedGraph.Findings)
	if strings.TrimSpace(entry.Conformance.SchemaVersion) != correlationDSLSchema {
		v.add(IssueMissingConformanceProof, prefix+".conformance.schemaVersion", componentID, "rule-pack conformance proof schema must be correlation-dsl")
	}
}

func (v *indexVerifier) validateEmittedGraphLabels(prefix, componentID string, labels []string) {
	for i, label := range labels {
		field := fmt.Sprintf("%s[%d]", prefix, i)
		trimmed := strings.TrimSpace(label)
		if trimmed == "" {
			v.add(IssueMissingMetadata, field, componentID, "emitted graph intent must not be blank")
			continue
		}
		if label != trimmed {
			v.add(IssueUnsupportedComponentType, field, componentID, fmt.Sprintf("emitted graph intent %q must be canonical without surrounding whitespace", label))
			continue
		}
		if strings.ContainsAny(label, ";,=|") {
			v.add(IssueUnsupportedComponentType, field, componentID, fmt.Sprintf("emitted graph intent %q must not contain annotation delimiter characters", label))
		}
	}
}
