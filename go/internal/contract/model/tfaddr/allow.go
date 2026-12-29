// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfaddr

import (
	"strings"

	tfstatev1 "github.com/eshu-hq/eshu-sdk/factschema/terraformstate/v1"
)

const dataSourceTypePrefix = "data."

// AllowlistFor returns the ordered allowlist for one managed Terraform
// resource type by delegating to the contracts-owned drift allowlist
// (terraformstate/v1.DriftAllowlistFor).
//
// terraformstate/v1.DriftAllowlistFor carries 14 managed resource types
// (consumed by both eshu-collector-terraform-state and tfconfigstate.Classify,
// which compares managed terraform_resources config rows against state rows)
// plus 1 data-source entry ("data.aws_lb_target_group") consumed exclusively
// by eshu-collector-terraform-state (mode == "data") for cross-stack state
// correlation (#12307). Because tfconfigstate.Classify does not load
// terraform_data_sources, AllowlistFor returns nil for any "data."-prefixed
// key and attribute_drift fires only on the 14 managed resource types. Returns
// nil when the type has no allowlist entry.
func AllowlistFor(resourceType string) []string {
	if strings.HasPrefix(resourceType, dataSourceTypePrefix) {
		return nil
	}
	return tfstatev1.DriftAllowlistFor(resourceType)
}
