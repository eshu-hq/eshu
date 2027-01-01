// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import (
	"errors"
	"fmt"
	"strings"
)

// ErrReducerComponentReserved marks a manifest or index entry that declares
// the reserved Tier-3 reducer component type.
var ErrReducerComponentReserved = errors.New("componentType reducer is reserved")

// ConsumedFact declares one fact kind a rule pack reads.
type ConsumedFact struct {
	Kind           string   `yaml:"kind" json:"kind"`
	SchemaVersions []string `yaml:"schemaVersions" json:"schemaVersions"`
}

// EmittedGraph declares the node, edge, and finding intents a rule pack may
// propose. Core admission remains the only graph writer.
type EmittedGraph struct {
	Nodes    []string `yaml:"nodes,omitempty" json:"nodes,omitempty"`
	Edges    []string `yaml:"edges,omitempty" json:"edges,omitempty"`
	Findings []string `yaml:"findings,omitempty" json:"findings,omitempty"`
}

// ConformanceProof points at the reviewed correlation-dsl proof for a rule pack.
type ConformanceProof struct {
	SchemaVersion string `yaml:"schemaVersion" json:"schemaVersion"`
	Status        string `yaml:"status" json:"status"`
	ProofURI      string `yaml:"proofUri" json:"proofUri"`
}

func (m Manifest) validateRulePackIdentity() error {
	if err := validatePublisherNamespace(m.Metadata.ID, m.Metadata.Publisher); err != nil {
		return err
	}
	if len(m.Spec.EmittedFacts) > 0 {
		return fmt.Errorf("spec.emittedFacts is collector-only and must be empty for componentType %q", ComponentTypeRulePack)
	}
	if len(m.Spec.CollectorKinds) > 0 {
		return fmt.Errorf("spec.collectorKinds is collector-only and must be empty for componentType %q", ComponentTypeRulePack)
	}
	if strings.TrimSpace(m.Spec.Runtime.SDKProtocol) != "" || strings.TrimSpace(m.Spec.Runtime.Adapter) != "" {
		return fmt.Errorf("spec.runtime is collector-only and must be empty for componentType %q", ComponentTypeRulePack)
	}
	if len(m.Spec.Artifacts) == 0 {
		return fmt.Errorf("spec.artifacts must include at least one digest-pinned bundle ref")
	}
	for _, artifact := range m.Spec.Artifacts {
		if err := artifact.Validate(); err != nil {
			return err
		}
	}
	if err := validateConsumedFacts(m.Spec.ConsumedFacts); err != nil {
		return err
	}
	if err := m.Spec.EmittedGraph.Validate(); err != nil {
		return err
	}
	return m.Spec.Conformance.validateRulePack()
}

func validateConsumedFacts(facts []ConsumedFact) error {
	if len(facts) == 0 {
		return fmt.Errorf("spec.consumedFacts must include at least one fact kind")
	}
	for _, fact := range facts {
		if err := validateIdentifier("consumed fact kind", fact.Kind); err != nil {
			return err
		}
		if len(fact.SchemaVersions) == 0 {
			return fmt.Errorf("consumed fact kind %q must declare at least one schema version", fact.Kind)
		}
		for _, version := range fact.SchemaVersions {
			if strings.TrimSpace(version) == "" {
				return fmt.Errorf("consumed fact kind %q has an empty schema version", fact.Kind)
			}
		}
	}
	return nil
}

// Validate checks that a rule pack declares at least one graph intent.
func (g EmittedGraph) Validate() error {
	if len(g.Nodes)+len(g.Edges)+len(g.Findings) == 0 {
		return fmt.Errorf("spec.emittedGraph must declare at least one node, edge, or finding")
	}
	for _, label := range append(append([]string{}, g.Nodes...), append(g.Edges, g.Findings...)...) {
		if err := validateGraphIntent(label); err != nil {
			return err
		}
	}
	return nil
}

func validateGraphIntent(label string) error {
	trimmed := strings.TrimSpace(label)
	if trimmed == "" {
		return fmt.Errorf("emitted graph intent is required")
	}
	if label != trimmed {
		return fmt.Errorf("emitted graph intent %q must be canonical without surrounding whitespace", label)
	}
	if strings.ContainsAny(label, ";,=|") {
		return fmt.Errorf("emitted graph intent %q must not contain annotation delimiter characters", label)
	}
	return nil
}

func (p ConformanceProof) validateRulePack() error {
	if strings.TrimSpace(p.SchemaVersion) != CorrelationDSLConformanceSchema {
		return fmt.Errorf("spec.conformance.schemaVersion must be %q", CorrelationDSLConformanceSchema)
	}
	if strings.TrimSpace(p.Status) != "passed" {
		return fmt.Errorf("spec.conformance.status must be %q", "passed")
	}
	if strings.TrimSpace(p.ProofURI) == "" {
		return fmt.Errorf("spec.conformance.proofUri is required for correlation-dsl proof")
	}
	return nil
}

// PublisherNamespaceGranted reports whether componentID sits in publisher's
// namespace. Index membership uses the same check and never grants runtime trust.
func PublisherNamespaceGranted(componentID, publisher string) bool {
	return validatePublisherNamespace(componentID, publisher) == nil
}

func validatePublisherNamespace(componentID, publisher string) error {
	id := strings.TrimSpace(componentID)
	pub := strings.TrimSpace(publisher)
	if id == "" || pub == "" {
		return fmt.Errorf("publisher namespace requires metadata.id and metadata.publisher")
	}
	if !strings.Contains(id, ".") {
		return fmt.Errorf("component id %q must be namespaced under publisher namespace %q", id, pub)
	}
	if strings.HasPrefix(id, pub+".") || strings.HasPrefix(id, "dev."+pub+".") {
		return nil
	}
	if pub == "eshu-hq" && (strings.HasPrefix(id, "dev.eshu.") || strings.HasPrefix(id, "eshu.")) {
		return nil
	}
	return fmt.Errorf("component id %q is outside publisher namespace %q", id, pub)
}
