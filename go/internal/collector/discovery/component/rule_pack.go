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
	if strings.TrimSpace(entry.Conformance.SchemaVersion) != correlationDSLSchema {
		v.add(IssueMissingConformanceProof, prefix+".conformance.schemaVersion", componentID, "rule-pack conformance proof schema must be correlation-dsl")
	}
}
