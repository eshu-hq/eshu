// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declarative

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/governanceaudit"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// providerOutcome classifies what convergeProvider did to one provider.
type providerOutcome int

const (
	outcomeUnchanged providerOutcome = iota
	outcomeCreated
	outcomeUpdated
	// outcomeDisabled is produced by disableProvider, never by
	// convergeProvider; it exists so auditOutcome has one switch over every
	// provider-level outcome.
	outcomeDisabled
)

// mappingListPageSize bounds one ListAdminIdPGroupMappingsPage call while
// diffing stale mappings.
const mappingListPageSize = 500

// convergeProvider brings one provider row to the desired revision and
// leaves it active. The flow never opens a sealed secret: revision
// convergence is decided by comparing the stored active revision id
// with the desired deterministic revision id, which MACs the
// configuration and secret. Branding is not part of the revision id; it
// is converged separately on the provider row, because
// RevertProviderConfig never writes branding columns.
//
// Boot-time enable deliberately runs no live IdP connection probe (the
// Admin API's test-connection gate protects interactive edits). The
// operator's declarative file is the tested intent, a cluster bring-up
// must not depend on IdP reachability, and login still fails closed
// against a wrong issuer or secret at sign-in time.
func (r *Reconciler) convergeProvider(ctx context.Context, desired desiredProvider) (providerOutcome, error) {
	detail, found, err := r.Store.GetProviderConfigDetail(ctx, desired.providerConfigID, desired.tenantID)
	if err != nil {
		return outcomeUnchanged, fmt.Errorf("get provider config: %w", err)
	}
	if found && detail.ProviderKind != desired.kind {
		return outcomeUnchanged, fmt.Errorf("%w: provider %q in tenant %q is %q, declarative file declares %q; delete or rename one of them",
			ErrProviderKindConflict, desired.providerConfigID, desired.tenantID, detail.ProviderKind, desired.kind)
	}
	if found && detail.ActiveRevisionID == desired.revisionID {
		changed := false
		if detail.DisplayLabel != desired.displayLabel || detail.BrandPreset != desired.brandPreset {
			// Branding drift under a converged revision (Admin UI edit,
			// or a branding-only flip in the file): the declarative file
			// is authoritative, so write the declared branding back.
			brandingChanged, err := r.convergeBranding(ctx, desired)
			if err != nil {
				return outcomeUnchanged, err
			}
			changed = brandingChanged
		}
		if detail.Status != "active" {
			if err := r.enableProvider(ctx, desired); err != nil {
				return outcomeUnchanged, err
			}
			changed = true
		}
		if changed {
			return outcomeUpdated, nil
		}
		return outcomeUnchanged, nil
	}
	if !found {
		created, err := r.createProvider(ctx, desired)
		if err == nil && created {
			if err := r.enableProvider(ctx, desired); err != nil {
				return outcomeUnchanged, err
			}
			return outcomeCreated, nil
		}
		if err != nil && !errors.Is(err, pgstatus.ErrProviderConfigDuplicateKey) {
			return outcomeUnchanged, err
		}
		// Duplicate tenant/kind/key: either a concurrent replica created
		// this same provider between the read and the insert, or another
		// provider_config_id already owns this identity key. Re-read by id
		// to tell the two apart.
		detail, found, err = r.Store.GetProviderConfigDetail(ctx, desired.providerConfigID, desired.tenantID)
		if err != nil {
			return outcomeUnchanged, fmt.Errorf("get provider config after duplicate key: %w", err)
		}
		if !found {
			return outcomeUnchanged, fmt.Errorf("create provider config: %w: another provider_config_id already owns this provider identity in tenant %q",
				pgstatus.ErrProviderConfigDuplicateKey, desired.tenantID)
		}
		if detail.ProviderKind != desired.kind {
			return outcomeUnchanged, fmt.Errorf("%w: provider %q in tenant %q is %q, declarative file declares %q; delete or rename one of them",
				ErrProviderKindConflict, desired.providerConfigID, desired.tenantID, detail.ProviderKind, desired.kind)
		}
		if detail.ActiveRevisionID == desired.revisionID && detail.Status == "active" {
			if detail.DisplayLabel != desired.displayLabel || detail.BrandPreset != desired.brandPreset {
				if _, err := r.convergeBranding(ctx, desired); err != nil {
					return outcomeUnchanged, err
				}
				return outcomeUpdated, nil
			}
			return outcomeUnchanged, nil
		}
	}
	brandingWritten, err := r.updateProvider(ctx, desired)
	if err != nil {
		// A concurrent replica applying the same change can make this
		// write lose the revision-insert race. One convergence re-read
		// distinguishes that benign outcome from a real failure.
		detail, found, gerr := r.Store.GetProviderConfigDetail(ctx, desired.providerConfigID, desired.tenantID)
		if gerr == nil && found && detail.ActiveRevisionID == desired.revisionID {
			if detail.DisplayLabel != desired.displayLabel || detail.BrandPreset != desired.brandPreset {
				if _, err := r.convergeBranding(ctx, desired); err != nil {
					return outcomeUnchanged, err
				}
			}
			if detail.Status == "active" {
				return outcomeUpdated, nil
			}
			if err := r.enableProvider(ctx, desired); err != nil {
				return outcomeUnchanged, err
			}
			return outcomeUpdated, nil
		}
		return outcomeUnchanged, err
	}
	if !brandingWritten {
		// Revert path: RevertProviderConfig never writes branding, so a
		// flip back (A -> B -> A) must restore the declared branding
		// explicitly or the row keeps B forever.
		if _, err := r.convergeBranding(ctx, desired); err != nil {
			return outcomeUnchanged, err
		}
	}
	if err := r.enableProvider(ctx, desired); err != nil {
		return outcomeUnchanged, err
	}
	return outcomeUpdated, nil
}

// convergeBranding writes the declared display label and brand preset to
// the provider row and reports whether the stored branding changed. The
// store compares under its row lock, so calling this when branding is
// already correct writes nothing.
func (r *Reconciler) convergeBranding(ctx context.Context, desired desiredProvider) (bool, error) {
	result, err := r.Store.UpdateProviderConfigBranding(ctx, pgstatus.ProviderConfigBrandingUpdate{
		ProviderConfigID: desired.providerConfigID,
		TenantID:         desired.tenantID,
		DisplayLabel:     desired.displayLabel,
		BrandPreset:      desired.brandPreset,
	})
	if err != nil {
		return false, fmt.Errorf("update provider branding: %w", err)
	}
	if !result.Found {
		return false, fmt.Errorf("update provider branding: %w", pgstatus.ErrProviderConfigNotFound)
	}
	return result.Changed, nil
}

// createProvider inserts the provider and its first revision. It reports
// created=false only when the store found the row already present through
// the duplicate-key path, which convergeProvider handles by re-reading.
func (r *Reconciler) createProvider(ctx context.Context, desired desiredProvider) (bool, error) {
	_, err := r.Store.CreateProviderConfig(ctx, pgstatus.ProviderConfigCreate{
		ProviderConfigID:  desired.providerConfigID,
		TenantID:          desired.tenantID,
		ProviderKind:      desired.kind,
		ProviderKeyHash:   desired.keyHash,
		IssuerHash:        desired.issuerHash,
		ClientIDHash:      desired.clientIDHash,
		MetadataURLHash:   desired.metadataURLHash,
		EntityIDHash:      desired.entityIDHash,
		RevisionID:        desired.revisionID,
		Configuration:     desired.configurationJSON,
		ConfigurationHash: desired.configurationHash(),
		MetadataHash:      desired.metadataHash(),
		PlaintextSecret:   desired.secretJSON,
		DisplayLabel:      desired.displayLabel,
		BrandPreset:       desired.brandPreset,
		Now:               r.now(),
	})
	if err != nil {
		return false, fmt.Errorf("create provider config: %w", err)
	}
	return true, nil
}

// updateProvider moves an existing provider to the desired revision,
// reactivating the existing revision row when this exact desired state was
// stored before (secret flipped back) and inserting a new revision
// otherwise. brandingWritten is true only on the new-revision path, whose
// UpdateProviderConfig carries branding in the same transaction; the
// revert path reports false so the caller converges branding explicitly.
func (r *Reconciler) updateProvider(ctx context.Context, desired desiredProvider) (bool, error) {
	revisions, err := r.Store.ListProviderConfigRevisions(ctx, desired.providerConfigID, desired.tenantID)
	if err != nil {
		return false, fmt.Errorf("list provider config revisions: %w", err)
	}
	for _, revision := range revisions {
		if revision.RevisionID == desired.revisionID {
			result, err := r.Store.RevertProviderConfig(ctx, pgstatus.ProviderConfigRevert{
				ProviderConfigID: desired.providerConfigID,
				TenantID:         desired.tenantID,
				TargetRevisionID: desired.revisionID,
				Now:              r.now(),
			})
			if err != nil {
				return false, fmt.Errorf("revert provider config: %w", err)
			}
			if !result.Found {
				return false, fmt.Errorf("revert provider config: %w", pgstatus.ErrProviderConfigNotFound)
			}
			return false, nil
		}
	}
	result, err := r.Store.UpdateProviderConfig(ctx, pgstatus.ProviderConfigUpdate{
		ProviderConfigID:  desired.providerConfigID,
		TenantID:          desired.tenantID,
		ProviderKind:      desired.kind,
		RevisionID:        desired.revisionID,
		Configuration:     desired.configurationJSON,
		ConfigurationHash: desired.configurationHash(),
		MetadataHash:      desired.metadataHash(),
		PlaintextSecret:   desired.secretJSON,
		DisplayLabel:      &desired.displayLabel,
		BrandPreset:       &desired.brandPreset,
		Now:               r.now(),
	})
	if err != nil {
		return false, fmt.Errorf("update provider config: %w", err)
	}
	if !result.Found {
		return false, fmt.Errorf("update provider config: %w", pgstatus.ErrProviderConfigNotFound)
	}
	return true, nil
}

// enableProvider activates the desired revision under the store's
// compare-and-swap guard, so a revision swapped in by a concurrent writer
// surfaces as ErrProviderConfigRevisionChanged instead of being enabled
// untested.
func (r *Reconciler) enableProvider(ctx context.Context, desired desiredProvider) error {
	result, err := r.Store.EnableProviderConfig(ctx, pgstatus.ProviderConfigEnable{
		ProviderConfigID:         desired.providerConfigID,
		TenantID:                 desired.tenantID,
		ExpectedActiveRevisionID: desired.revisionID,
		Now:                      r.now(),
	})
	if err != nil {
		return fmt.Errorf("enable provider config: %w", err)
	}
	if !result.Found {
		return fmt.Errorf("enable provider config: %w", pgstatus.ErrProviderConfigNotFound)
	}
	return nil
}

// syncMappings converges one declared provider's group-role mappings: it
// lists the existing mappings first, creates only the desired mappings
// that are not already active (stamped with the declarative source), and
// tombstones active mappings for the same provider that the file no
// longer declares. An unchanged restart therefore issues zero mapping
// writes, preserving effective_at, updated_at, and any admin-set
// expires_at on rows it did not need to touch — the store's create is an
// upsert that would restamp all three. For a declared provider the file
// is authoritative for mappings, including ones an admin added through
// the Admin UI; mappings of undeclared providers are never touched. It
// returns the numbers created and deleted by this run.
func (r *Reconciler) syncMappings(ctx context.Context, desired desiredProvider) (int, int, error) {
	existing, err := r.listProviderMappings(ctx, desired)
	if err != nil {
		return 0, 0, err
	}
	activeRefs := make(map[string]struct{}, len(existing))
	for _, item := range existing {
		if item.Status == "active" {
			activeRefs[item.MappingRef] = struct{}{}
		}
	}
	created := 0
	for _, mapping := range desired.mappings {
		if _, active := activeRefs[mapping.ref]; active {
			continue
		}
		result, err := r.Store.CreateAdminIdPGroupMapping(ctx, pgstatus.AdminIdPGroupMappingCreate{
			ProviderConfigID:   desired.providerConfigID,
			ExternalGroupHash:  mapping.externalGroupHash,
			TenantID:           desired.tenantID,
			WorkspaceID:        desired.workspaceID,
			RoleID:             mapping.roleID,
			MappingSource:      MappingSourceDeclarative,
			PolicyRevisionHash: policyRevisionHash(desired.tenantID, desired.workspaceID),
			EffectiveAt:        r.now(),
		})
		if err != nil {
			return created, 0, fmt.Errorf("create group role mapping: %w", err)
		}
		if !result.ProviderValid {
			return created, 0, fmt.Errorf("%w: provider %q in tenant %q", ErrProviderNotActive, desired.providerConfigID, desired.tenantID)
		}
		if !result.RoleValid {
			return created, 0, fmt.Errorf("%w: role_id %q in tenant %q (provider %q)", ErrUnknownRole, mapping.roleID, desired.tenantID, desired.providerConfigID)
		}
		// Count every mapping this run made active: fresh inserts and
		// reactivations of tombstoned rows alike (the store's upsert
		// reports Created only for brand-new rows).
		created++
	}

	desiredRefs := make(map[string]struct{}, len(desired.mappings))
	for _, mapping := range desired.mappings {
		desiredRefs[mapping.ref] = struct{}{}
	}
	deleted := 0
	for _, item := range existing {
		if item.Status != "active" {
			continue
		}
		if _, want := desiredRefs[item.MappingRef]; want {
			continue
		}
		result, err := r.Store.DeleteAdminIdPGroupMapping(ctx, pgstatus.AdminIdPGroupMappingDelete{
			MappingRef:  item.MappingRef,
			TenantID:    desired.tenantID,
			WorkspaceID: desired.workspaceID,
			RevokedAt:   r.now(),
		})
		if err != nil {
			return created, deleted, fmt.Errorf("delete stale group role mapping: %w", err)
		}
		if result.Deleted {
			deleted++
		}
	}
	return created, deleted, nil
}

// listProviderMappings pages through the tenant/workspace mapping list
// and returns only this provider's rows.
func (r *Reconciler) listProviderMappings(ctx context.Context, desired desiredProvider) ([]pgstatus.AdminIdPGroupMappingListItem, error) {
	var out []pgstatus.AdminIdPGroupMappingListItem
	afterRef := ""
	for {
		page, err := r.Store.ListAdminIdPGroupMappingsPage(ctx, desired.tenantID, desired.workspaceID, afterRef, mappingListPageSize)
		if err != nil {
			return nil, fmt.Errorf("list group role mappings: %w", err)
		}
		for _, item := range page {
			afterRef = item.MappingRef
			if item.ProviderConfigID == desired.providerConfigID {
				out = append(out, item)
			}
		}
		if len(page) < mappingListPageSize {
			return out, nil
		}
	}
}

// auditOutcome records governance audit events for what this run changed:
// the provider outcome, plus mapping creates and revokes even when the
// provider revision itself was unchanged (a mappings-only file edit is a
// grant change an auditor must see). A fully unchanged provider emits
// nothing, so a steady-state restart leaves no audit noise. Emission is
// best-effort: an audit append failure is logged, never allowed to fail
// startup after the provider has already converged. Events carry ids
// only, never secrets or raw group names.
func (r *Reconciler) auditOutcome(ctx context.Context, desired desiredProvider, outcome providerOutcome, mappingsCreated, mappingsDeleted int) {
	if r.Audit == nil {
		return
	}
	var events []governanceaudit.Event
	appendEvent := func(reason string) {
		events = append(events, governanceaudit.Event{
			Type:          governanceaudit.EventTypeIDPConfigChange,
			ActorClass:    governanceaudit.ActorClassSystem,
			ScopeClass:    governanceaudit.ScopeClassAdmin,
			Decision:      governanceaudit.DecisionAllowed,
			ReasonCode:    reason,
			CorrelationID: "provider:" + desired.providerConfigID,
			OccurredAt:    r.now(),
			TenantID:      desired.tenantID,
			WorkspaceID:   desired.workspaceID,
		})
	}
	switch outcome {
	case outcomeCreated:
		appendEvent(ReasonProviderCreated)
	case outcomeUpdated:
		appendEvent(ReasonProviderUpdated)
	case outcomeDisabled:
		appendEvent(ReasonProviderDisabled)
	case outcomeUnchanged:
		// No provider event; mapping-only changes still audit below.
	}
	if mappingsCreated > 0 {
		appendEvent(ReasonMappingCreated)
	}
	if mappingsDeleted > 0 {
		appendEvent(ReasonMappingRevoked)
	}
	if len(events) == 0 {
		return
	}
	err := r.Audit.Append(ctx, events)
	if err != nil {
		r.logWarn(ctx, "declarative provider audit append failed",
			slog.String("event", "auth.declarative.audit_failed"),
			slog.String("provider_config_id", desired.providerConfigID),
			slog.String("error", err.Error()))
	}
}
