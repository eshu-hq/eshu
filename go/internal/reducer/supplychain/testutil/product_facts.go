// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

// ImpactMatchCriteriaID is the canonical match-criteria id for product (CPE) fixtures.
const ImpactMatchCriteriaID = "b5ec4c98-0000-4000-9000-000000000001"

// ImpactProductCriteria is the canonical CPE match criteria for product fixtures.
const ImpactProductCriteria = "cpe:2.3:a:example:server:1.4.2:*:*:*:*:*:*:*"

// NVDAffectedProductFactWithLogic builds a vulnerability.affected_product
// envelope with the same payload keys the NVD collector emits, including the
// four operator and negate flags the reducer used to drop (#9696).
func NVDAffectedProductFactWithLogic(
	factID string,
	cveID string,
	criteria string,
	matchCriteriaID string,
	logic NVDLogicalContext,
) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityAffectedProductFactKind,
		Payload: map[string]any{
			"cve_id":                        cveID,
			"criteria":                      criteria,
			"match_criteria_id":             matchCriteriaID,
			"vulnerable":                    true,
			"source":                        "nvd",
			"source_configuration_operator": logic.ConfigurationOperator,
			"source_configuration_negate":   logic.ConfigurationNegate,
			"source_node_operator":          logic.NodeOperator,
			"source_node_negate":            logic.NodeNegate,
		},
	}
}

// NVDLogicalContext is the configuration- and node-level logic the NVD
// collector copies onto every vulnerability.affected_product payload
// (newNVDAffectedProductEnvelope in the vulnerability-intelligence collector).
type NVDLogicalContext struct {
	ConfigurationOperator string
	ConfigurationNegate   bool
	NodeOperator          string
	NodeNegate            bool
}

// OwnedSBOMProductEvidence is the SBOM, attachment, and image evidence that
// turns a vulnerable CPE match into an affected_derived finding for
// ImpactProductCriteria.
func OwnedSBOMProductEvidence() []facts.Envelope {
	return []facts.Envelope{
		SBOMComponentCPEImpactFact("component-1", "doc-1", ImpactProductCriteria),
		SBOMAttachmentImpactFact("attachment-1", "doc-1", ImpactSubjectDigest),
		ContainerImageIdentityImpactFact("image-1", ImpactSubjectDigest, RepositoryID),
	}
}

// VulnerabilityAffectedProductFact builds a vulnerability affected-product (CPE) fact.
func VulnerabilityAffectedProductFact(
	factID string,
	cveID string,
	criteria string,
	matchCriteriaID string,
	vulnerable bool,
) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityAffectedProductFactKind,
		Payload: map[string]any{
			"cve_id":            cveID,
			"criteria":          criteria,
			"match_criteria_id": matchCriteriaID,
			"vulnerable":        vulnerable,
			"source":            "nvd",
		},
	}
}

// VulnerabilityAffectedProductWithRangeFact builds an affected-product fact with an explicit version range.
func VulnerabilityAffectedProductWithRangeFact(
	factID, cveID, criteria, matchCriteriaID string,
	vulnerable bool,
	startInc, startExc, endInc, endExc string,
) facts.Envelope {
	env := VulnerabilityAffectedProductFact(factID, cveID, criteria, matchCriteriaID, vulnerable)
	if startInc != "" {
		env.Payload["version_start_including"] = startInc
	}
	if startExc != "" {
		env.Payload["version_start_excluding"] = startExc
	}
	if endInc != "" {
		env.Payload["version_end_including"] = endInc
	}
	if endExc != "" {
		env.Payload["version_end_excluding"] = endExc
	}
	return env
}
