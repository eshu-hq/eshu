// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfigstate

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
// nil when the type has no allowlist entry. Use AllowlistResourceTypes to
// enumerate covered managed resource types.
func AllowlistFor(resourceType string) []string {
	if strings.HasPrefix(resourceType, dataSourceTypePrefix) {
		return nil
	}
	return tfstatev1.DriftAllowlistFor(resourceType)
}

// AllowlistResourceTypes returns the sorted list of managed Terraform resource
// types covered by this classifier's attribute_drift surface by filtering
// "data."-prefixed entries out of the contracts-owned attribute allowlist
// (terraformstate/v1.DriftAllowlistResourceTypes). Useful for telemetry
// cardinality assertions and documentation pages that enumerate supported
// config-vs-state drift surfaces.
func AllowlistResourceTypes() []string {
	all := tfstatev1.DriftAllowlistResourceTypes()
	managed := make([]string, 0, len(all))
	for _, rt := range all {
		if strings.HasPrefix(rt, dataSourceTypePrefix) {
			continue
		}
		managed = append(managed, rt)
	}
	return managed
}
