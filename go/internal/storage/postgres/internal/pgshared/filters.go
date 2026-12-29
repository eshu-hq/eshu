// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"slices"
	"strings"
)

// CleanStringFilterValues trims each value, drops blanks, deduplicates, and
// sorts the result, so a caller-supplied filter list becomes a canonical
// set before it is bound into a query. The result is never nil.
func CleanStringFilterValues(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		cleaned = append(cleaned, value)
	}
	slices.Sort(cleaned)
	return cleaned
}
