// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
	adminstore "github.com/eshu-hq/eshu/go/internal/query/admin/store"
	runtimedeclaration "github.com/eshu-hq/eshu/go/internal/query/runtime/declaration"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/reducer/ssmhost"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// The builders below mirror the TagHistoryHandler, runtimedeclaration.Handler
// and SSMHostInventoryHandler literals in go/internal/query/serve_router.go,
// like the builders in probes_handler_wiring_test.go: every graph port goes on
// the graph recorder and every Postgres-backed port on the SQL recorder.

// The probedHandlerPorts entries for the four handlers built here.
var (
	graphLaneTagHistoryPorts = handlerPorts{literal: "TagHistoryHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}, unset: map[string]string{
		"Cursors": "the continuation-token sealer, not a store: serve_router.go leaves it nil and only " +
			"cmd/eshu-local-api/wiring.go assigns the deployment keyring; Seal and Open read nothing",
	}}
	graphLaneRuntimeDeclarationPorts = handlerPorts{literal: "runtimedeclaration.Handler", omitted: map[string]string{
		"Profile": profileNotAStore, "Instruments": instrumentsNotAStore,
	}}
	graphLaneSSMHostPorts = handlerPorts{literal: "SSMHostInventoryHandler", omitted: map[string]string{
		"Profile": profileNotAStore,
	}}
	graphLaneAdminPorts = handlerPorts{literal: "AdminHandler", omitted: map[string]string{
		"Instruments": instrumentsNotAStore,
		"OmitProofReads": "a mount switch for the tuning report and work-items routes, not a store; false keeps " +
			"them mounted and leaves the completeness route unchanged",
		"Recovery":            adminRouteOnly("the replay, reopen and recover-generations mutations"),
		"Reindexer":           adminRouteOnly("the reindex mutation"),
		"Repositories":        adminRouteOnly("the repository-scoped reindex request's repository matcher"),
		"RepositoryReindexer": adminRouteOnly("the repository-scoped reindex mutation"),
		"ReindexProgress":     adminRouteOnly("the reindex progress route"),
	}, unset: map[string]string{
		"Clock":           "the idempotency clock, not a store; nil uses the wall clock",
		"FinalizeTimeout": "the mutation finalize bound, not a store; zero selects the default",
	}}
)

func wiredTagHistoryHandler(graph *audit.GraphRecorder) *query.TagHistoryHandler {
	return &query.TagHistoryHandler{Neo4j: graph}
}

func wiredRuntimeDeclarationHandler(graph *audit.GraphRecorder) *runtimedeclaration.Handler {
	return &runtimedeclaration.Handler{Neo4j: graph}
}

// probeSSMHostBounds are positive freshness bounds, the shape an operator
// configures through ESHU_SSM_HOST_MAX_CAPTURE_AGE and its two siblings.
// Production zeroes them when those variables are unset, and the handler then
// answers 503 before any read, so the probe runs the configured deployment.
var probeSSMHostBounds = ssmhost.Bounds{
	MaxCaptureAge:             24 * time.Hour,
	MaxCrossTypeSkew:          time.Hour,
	MaxPlatformObservationAge: 24 * time.Hour,
}

func wiredSSMHostInventoryHandler(store db.ReadStore, graph *audit.GraphRecorder) *query.SSMHostInventoryHandler {
	return &query.SSMHostInventoryHandler{
		Content: query.NewContentReaderWithReadStore(store),
		Graph:   graph,
		Bounds:  probeSSMHostBounds,
		Now:     time.Now,
	}
}

// deltaUnionExecQueryer is the db.ExecQueryer the delta-union FactStore reads
// through. Production passes pgstatus.SQLDB{DB: writer}
// (serve_router.go, AdminHandler.Completeness), which forwards QueryContext
// to the *sql.DB unchanged. The probe forwards it to the Recorder instead,
// because the recording *sql.DB answers no rows and the completeness check
// issues its base, fact and repository reads and its graph read only after an
// active delta generation is found. The FactStore, and so every statement and
// bind, is the production one.
type deltaUnionExecQueryer struct{ *audit.Recorder }

// ExecContext refuses: the completeness check is read-only.
func (deltaUnionExecQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("audit: the delta-union completeness check never writes")
}

// wiredAdminHandler mirrors the AdminHandler literal in serve_router.go: the
// writer-backed Store and the governance audit appender on one recordingDB,
// the read store on the Recorder, and the completeness checker over
// deltaUnionExecQueryer.
func wiredAdminHandler(store *audit.Recorder, graph *audit.GraphRecorder) *query.AdminHandler {
	writer := recordingDB(store)
	var appender query.GovernanceAuditAppender
	if a, ok := query.CoreGovernanceAuditStore(writer, nil, nil).(query.GovernanceAuditAppender); ok {
		appender = a
	}
	return &query.AdminHandler{
		Store:     query.NewPostgresAdminStore(writer, nil),
		Audit:     appender,
		ReadStore: adminstore.NewReadStore(store),
		Completeness: &admin.DeltaUnionCompletenessChecker{
			Active: pgstatus.NewFactStore(deltaUnionExecQueryer{store}),
			Graph:  graph,
		},
	}
}

// adminRouteOnly is the omission reason for an admin port only another admin
// route reads: the delta-union completeness route reads only Completeness.
func adminRouteOnly(what string) string {
	return "serves " + what + " (assigned on router.Admin in serve_adapters_data.go); the delta-union " +
		"completeness route never calls it"
}
