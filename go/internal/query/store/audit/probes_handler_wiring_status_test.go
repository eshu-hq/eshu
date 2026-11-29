// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/manifest"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// wiredStatusHandler builds the StatusHandler as completeCoreStatusRouter
// (serve_router.go) does. The *sql.DB ports, DB and the governance audit
// store production builds on the same writer handle, share one recordingDB,
// so their statements land on sql beside the db.ReadStore reads of the status
// reader, the retirement store and the live activity store. Profile and
// Governance are configuration, not stores, and stay at their production zero
// values.
func wiredStatusHandler(sql *audit.Recorder, graph *audit.GraphRecorder) *query.StatusHandler {
	writer := recordingDB(sql)
	return &query.StatusHandler{
		Neo4j:           graph,
		GraphBackend:    querycontract.GraphBackendNeo4j,
		DB:              writer,
		StatusReader:    wiredStatusReader(sql),
		Retirements:     pgstatus.NewRetirementStore(sql),
		GovernanceAudit: query.CoreGovernanceAuditStore(writer, nil, nil),
		LiveActivity:    pgstatus.NewInstrumentedLiveActivityStore(sql, nil),
	}
}

// wiredManifestDependenciesHandler builds the manifest dependency handler as
// serve_router.go does: its store is the Postgres adapter over the writer
// *sql.DB, here a recordingDB on sql.
func wiredManifestDependenciesHandler(sql *audit.Recorder) *manifest.Handler {
	return &manifest.Handler{Store: manifest.NewPostgresManifestDependencyStore(recordingDB(sql), nil, nil)}
}

// TestSQLDBPortBuildersRecordTheirReads pins that the builders route their
// *sql.DB ports to the probe's Recorder: the status handler's governance audit
// port and the manifest dependency route record a statement there, and the
// repository handler's ManifestDependencies port is wired, not left nil. A
// builder that handed a port its own database would leave that port's reads
// off the probe's record.
func TestSQLDBPortBuildersRecordTheirReads(t *testing.T) {
	status := &audit.Recorder{}
	h := wiredStatusHandler(status, &audit.GraphRecorder{})
	if h.DB == nil {
		t.Fatal("wiredStatusHandler leaves DB nil; production sets it to the writer handle")
	}
	_, _ = h.GovernanceAudit.Summary(context.Background())
	if len(status.Statements()) == 0 {
		t.Error("the status handler's governance audit port recorded nothing on the probe's Recorder")
	}

	manifestReads := &audit.Recorder{}
	serve(context.Background(), wiredManifestDependenciesHandler(manifestReads),
		"/api/v0/repository/manifest-dependencies?repository_id="+canonicalProbeRepo, "")
	if len(manifestReads.Statements()) == 0 {
		t.Error("the manifest dependency route recorded nothing on the probe's Recorder")
	}

	if wiredRepositoryHandler(&audit.Recorder{}, &audit.GraphRecorder{}).ManifestDependencies == nil {
		t.Error("wiredRepositoryHandler leaves ManifestDependencies nil; production wires the manifest dependency store")
	}
}
