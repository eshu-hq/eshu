// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

// NewestCopyCVE builds one vulnerability.cve copy in its own scope and
// generation, the way a per-window advisory generation holds it.
func NewestCopyCVE(
	factID, scopeID, cveID, source, advisoryID string,
	score float64, modifiedAt, status, withdrawnAt string,
) facts.Envelope {
	envelope := VulnerabilityCVEFactWithProvenance(factID, cveID, source, advisoryID, score, "", "", modifiedAt)
	if modifiedAt == "" {
		delete(envelope.Payload, "modified_at")
	}
	if status != "" {
		envelope.Payload["status"] = status
	}
	if withdrawnAt != "" {
		envelope.Payload["withdrawn_at"] = withdrawnAt
	}
	envelope.ScopeID = scopeID
	envelope.GenerationID = "generation:" + scopeID
	return envelope
}

// NewestCopyProduct builds the affected_product fact one NVD copy's scope
// carries, so a copy is a CVE fact plus its product fact. The product payload
// carries no modified_at; the copy ties to its scope and generation.
func NewestCopyProduct(factID, scopeID, cveID, criteria, matchCriteriaID string) facts.Envelope {
	envelope := VulnerabilityAffectedProductFact(factID, cveID, criteria, matchCriteriaID, true)
	envelope.ScopeID = scopeID
	envelope.GenerationID = "generation:" + scopeID
	return envelope
}

// NewestCopyProductAnchors anchors every named criteria through one shared
// SBOM document, attachment, and image identity, so each classified product
// has the owned anchor the findings gate requires.
func NewestCopyProductAnchors(criteria ...string) []facts.Envelope {
	envelopes := make([]facts.Envelope, 0, len(criteria)+3)
	for i, criterion := range criteria {
		envelopes = append(envelopes, SBOMComponentCPEImpactFact(
			"component-10735-"+string(rune('a'+i)), "doc-10735", criterion))
	}
	return append(envelopes,
		SBOMAttachmentImpactFact("attachment-10735", "doc-10735", ImpactSubjectDigest),
		ContainerImageIdentityImpactFact("image-10735", ImpactSubjectDigest, RepositoryID),
	)
}

// QuarantinedCVEFact is a vulnerability.cve fact whose status has the wrong JSON
// type, so the typed decode quarantines it and it never reaches the index.
func QuarantinedCVEFact(factID, cveID, source, advisoryID string) facts.Envelope {
	envelope := RetractionCVEFact(factID, cveID, source, advisoryID, "")
	envelope.Payload["status"] = float64(7)
	return envelope
}

// RecordCVE is the canonical CVE id for retraction-record fixtures.
const RecordCVE = "CVE-2023-9990"

// RecordConsumer builds the consuming host envelope for retraction-record fixtures.
func RecordConsumer() facts.Envelope {
	return PackageConsumptionFactWithRange("use", RecordNPM, RepositoryID, "4.17.20")
}

// RecordGHSA is the canonical GHSA id for retraction-record fixtures.
const RecordGHSA = "GHSA-1"

// RecordHost builds the Ubuntu host envelope for retraction-record fixtures.
func RecordHost() facts.Envelope { return UbuntuCurl("22.04", RecordVersion).Envelope() }

// RecordHostLine is the canonical host release line for retraction-record fixtures.
const RecordHostLine = "ubuntu-22.04"

// RecordLive is a live cve fact.
func RecordLive(id, source, advisory string) facts.Envelope {
	return VulnerabilityCVEFactWithProvenance(id, RecordCVE, source, advisory, 7.5, "", "HIGH", "2026-10-01T00:00:00Z")
}

// RecordNPM is the canonical npm package id for retraction-record fixtures.
const RecordNPM = "npm://registry.npmjs.org/lodash"

// RecordNPMFact is an affected_package fact of an npm record.
func RecordNPMFact(id, advisory, version, fix string) facts.Envelope {
	return VulnerabilityAffectedPackageFactWithSource(id, RecordCVE, "osv", advisory, RecordNPM, "npm", "lodash", version, fix)
}

// RecordOSFact is one affected_package fact of an OS record, listing version on line.
func RecordOSFact(id, source, advisory, line, version string, fix ...any) facts.Envelope {
	payload := map[string]any{
		"cve_id": RecordCVE, "advisory_id": advisory, "source": source, "ecosystem": "os",
		"package_id": RecordPackage, "package_name": "curl",
		"purl": "pkg:deb/ubuntu/curl?arch=amd64&distro=" + line, "affected_versions": []any{version},
	}
	if len(fix) > 0 {
		payload["fixed_versions"] = fix
	}
	return facts.Envelope{FactID: id, FactKind: chain.VulnerabilityAffectedPackageFactKind, Payload: payload}
}

// RecordOSV is the canonical OSV id for retraction-record fixtures.
const RecordOSV = "OSV-1"

// RecordPackage is the canonical package URL for retraction-record fixtures.
const RecordPackage = "pkg:deb/ubuntu/curl"

// RecordRejected is a cve fact whose status is Rejected.
func RecordRejected(id, source, advisory string) facts.Envelope {
	envelope := RecordLive(id, source, advisory)
	envelope.Payload["status"] = "Rejected"
	return envelope
}

// RecordVendor is the canonical vendor advisory id for retraction-record fixtures.
const RecordVendor = "USN-9990-1"

// RecordVendorFact is an affected_package fact of the Ubuntu record.
func RecordVendorFact(id, line, version string, fix ...any) facts.Envelope {
	return RecordOSFact(id, "ubuntu", RecordVendor, line, version, fix...)
}

// RecordVersion is the canonical package version for retraction-record fixtures.
const RecordVersion = "1.0-3"

// RecordWithdrawn is a withdrawn cve fact.
func RecordWithdrawn(id, source, advisory string) facts.Envelope {
	return VulnerabilityCVEFactWithdrawn(id, RecordCVE, source, advisory, 7.5, "HIGH", "2026-10-01T00:00:00Z", "2026-11-01T00:00:00Z")
}

// RetractionCVEFact builds a vulnerability.cve envelope that carries the #9695
// status and replaced_by keys the way the NVD and OSV collectors write them.
func RetractionCVEFact(
	factID string,
	cveID string,
	source string,
	advisoryID string,
	status string,
	replacedBy ...string,
) facts.Envelope {
	envelope := VulnerabilityCVEFactWithProvenance(
		factID, cveID, source, advisoryID, 7.5, "", "HIGH", "2026-05-18T10:00:00Z",
	)
	if status != "" {
		envelope.Payload["status"] = status
	}
	if len(replacedBy) > 0 {
		values := make([]any, 0, len(replacedBy))
		for _, id := range replacedBy {
			values = append(values, id)
		}
		envelope.Payload["replaced_by"] = values
	}
	return envelope
}

// RetractionPackageEvidence is the package and consumption evidence that gives
// every retraction test an owned anchor, so a finding is emitted whatever the
// advisory status says.
func RetractionPackageEvidence(cveID string, source string, advisoryID string) []facts.Envelope {
	return []facts.Envelope{
		VulnerabilityAffectedPackageFactWithSource(
			"affected-"+source, cveID, source, advisoryID, RetractionPackageID, "npm", "widget", "1.0.0", "1.0.1",
		),
		PackageConsumptionFactWithRange("consume-1", RetractionPackageID, RepositoryID, "1.0.0"),
	}
}

// RetractionPackageID is the canonical package id for retraction fixtures (npm widget).
const RetractionPackageID = "npm://registry.npmjs.org/widget"
