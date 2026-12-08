// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

// BuildListQueryForTest exposes buildListQuery to external config_test live
// EXPLAIN proofs so plans are captured from the exact production SQL builder.
func BuildListQueryForTest(filter Filter) (string, []any) {
	return buildListQuery(filter, NormalizeLimit(filter.Limit))
}
