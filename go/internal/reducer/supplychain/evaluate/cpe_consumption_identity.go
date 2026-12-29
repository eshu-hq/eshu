// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"strings"

	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

// cpeConsumptionReachabilityManifest is the handled reachability token for a
// CPE product matched through repository manifest consumption. It reuses
// package_manifest (not a new "manifest" token) so the reachability fold
// and the missing-evidence gate treat it as the dependency evidence it is.
const cpeConsumptionReachabilityManifest = "package_manifest"

// applyCPEConsumptionIdentity carries the matched Maven row's package
// identity onto a CPE-bridge finding. Without it the finding publishes no
// package identity and ecosystem-filtered reads cannot select it, while the
// missing-evidence gate reports a false "package version evidence missing"
// entry for a verified observed version.
func applyCPEConsumptionIdentity(finding *scfinding.SupplyChainImpactFinding, consumption supplychainmodel.PackageConsumption) {
	if packageID := strings.TrimSpace(consumption.PackageID); packageID != "" {
		finding.PackageID = packageID
	}
	finding.Ecosystem = "maven"
	if group, artifact, ok := parseMavenCoordinate(consumption.PackageID); ok {
		finding.PackageName = group + ":" + artifact
	}
}

// ApplyCPEHostApplicationIdentity carries the matched SSM host
// application's observed identity onto a CPE-bridge finding: the row's
// package ID when the inventory carries one, and the installed display
// name the token join verified. The installer ecosystem stays blank —
// inventory display names never prove it — so no ecosystem is guessed.
func ApplyCPEHostApplicationIdentity(finding *scfinding.SupplyChainImpactFinding, path CpeConsumptionImpactPath) {
	for _, app := range path.HostApps {
		if packageID := strings.TrimSpace(app.PackageID); packageID != "" && strings.TrimSpace(finding.PackageID) == "" {
			finding.PackageID = packageID
		}
		if name := strings.TrimSpace(app.Name); name != "" && strings.TrimSpace(finding.PackageName) == "" {
			finding.PackageName = name
		}
	}
}
