// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

// AssertContainsString fails the test when values does not contain want.
func AssertContainsString(t *testing.T, values []string, want string) {
	t.Helper()
	for _, value := range values {
		if strings.EqualFold(value, want) {
			return
		}
	}
	t.Fatalf("%#v does not contain %q", values, want)
}

// CompareSign returns -1, 0, or 1 as value is negative, zero, or positive, for comparator assertions.
func CompareSign(value int) int {
	switch {
	case value < 0:
		return -1
	case value > 0:
		return 1
	default:
		return 0
	}
}

// VulnerabilityAffectedPackageMalformedRangeFact builds a
// vulnerability.affected_package fixture. advisory_id is set equal to cveID:
// every real collector source always sets it, so a fixture without it was
// never realistic collector output.
func VulnerabilityAffectedPackageMalformedRangeFact(
	factID string,
	cveID string,
	packageID string,
	ecosystem string,
	name string,
	introduced string,
	fixedVersion string,
) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityAffectedPackageFactKind,
		Payload: map[string]any{
			"cve_id":       cveID,
			"advisory_id":  cveID,
			"package_id":   packageID,
			"ecosystem":    ecosystem,
			"package_name": name,
			"fixed_versions": []any{
				fixedVersion,
			},
			"affected_ranges": []any{
				map[string]any{
					"type": "SEMVER",
					"events": []any{
						map[string]any{"introduced": introduced},
						map[string]any{"fixed": fixedVersion},
					},
				},
			},
		},
	}
}

// VulnerabilityAffectedPackageMavenRangeFact builds a
// vulnerability.affected_package fixture. advisory_id is set equal to cveID:
// every real collector source always sets it, so a fixture without it was
// never realistic collector output.
func VulnerabilityAffectedPackageMavenRangeFact(
	factID string,
	cveID string,
	packageID string,
	affectedRange string,
	fixedVersion string,
) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityAffectedPackageFactKind,
		Payload: map[string]any{
			"cve_id":         cveID,
			"advisory_id":    cveID,
			"package_id":     packageID,
			"ecosystem":      "maven",
			"package_name":   "org.apache.maven:maven-core",
			"affected_range": affectedRange,
			"fixed_versions": []any{fixedVersion},
		},
	}
}

// VulnerabilityAffectedPackageRawRangeFact builds a
// vulnerability.affected_package fixture. advisory_id is set equal to cveID:
// every real collector source always sets it, so a fixture without it was
// never realistic collector output.
func VulnerabilityAffectedPackageRawRangeFact(
	factID string,
	cveID string,
	packageID string,
	ecosystem string,
	name string,
	affectedRange string,
	fixedVersion string,
) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.VulnerabilityAffectedPackageFactKind,
		Payload: map[string]any{
			"cve_id":         cveID,
			"advisory_id":    cveID,
			"package_id":     packageID,
			"ecosystem":      ecosystem,
			"package_name":   name,
			"affected_range": affectedRange,
			"fixed_versions": []any{fixedVersion},
		},
	}
}
