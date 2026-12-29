// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import "github.com/eshu-hq/eshu/go/internal/workflow"

// Per-source reducer backpressure env contract aliases.
const (
	SourceBackpressureEngageAgeEnv     = workflow.SourceBackpressureEngageAgeEnv
	SourceBackpressureReleaseAgeEnv    = workflow.SourceBackpressureReleaseAgeEnv
	SourceBackpressureDepthFloorEnv    = workflow.SourceBackpressureDepthFloorEnv
	SourceBackpressureGrantDelayEnv    = workflow.SourceBackpressureGrantDelayEnv
	SourceBackpressureMaxEngagementEnv = workflow.SourceBackpressureMaxEngagementEnv
	SourceBackpressureSignalCacheEnv   = workflow.SourceBackpressureSignalCacheEnv
)

// LoadSourceBackpressureConfig aliases workflow.LoadSourceBackpressureConfig.
var LoadSourceBackpressureConfig = workflow.LoadSourceBackpressureConfig
