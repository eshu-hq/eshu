// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudinventory

import "slices"

// AllowlistedCloudResourceAttributeKeys returns a sorted slice of every
// allowlisted non-secret cloud resource attribute key for tests.
func AllowlistedCloudResourceAttributeKeys() []string {
	keys := make([]string, 0, len(allowlistedCloudResourceAttributeKeys))
	for key := range allowlistedCloudResourceAttributeKeys {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
