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

// Variables and functions aliasing sdktruth for core callers.
var (
	AllDeploymentTruthTiers     = sdktruth.AllDeploymentTruthTiers
	ClassifyDeploymentTruthTier = sdktruth.ClassifyDeploymentTruthTier
	ParseDeploymentTruthTier    = sdktruth.ParseDeploymentTruthTier
)
