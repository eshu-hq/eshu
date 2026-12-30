// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"reflect"
	"strings"
	"testing"

	reducerderivedv1 "github.com/eshu-hq/eshu-sdk/factschema/reducerderived/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// ContainerImageIdentityImpactFact builds a reducer_container_image_identity
// envelope. ScopeID/GenerationID/image_ref derive from factID so distinct
// calls produce distinct logical rows (containerImageIdentityLogicalKey,
// anchor_consensus.go): the dedup there must not collapse
// unrelated synthetic rows just because this fixture left them blank. A test
// simulating a legacy/v2 duplicate must override these fields to match
// between the two envelopes and override/delete identity_format for the
// legacy side (see TestBuildSupplyChainImageIdentityConsensusCollapsesLegacyAndV2Duplicate).
func ContainerImageIdentityImpactFact(factID string, digest string, repositoryID string) facts.Envelope {
	return facts.Envelope{
		FactID:       factID,
		FactKind:     reducercontract.ContainerImageIdentityFactKind,
		ScopeID:      "scope:" + factID,
		GenerationID: "generation:" + factID,
		Payload: map[string]any{
			"digest":        digest,
			"repository_id": repositoryID,
			"image_ref":     "registry.example/synthetic-image-ref:" + factID,
			// Literal pinned to
			// containerimage.ContainerImageIdentityFormatImageRef by
			// TestLiteralPinsMatchOwnerConstants; this package may not
			// import the containerimage handler package.
			"identity_format":  "image_ref_v2",
			"canonical_writes": 1,
		},
	}
}

// CriticalV31Vector is a maximal CVSS 3.1 vector string for severity fixtures.
const CriticalV31Vector = "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"

// FilledImpactPayload returns a typed payload with every field populated, so a
// per-field mutation always has a value to change.
func FilledImpactPayload(t *testing.T) reducerderivedv1.SupplyChainImpactFinding {
	t.Helper()
	var payload reducerderivedv1.SupplyChainImpactFinding
	FillValue(reflect.ValueOf(&payload).Elem())
	payload.Provenance = map[string]any{"selected_severity_label": "high", "other": "x"}
	payload.Suppression = map[string]any{"expires_at": "2027-01-01T00:00:00Z"}
	return payload
}

// ImpactPURL is the canonical versioned package URL paired with [PackageID].
const ImpactPURL = "pkg:npm/example@1.2.3"

// ImpactSubjectDigest is the canonical subject image digest for impact fixtures.
const ImpactSubjectDigest = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

// JVMAffectedPackageRangeFact builds a vulnerability.affected_package
// fixture. advisory_id is set equal to cveID: every real collector source
// always sets it, so a fixture without it was never realistic collector
// output.
func JVMAffectedPackageRangeFact(
	factID string,
	cveID string,
	packageID string,
	packageName string,
	affectedRange string,
	fixedVersion string,
) facts.Envelope {
	// The OSV collector emits the bare artifact id as package_name and the
	// group in the purl and package_id (issue #9286). Callers pass the
	// group:artifact coordinate for readability; the fixture splits it into
	// the real OSV shape so a join that only works on a coordinate-shaped
	// package_name cannot pass.
	_, artifact, hasGroup := strings.Cut(packageName, ":")
	if !hasGroup {
		artifact = packageName
	}
	payload := map[string]any{
		"cve_id":         cveID,
		"advisory_id":    cveID,
		"package_id":     packageID,
		"ecosystem":      "maven",
		"package_name":   artifact,
		"affected_range": affectedRange,
		"fixed_versions": []any{fixedVersion},
	}
	if strings.HasPrefix(packageID, "pkg:") {
		payload["purl"] = packageID
	}
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityAffectedPackageFactKind,
		Payload:  payload,
	}
}

// MultiSourceAffectedPackageFact builds a vulnerability affected-package fact carrying several advisory sources.
func MultiSourceAffectedPackageFact(
	factID string,
	cveID string,
	packageID string,
	ecosystem string,
	name string,
	source string,
	advisoryID string,
	fixedVersions []string,
	affectedRange string,
) facts.Envelope {
	fixed := make([]any, 0, len(fixedVersions))
	for _, version := range fixedVersions {
		fixed = append(fixed, version)
	}
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityAffectedPackageFactKind,
		Payload: map[string]any{
			"cve_id":         cveID,
			"package_id":     packageID,
			"ecosystem":      ecosystem,
			"package_name":   name,
			"source":         source,
			"advisory_id":    advisoryID,
			"fixed_versions": fixed,
			"affected_range": affectedRange,
		},
	}
}

// PackageVersionFact builds a package version fact for one package at one version.
func PackageVersionFact(factID string, packageID string, purl string, version string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.PackageRegistryPackageVersionFactKind,
		Payload: map[string]any{
			"package_id": packageID,
			"purl":       purl,
			"version":    version,
		},
	}
}

// SBOMAttachmentImpactFact builds an SBOM attachment fact linking a document to its subject digest.
func SBOMAttachmentImpactFact(factID string, documentID string, subjectDigest string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: reducercontract.SBOMAttestationAttachmentFactKind,
		Payload: map[string]any{
			"document_id":       documentID,
			"subject_digest":    subjectDigest,
			"attachment_status": "attached_verified",
			"canonical_writes":  1,
		},
	}
}

// SBOMComponentImpactFact builds an SBOM component fact identified by package URL.
func SBOMComponentImpactFact(factID string, documentID string, purl string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.SBOMComponentFactKind,
		Payload: map[string]any{
			"document_id": documentID,
			"purl":        purl,
			"name":        "example",
			"version":     "1.2.3",
		},
	}
}

// VulnerabilityAffectedPackageFact builds a vulnerability.affected_package
// fixture. advisory_id is set equal to cveID for the same reason as
// VulnerabilityCVEFact: every real collector source always sets it, so a
// fixture without it was never realistic collector output.
func VulnerabilityAffectedPackageFact(
	factID string,
	cveID string,
	packageID string,
	ecosystem string,
	name string,
	affectedVersion string,
	fixedVersion string,
) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityAffectedPackageFactKind,
		Payload: map[string]any{
			"cve_id":            cveID,
			"advisory_id":       cveID,
			"package_id":        packageID,
			"ecosystem":         ecosystem,
			"package_name":      name,
			"affected_versions": []any{affectedVersion},
			"fixed_versions":    []any{fixedVersion},
		},
	}
}

// VulnerabilityAffectedPackageGoRangeFact builds an affected-package fact whose range uses Go module version syntax.
func VulnerabilityAffectedPackageGoRangeFact(
	factID string,
	cveID string,
	packageID string,
	modulePath string,
	fixedVersion string,
) facts.Envelope {
	envelope := VulnerabilityAffectedPackageRangeFact(factID, cveID, packageID, "gomod", modulePath, fixedVersion)
	envelope.Payload["purl"] = "pkg:golang/" + strings.TrimSpace(modulePath)
	return envelope
}

// VulnerabilityCVEFact builds a vulnerability.cve fixture. advisory_id is set
// equal to cveID: every real collector source (OSV, NVD)
// unconditionally sets advisory_id before emission (NVD sets it identical to
// the CVE id; OSV sets it to its own advisory id), so a fixture with a
// cve_id but no advisory_id was never realistic collector output — it
// silently exercised a payload shape the typed decode seam now correctly
// rejects as missing its one required field.
func VulnerabilityCVEFact(factID string, cveID string, cvssScore float64) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityCVEFactKind,
		Payload: map[string]any{
			"cve_id":      cveID,
			"advisory_id": cveID,
			"cvss_score":  cvssScore,
			"aliases":     []any{cveID},
		},
	}
}

// VulnerabilityCVEFactWithDates builds a vulnerability CVE fact with explicit published and modified dates.
func VulnerabilityCVEFactWithDates(
	factID string,
	cveID string,
	cvssScore float64,
	cvssVector string,
	publishedAt string,
	modifiedAt string,
) facts.Envelope {
	envelope := VulnerabilityCVEFact(factID, cveID, cvssScore)
	envelope.Payload["cvss_vector"] = cvssVector
	envelope.Payload["published_at"] = publishedAt
	envelope.Payload["modified_at"] = modifiedAt
	return envelope
}

// VulnerabilityEPSSFact builds a vulnerability EPSS score fact for one CVE.
func VulnerabilityEPSSFact(factID string, cveID string, probability string, percentile string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityEPSSScoreFactKind,
		Payload: map[string]any{
			"cve_id":      cveID,
			"probability": probability,
			"percentile":  percentile,
			"score_date":  "2026-05-16",
		},
	}
}

// VulnerabilityKEVFact builds a vulnerability KEV (known exploited) fact for one CVE.
func VulnerabilityKEVFact(factID string, cveID string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityKnownExploitedFactKind,
		Payload: map[string]any{
			"cve_id":     cveID,
			"date_added": "2026-05-16",
		},
	}
}
