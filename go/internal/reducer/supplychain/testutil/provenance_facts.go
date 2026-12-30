// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

// VulnerabilityAffectedPackageFactWithSource builds an affected-package fact attributed to one advisory source.
func VulnerabilityAffectedPackageFactWithSource(
	factID string,
	cveID string,
	source string,
	advisoryID string,
	packageID string,
	ecosystem string,
	packageName string,
	affectedVersion string,
	fixedVersion string,
) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityAffectedPackageFactKind,
		Payload: map[string]any{
			"cve_id":            cveID,
			"advisory_id":       advisoryID,
			"source":            source,
			"package_id":        packageID,
			"ecosystem":         ecosystem,
			"package_name":      packageName,
			"affected_versions": []any{affectedVersion},
			"fixed_versions":    []any{fixedVersion},
		},
	}
}

// VulnerabilityAffectedPackageMultiFixed builds an affected-package fact with several fixed versions.
func VulnerabilityAffectedPackageMultiFixed(
	factID string,
	cveID string,
	source string,
	advisoryID string,
	packageID string,
	ecosystem string,
	packageName string,
	fixedVersions []string,
) facts.Envelope {
	fixed := make([]any, 0, len(fixedVersions))
	for _, value := range fixedVersions {
		fixed = append(fixed, value)
	}
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityAffectedPackageFactKind,
		Payload: map[string]any{
			"cve_id":         cveID,
			"advisory_id":    advisoryID,
			"source":         source,
			"package_id":     packageID,
			"ecosystem":      ecosystem,
			"package_name":   packageName,
			"fixed_versions": fixed,
		},
	}
}

// VulnerabilityCVEFactWithProvenance builds a CVE envelope including
// source-attributed severity and modification timestamp so reducer admission
// can preserve provenance.
func VulnerabilityCVEFactWithProvenance(
	factID string,
	cveID string,
	source string,
	advisoryID string,
	cvssScore float64,
	cvssVector string,
	severityLabel string,
	modifiedAt string,
) facts.Envelope {
	payload := map[string]any{
		"cve_id":         cveID,
		"advisory_id":    advisoryID,
		"source":         source,
		"cvss_score":     cvssScore,
		"cvss_vector":    cvssVector,
		"severity_label": severityLabel,
		"modified_at":    modifiedAt,
		"aliases":        []any{cveID, advisoryID},
	}
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityCVEFactKind,
		Payload:  payload,
	}
}

// VulnerabilityCVEFactWithdrawn builds a withdrawn vulnerability CVE fact.
func VulnerabilityCVEFactWithdrawn(
	factID string,
	cveID string,
	source string,
	advisoryID string,
	cvssScore float64,
	severityLabel string,
	modifiedAt string,
	withdrawnAt string,
) facts.Envelope {
	envelope := VulnerabilityCVEFactWithProvenance(factID, cveID, source, advisoryID, cvssScore, "", severityLabel, modifiedAt)
	envelope.Payload["withdrawn_at"] = withdrawnAt
	return envelope
}
