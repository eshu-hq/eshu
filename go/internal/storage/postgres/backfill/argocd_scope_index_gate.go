// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import "context"

// MaintenanceGate is the shared reducer maintenance admission gate
// (maintgate.Gate) as consumed by the ArgoCD scope-index maintainer.
// Nil means ungated. Acquire returns a nil release on every pause or
// error (the gate has already released its slot).
type MaintenanceGate interface {
	Acquire(ctx context.Context, loopName string) (release func(), pausedReason string, err error)
}

// runGatedOnce acquires the gate for one pass and releases the slot when
// the pass ends; a paused pass returns a zero report and no error.
func (m *ArgoCDManifestScopeIndexMaintainer) runGatedOnce(ctx context.Context) (ArgoCDManifestScopeIndexMaintenanceReport, error) {
	if m.Gate == nil {
		return m.RunOnce(ctx)
	}
	release, reason, err := m.Gate.Acquire(ctx, "argocd_manifest_scope_index")
	if err != nil {
		if ctx.Err() != nil {
			return ArgoCDManifestScopeIndexMaintenanceReport{}, ctx.Err()
		}
		return ArgoCDManifestScopeIndexMaintenanceReport{}, nil
	}
	if reason != "" {
		return ArgoCDManifestScopeIndexMaintenanceReport{}, nil
	}
	defer release()
	return m.RunOnce(ctx)
}
