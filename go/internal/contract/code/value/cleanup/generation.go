// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cleanup

import "context"

// CurrentGeneration identifies one current source generation whose
// reducer-owned value-flow evidence may have stale graph rows from older
// generations.
type CurrentGeneration struct {
	ScopeID      string
	GenerationID string
}

// CurrentGenerationReader lists active repository-scope generations for
// bounded stale value-flow evidence cleanup.
type CurrentGenerationReader interface {
	ListCurrentCodeValueFlowGenerations(
		ctx context.Context,
		afterScopeID string,
		limit int,
	) ([]CurrentGeneration, error)
}
