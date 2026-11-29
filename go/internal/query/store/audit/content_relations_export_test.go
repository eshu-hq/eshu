// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import (
	"maps"
	"slices"
)

// ContentStoreRelations returns, sorted, the content relations a CTE may not
// shadow, so the external tests can compare the list with the schema.
func ContentStoreRelations() []string {
	return slices.Sorted(maps.Keys(contentStoreRelations))
}
