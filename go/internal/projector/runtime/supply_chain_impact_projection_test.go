// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func TestBuildProjectionQueuesSupplyChainImpactForVulnerabilityEvidence(t *testing.T) {
	t.Parallel()

	scopeValue := scope.IngestionScope{
		ScopeID:      "vuln-intel://osv/maven/log4j-core",
		SourceSystem: "vulnerability_intelligence",
	}
	generation := scope.ScopeGeneration{
		ScopeID:      scopeValue.ScopeID,
		GenerationID: "generation-1",
	}
	projection, err := buildProjection(scopeValue, generation, []facts.Envelope{{
		FactID:        "fact-cve",
		ScopeID:       scopeValue.ScopeID,
		GenerationID:  generation.GenerationID,
		FactKind:      chain.VulnerabilityCVEFactKind,
		SchemaVersion: chain.VulnerabilityIntelligenceSchemaVersionV1,
		SourceRef: facts.Ref{
			SourceSystem: "vulnerability_intelligence",
		},
	}})
	if err != nil {
		t.Fatalf("buildProjection() error = %v, want nil", err)
	}

	intent := requireSupplyChainImpactIntent(t, projection.reducerIntents)
	if intent.ScopeID != scopeValue.ScopeID {
		t.Fatalf("ScopeID = %q, want %q", intent.ScopeID, scopeValue.ScopeID)
	}
	if intent.GenerationID != generation.GenerationID {
		t.Fatalf("GenerationID = %q, want %q", intent.GenerationID, generation.GenerationID)
	}
	if intent.FactID != "fact-cve" {
		t.Fatalf("FactID = %q, want fact-cve", intent.FactID)
	}
	if intent.SourceSystem != "vulnerability_intelligence" {
		t.Fatalf("SourceSystem = %q, want vulnerability_intelligence", intent.SourceSystem)
	}
}

func TestBuildProjectionQueuesSupplyChainImpactForSuppressionEvidence(t *testing.T) {
	t.Parallel()

	scopeValue := scope.IngestionScope{
		ScopeID:      "operator:vulnerability_suppressions",
		SourceSystem: "eshu_policy",
	}
	generation := scope.ScopeGeneration{
		ScopeID:      scopeValue.ScopeID,
		GenerationID: "generation-suppression-1",
	}
	projection, err := buildProjection(scopeValue, generation, []facts.Envelope{{
		FactID:        "fact-suppression-1",
		ScopeID:       scopeValue.ScopeID,
		GenerationID:  generation.GenerationID,
		FactKind:      chain.VulnerabilitySuppressionFactKind,
		SchemaVersion: chain.VulnerabilitySuppressionSchemaVersionV1,
		SourceRef: facts.Ref{
			SourceSystem: "eshu_policy",
		},
	}})
	if err != nil {
		t.Fatalf("buildProjection() error = %v, want nil", err)
	}

	intent := requireSupplyChainImpactIntent(t, projection.reducerIntents)
	if got, want := intent.FactID, "fact-suppression-1"; got != want {
		t.Fatalf("FactID = %q, want %q", got, want)
	}
	if got, want := intent.Reason, "vulnerability suppression evidence observed"; got != want {
		t.Fatalf("Reason = %q, want %q", got, want)
	}
	if got, want := intent.SourceSystem, "eshu_policy"; got != want {
		t.Fatalf("SourceSystem = %q, want %q", got, want)
	}
}

func TestBuildProjectionQueuesSupplyChainImpactForPackageIdentityEvidence(t *testing.T) {
	t.Parallel()

	scopeValue := scope.IngestionScope{
		ScopeID:      "package-registry:npm:vite",
		SourceSystem: "package_registry",
	}
	generation := scope.ScopeGeneration{
		ScopeID:      scopeValue.ScopeID,
		GenerationID: "generation-1",
	}
	projection, err := buildProjection(scopeValue, generation, []facts.Envelope{
		packageIdentityEnvelope("fact-package-1", scopeValue.ScopeID, generation.GenerationID),
	})
	if err != nil {
		t.Fatalf("buildProjection() error = %v, want nil", err)
	}

	intent := requireSupplyChainImpactIntent(t, projection.reducerIntents)
	if got, want := intent.FactID, "fact-package-1"; got != want {
		t.Fatalf("FactID = %q, want %q", got, want)
	}
	if got, want := intent.Reason, "package registry identity observed"; got != want {
		t.Fatalf("Reason = %q, want %q", got, want)
	}
	if got, want := intent.SourceSystem, "package_registry"; got != want {
		t.Fatalf("SourceSystem = %q, want %q", got, want)
	}
}

func TestBuildProjectionQueuesSupplyChainImpactForSBOMComponentEvidence(t *testing.T) {
	t.Parallel()

	scopeValue := scope.IngestionScope{
		ScopeID:      "sbom://registry.example.com/team/api",
		SourceSystem: "sbom_attestation",
	}
	generation := scope.ScopeGeneration{
		ScopeID:      scopeValue.ScopeID,
		GenerationID: "generation-sbom",
	}
	projection, err := buildProjection(scopeValue, generation, []facts.Envelope{{
		FactID:        "fact-sbom-component",
		ScopeID:       scopeValue.ScopeID,
		GenerationID:  generation.GenerationID,
		FactKind:      chain.SBOMComponentFactKind,
		SchemaVersion: chain.SBOMAttestationSchemaVersionV1,
		Payload: map[string]any{
			"document_id": "doc-1",
			"purl":        "pkg:npm/example@1.2.3",
		},
		SourceRef: facts.Ref{
			SourceSystem: "sbom_attestation",
		},
	}})
	if err != nil {
		t.Fatalf("buildProjection() error = %v, want nil", err)
	}

	intent := requireSupplyChainImpactIntent(t, projection.reducerIntents)
	if got, want := intent.FactID, "fact-sbom-component"; got != want {
		t.Fatalf("FactID = %q, want %q", got, want)
	}
	if got, want := intent.Reason, "SBOM package evidence observed"; got != want {
		t.Fatalf("Reason = %q, want %q", got, want)
	}
	if got, want := intent.SourceSystem, "sbom_attestation"; got != want {
		t.Fatalf("SourceSystem = %q, want %q", got, want)
	}
}

func TestBuildProjectionQueuesSupplyChainImpactForSBOMDocumentOnlyAndEmptyRemoval(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		scopeID    string
		envelopes  []facts.Envelope
		wantFactID string
		wantReason string
	}{
		{
			name:    "sbom.document only removes components",
			scopeID: "sbom://registry.example.com/team/api",
			envelopes: []facts.Envelope{{
				FactID:        "fact-sbom-doc",
				ScopeID:       "sbom://registry.example.com/team/api",
				GenerationID:  "generation-sbom-2",
				FactKind:      chain.SBOMDocumentFactKind,
				SchemaVersion: chain.SBOMAttestationSchemaVersionV1,
				Payload: map[string]any{
					"document_id": "doc-1",
				},
				SourceRef: facts.Ref{SourceSystem: "sbom_attestation"},
			}},
			wantFactID: "fact-sbom-doc",
			wantReason: "SBOM document evidence observed",
		},
		{
			name:    "clean attestation.statement only removes SBOM document",
			scopeID: "sbom_attestation:example-org/team-api",
			envelopes: []facts.Envelope{{
				FactID:        "fact-att-stmt",
				ScopeID:       "sbom_attestation:example-org/team-api",
				GenerationID:  "generation-sbom-2",
				FactKind:      chain.AttestationStatementFactKind,
				SchemaVersion: chain.SBOMAttestationSchemaVersionV1,
				Payload: map[string]any{
					"parse_status": "parsed",
				},
				SourceRef: facts.Ref{SourceSystem: "sbom_attestation"},
			}},
			wantFactID: "fact-att-stmt",
			wantReason: "SBOM scope attestation-only retraction check",
		},
		{
			name:       "empty generation removes SBOM document",
			scopeID:    "sbom_attestation:example-org/team-api",
			envelopes:  nil,
			wantFactID: "",
			wantReason: "SBOM scope empty generation retraction",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			scopeValue := scope.IngestionScope{
				ScopeID:      tc.scopeID,
				ScopeKind:    scope.KindSBOMAttestation,
				SourceSystem: "sbom_attestation",
			}
			generation := scope.ScopeGeneration{
				ScopeID:      tc.scopeID,
				GenerationID: "generation-sbom-2",
			}
			projection, err := buildProjection(scopeValue, generation, tc.envelopes)
			if err != nil {
				t.Fatalf("buildProjection() error = %v, want nil", err)
			}
			intent := requireSupplyChainImpactIntent(t, projection.reducerIntents)
			if intent.FactID != tc.wantFactID {
				t.Fatalf("FactID = %q, want %q", intent.FactID, tc.wantFactID)
			}
			if intent.Reason != tc.wantReason {
				t.Fatalf("Reason = %q, want %q", intent.Reason, tc.wantReason)
			}
			if intent.SourceSystem != "sbom_attestation" {
				t.Fatalf("SourceSystem = %q, want sbom_attestation", intent.SourceSystem)
			}
		})
	}
}

func TestBuildProjectionSkipsSupplyChainImpactForUnparseableSBOMDocument(t *testing.T) {
	t.Parallel()

	scopeValue := scope.IngestionScope{
		ScopeID:      "sbom://registry.example.com/team/api",
		ScopeKind:    scope.KindSBOMAttestation,
		SourceSystem: "sbom_attestation",
	}
	generation := scope.ScopeGeneration{
		ScopeID:      scopeValue.ScopeID,
		GenerationID: "generation-sbom-bad",
	}
	projection, err := buildProjection(scopeValue, generation, []facts.Envelope{{
		FactID:        "fact-sbom-doc-bad",
		ScopeID:       scopeValue.ScopeID,
		GenerationID:  generation.GenerationID,
		FactKind:      chain.SBOMDocumentFactKind,
		SchemaVersion: chain.SBOMAttestationSchemaVersionV1,
		Payload: map[string]any{
			"document_id":  "doc-1",
			"parse_status": "unparseable",
		},
		SourceRef: facts.Ref{SourceSystem: "sbom_attestation"},
	}})
	if err != nil {
		t.Fatalf("buildProjection() error = %v, want nil", err)
	}
	for _, intent := range projection.reducerIntents {
		if intent.Domain == reducer.DomainSupplyChainImpact {
			t.Fatalf("buildProjection() queued a supply_chain_impact intent for unparseable sbom.document: %#v", intent)
		}
	}
}

func TestBuildProjectionQueuesSupplyChainImpactForOCIReferrerEvidence(t *testing.T) {
	t.Parallel()

	scopeValue := scope.IngestionScope{
		ScopeID:      "oci-registry://registry.example.com/team/api",
		SourceSystem: "oci_registry",
	}
	generation := scope.ScopeGeneration{
		ScopeID:      scopeValue.ScopeID,
		GenerationID: "generation-oci",
	}
	projection, err := buildProjection(scopeValue, generation, []facts.Envelope{
		ociRegistryReferrerEnvelope("fact-oci-referrer-1", scopeValue.ScopeID, generation.GenerationID),
	})
	if err != nil {
		t.Fatalf("buildProjection() error = %v, want nil", err)
	}

	intent := requireSupplyChainImpactIntent(t, projection.reducerIntents)
	if got, want := intent.FactID, "fact-oci-referrer-1"; got != want {
		t.Fatalf("FactID = %q, want %q", got, want)
	}
	if got, want := intent.Reason, "OCI image subject evidence observed"; got != want {
		t.Fatalf("Reason = %q, want %q", got, want)
	}
}

// TestBuildProjectionSkipsSupplyChainImpactForSnapshotOnlyEvidence proves a
// source-snapshot-only generation does not queue a supply_chain_impact
// intent. The builder-level equivalent
// (TestBuildSupplyChainImpactReducerIntentNoFactNoIntent) moved into
// supply/chain/impact/intents_test.go with the extraction; this
// dispatcher-level case stays at root because it exercises buildProjection,
// not the builder directly.
func TestBuildProjectionSkipsSupplyChainImpactForSnapshotOnlyEvidence(t *testing.T) {
	t.Parallel()

	scopeValue := scope.IngestionScope{ScopeID: "vuln-intel://first/epss"}
	generation := scope.ScopeGeneration{ScopeID: scopeValue.ScopeID, GenerationID: "generation-1"}
	projection, err := buildProjection(scopeValue, generation, []facts.Envelope{{
		FactID:        "snapshot",
		ScopeID:       scopeValue.ScopeID,
		GenerationID:  generation.GenerationID,
		FactKind:      chain.VulnerabilitySourceSnapshotFactKind,
		SchemaVersion: chain.VulnerabilityIntelligenceSchemaVersionV1,
	}})
	if err != nil {
		t.Fatalf("buildProjection() error = %v, want nil", err)
	}
	for _, intent := range projection.reducerIntents {
		if intent.Domain == reducer.DomainSupplyChainImpact {
			t.Fatalf("buildProjection() queued a supply_chain_impact intent for source snapshot only: %#v", intent)
		}
	}
}

func requireSupplyChainImpactIntent(t *testing.T, intents []ReducerIntent) ReducerIntent {
	t.Helper()
	for _, intent := range intents {
		if intent.Domain == reducer.DomainSupplyChainImpact {
			return intent
		}
	}
	t.Fatalf("supply_chain_impact intent missing from %#v", intents)
	return ReducerIntent{}
}
