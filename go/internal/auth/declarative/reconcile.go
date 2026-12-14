// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declarative

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// providerOutcome classifies what convergeProvider did to one provider.
type providerOutcome int

const (
	outcomeUnchanged providerOutcome = iota
	outcomeCreated
	outcomeUpdated
)

// mappingListPageSize bounds one ListAdminIdPGroupMappingsPage call while
// diffing stale mappings.
const mappingListPageSize = 500

// convergeProvider brings one provider row to the desired revision and
// leaves it active. The flow never opens a sealed secret: convergence is
// decided by comparing the stored active revision id with the desired
// deterministic revision id, which already hashes the configuration,
// secret, and branding inputs.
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
		if detail.DisplayLabel != desired.displayLabel || detail.BrandPreset != desired.brandPreset {
			// Branding lives on the provider row, and every write path
			// that changes it also creates a new revision, so drift under
			// a converged revision means out-of-band database edits. The
			// login-relevant revision content is already correct; surface
			// the drift and leave the row alone instead of failing boot.
			r.logWarn(ctx, "declarative provider branding drifted under converged revision; leaving stored branding in place",
				slog.String("event", "auth.declarative.branding_drift"),
				slog.String("provider_config_id", desired.providerConfigID),
				slog.String("tenant_id", desired.tenantID))
		}
		if detail.Status == "active" {
			return outcomeUnchanged, nil
		}
		if err := r.enableProvider(ctx, desired); err != nil {
			return outcomeUnchanged, err
		}
		return outcomeUpdated, nil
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
			return outcomeUnchanged, nil
		}
	}
	if err := r.updateProvider(ctx, desired); err != nil {
		// A concurrent replica applying the same change can make this
		// write lose the revision-insert race. One convergence re-read
		// distinguishes that benign outcome from a real failure.
		detail, found, gerr := r.Store.GetProviderConfigDetail(ctx, desired.providerConfigID, desired.tenantID)
		if gerr == nil && found && detail.ActiveRevisionID == desired.revisionID {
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
	if err := r.enableProvider(ctx, desired); err != nil {
		return outcomeUnchanged, err
	}
	return outcomeUpdated, nil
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
// otherwise.
func (r *Reconciler) updateProvider(ctx context.Context, desired desiredProvider) error {
	revisions, err := r.Store.ListProviderConfigRevisions(ctx, desired.providerConfigID, desired.tenantID)
	if err != nil {
		return fmt.Errorf("list provider config revisions: %w", err)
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
				return fmt.Errorf("revert provider config: %w", err)
			}
			if !result.Found {
				return fmt.Errorf("revert provider config: %w", pgstatus.ErrProviderConfigNotFound)
			}
			return nil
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
		return fmt.Errorf("update provider config: %w", err)
	}
	if !result.Found {
		return fmt.Errorf("update provider config: %w", pgstatus.ErrProviderConfigNotFound)
	}
	return nil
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
// creates every desired mapping (idempotently, stamped with the
// declarative source) and tombstones active mappings for the same
// provider that the file no longer declares. For a declared provider the
// file is authoritative for mappings, including ones an admin added
// through the Admin UI; mappings of undeclared providers are never
// touched. It returns the numbers created and deleted by this run.
func (r *Reconciler) syncMappings(ctx context.Context, desired desiredProvider) (int, int, error) {
	created := 0
	for _, mapping := range desired.mappings {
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
		if result.Created {
			created++
		}
	}

	desiredRefs := make(map[string]struct{}, len(desired.mappings))
	for _, mapping := range desired.mappings {
		desiredRefs[mapping.ref] = struct{}{}
	}
	deleted := 0
	afterRef := ""
	for {
		page, err := r.Store.ListAdminIdPGroupMappingsPage(ctx, desired.tenantID, desired.workspaceID, afterRef, mappingListPageSize)
		if err != nil {
			return created, deleted, fmt.Errorf("list group role mappings: %w", err)
		}
		for _, item := range page {
			afterRef = item.MappingRef
			if item.ProviderConfigID != desired.providerConfigID || item.Status != "active" {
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
		if len(page) < mappingListPageSize {
			break
		}
	}
	return created, deleted, nil
}

// auditOutcome records one governance audit event for a provider this run
// created or changed. Unchanged providers emit nothing, so a steady-state
// restart leaves no audit noise. Emission is best-effort: an audit append
// failure is logged, never allowed to fail startup after the provider has
// already converged. The event carries ids and counts only, never secrets
// or raw group names.
func (r *Reconciler) auditOutcome(ctx context.Context, desired desiredProvider, outcome providerOutcome) {
	if r.Audit == nil || outcome == outcomeUnchanged {
		return
	}
	reason := ReasonProviderUpdated
	if outcome == outcomeCreated {
		reason = ReasonProviderCreated
	}
	err := r.Audit.Append(ctx, []governanceaudit.Event{{
		Type:          governanceaudit.EventTypeIDPConfigChange,
		ActorClass:    governanceaudit.ActorClassSystem,
		ScopeClass:    governanceaudit.ScopeClassAdmin,
		Decision:      governanceaudit.DecisionAllowed,
		ReasonCode:    reason,
		CorrelationID: "provider:" + desired.providerConfigID,
		OccurredAt:    r.now(),
		TenantID:      desired.tenantID,
		WorkspaceID:   desired.workspaceID,
	}})
	if err != nil {
		r.logWarn(ctx, "declarative provider audit append failed",
			slog.String("event", "auth.declarative.audit_failed"),
			slog.String("provider_config_id", desired.providerConfigID),
			slog.String("error", err.Error()))
	}
}
