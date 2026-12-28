// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package write

import "context"

// GraphQueryRunner executes read-only graph queries for reducer lookups.
type GraphQueryRunner interface {
	Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
}
