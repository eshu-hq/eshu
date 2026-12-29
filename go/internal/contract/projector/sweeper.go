// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import "context"

// PendingConfigStateDriftScope names one state_snapshot:* scope with an active
// generation that the catch-up sweeper re-enqueues for config_state_drift.
type PendingConfigStateDriftScope struct {
	ScopeID      string
	GenerationID string
}

// ActiveStateSnapshotScopeLister lists active state_snapshot:* scopes using
// keyset pagination.
type ActiveStateSnapshotScopeLister interface {
	ListActiveStateSnapshotScopes(ctx context.Context, afterScopeID string, limit int) ([]PendingConfigStateDriftScope, error)
}

// PendingRepoReopenDrainCounts reports one pending repo reopen drain pass.
type PendingRepoReopenDrainCounts struct {
	Claimed    int
	Recovered  int
	Failed     int
	Superseded int
}

// PendingRepoReopenDrainer drains due config_state_drift_repo_reopen_pending
// rows.
type PendingRepoReopenDrainer interface {
	DrainPendingRepoReopens(ctx context.Context, limit int) (PendingRepoReopenDrainCounts, error)
}

// PendingSearchDocumentScope is one repository scope whose active generation
// has no curated search-document projection yet.
type PendingSearchDocumentScope struct {
	ScopeID      string
	GenerationID string
	SourceSystem string
}

// PendingSearchDocumentLister lists repository scopes whose active generation
// still needs a curated search-document projection.
type PendingSearchDocumentLister interface {
	ListPendingSearchDocumentScopes(ctx context.Context, limit int) ([]PendingSearchDocumentScope, error)
}
