// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package page

import queryfields "github.com/eshu-hq/eshu/go/internal/query/fields"

// Collection names the array of data that the response's offset addresses. It
// reports false unless the response is offset paged and that array is provable:
// it must be the only array of objects whose length equals the response's count
// and pagination.returned, or, when neither is present, the only non-empty
// array at all. It must hold at least two rows.
func Collection(data map[string]any) (string, bool) {
	if !offsetPaged(data) {
		return "", false
	}
	witnesses := rowCountWitnesses(data)
	var matches []string
	for key, value := range data {
		rows, ok := value.([]any)
		if !ok || len(rows) == 0 {
			continue
		}
		if len(witnesses) > 0 && (!objectRows(rows) || !allEqual(witnesses, len(rows))) {
			continue
		}
		matches = append(matches, key)
	}
	if len(matches) != 1 || !queryfields.IsCollectionKey(matches[0]) {
		return "", false
	}
	rows := data[matches[0]].([]any)
	if len(rows) < 2 || !objectRows(rows) {
		return "", false
	}
	return matches[0], true
}

// offsetPaged reports whether data is continued by offset: a pagination block
// in offset mode, or numeric offset and limit, and no cursor other than an
// object that carries only an offset.
func offsetPaged(data map[string]any) bool {
	if _, walk := data["rank_walk"]; walk {
		return false
	}
	switch cursor := data["next_cursor"].(type) {
	case nil:
	case string:
		if cursor != "" {
			return false
		}
	case map[string]any:
		if _, ok := cursor["offset"]; !ok || len(cursor) != 1 {
			return false
		}
	default:
		return false
	}
	pagination, _ := data["pagination"].(map[string]any)
	if mode, ok := pagination["mode"].(string); ok && mode != "" {
		return mode == "offset"
	}
	_, hasOffset := data["offset"].(float64)
	_, hasLimit := data["limit"].(float64)
	return hasOffset && hasLimit
}

// rowCountWitnesses returns the response's own statements of how many rows the
// page holds.
func rowCountWitnesses(data map[string]any) []int {
	var out []int
	if count, ok := data["count"].(float64); ok {
		out = append(out, int(count))
	}
	if pagination, ok := data["pagination"].(map[string]any); ok {
		if returned, ok := pagination["returned"].(float64); ok {
			out = append(out, int(returned))
		}
	}
	return out
}

func allEqual(values []int, want int) bool {
	for _, value := range values {
		if value != want {
			return false
		}
	}
	return true
}

func objectRows(rows []any) bool {
	for _, row := range rows {
		if _, ok := row.(map[string]any); !ok {
			return false
		}
	}
	return true
}
