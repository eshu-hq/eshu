// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"context"
	"database/sql"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query"
	adminidentity "github.com/eshu-hq/eshu/go/internal/query/admin/identity"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	auditstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/governance/audit"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func newCoreAdminIdentityReadAdapter(
	rawDB *sql.DB,
	instruments *telemetry.Instruments,
) query.AdminIdentityReadStore {
	if rawDB == nil {
		return nil
	}
	return adminidentity.NewAdminIdentityReadAdmission(
		pgstatus.NewIdentitySubjectStore(InstrumentedDB(rawDB, instruments, "identity_subjects")),
	)
}

// coreAdminGovernanceAuditReader adapts the Postgres governance audit store's
// authorized List and aggregate query.Summary into the tenant-admin audit read
// contract.
type coreAdminGovernanceAuditReader struct {
	store   auditstore.GovernanceAuditReader
	summary query.GovernanceAuditSummaryReader
}

func newCoreAdminGovernanceAuditReaderWithReadStore(
	reader db.Queryer,
	instruments *telemetry.Instruments,
	summary query.GovernanceAuditSummaryReader,
	logger *slog.Logger,
) *coreAdminGovernanceAuditReader {
	if reader == nil {
		return nil
	}
	return &coreAdminGovernanceAuditReader{
		store:   newCoreGovernanceAuditReader(reader, instruments, logger),
		summary: summary,
	}
}

// ListAuditEvents lists authorized audit events for the admin surface.
func (a *coreAdminGovernanceAuditReader) ListAuditEvents(
	ctx context.Context,
	q query.AdminAuditQuery,
) ([]governanceaudit.Event, error) {
	return a.store.List(ctx, auditstore.GovernanceAuditQuery{
		OperatorAuthorized: q.OperatorAuthorized,
		EventType:          governanceaudit.EventType(q.EventType),
		Decision:           governanceaudit.Decision(q.Decision),
		ReasonCode:         q.ReasonCode,
		OccurredAfter:      q.OccurredAfter,
		OccurredBefore:     q.OccurredBefore,
		Limit:              q.Limit,
		Offset:             q.Offset,
		OrderDesc:          q.OrderDesc,
		TenantID:           q.TenantID,
	})
}

// SummarizeAuditEvents aggregates audit counts, preferring the cached
// summary reader when wired.
func (a *coreAdminGovernanceAuditReader) SummarizeAuditEvents(
	ctx context.Context,
) (governanceaudit.Summary, error) {
	if a.summary != nil {
		return a.summary.Summary(ctx)
	}
	return a.store.Summary(ctx)
}

// SummarizeAuditEventsForTenant aggregates audit counts for one tenant,
// bypassing the cache (which is not keyed by tenant).
func (a *coreAdminGovernanceAuditReader) SummarizeAuditEventsForTenant(
	ctx context.Context,
	tenantID string,
) (governanceaudit.Summary, error) {
	return a.store.SummaryForTenant(ctx, tenantID)
}

// coreAdminIdentityMutationAdapter translates the admin mutation contract
// into the Postgres identity subject store. The raw external group name
// never crosses this boundary; only its precomputed hash does.
type coreAdminIdentityMutationAdapter struct {
	store *pgstatus.IdentitySubjectStore
}

var _ query.AdminIdentityAdmission = (*coreAdminIdentityMutationAdapter)(nil)

// newCoreAdminIdentityMutationHandler wires the tenant-scoped admin identity
// mutations through the versioned admission contract.
func newCoreAdminIdentityMutationHandler(
	store query.AdminIdentityAdmission,
	governanceAudit query.GovernanceAuditSummaryReader,
) *query.AdminIdentityMutationHandler {
	handler := &query.AdminIdentityMutationHandler{
		Audit: coreRecoveryAuditAppender(governanceAudit),
	}
	if store = unwrapNilAdmissionPort(store); store != nil {
		handler.Store = store
	}
	return handler
}

// newCorePostgresAdminIdentityMutationAdapter builds the mutation adapter,
// or nil without a database.
func newCorePostgresAdminIdentityMutationAdapter(
	rawDB *sql.DB,
	instruments *telemetry.Instruments,
) *coreAdminIdentityMutationAdapter {
	if rawDB == nil {
		return nil
	}
	return &coreAdminIdentityMutationAdapter{
		store: pgstatus.NewIdentitySubjectStore(InstrumentedDB(rawDB, instruments, "identity_subjects")),
	}
}

// RevokeAdminInvitation soft-revokes an invitation (idempotent).
func (a *coreAdminIdentityMutationAdapter) RevokeAdminInvitation(
	ctx context.Context,
	req query.AdminInvitationRevokeRequest,
) (query.AdminInvitationRevokeResult, error) {
	result, err := a.store.RevokeAdminInvitation(ctx, pgstatus.AdminInvitationRevoke{
		InviteID:    req.InviteID,
		TenantID:    req.TenantID,
		WorkspaceID: req.WorkspaceID,
		RevokedAt:   req.RevokedAt,
	})
	if err != nil {
		return query.AdminInvitationRevokeResult{}, err
	}
	return query.AdminInvitationRevokeResult{
		Found:   result.Found,
		Revoked: result.Revoked,
		Status:  result.Status,
	}, nil
}

// GrantAdminRoleAssignment idempotently activates a membership-role row.
func (a *coreAdminIdentityMutationAdapter) GrantAdminRoleAssignment(
	ctx context.Context,
	req query.AdminRoleAssignmentGrantRequest,
) (query.AdminRoleAssignmentMutationResult, error) {
	result, err := a.store.GrantAdminRoleAssignment(ctx, pgstatus.AdminRoleAssignmentGrant{
		TenantID:           req.TenantID,
		WorkspaceID:        req.WorkspaceID,
		UserID:             req.UserID,
		RoleID:             req.RoleID,
		AssignmentSource:   req.AssignmentSource,
		PolicyRevisionHash: req.PolicyRevisionHash,
		EffectiveAt:        req.EffectiveAt,
	})
	if err != nil {
		return query.AdminRoleAssignmentMutationResult{}, err
	}
	return query.AdminRoleAssignmentMutationResult{
		RoleValid: result.RoleValid,
		UserValid: result.UserValid,
		Changed:   result.Changed,
		Status:    result.Status,
	}, nil
}

// RevokeAdminRoleAssignment tombstones a membership-role row (idempotent).
func (a *coreAdminIdentityMutationAdapter) RevokeAdminRoleAssignment(
	ctx context.Context,
	req query.AdminRoleAssignmentRevokeRequest,
) (query.AdminRoleAssignmentMutationResult, error) {
	result, err := a.store.RevokeAdminRoleAssignment(ctx, pgstatus.AdminRoleAssignmentRevoke{
		TenantID:    req.TenantID,
		WorkspaceID: req.WorkspaceID,
		UserID:      req.UserID,
		RoleID:      req.RoleID,
		RevokedAt:   req.RevokedAt,
	})
	if err != nil {
		return query.AdminRoleAssignmentMutationResult{}, err
	}
	return query.AdminRoleAssignmentMutationResult{
		RoleValid: result.RoleValid,
		Changed:   result.Changed,
		Status:    result.Status,
	}, nil
}

// CreateAdminIdPGroupMapping idempotently activates a group→role mapping.
func (a *coreAdminIdentityMutationAdapter) CreateAdminIdPGroupMapping(
	ctx context.Context,
	req query.AdminIdPGroupMappingCreateRequest,
) (query.AdminIdPGroupMappingCreateResult, error) {
	result, err := a.store.CreateAdminIdPGroupMapping(ctx, pgstatus.AdminIdPGroupMappingCreate{
		ProviderConfigID:   req.ProviderConfigID,
		ExternalGroupHash:  req.ExternalGroupHash,
		TenantID:           req.TenantID,
		WorkspaceID:        req.WorkspaceID,
		RoleID:             req.RoleID,
		MappingSource:      req.MappingSource,
		PolicyRevisionHash: req.PolicyRevisionHash,
		EffectiveAt:        req.EffectiveAt,
	})
	if err != nil {
		return query.AdminIdPGroupMappingCreateResult{}, err
	}
	return query.AdminIdPGroupMappingCreateResult{
		ProviderValid: result.ProviderValid,
		RoleValid:     result.RoleValid,
		Created:       result.Created,
		MappingRef:    result.MappingRef,
		Status:        result.Status,
	}, nil
}

// DeleteAdminIdPGroupMapping tombstones one mapping by mapping_ref
// (idempotent).
func (a *coreAdminIdentityMutationAdapter) DeleteAdminIdPGroupMapping(
	ctx context.Context,
	req query.AdminIdPGroupMappingDeleteRequest,
) (query.AdminIdPGroupMappingDeleteResult, error) {
	result, err := a.store.DeleteAdminIdPGroupMapping(ctx, pgstatus.AdminIdPGroupMappingDelete{
		MappingRef:  req.MappingRef,
		TenantID:    req.TenantID,
		WorkspaceID: req.WorkspaceID,
		RevokedAt:   req.RevokedAt,
	})
	if err != nil {
		return query.AdminIdPGroupMappingDeleteResult{}, err
	}
	return query.AdminIdPGroupMappingDeleteResult{
		Found:   result.Found,
		Deleted: result.Deleted,
	}, nil
}
