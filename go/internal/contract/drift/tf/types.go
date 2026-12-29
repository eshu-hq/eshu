// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tf

import "github.com/eshu-hq/eshu/go/internal/contract/model/tfaddr"

// TerraformConfigStateDriftPackName is the stable rule-pack identifier for
// Terraform config-vs-state drift correlation.
const TerraformConfigStateDriftPackName = "terraform_config_state_drift"

// ResourceRow aliases the canonical Layer 0 Terraform config/state/prior
// resource row in contract/model/tfaddr.
type ResourceRow = tfaddr.ResourceRow

// AddressedRow couples a Terraform resource address with the optional config,
// state, and prior-state views the classifier needs.
type AddressedRow struct {
	Address      string
	ResourceType string
	Config       *ResourceRow
	State        *ResourceRow
	Prior        *ResourceRow
}
