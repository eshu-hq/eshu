// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rules

import "github.com/eshu-hq/eshu/go/internal/correlation/pack"

// AWSCloudRuntimeDriftPackName is the stable rule-pack identifier for the
// first AWS cloud-runtime drift slice.
const AWSCloudRuntimeDriftPackName = "aws_cloud_runtime_drift"

// AWS cloud-runtime drift rule names referenced by telemetry and tests.
const (
	AWSCloudRuntimeDriftRuleExtractARNKey   = "extract-arn-key"
	AWSCloudRuntimeDriftRuleMatchCloudState = "match-cloud-state-config-by-arn"
	AWSCloudRuntimeDriftRuleDeriveFinding   = "derive-cloud-runtime-finding"
	AWSCloudRuntimeDriftRuleAdmitFinding    = "admit-cloud-runtime-finding"
	AWSCloudRuntimeDriftRuleExplainFinding  = "explain-cloud-runtime-finding"
)

// AWSCloudRuntimeDriftRulePack loads the embedded correlation-pack/v1 YAML
// pack for joining AWS runtime observations with Terraform state and config by
// ARN.
func AWSCloudRuntimeDriftRulePack() pack.Pack {
	return mustLoadPack(AWSCloudRuntimeDriftPackName)
}
