// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rules

// AWSCloudRuntimeDriftPackName is the stable domain/metric pack identifier for
// the AWS cloud-runtime drift slice. AWS candidates evaluate through the
// unified MultiCloudRuntimeDriftRulePack (#13821) while preserving this pack
// label on existing AWS metrics, logs, and candidate kinds.
const AWSCloudRuntimeDriftPackName = "aws_cloud_runtime_drift"

// AWSCloudRuntimeDriftRuleAdmitFinding is the admit rule name shared across the
// unified multi_cloud_runtime_drift pack and existing AWS telemetry labels.
const AWSCloudRuntimeDriftRuleAdmitFinding = "admit-cloud-runtime-finding"
