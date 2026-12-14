// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declarative

import (
	"context"
	"fmt"
	"log/slog"

	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// Skip reasons logged on auth.declarative.disable_skipped. Bounded values so
// operators can group the line.
const (
	disableSkipNotFound = "not_found"
	disableSkipInactive = "already_inactive"
)

// providerActiveStatus is the identity_provider_configs.status value that
// makes a provider appear on the login page.
const providerActiveStatus = "active"

// applyDisables turns off every provider whose entry says enabled: false and
// whose row is currently active (#12793). It runs before any enabled entry
// is validated or written, so a kill switch cannot be held back by a broken
// or incomplete sibling entry: disabling is the fail-safe direction, and
// during an incident the operator may have already unmounted secrets that an
// enabled entry still names. It reads only identity (tenant_id and
// provider_config_id), needs no keyring, and never creates a tenant slot.
func (r *Reconciler) applyDisables(ctx context.Context, disabled []Provider, summary *Summary) error {
	for _, entry := range disabled {
		applied, err := r.disableProvider(ctx, entry)
		if err != nil {
			return fmt.Errorf("provider %q: %w", entry.ProviderConfigID, err)
		}
		if applied {
			summary.Disabled++
			continue
		}
		summary.Skipped++
	}
	return nil
}

// disableProvider disables one declared-off provider and reports whether it
// wrote. A missing row (never created, or tombstoned: the store read hides
// tombstoned rows) and a row that is not active are idempotent no-ops that
// write and audit nothing, which is what keeps a repeat boot with the same
// file silent. The row is matched on (tenant_id, provider_config_id) alone:
// the declared provider_kind is ignored, so a stale kind can never leave an
// active provider standing during an incident (re-enabling it later still
// fails closed on a kind conflict). Audit emission is best-effort, like the
// converge path: the disable has already committed.
func (r *Reconciler) disableProvider(ctx context.Context, entry Provider) (bool, error) {
	detail, found, err := r.Store.GetProviderConfigDetail(ctx, entry.ProviderConfigID, entry.TenantID)
	if err != nil {
		return false, fmt.Errorf("get provider config: %w", err)
	}
	if !found {
		r.logDisableSkipped(ctx, entry, disableSkipNotFound)
		return false, nil
	}
	if detail.Status != providerActiveStatus {
		r.logDisableSkipped(ctx, entry, disableSkipInactive)
		return false, nil
	}
	result, err := r.Store.DisableProviderConfig(ctx, pgstatus.ProviderConfigDisable{
		ProviderConfigID: entry.ProviderConfigID,
		TenantID:         entry.TenantID,
		Now:              r.now(),
	})
	if err != nil {
		return false, fmt.Errorf("disable provider config: %w", err)
	}
	if !result.Found {
		// Tombstoned between the read and the write: the provider is off.
		r.logDisableSkipped(ctx, entry, disableSkipNotFound)
		return false, nil
	}
	r.logInfo(ctx, "declarative provider disabled",
		slog.String("event", "auth.declarative.provider_disabled"),
		slog.String("provider_config_id", entry.ProviderConfigID),
		slog.String("tenant_id", entry.TenantID),
		slog.String("workspace_id", entry.WorkspaceID))
	r.auditOutcome(ctx, desiredProvider{
		providerConfigID: entry.ProviderConfigID,
		tenantID:         entry.TenantID,
		workspaceID:      entry.WorkspaceID,
	}, outcomeDisabled, 0, 0)
	return true, nil
}

// logDisableSkipped records why an enabled: false entry needed no write.
func (r *Reconciler) logDisableSkipped(ctx context.Context, entry Provider, reason string) {
	r.logInfo(ctx, "declarative provider already disabled or absent; nothing to disable",
		slog.String("event", "auth.declarative.disable_skipped"),
		slog.String("provider_config_id", entry.ProviderConfigID),
		slog.String("tenant_id", entry.TenantID),
		slog.String("reason", reason))
}
