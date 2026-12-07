// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfigstate

import tfstatev1 "github.com/eshu-hq/eshu-sdk/factschema/terraformstate/v1"

// AllowlistFor returns the ordered allowlist for one resource type by
// delegating to the contracts-owned drift allowlist
// (terraformstate/v1.DriftAllowlistFor). Returns nil when the type has no
// allowlist entry — attribute_drift cannot fire for such resources in v1.
// Use AllowlistResourceTypes to enumerate covered types.
func AllowlistFor(resourceType string) []string {
	return tfstatev1.DriftAllowlistFor(resourceType)
}

// AllowlistResourceTypes returns the sorted list of resource types covered by
// the contracts-owned attribute allowlist
// (terraformstate/v1.DriftAllowlistResourceTypes). Useful for telemetry
// cardinality assertions and documentation pages that enumerate supported
// drift surfaces.
func AllowlistResourceTypes() []string {
	return tfstatev1.DriftAllowlistResourceTypes()
}
