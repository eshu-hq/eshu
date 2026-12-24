// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import sdkcloud "github.com/eshu-hq/eshu-sdk/runtimecontract/status/cloud"

// AWSFreshnessJSON aliases sdkcloud.AWSFreshnessJSON for core callers.
type AWSFreshnessJSON = sdkcloud.AWSFreshnessJSON

// AWSFreshnessSnapshot aliases sdkcloud.AWSFreshnessSnapshot for core callers.
type AWSFreshnessSnapshot = sdkcloud.AWSFreshnessSnapshot

// AWSScanJSON aliases sdkcloud.AWSScanJSON for core callers.
type AWSScanJSON = sdkcloud.AWSScanJSON

// AWSScanStatus aliases sdkcloud.AWSScanStatus for core callers.
type AWSScanStatus = sdkcloud.AWSScanStatus

// Variables and functions aliasing sdkcloud for core callers.
var (
	AWSFreshnessJSONFrom      = sdkcloud.AWSFreshnessJSONFrom
	AWSScansJSON              = sdkcloud.AWSScansJSON
	CloneAWSFreshnessSnapshot = sdkcloud.CloneAWSFreshnessSnapshot
	CloneAWSScanStatuses      = sdkcloud.CloneAWSScanStatuses
	RenderAWSFreshnessLines   = sdkcloud.RenderAWSFreshnessLines
	RenderAWSScanLines        = sdkcloud.RenderAWSScanLines
)
