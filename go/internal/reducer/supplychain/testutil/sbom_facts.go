// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

// ContainerImageIdentityImpactFactWithBuildProvenance builds a
// reducer_container_image_identity fact carrying BOTH source_repository_ids
// (the #5464 os_package join's anchor field) and build_provenance_repository_ids
// (the #5801 fix's stronger-evidence field). It models the exact scenario the
// #5801 fix reconciles: an image whose OCI config source label names one
// repository (build evidence, the sole entry in build_provenance_repository_ids)
// while a DIFFERENT repository's Kubernetes/deploy manifest merely references
// the same digest (a weaker scope anchor that also lands in
// source_repository_ids, making that field carry two distinct repositories).
func ContainerImageIdentityImpactFactWithBuildProvenance(
	factID string,
	digest string,
	decoyRepositoryID string,
	buildProvenanceRepositoryID string,
	sourceRepositoryIDs ...string,
) facts.Envelope {
	envelope := ContainerImageIdentityImpactFact(factID, digest, decoyRepositoryID)
	envelope.Payload["source_repository_ids"] = append([]string(nil), sourceRepositoryIDs...)
	envelope.Payload["build_provenance_repository_ids"] = []string{buildProvenanceRepositoryID}
	return envelope
}

// ContainerImageIdentityImpactFactWithSourceRepositoryIDs builds a
// reducer_container_image_identity fact carrying BOTH the OCI-registry-path
// repository_id (decoyRepositoryID — deliberately distinct from any repo id
// these tests expect the join to produce) and the git source_repository_ids
// the #5464 os_package join actually anchors on. #5464 STEP 1 found that
// repository_id is the OCI/container registry's OWN repository identifier
// (e.g. "oci-registry://ghcr.io/org/repo") and can never equal a
// workload/service/deployment-lane repositoryID, which is always the git
// "repository:..." entity id carried in source_repository_ids — so a decoy
// repository_id here proves the join reads the right field rather than
// merely tolerating an absent one.
func ContainerImageIdentityImpactFactWithSourceRepositoryIDs(
	factID string,
	digest string,
	decoyRepositoryID string,
	sourceRepositoryIDs ...string,
) facts.Envelope {
	envelope := ContainerImageIdentityImpactFact(factID, digest, decoyRepositoryID)
	envelope.Payload["source_repository_ids"] = append([]string(nil), sourceRepositoryIDs...)
	return envelope
}

// HostSBOMCriteria is the canonical CPE criteria for host SBOM match fixtures.
const HostSBOMCriteria = "cpe:2.3:a:example:server:1.4.2:*:*:*:*:*:*:*"

// HostSBOMMatchID is the canonical match id for host SBOM match fixtures.
const HostSBOMMatchID = "b5ec4c98-0000-4000-9000-0000000000b1"

// SBOMComponentCPEImpactFact builds an SBOM component fact identified by CPE.
func SBOMComponentCPEImpactFact(factID string, documentID string, cpe string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.SBOMComponentFactKind,
		Payload: map[string]any{
			"document_id": documentID,
			"cpe":         cpe,
			"name":        "example server",
			"version":     "1.4.2",
		},
	}
}

// SBOMComponentCPEWithVersionFact builds an SBOM component fact identified by CPE with an explicit version and package URL.
func SBOMComponentCPEWithVersionFact(factID, documentID, cpe, version, purl string) facts.Envelope {
	payload := map[string]any{"document_id": documentID, "cpe": cpe}
	if version != "" {
		payload["version"] = version
	}
	if purl != "" {
		payload["purl"] = purl
	}
	return facts.Envelope{FactID: factID, FactKind: chain.SBOMComponentFactKind, Payload: payload}
}

// SBOMComponentImpactFactWithPackageID builds an SBOM component fact that carries
// the canonical package_id, mirroring the collector after the canonical-identity
// fix.
func SBOMComponentImpactFactWithPackageID(factID string, documentID string, purl string, packageID string) facts.Envelope {
	envelope := SBOMComponentImpactFact(factID, documentID, purl)
	envelope.Payload["package_id"] = packageID
	return envelope
}

// SBOMComponentImpactFactWithPackageIDVersion builds an SBOM component fact carrying an explicit package id and version.
func SBOMComponentImpactFactWithPackageIDVersion(factID, documentID, purl, packageID, version string) facts.Envelope {
	envelope := SBOMComponentImpactFactWithPackageID(factID, documentID, purl, packageID)
	envelope.Payload["version"] = version
	return envelope
}

// SBOMVersionGuardEnvelopes builds the envelope pair exercising the SBOM version guard for one field version.
func SBOMVersionGuardEnvelopes(fieldVersion, purl string) []facts.Envelope {
	affected := VulnerabilityAffectedPackageMalformedRangeFact(
		"affected-version", "CVE-2026-91913", CrossScopeAffectedPackageID,
		"npm", "lodash", "4.17.11", "4.17.21",
	)
	affected.Payload["purl"] = CrossScopeAffectedPURL
	component := SBOMComponentImpactFactWithPackageID("component-version", "doc-version", purl, CrossScopeAffectedPackageID)
	component.Payload["version"] = fieldVersion
	return []facts.Envelope{
		VulnerabilityCVEFact("cve-version", "CVE-2026-91913", 8.0),
		affected,
		component,
		SBOMAttachmentImpactFact("attachment-version", "doc-version", ImpactSubjectDigest),
		ContainerImageIdentityImpactFact("image-version", ImpactSubjectDigest, RepositoryID),
	}
}
