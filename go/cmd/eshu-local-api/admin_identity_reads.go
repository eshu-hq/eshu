// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"go.opentelemetry.io/otel"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query"
	adminidentity "github.com/eshu-hq/eshu/go/internal/query/admin/identity"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/governance/audit"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// newAdminIdentityReadHandlerWithAuditReadStore wires the tenant-scoped admin identity read
// endpoints over Postgres. The handler is nil-safe: a nil database yields a
// handler whose identity store and audit reader are nil, so each route returns 503
// rather than panicking. logger is the API's structured logger, threaded to the
// audit reader's store so its unknown-enum warn (#6574) lands in the API log.
func newAdminIdentityReadHandlerWithAuditReadStore(
	database *sql.DB, reader db.Queryer, instruments *telemetry.Instruments,
	governanceAudit query.GovernanceAuditSummaryReader, logger *slog.Logger,
) *query.AdminIdentityReadHandler {
	handler := &query.AdminIdentityReadHandler{}
	if store := newPostgresAdminIdentityReadAdapter(database, instruments); store != nil {
		handler.Store = store
	}
	if reader := newAdminGovernanceAuditReaderWithReadStore(reader, instruments, governanceAudit, logger); reader != nil {
		handler.Audit = reader
	}
	return handler
}

func newPostgresAdminIdentityReadAdapter(
	rawDB *sql.DB,
	instruments *telemetry.Instruments,
) query.AdminIdentityReadStore {
	if rawDB == nil {
		return nil
	}
	identityDB := db.ExecQueryer(pgstatus.SQLDB{DB: rawDB})
	if instruments != nil {
		identityDB = &pgstatus.InstrumentedDB{
			Inner:       identityDB,
			Tracer:      otel.Tracer(telemetry.DefaultSignalName),
			Instruments: instruments,
			StoreName:   "identity_subjects",
		}
	}
	return adminidentity.NewAdminIdentityReadAdmission(pgstatus.NewIdentitySubjectStore(identityDB))
}

// adminGovernanceAuditReader adapts the Postgres governance audit store's
// authorized List and aggregate Summary into the query-layer admin audit read
// contract. List and Summary share one store; a reader that does not implement
// the detailed List surface disables the events endpoint without failing
// startup.
type adminGovernanceAuditReader struct {
	store   auditstore.GovernanceAuditReader
	summary query.GovernanceAuditSummaryReader
}

func newAdminGovernanceAuditReaderWithReadStore(
	reader db.Queryer, instruments *telemetry.Instruments,
	summary query.GovernanceAuditSummaryReader, logger *slog.Logger,
) *adminGovernanceAuditReader {
	if reader == nil {
		return nil
	}
	return &adminGovernanceAuditReader{
		store:   newGovernanceAuditReader(reader, instruments, logger),
		summary: summary,
	}
}

func (a *adminGovernanceAuditReader) ListAuditEvents(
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

func (a *adminGovernanceAuditReader) SummarizeAuditEvents(
	ctx context.Context,
) (governanceaudit.Summary, error) {
	if a.summary != nil {
		return a.summary.Summary(ctx)
	}
	return a.store.Summary(ctx)
}

// SummarizeAuditEventsForTenant returns aggregate audit counts scoped to a
// single tenant. It bypasses the in-memory summary cache (a.summary) because
// the cache is not keyed by tenant; a direct DB hit is intentional here and is
// served efficiently by the governance_audit_events_tenant_idx partial index
// added in the #3717 schema migration.
func (a *adminGovernanceAuditReader) SummarizeAuditEventsForTenant(
	ctx context.Context,
	tenantID string,
) (governanceaudit.Summary, error) {
	return a.store.SummaryForTenant(ctx, tenantID)
}

// newGovernanceAuditReadStore keeps status and audit summaries on the reader.
func newGovernanceAuditReadStore(reader db.Queryer, instruments *telemetry.Instruments, logger *slog.Logger) query.GovernanceAuditSummaryReader {
	if reader == nil {
		return nil
	}
	return newGovernanceAuditReader(reader, instruments, logger)
}

func newGovernanceAuditReader(reader db.Queryer, instruments *telemetry.Instruments, logger *slog.Logger) auditstore.GovernanceAuditReader {
	if instruments != nil {
		reader = &pgstatus.InstrumentedQueryer{Inner: reader, Tracer: otel.Tracer(telemetry.DefaultSignalName), Instruments: instruments, StoreName: "governance_audit"}
	}
	return auditstore.NewGovernanceAuditReader(reader).WithLogger(logger)
}
