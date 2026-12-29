// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfigstate

import (
	"github.com/eshu-hq/eshu/go/internal/contract/model/tfaddr"
)

// AllowlistFor returns the ordered allowlist for one managed Terraform
// resource type. It delegates to tfaddr.AllowlistFor, the single source of
// truth; attribute_drift fires only on the managed resource types it
// covers, never on "data."-prefixed keys.
func AllowlistFor(resourceType string) []string {
	return tfaddr.AllowlistFor(resourceType)
}

// AllowlistResourceTypes returns the sorted list of managed Terraform
// resource types covered by this classifier's attribute_drift surface. It
// delegates to tfaddr.AllowlistResourceTypes, the single source of truth.
func AllowlistResourceTypes() []string {
	return tfaddr.AllowlistResourceTypes()
}
