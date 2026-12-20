// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"database/sql"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
	adminidentity "github.com/eshu-hq/eshu/go/internal/query/admin/identity"
	adminstore "github.com/eshu-hq/eshu/go/internal/query/admin/store"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	auditstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/governance/audit"
)

// The builders below mirror the AdminHandler literal in serve_router.go with
// the ports wireCoreAdminRecovery (serve_adapters_data.go) assigns after it,
// and NewCoreAdminRetirementHandler, for the two routes that serve
// operator.repository_catalog.lookup: POST /api/v0/admin/reindex and POST
// /api/v0/admin/repository-retirements. Every *sql.DB port runs on one
// recordingDB, as production shares the writer, and the catalog matcher is the
// production ContentReader on the probe's Recorder.

// The probedHandlerPorts entries for the two handlers built here.
var (
	catalogLookupAdminPorts = handlerPorts{literal: "AdminHandler", omitted: map[string]string{
		"Instruments": instrumentsNotAStore,
		"OmitProofReads": "a mount switch for the tuning report and work-items routes, not a store; false keeps " +
			"them mounted and changes neither the reindex nor the completeness route",
		"ReindexProgress": "read only by GET /api/v0/admin/reindex/progress; the reindex mutation never calls it, and " +
			"production builds it from the unexported coreReindexProgressSource",
	}, unset: map[string]string{
		"Clock":            "the idempotency clock, not a store; nil uses the wall clock",
		"FinalizeTimeout":  "the mutation finalize bound, not a store; zero selects the default",
		"InProgressExpiry": "the stale in_progress CAS reclaim threshold, not a store; zero selects the 1h default",
	}}
	catalogLookupRetirementPorts = handlerPorts{literal: "AdminRetirementHandler", unset: map[string]string{
		"Clock": "the audit-event clock, not a store; nil uses the wall clock",
	}}
	adminIdentityReadPorts = handlerPorts{literal: "AdminIdentityReadHandler", unset: map[string]string{
		"Store": "wired outside serve_router.go by cmd/eshu-local-api/admin_identity_reads.go; wiredAdminIdentityReadHandler wires it on recordingDB",
		"Audit": "wired outside serve_router.go by cmd/eshu-local-api/admin_identity_reads.go; wiredAdminIdentityReadHandler wires it on the probe Recorder",
	}}
)

// probeGovernanceAppender is the governance audit appender production builds
// on the writer (CoreGovernanceAuditStore, coreRecoveryAuditAppender).
func probeGovernanceAppender(writer *sql.DB) query.GovernanceAuditAppender {
	if appender, ok := query.CoreGovernanceAuditStore(writer, nil, nil).(query.GovernanceAuditAppender); ok {
		return appender
	}
	return nil
}

// wiredAdminReindexHandler mirrors the AdminHandler literal in serve_router.go
// and the ports wireCoreAdminRecovery sets: Recovery, Reindexer, Repositories
// (the content reader) and RepositoryReindexer, each on the writer. It is the
// one AdminHandler builder: the reindex probes and the delta-union
// completeness probe both serve it.
func wiredAdminReindexHandler(store *audit.Recorder, graph *audit.GraphRecorder) *query.AdminHandler {
	return wiredAdminHandlerAnswering(store, graph, nil)
}

// wiredAdminHandlerAnswering is wiredAdminReindexHandler with the writer
// answering the rows answer seeds (recordingDBAnswering). The completeness
// checker reads through pgstatus.SQLDB on that writer, as production builds
// it, and issues its fact, repository and graph reads only after an active
// delta generation is found, so its probe seeds those rows here.
func wiredAdminHandlerAnswering(store *audit.Recorder, graph *audit.GraphRecorder, answer sqlAnswer) *query.AdminHandler {
	writer := recordingDBAnswering(store, answer)
	recovery, err := query.NewCoreAdminRecovery(writer, nil)
	if err != nil {
		panic(err)
	}
	reindexer, err := query.NewCoreAdminReindexer(writer)
	if err != nil {
		panic(err)
	}
	return &query.AdminHandler{
		Store:     query.NewPostgresAdminStore(writer, nil),
		ReadStore: adminstore.NewReadStore(store),
		Audit:     probeGovernanceAppender(writer),
		Completeness: &admin.DeltaUnionCompletenessChecker{
			Active: pgstatus.NewFactStore(pgstatus.SQLDB{DB: writer}),
			Graph:  graph,
		},
		Recovery:            recovery,
		Reindexer:           reindexer,
		Repositories:        query.NewContentReaderWithReadStore(store),
		RepositoryReindexer: query.NewCoreAdminRepositoryReindexer(writer),
	}
}

// wiredAdminRetirementHandler builds the retirement handler with the
// production constructor wireCoreAdminRecovery calls: the content reader as
// the catalog and the mark, fence and purge ports on the writer.
func wiredAdminRetirementHandler(store *audit.Recorder) *query.AdminRetirementHandler {
	writer := recordingDB(store)
	return query.NewCoreAdminRetirementHandler(writer, query.NewContentReaderWithReadStore(store), probeGovernanceAppender(writer), nil)
}

// probeAdminGovernanceAuditReader adapts auditstore.GovernanceAuditReader to
// adminidentity.GovernanceAuditReadAdmission, mirroring adminGovernanceAuditReader
// in cmd/eshu-local-api/admin_identity_reads.go.
type probeAdminGovernanceAuditReader struct {
	store auditstore.GovernanceAuditReader
}

func (a probeAdminGovernanceAuditReader) ListAuditEvents(
	ctx context.Context,
	q adminidentity.AuditQuery,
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

func (a probeAdminGovernanceAuditReader) SummarizeAuditEvents(
	ctx context.Context,
) (governanceaudit.Summary, error) {
	return a.store.Summary(ctx)
}

func (a probeAdminGovernanceAuditReader) SummarizeAuditEventsForTenant(
	ctx context.Context,
	tenantID string,
) (governanceaudit.Summary, error) {
	return a.store.SummaryForTenant(ctx, tenantID)
}

// wiredAdminIdentityReadHandler builds AdminIdentityReadHandler as
// newAdminIdentityReadHandlerWithAuditReadStore in
// cmd/eshu-local-api/admin_identity_reads.go does: the identity subject read
// admission over recordingDB and the governance audit reader over the SQL
// recorder.
func wiredAdminIdentityReadHandler(store *audit.Recorder) *query.AdminIdentityReadHandler {
	writer := recordingDB(store)
	return &query.AdminIdentityReadHandler{
		Store: adminidentity.NewAdminIdentityReadAdmission(pgstatus.NewIdentitySubjectStore(pgstatus.SQLDB{DB: writer})),
		Audit: probeAdminGovernanceAuditReader{store: auditstore.NewGovernanceAuditReader(store)},
	}
}
