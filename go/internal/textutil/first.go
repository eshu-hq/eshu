// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package textutil

import "strings"

// FirstNonEmpty returns the trimmed text of the first value that contains
// non-whitespace characters, or "" when every value is blank.
func FirstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
