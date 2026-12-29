// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

// MultiVersionRepositoryGroupsSubSignal is the Result.SubSignals key counting
// the (repository, CVE, advisory, package) groups whose findings classify two
// or more observed versions (#11113); 0 when none, so a clean pass is
// visible.
const MultiVersionRepositoryGroupsSubSignal = "multi_version_repository_groups"

// CountMultiVersionRepositoryGroups counts the (repository, CVE, advisory,
// package) groups of repository-anchored findings that hold two or more
// observed versions: the groups the per-version split classified more than
// once. Image-subject and scan-target findings are left out; they split per
// digest (#9858, #10057).
func CountMultiVersionRepositoryGroups(findings []scfinding.SupplyChainImpactFinding) int {
	type groupKey struct{ repositoryID, cveID, advisoryID, packageID string }
	first := make(map[groupKey]string)
	multi := make(map[groupKey]struct{})
	for _, finding := range findings {
		if finding.RepositoryID == "" || finding.SubjectDigest != "" || finding.ScanTargetID != "" {
			continue
		}
		key := groupKey{finding.RepositoryID, finding.CVEID, finding.AdvisoryID, finding.PackageID}
		version, seen := first[key]
		switch {
		case !seen:
			first[key] = finding.ObservedVersion
		case version != finding.ObservedVersion:
			multi[key] = struct{}{}
		}
	}
	return len(multi)
}

// CollectManifestDependencyFilterKeys extracts manifest dependency keys and wildcard probes for active evidence filtering.
func CollectManifestDependencyFilterKeys(
	envelopes []facts.Envelope,
	hasContentEntity bool,
	repositoryIDs, packageIDs, purls, productCriteria []string,
) ([]correlation.PackageManifestDependency, []string, []string, []string, []string) {
	if !hasContentEntity {
		return nil, repositoryIDs, packageIDs, purls, productCriteria
	}
	deps := correlation.ExtractPackageManifestDependencies(envelopes)
	for _, dep := range deps {
		repositoryIDs = append(repositoryIDs, dep.RepositoryID)
		if packageID, purl := CanonicalGoManifestPackageIdentity(dep); packageID != "" {
			packageIDs = append(packageIDs, packageID)
			purls = append(purls, purl)
		}
	}
	return deps, repositoryIDs, packageIDs, purls, append(productCriteria, manifestWildcardProbes(deps)...)
}
