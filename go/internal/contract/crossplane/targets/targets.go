// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targets

import "context"

// CompositionTargetKey identifies one Crossplane composite resource type
// (composite_group, composite_kind) referenced by a CrossplaneComposition in a
// scope.
type CompositionTargetKey struct {
	CompositeGroup string
	CompositeKind  string
}

// CompositionTargetStore persists per-scope CrossplaneComposition target keys
// and their confirmed XRD UIDs so cross-scope XRD sweeps re-drive Composition
// scopes when their target XRD lands, moves, changes UID, or becomes ambiguous.
type CompositionTargetStore interface {
	ReplaceScopeTargets(ctx context.Context, scopeID, generationID string, targets []CompositionTargetKey) (hasNewKey bool, err error)
	UpdateConfirmedXRD(ctx context.Context, scopeID, generationID string, key CompositionTargetKey, confirmedXRDUID string) error
}
