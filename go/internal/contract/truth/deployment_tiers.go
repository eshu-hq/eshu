// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package truth

import sdktruth "github.com/eshu-hq/eshu-sdk/runtimecontract/truth"

// DeploymentTruthTier aliases sdktruth.DeploymentTruthTier for core callers.
type DeploymentTruthTier = sdktruth.DeploymentTruthTier

// Constants aliasing sdktruth for core callers.
const (
	TierConfigOnly           = sdktruth.TierConfigOnly
	TierDeclaredRef          = sdktruth.TierDeclaredRef
	TierProvenanceCIDeclared = sdktruth.TierProvenanceCIDeclared
	TierRuntimeConfirmed     = sdktruth.TierRuntimeConfirmed
)

// AllDeploymentTruthTiers returns every known tier in strict descending rank
// order (strongest first). Declared as a function rather than a package var so
// callers inline through to sdktruth.AllDeploymentTruthTiers without forcing
// the returned slice literal to escape to the heap.
func AllDeploymentTruthTiers() []DeploymentTruthTier {
	return sdktruth.AllDeploymentTruthTiers()
}

// ClassifyDeploymentTruthTier determines the strongest deployment truth tier
// from the available evidence signals.
func ClassifyDeploymentTruthTier(
	hasLiveEvidence bool,
	hasInstances bool,
	hasDeploymentSources bool,
	hasConfigEnvironments bool,
) DeploymentTruthTier {
	return sdktruth.ClassifyDeploymentTruthTier(
		hasLiveEvidence,
		hasInstances,
		hasDeploymentSources,
		hasConfigEnvironments,
	)
}

// ParseDeploymentTruthTier aliases sdktruth.ParseDeploymentTruthTier for core
// callers.
var ParseDeploymentTruthTier = sdktruth.ParseDeploymentTruthTier
