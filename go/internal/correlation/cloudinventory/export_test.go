// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudinventory

import (
	"slices"

	cloudinvcontract "github.com/eshu-hq/eshu/go/internal/contract/cloud/inventory"
)

// AllowlistedCloudResourceAttributeKeys returns a sorted slice of every
// allowlisted non-secret cloud resource attribute key for tests.
func AllowlistedCloudResourceAttributeKeys() []string {
	raw := cloudinvcontract.AllowlistedCloudResourceAttributeKeys()
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
