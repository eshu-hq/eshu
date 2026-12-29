// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// cpeConsumptionRowIndex is the per-pass materialization of the Maven
// consumption and SSM host application rows the CPE bridge joins against.
// matchingConsumptionProductImpactPaths used to re-parse every row's Maven
// coordinate and re-tokenize every host display name for every CPE product
// (O(products x rows) with per-row allocation); the index parses and
// normalizes each row once and serves each product its candidate rows by
// normalized identity token. Lookups return the same candidate sets the
// full scan did — the per-row match predicates (matchMavenConsumptionRow,
// matchHostApplicationRow) still decide — so the join result is unchanged
// and only the scan cost disappears.
type cpeConsumptionRowIndex struct {
	// mavenByArtifact keys Maven rows by normalized artifact token: the
	// exact join probes one key.
	mavenByArtifact map[string][]supplychainmodel.PackageConsumption
	// mavenByGroup keys Maven rows by normalized owning group: the
	// curated-alias join probes the alias groups.
	mavenByGroup map[string][]supplychainmodel.PackageConsumption
	// hostByToken keys SSM host applications by normalized display-name
	// token: the host join probes the CPE product token.
	hostByToken map[string][]supplychainmodel.HostApplication
}

// buildCPEConsumptionRowIndex materializes the row index once per pass over
// the pass's admitted consumption and host application rows. Rows whose
// Maven coordinate does not parse, or whose normalized identity is empty,
// never match and are left out exactly as the per-row matcher skipped them.
func buildCPEConsumptionRowIndex(
	consumption map[string][]supplychainmodel.PackageConsumption,
	hostApps []supplychainmodel.HostApplication,
) cpeConsumptionRowIndex {
	index := cpeConsumptionRowIndex{
		mavenByArtifact: map[string][]supplychainmodel.PackageConsumption{},
		mavenByGroup:    map[string][]supplychainmodel.PackageConsumption{},
		hostByToken:     map[string][]supplychainmodel.HostApplication{},
	}
	for _, rows := range consumption {
		for _, row := range rows {
			group, artifact, ok := parseMavenCoordinate(row.PackageID)
			if !ok {
				continue
			}
			groupNorm := normalizeCPENameToken(group)
			artifactNorm := normalizeCPENameToken(artifact)
			if groupNorm == "" || artifactNorm == "" {
				continue
			}
			index.mavenByArtifact[artifactNorm] = append(index.mavenByArtifact[artifactNorm], row)
			index.mavenByGroup[groupNorm] = append(index.mavenByGroup[groupNorm], row)
		}
	}
	for _, app := range hostApps {
		for _, token := range cpeDisplayNameTokens(app.Name) {
			if token == "" {
				continue
			}
			index.hostByToken[token] = append(index.hostByToken[token], app)
		}
	}
	return index
}

// cpeMavenExactCandidates returns the Maven rows whose artifact names the
// CPE product: the same rows the full scan's exact branch admitted.
func (index cpeConsumptionRowIndex) cpeMavenExactCandidates(productNorm string) []supplychainmodel.PackageConsumption {
	return index.mavenByArtifact[productNorm]
}

// cpeMavenAliasCandidates returns the Maven rows in the curated alias
// groups for a vendor/product pair: the same rows the full scan's alias
// branch admitted.
func (index cpeConsumptionRowIndex) cpeMavenAliasCandidates(vendorNorm, productNorm string) []supplychainmodel.PackageConsumption {
	aliasGroup, ok := cpeMavenAliasGroups[vendorNorm+"\x00"+productNorm]
	if !ok {
		return nil
	}
	return index.mavenByGroup[normalizeCPENameToken(aliasGroup)]
}

// cpeHostCandidates returns the SSM host applications whose display name
// carries the CPE product token: the same rows the full scan's host branch
// admitted.
func (index cpeConsumptionRowIndex) cpeHostCandidates(productNorm string) []supplychainmodel.HostApplication {
	return index.hostByToken[productNorm]
}
