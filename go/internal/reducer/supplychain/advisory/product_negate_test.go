// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

func TestBuildSupplyChainImpactFindingsNegatedNVDConfigurationNeverProducesAffected(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		logic testutil.NVDLogicalContext
	}{
		{
			name:  "negated configuration",
			logic: testutil.NVDLogicalContext{ConfigurationOperator: "OR", ConfigurationNegate: true, NodeOperator: "OR"},
		},
		{
			name:  "negated node",
			logic: testutil.NVDLogicalContext{ConfigurationOperator: "OR", NodeOperator: "OR", NodeNegate: true},
		},
		{
			name:  "negated configuration and node",
			logic: testutil.NVDLogicalContext{ConfigurationOperator: "AND", ConfigurationNegate: true, NodeOperator: "AND", NodeNegate: true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			envelopes := []facts.Envelope{
				testutil.VulnerabilityCVEFact("cve-negate", "CVE-2026-0900", 8.6),
				testutil.NVDAffectedProductFactWithLogic("product-1", "CVE-2026-0900", testutil.ImpactProductCriteria, testutil.ImpactMatchCriteriaID, tc.logic),
			}
			envelopes = append(envelopes, testutil.OwnedSBOMProductEvidence()...)

			findings := scevaluate.BuildSupplyChainImpactFindings(envelopes)

			if got := len(findings); got != 0 {
				t.Fatalf("len(findings) = %d, want 0 for a negated NVD configuration: %#v", got, findings)
			}
		})
	}
}

func TestBuildSupplyChainImpactFindingsNonNegatedNVDConfigurationStillProducesAffected(t *testing.T) {
	t.Parallel()

	// Positive control: operators AND/OR with negate=false must keep today's
	// affected_derived result, so the downgrade cannot over-drop (#9696).
	for _, tc := range []struct {
		name  string
		logic testutil.NVDLogicalContext
	}{
		{name: "OR node", logic: testutil.NVDLogicalContext{ConfigurationOperator: "OR", NodeOperator: "OR"}},
		{name: "AND node", logic: testutil.NVDLogicalContext{ConfigurationOperator: "AND", NodeOperator: "AND"}},
		{name: "flags absent", logic: testutil.NVDLogicalContext{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			envelopes := []facts.Envelope{
				testutil.VulnerabilityCVEFact("cve-negate", "CVE-2026-0901", 8.6),
				testutil.NVDAffectedProductFactWithLogic("product-1", "CVE-2026-0901", testutil.ImpactProductCriteria, testutil.ImpactMatchCriteriaID, tc.logic),
			}
			envelopes = append(envelopes, testutil.OwnedSBOMProductEvidence()...)

			findings := scevaluate.BuildSupplyChainImpactFindings(envelopes)

			if got, want := len(findings), 1; got != want {
				t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
			}
			findingtest.AssertSupplyChainImpactStatus(t, findings[0], scfinding.SupplyChainImpactAffectedDerived)
		})
	}
}

func TestBuildSupplyChainImpactFindingsNegatedProductDoesNotHideSiblingMatch(t *testing.T) {
	t.Parallel()

	// One CVE carries a negated match for the owned product and a separate,
	// non-negated match for a different CPE the SBOM also lists. Only the
	// non-negated match may produce a finding, whichever fact comes first: a
	// downgrade that wiped the CVE's earlier matches would pass only one order.
	// This covers a sibling with a different CPE. The same CPE repeated under
	// another configuration is one fact per CVE and is merged by the collector.
	const siblingCriteria = "cpe:2.3:a:example:agent:2.0.0:*:*:*:*:*:*:*"
	negated := testutil.NVDAffectedProductFactWithLogic("product-negated", "CVE-2026-0902", testutil.ImpactProductCriteria, testutil.ImpactMatchCriteriaID,
		testutil.NVDLogicalContext{ConfigurationOperator: "OR", ConfigurationNegate: true, NodeOperator: "OR"})
	live := testutil.NVDAffectedProductFactWithLogic("product-live", "CVE-2026-0902", siblingCriteria, "b5ec4c98-0000-4000-9000-000000000002",
		testutil.NVDLogicalContext{ConfigurationOperator: "OR", NodeOperator: "OR"})

	for _, tc := range []struct {
		name     string
		products []facts.Envelope
	}{
		{name: "negated first", products: []facts.Envelope{negated, live}},
		{name: "live first", products: []facts.Envelope{live, negated}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			envelopes := []facts.Envelope{testutil.VulnerabilityCVEFact("cve-negate", "CVE-2026-0902", 8.6)}
			envelopes = append(envelopes, tc.products...)
			envelopes = append(envelopes,
				testutil.SBOMComponentCPEImpactFact("component-1", "doc-1", testutil.ImpactProductCriteria),
				testutil.SBOMComponentCPEImpactFact("component-2", "doc-1", siblingCriteria),
				testutil.SBOMAttachmentImpactFact("attachment-1", "doc-1", testutil.ImpactSubjectDigest),
				testutil.ContainerImageIdentityImpactFact("image-1", testutil.ImpactSubjectDigest, testutil.RepositoryID),
			)

			findings := scevaluate.BuildSupplyChainImpactFindings(envelopes)

			if got, want := len(findings), 1; got != want {
				t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
			}
			if got := findings[0].ProductCriteria; got != siblingCriteria {
				t.Fatalf("ProductCriteria = %q, want the non-negated sibling %q", got, siblingCriteria)
			}
		})
	}
}

// TestBuildSupplyChainImpactFindingsOlderProductFactsAreNotNegated proves a
// fact without the four logic keys (written before the collector kept them), or
// carrying JSON null for them, is not read as negated.
func TestBuildSupplyChainImpactFindingsOlderProductFactsAreNotNegated(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		mutate func(payload map[string]any)
	}{
		{name: "keys omitted", mutate: func(payload map[string]any) {
			for _, key := range []string{"source_configuration_operator", "source_configuration_negate", "source_node_operator", "source_node_negate"} {
				delete(payload, key)
			}
		}},
		{name: "null values", mutate: func(payload map[string]any) {
			for _, key := range []string{"source_configuration_operator", "source_configuration_negate", "source_node_operator", "source_node_negate"} {
				payload[key] = nil
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			product := testutil.NVDAffectedProductFactWithLogic("product-1", "CVE-2026-0904", testutil.ImpactProductCriteria, testutil.ImpactMatchCriteriaID, testutil.NVDLogicalContext{})
			tc.mutate(product.Payload)
			envelopes := []facts.Envelope{testutil.VulnerabilityCVEFact("cve-negate", "CVE-2026-0904", 8.6), product}
			envelopes = append(envelopes, testutil.OwnedSBOMProductEvidence()...)

			findings := scevaluate.BuildSupplyChainImpactFindings(envelopes)

			if got, want := len(findings), 1; got != want {
				t.Fatalf("len(findings) = %d, want %d for an older fact: %#v", got, want, findings)
			}
			findingtest.AssertSupplyChainImpactStatus(t, findings[0], scfinding.SupplyChainImpactAffectedDerived)
		})
	}
}

func TestSupplyChainAffectedProductFromEnvelopeDecodesLogicalFlags(t *testing.T) {
	t.Parallel()

	envelope := testutil.NVDAffectedProductFactWithLogic("product-1", "CVE-2026-0903", testutil.ImpactProductCriteria, testutil.ImpactMatchCriteriaID,
		testutil.NVDLogicalContext{ConfigurationOperator: "AND", ConfigurationNegate: true, NodeOperator: "OR", NodeNegate: true})

	product, err := advisory.SupplyChainAffectedProductFromEnvelope(envelope)
	if err != nil {
		t.Fatalf("supplyChainAffectedProductFromEnvelope() error = %v", err)
	}

	if !product.ConfigurationNegate || !product.NodeNegate {
		t.Fatalf("negate flags = (%t, %t), want both true", product.ConfigurationNegate, product.NodeNegate)
	}
	if product.ConfigurationOperator != "AND" || product.NodeOperator != "OR" {
		t.Fatalf("operators = (%q, %q), want (AND, OR)", product.ConfigurationOperator, product.NodeOperator)
	}
	if !product.Negated() {
		t.Fatal("Negated() = false, want true when either negate flag is set")
	}
}
