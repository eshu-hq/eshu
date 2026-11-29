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
// reader, the retirement store and the live activity store. It leaves unset:
//   - Profile: configuration, not a store; empty is the production profile.
//   - Governance: configuration, not a store. cmd/core-api sets it from
//     query.GovernanceStatusConfigFromEnv, so the governance route answers
//     differently with it set; a probe of that route drives both values.
//   - NarrationPosture: a function, not a store. BuildCoreRouter sets it after
//     completeCoreStatusRouter when the binary supplies one (cmd/core-api
//     does), and it overrides the DB-derived answer-narration posture; a
//     probe of that route drives it nil and set.
//
// A probe that needs Governance or NarrationPosture set wraps this builder
// and sets them in its second wiring state.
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
