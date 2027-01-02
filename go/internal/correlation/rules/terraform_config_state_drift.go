// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rules

import (
	tfdrift "github.com/eshu-hq/eshu/go/internal/contract/drift/tf"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

// TerraformConfigStateDriftPackName aliases the Layer 0 rule-pack identifier.
const TerraformConfigStateDriftPackName = tfdrift.TerraformConfigStateDriftPackName

// Drift rule names referenced by the reducer handler and telemetry tests.
const (
	TerraformConfigStateDriftRuleExtractAddressKey    = "extract-resource-address-key"
	TerraformConfigStateDriftRuleMatchConfigToState   = "match-config-against-state"
	TerraformConfigStateDriftRuleDeriveDriftKind      = "derive-drift-classification"
	TerraformConfigStateDriftRuleAdmitDriftEvidence   = "admit-drift-evidence"
	TerraformConfigStateDriftRuleExplainDriftDecision = "explain-drift-classification"
)

// TerraformConfigStateDriftRulePack loads the embedded correlation-pack/v1
// YAML pack for Terraform config-vs-state drift evaluation.
func TerraformConfigStateDriftRulePack() pack.Pack {
	return mustLoadPack(TerraformConfigStateDriftPackName)
}
