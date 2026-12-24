// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scope

import sdkscope "github.com/eshu-hq/eshu-sdk/runtimecontract/scope"

// Variables and functions aliasing sdkscope for core callers.
var (
	NewTerraformStateSnapshotGeneration = sdkscope.NewTerraformStateSnapshotGeneration
	NewTerraformStateSnapshotScope      = sdkscope.NewTerraformStateSnapshotScope
)
