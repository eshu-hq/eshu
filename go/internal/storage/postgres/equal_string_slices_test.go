// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import "slices"

func equalStringSlices(a, b []string) bool {
	return slices.Equal(a, b)
}
