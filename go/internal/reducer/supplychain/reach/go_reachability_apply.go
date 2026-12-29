// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reach

import (
	"strings"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
)

// GoSupplyChainReachabilityEvidencePath executes supply-chain reducer logic in the reach package.
func GoSupplyChainReachabilityEvidencePath(finding GoVulnerabilityFinding) []string {
	path := []string{chain.VulnerabilityGoModuleEvidenceFactKind}
	switch finding.Reachability {
	case GoVulnReachabilitySymbolReachable,
		GoVulnReachabilityPackageImportReachable,
		GoVulnReachabilityNotCalled:
		path = append(path, chain.VulnerabilityGoCallReachabilityFactKind)
	case GoVulnReachabilityModuleOnly, GoVulnReachabilityUnknown, GoVulnReachabilityAnalysisFailed:
		// Module-only, unknown, and analysis-failed reachability carry no
		// call-graph evidence, so they contribute no evidence kind. Matches
		// the pre-move default (no append); listed explicitly for
		// exhaustiveness.
	}
	return path
}

// GoSupplyChainReachabilityKey executes supply-chain reducer logic in the reach package.
func GoSupplyChainReachabilityKey(osvID, modulePath, repositoryID string) string {
	return strings.TrimSpace(osvID) + "\x00" + packageidentity.LowerASCII(strings.TrimSpace(modulePath)) + "\x00" + strings.TrimSpace(repositoryID)
}
