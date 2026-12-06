// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

type recordingServiceIntelGraph struct {
	workloadID string
	name       string

	mu            sync.Mutex
	runQueries    []string
	singleQueries []string
}

func (g *recordingServiceIntelGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.mu.Lock()
	g.runQueries = append(g.runQueries, cypher)
	g.mu.Unlock()
	if strings.Contains(cypher, "MATCH (w:Workload)") {
		if svc, _ := params["service_name"].(string); svc == g.name || svc == g.workloadID {
			return []map[string]any{g.workloadRow()}, nil
		}
		if wid, _ := params["workload_id"].(string); wid == g.workloadID {
			return []map[string]any{g.workloadRow()}, nil
		}
	}
	return nil, nil
}

func (g *recordingServiceIntelGraph) RunSingle(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
	g.mu.Lock()
	g.singleQueries = append(g.singleQueries, cypher)
	g.mu.Unlock()
	if strings.Contains(cypher, "MATCH (w:Workload)") {
		if wid, _ := params["workload_id"].(string); wid == g.workloadID {
			return g.workloadRow(), nil
		}
	}
	return nil, nil
}

func (g *recordingServiceIntelGraph) singleCypherQueries() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]string, len(g.singleQueries))
	copy(out, g.singleQueries)
	return out
}

func (g *recordingServiceIntelGraph) workloadRow() map[string]any {
	return map[string]any{
		"id":          g.workloadID,
		"name":        g.name,
		"kind":        "service",
		"repo_id":     "",
		"repo_name":   "",
		"environment": "",
	}
}

type recordingSQLDriver struct{}

func (recordingSQLDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("recordingSQLDriver: use sql.OpenDB")
}

type recordingSQLConnector struct {
	mu      sync.Mutex
	queries []string
	err     error
}

func (c *recordingSQLConnector) Connect(context.Context) (driver.Conn, error) {
	return &recordingSQLConn{connector: c}, nil
}

func (c *recordingSQLConnector) Driver() driver.Driver { return recordingSQLDriver{} }

func (c *recordingSQLConnector) record(query string) {
	c.mu.Lock()
	c.queries = append(c.queries, query)
	c.mu.Unlock()
}

func (c *recordingSQLConnector) recordedQueries() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, len(c.queries))
	copy(out, c.queries)
	return out
}

type recordingSQLConn struct {
	connector *recordingSQLConnector
}

var _ driver.QueryerContext = (*recordingSQLConn)(nil)

func (c *recordingSQLConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("recordingSQLConn: Prepare not supported")
}

func (c *recordingSQLConn) Close() error { return nil }

func (c *recordingSQLConn) Begin() (driver.Tx, error) {
	return nil, errors.New("recordingSQLConn: Begin not supported")
}

func (c *recordingSQLConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.connector.record(query)
	// Let the supports-readiness gate pass so the winners watermark query is
	// also captured before returning the deterministic error.
	if strings.Contains(query, "supply_chain_impact_finding_supports_backfill") {
		return &singleBoolRows{val: true}, nil
	}
	return nil, c.connector.err
}

type singleBoolRows struct {
	val  bool
	done bool
}

func (r *singleBoolRows) Columns() []string { return []string{"ready"} }
func (r *singleBoolRows) Close() error      { return nil }
func (r *singleBoolRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = r.val
	return nil
}

func newRecordingSQLDB(t *testing.T, label string) (*sql.DB, *recordingSQLConnector) {
	t.Helper()
	conn := &recordingSQLConnector{err: errors.New("fixture query failure: " + label)}
	db := sql.OpenDB(conn)
	t.Cleanup(func() { _ = db.Close() })
	return db, conn
}

// TestBuildServiceIntelligenceReportHandlerGraphBackendPassthrough proves that
// ServiceIntelligenceReportDeps.GraphBackend reaches the constructed
// entity.Handler and drives its real dialect switch (single CALL () Neo4j
// anchor versus per-label loop for NornicDB/zero). GET .../intelligence-report
// calls BuildServiceStoryEnvelope, which does not read entity.Handler.GraphBackend,
// so we verify the constructed entity.Handler via GetEntityContext as well as
// serving the intelligence-report route with Instruments wired.
func TestBuildServiceIntelligenceReportHandlerGraphBackendPassthrough(t *testing.T) {
	t.Parallel()
	provider := sdkmetric.NewMeterProvider()
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	instruments, err := NewInstruments(provider)
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	cases := []struct {
		name             string
		backend          GraphBackend
		wantSingleAnchor bool
	}{
		{name: "zero_uses_per_label_loop", backend: "", wantSingleAnchor: false},
		{name: "nornicdb_uses_per_label_loop", backend: GraphBackendNornicDB, wantSingleAnchor: false},
		{name: "neo4j_uses_single_call_anchor", backend: GraphBackendNeo4j, wantSingleAnchor: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			graph := &recordingServiceIntelGraph{workloadID: "workload:checkout", name: "checkout"}
			handler, err := buildServiceIntelligenceReportHandler(ServiceIntelligenceReportDeps{
				Graph:        graph,
				GraphBackend: tc.backend,
				Instruments:  instruments,
			})
			if err != nil {
				t.Fatalf("buildServiceIntelligenceReportHandler: %v", err)
			}
			if handler.Entities.GraphBackend != tc.backend {
				t.Errorf("Entities.GraphBackend = %q; want %q", handler.Entities.GraphBackend, tc.backend)
			}

			entityReq := httptest.NewRequest(http.MethodGet, "/api/v0/entities/entity:missing/context", nil)
			entityReq.SetPathValue("entity_id", "entity:missing")
			entityReq = entityReq.WithContext(ContextWithSharedAuthContext(entityReq.Context()))
			entityRec := httptest.NewRecorder()
			handler.Entities.GetEntityContext(entityRec, entityReq)

			queries := graph.singleCypherQueries()
			if tc.wantSingleAnchor {
				if len(queries) != 1 {
					t.Fatalf("backend=%q issued %d RunSingle statements; want 1 single-anchor statement", tc.backend, len(queries))
				}
				if !strings.Contains(queries[0], "CALL () {") {
					t.Fatalf("backend=%q Cypher missing Neo4j CALL () anchor:\n%s", tc.backend, queries[0])
				}
			} else {
				if len(queries) <= 1 {
					t.Fatalf("backend=%q issued %d RunSingle statements; want > 1 per-label loop statements", tc.backend, len(queries))
				}
				for i, q := range queries {
					if strings.Contains(q, "CALL () {") {
						t.Fatalf("backend=%q statement[%d] unexpectedly used Neo4j CALL () anchor:\n%s", tc.backend, i, q)
					}
				}
			}

			mux := http.NewServeMux()
			if err := MountServiceIntelligenceReport(mux, ServiceIntelligenceReportDeps{
				Graph:        graph,
				GraphBackend: tc.backend,
				Instruments:  instruments,
			}); err != nil {
				t.Fatalf("MountServiceIntelligenceReport: %v", err)
			}
			reportReq := httptest.NewRequest(http.MethodGet, "/api/v0/services/checkout/intelligence-report", nil)
			reportReq.Header.Set("Accept", "application/eshu.envelope+json")
			reportReq = reportReq.WithContext(ContextWithSharedAuthContext(reportReq.Context()))
			reportRec := httptest.NewRecorder()
			mux.ServeHTTP(reportRec, reportReq)
			if reportRec.Code != http.StatusOK {
				t.Fatalf("backend=%q GET intelligence-report = %d; want 200; body=%s", tc.backend, reportRec.Code, reportRec.Body.String())
			}
		})
	}
}

func TestMountServiceIntelligenceReportReadImpactFromWinnersPassthrough(t *testing.T) {
	t.Parallel()
	discardLogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("winners_enabled_queries_winners_read_model", func(t *testing.T) {
		t.Parallel()
		scDB, scConn := newRecordingSQLDB(t, "winners-enabled")
		mux := http.NewServeMux()
		if err := MountServiceIntelligenceReport(mux, ServiceIntelligenceReportDeps{
			SupplyChainDB:         scDB,
			Graph:                 &recordingServiceIntelGraph{workloadID: "workload:checkout", name: "checkout"},
			ReadImpactFromWinners: true,
			Logger:                discardLogger,
		}); err != nil {
			t.Fatalf("MountServiceIntelligenceReport: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/api/v0/services/checkout/intelligence-report", nil)
		req.Header.Set("Accept", "application/eshu.envelope+json")
		req = req.WithContext(ContextWithSharedAuthContext(req.Context()))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200; body=%s", rec.Code, rec.Body.String())
		}

		queries := scConn.recordedQueries()
		if len(queries) == 0 {
			t.Fatal("SupplyChainDB received 0 SQL queries; want winners readiness and watermark probes")
		}
		joined := strings.Join(queries, "\n---\n")
		if !strings.Contains(joined, "supply_chain_impact_finding_supports_backfill") {
			t.Fatalf("ReadImpactFromWinners=true SQL missing supports readiness gate:\n%s", joined)
		}
		if !strings.Contains(joined, "supply_chain_impact_winners_materialization") {
			t.Fatalf("ReadImpactFromWinners=true SQL missing winners materialization watermark probe:\n%s", joined)
		}
		if strings.Contains(joined, "fact_records") {
			t.Fatalf("ReadImpactFromWinners=true SQL unexpectedly queried legacy fact_records:\n%s", joined)
		}
	})

	t.Run("winners_disabled_queries_legacy_fact_records", func(t *testing.T) {
		t.Parallel()
		scDB, scConn := newRecordingSQLDB(t, "winners-disabled")
		mux := http.NewServeMux()
		if err := MountServiceIntelligenceReport(mux, ServiceIntelligenceReportDeps{
			SupplyChainDB:         scDB,
			Graph:                 &recordingServiceIntelGraph{workloadID: "workload:checkout", name: "checkout"},
			ReadImpactFromWinners: false,
			Logger:                discardLogger,
		}); err != nil {
			t.Fatalf("MountServiceIntelligenceReport: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/api/v0/services/checkout/intelligence-report", nil)
		req.Header.Set("Accept", "application/eshu.envelope+json")
		req = req.WithContext(ContextWithSharedAuthContext(req.Context()))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200; body=%s", rec.Code, rec.Body.String())
		}

		queries := scConn.recordedQueries()
		if len(queries) == 0 {
			t.Fatal("SupplyChainDB received 0 SQL queries; want legacy inventory query")
		}
		joined := strings.Join(queries, "\n---\n")
		if !strings.Contains(joined, "fact_records") {
			t.Fatalf("ReadImpactFromWinners=false SQL missing legacy fact_records read:\n%s", joined)
		}
		for _, forbidden := range []string{
			"supply_chain_impact_finding_supports_backfill",
			"supply_chain_impact_winners_materialization",
			"supply_chain_impact_canonical_winners",
		} {
			if strings.Contains(joined, forbidden) {
				t.Fatalf("ReadImpactFromWinners=false SQL unexpectedly referenced %s:\n%s", forbidden, joined)
			}
		}
	})
}
