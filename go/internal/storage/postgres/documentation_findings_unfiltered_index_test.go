// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
)

func documentationFindingIndexKeysForTest(definition string) string {
	normalized := strings.ToLower(strings.Join(strings.Fields(definition), " "))
	marker := " on fact_records ("
	start := strings.Index(normalized, marker)
	if start < 0 {
		return normalized
	}
	remaining := normalized[start+len(marker):]
	end := strings.Index(remaining, ") where ")
	if end < 0 {
		return remaining
	}
	return remaining[:end]
}
