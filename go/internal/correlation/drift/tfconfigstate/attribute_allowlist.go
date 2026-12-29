// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfigstate

import (
	"strings"

	tfstatev1 "github.com/eshu-hq/eshu-sdk/factschema/terraformstate/v1"
	"github.com/eshu-hq/eshu/go/internal/contract/model/tfaddr"
)

const dataSourceTypePrefix = "data."

// AllowlistFor returns the ordered allowlist for one managed Terraform
// resource type. It delegates to tfaddr.AllowlistFor, the single source of
// truth; attribute_drift fires only on the managed resource types it
// covers, never on "data."-prefixed keys.
func AllowlistFor(resourceType string) []string {
	return tfaddr.AllowlistFor(resourceType)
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
