// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

const serviceIntelRoute = "/api/v0/services/checkout/intelligence-report"

type emptyServiceIntelGraph struct{}

func (emptyServiceIntelGraph) Run(context.Context, string, map[string]any) ([]map[string]any, error) {
	return nil, nil
}

func (emptyServiceIntelGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

type fakeServiceIntelGraph struct {
	workloadID string
	name       string
	repoID     string
	repoName   string
}

func (g fakeServiceIntelGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	if g.repoID != "" && strings.Contains(cypher, "[:DEFINES]") {
		return []map[string]any{{"repo_id": g.repoID, "repo_name": g.repoName}}, nil
	}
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

func (g fakeServiceIntelGraph) RunSingle(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
	if strings.Contains(cypher, "MATCH (w:Workload)") {
		if wid, _ := params["workload_id"].(string); wid == g.workloadID {
			return g.workloadRow(), nil
		}
	}
	return nil, nil
}

func (g fakeServiceIntelGraph) workloadRow() map[string]any {
	return map[string]any{
		"id":          g.workloadID,
		"name":        g.name,
		"kind":        "service",
		"repo_id":     g.repoID,
		"repo_name":   g.repoName,
		"environment": "",
	}
}

type countingFailConnector struct {
	dials atomic.Int32
	err   error
}

func (c *countingFailConnector) Connect(context.Context) (driver.Conn, error) {
	c.dials.Add(1)
	return nil, c.err
}

func (c *countingFailConnector) Driver() driver.Driver { return fakeDriver{} }

func newCountingFailDB(t *testing.T, label string) (*sql.DB, *countingFailConnector) {
	t.Helper()
	conn := &countingFailConnector{err: errors.New("fixture dial failure: " + label)}
	db := sql.OpenDB(conn)
	t.Cleanup(func() { _ = db.Close() })
	return db, conn
}

func doServiceIntelRequest(
	t *testing.T,
	mux http.Handler,
	method, path string,
	withSharedAuth bool,
) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Accept", "application/eshu.envelope+json")
	if withSharedAuth {
		req = req.WithContext(coreserve.ContextWithSharedAuthContext(req.Context()))
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestMountServiceIntelligenceReportNilMux(t *testing.T) {
	t.Parallel()
	if err := coreserve.MountServiceIntelligenceReport(nil, coreserve.ServiceIntelligenceReportDeps{}); err == nil {
		t.Fatal("MountServiceIntelligenceReport(nil, _) = nil; want non-nil error")
	}
}

func TestMountServiceIntelligenceReportNilGraph(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	err := coreserve.MountServiceIntelligenceReport(mux, coreserve.ServiceIntelligenceReportDeps{
		Graph: nil,
	})
	if err == nil {
		t.Fatal("MountServiceIntelligenceReport(mux, nil Graph) = nil; want non-nil error")
	}
	if !strings.Contains(err.Error(), "graph query is required") {
		t.Fatalf("error = %q; want mention of graph query requirement", err.Error())
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		rec := doServiceIntelRequest(t, mux, method, serviceIntelRoute, true)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s after nil-Graph mount = %d; want 404 (nothing mounted)", method, serviceIntelRoute, rec.Code)
		}
	}
}

func TestMountServiceIntelligenceReportTwicePanics(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	deps := coreserve.ServiceIntelligenceReportDeps{Graph: emptyServiceIntelGraph{}}
	if err := coreserve.MountServiceIntelligenceReport(mux, deps); err != nil {
		t.Fatalf("first mount: %v", err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("second MountServiceIntelligenceReport(mux, _) did not panic")
		}
	}()
	_ = coreserve.MountServiceIntelligenceReport(mux, deps)
}

func TestMountServiceIntelligenceReportInvalidBudgetFailsClosed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  string
	}{
		{"non_integer", "not-a-number"},
		{"below_min", "50"},
		{"above_max", "20000"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			err := coreserve.MountServiceIntelligenceReport(mux, coreserve.ServiceIntelligenceReportDeps{
				Graph: emptyServiceIntelGraph{},
				Getenv: func(key string) string {
					if key == "ESHU_CONTENT_SEARCH_BUDGET_MS" {
						return tc.raw
					}
					return ""
				},
			})
			if err == nil {
				t.Fatalf("ESHU_CONTENT_SEARCH_BUDGET_MS=%q: err = nil; want non-nil error", tc.raw)
			}
			// Must register nothing on mux when config validation fails.
			rec := doServiceIntelRequest(t, mux, http.MethodPost, serviceIntelRoute, false)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("POST %s after failed mount = %d; want 404 (nothing mounted)", serviceIntelRoute, rec.Code)
			}
		})
	}
}

func TestMountServiceIntelligenceReportValidBudgetMounts(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	err := coreserve.MountServiceIntelligenceReport(mux, coreserve.ServiceIntelligenceReportDeps{
		Graph: emptyServiceIntelGraph{},
		Getenv: func(key string) string {
			if key == "ESHU_CONTENT_SEARCH_BUDGET_MS" {
				return "500"
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("MountServiceIntelligenceReport with valid budget = %v; want nil", err)
	}
	rec := doServiceIntelRequest(t, mux, http.MethodGet, serviceIntelRoute, true)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET %s = %d; want 404 from empty graph", serviceIntelRoute, rec.Code)
	}
}

func TestMountServiceIntelligenceReportRouteAndMethodIsolation(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	if err := coreserve.MountServiceIntelligenceReport(mux, coreserve.ServiceIntelligenceReportDeps{
		Graph: emptyServiceIntelGraph{},
	}); err != nil {
		t.Fatalf("mount: %v", err)
	}

	postRec := doServiceIntelRequest(t, mux, http.MethodPost, serviceIntelRoute, true)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST %s = %d; want 405", serviceIntelRoute, postRec.Code)
	}

	unmounted := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v0/services/checkout/story"},
		{http.MethodGet, "/api/v0/services/checkout/context"},
		{http.MethodGet, "/api/v0/workloads/workload:checkout/story"},
		{http.MethodPost, "/api/v0/service/report/compose"},
		{http.MethodGet, "/readyz"},
		{http.MethodGet, "/api/v0/surface-inventory"},
	}
	for _, tc := range unmounted {
		rec := doServiceIntelRequest(t, mux, tc.method, tc.path, true)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d; want 404 (must stay unmounted)", tc.method, tc.path, rec.Code)
		}
	}
}

func TestMountServiceIntelligenceReportAuthAndProfile(t *testing.T) {
	t.Parallel()

	t.Run("shared_auth_and_bare_context_on_empty_graph_return_404_envelope", func(t *testing.T) {
		t.Parallel()
		mux := http.NewServeMux()
		if err := coreserve.MountServiceIntelligenceReport(mux, coreserve.ServiceIntelligenceReportDeps{
			Graph: emptyServiceIntelGraph{},
		}); err != nil {
			t.Fatalf("mount: %v", err)
		}
		for _, withAuth := range []bool{false, true} {
			rec := doServiceIntelRequest(t, mux, http.MethodGet, serviceIntelRoute, withAuth)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("withSharedAuth=%v: status = %d; want 404; body=%s", withAuth, rec.Code, rec.Body.String())
			}
			var env map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("decode 404 envelope: %v", err)
			}
			errObj, _ := env["error"].(map[string]any)
			if code, _ := errObj["code"].(string); code != "not_found" {
				t.Fatalf("withSharedAuth=%v: error.code = %q; want not_found", withAuth, code)
			}
		}
	})

	t.Run("shared_auth_on_populated_graph_composes_report_with_default_profile", func(t *testing.T) {
		t.Parallel()
		mux := http.NewServeMux()
		if err := coreserve.MountServiceIntelligenceReport(mux, coreserve.ServiceIntelligenceReportDeps{
			Graph: fakeServiceIntelGraph{workloadID: "workload:checkout", name: "checkout"},
		}); err != nil {
			t.Fatalf("mount: %v", err)
		}
		rec := doServiceIntelRequest(t, mux, http.MethodGet, serviceIntelRoute, true)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d; want 200; body=%s", serviceIntelRoute, rec.Code, rec.Body.String())
		}
		var env map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode 200 envelope: %v (raw=%s)", err, rec.Body.String())
		}
		if env["error"] != nil {
			t.Fatalf("envelope error = %v; want nil", env["error"])
		}
		data, _ := env["data"].(map[string]any)
		if data == nil {
			t.Fatalf("envelope data = nil; want composed report")
		}
		if !strings.Contains(rec.Body.String(), "checkout") {
			t.Fatalf("report body does not reference service checkout: %s", rec.Body.String())
		}
	})

	t.Run("local_lightweight_profile_returns_501", func(t *testing.T) {
		t.Parallel()
		mux := http.NewServeMux()
		if err := coreserve.MountServiceIntelligenceReport(mux, coreserve.ServiceIntelligenceReportDeps{
			Graph:   emptyServiceIntelGraph{},
			Profile: coreserve.QueryProfile("local_lightweight"),
		}); err != nil {
			t.Fatalf("mount: %v", err)
		}
		rec := doServiceIntelRequest(t, mux, http.MethodGet, serviceIntelRoute, true)
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("GET %s with local_lightweight = %d; want 501; body=%s", serviceIntelRoute, rec.Code, rec.Body.String())
		}
		var env map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode 501 envelope: %v", err)
		}
		errObj, _ := env["error"].(map[string]any)
		if code, _ := errObj["code"].(string); code != "unsupported_capability" {
			t.Fatalf("error.code = %q; want unsupported_capability", code)
		}
	})
}

func TestMountServiceIntelligenceReportDBAndSupplyChainDBRouting(t *testing.T) {
	t.Parallel()

	t.Run("nil_db_and_nil_supply_chain_db_serve_without_panic_or_db_logs", func(t *testing.T) {
		t.Parallel()
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
		mux := http.NewServeMux()
		if err := coreserve.MountServiceIntelligenceReport(mux, coreserve.ServiceIntelligenceReportDeps{
			Graph:  fakeServiceIntelGraph{workloadID: "workload:checkout", name: "checkout"},
			Logger: logger,
		}); err != nil {
			t.Fatalf("mount: %v", err)
		}
		rec := doServiceIntelRequest(t, mux, http.MethodGet, serviceIntelRoute, true)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200; body=%s", rec.Code, rec.Body.String())
		}
		if logBuf.Len() != 0 {
			t.Fatalf("unexpected warn logs with nil DBs: %s", logBuf.String())
		}
	})

	t.Run("nil_db_with_explicit_supply_chain_db_queries_supply_chain_only", func(t *testing.T) {
		t.Parallel()
		scDB, scConn := newCountingFailDB(t, "supply-chain-only")
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
		mux := http.NewServeMux()
		if err := coreserve.MountServiceIntelligenceReport(mux, coreserve.ServiceIntelligenceReportDeps{
			DB:            nil,
			SupplyChainDB: scDB,
			Graph:         fakeServiceIntelGraph{workloadID: "workload:checkout", name: "checkout"},
			Logger:        logger,
		}); err != nil {
			t.Fatalf("mount: %v", err)
		}
		rec := doServiceIntelRequest(t, mux, http.MethodGet, serviceIntelRoute, true)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200; body=%s", rec.Code, rec.Body.String())
		}
		if scConn.dials.Load() == 0 {
			t.Fatal("SupplyChainDB was not dialed; expected supply-chain source to query SupplyChainDB")
		}
		logs := logBuf.String()
		if !strings.Contains(logs, "serviceintel.supply_chain_load_error") {
			t.Errorf("logs = %q; want serviceintel.supply_chain_load_error", logs)
		}
		if strings.Contains(logs, "serviceintel.incident_load_error") {
			t.Errorf("logs = %q; unexpected incident load error when DB is nil", logs)
		}
	})

	t.Run("nil_supply_chain_db_falls_back_to_db", func(t *testing.T) {
		t.Parallel()
		primaryDB, primaryConn := newCountingFailDB(t, "primary-fallback")
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
		mux := http.NewServeMux()
		if err := coreserve.MountServiceIntelligenceReport(mux, coreserve.ServiceIntelligenceReportDeps{
			DB:            primaryDB,
			SupplyChainDB: nil,
			Graph:         fakeServiceIntelGraph{workloadID: "workload:checkout", name: "checkout"},
			Logger:        logger,
		}); err != nil {
			t.Fatalf("mount: %v", err)
		}
		rec := doServiceIntelRequest(t, mux, http.MethodGet, serviceIntelRoute, true)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200; body=%s", rec.Code, rec.Body.String())
		}
		if primaryConn.dials.Load() < 2 {
			t.Fatalf("primary DB dials = %d; want >= 2 (incidents + supply-chain fallback)", primaryConn.dials.Load())
		}
		logs := logBuf.String()
		if !strings.Contains(logs, "serviceintel.incident_load_error") {
			t.Errorf("logs = %q; want serviceintel.incident_load_error", logs)
		}
		if !strings.Contains(logs, "serviceintel.supply_chain_load_error") {
			t.Errorf("logs = %q; want serviceintel.supply_chain_load_error", logs)
		}
	})

	t.Run("split_db_and_supply_chain_db_route_independently", func(t *testing.T) {
		t.Parallel()
		primaryDB, primaryConn := newCountingFailDB(t, "primary-split")
		scDB, scConn := newCountingFailDB(t, "supply-chain-split")
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
		mux := http.NewServeMux()
		if err := coreserve.MountServiceIntelligenceReport(mux, coreserve.ServiceIntelligenceReportDeps{
			DB:                    primaryDB,
			SupplyChainDB:         scDB,
			ReadImpactFromWinners: true,
			Graph:                 fakeServiceIntelGraph{workloadID: "workload:checkout", name: "checkout"},
			Logger:                logger,
		}); err != nil {
			t.Fatalf("mount: %v", err)
		}
		rec := doServiceIntelRequest(t, mux, http.MethodGet, serviceIntelRoute, true)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200; body=%s", rec.Code, rec.Body.String())
		}
		if primaryConn.dials.Load() == 0 {
			t.Fatal("primary DB dials = 0; want >= 1 for incidents source")
		}
		if scConn.dials.Load() == 0 {
			t.Fatal("SupplyChainDB dials = 0; want >= 1 for supply-chain source")
		}
	})

	t.Run("entity_db_backed_stores_use_primary_db", func(t *testing.T) {
		t.Parallel()
		primaryDB, primaryConn := newCountingFailDB(t, "entity-cicd")
		mux := http.NewServeMux()
		if err := coreserve.MountServiceIntelligenceReport(mux, coreserve.ServiceIntelligenceReportDeps{
			DB:    primaryDB,
			Graph: fakeServiceIntelGraph{workloadID: "workload:checkout", name: "checkout", repoID: "repo:checkout"},
		}); err != nil {
			t.Fatalf("mount: %v", err)
		}
		rec := doServiceIntelRequest(t, mux, http.MethodGet, serviceIntelRoute, true)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d; want 500 when primary DB fails during entity CI/CD enrichment; body=%s", rec.Code, rec.Body.String())
		}
		if primaryConn.dials.Load() == 0 {
			t.Fatal("primary DB dials = 0; want >= 1 from entity.Handler DB-backed stores")
		}
	})
}

func TestMountServiceIntelligenceReportNilLoggerUsesDefault(t *testing.T) {
	t.Parallel()
	scDB, scConn := newCountingFailDB(t, "default-logger")

	mux := http.NewServeMux()
	if err := coreserve.MountServiceIntelligenceReport(mux, coreserve.ServiceIntelligenceReportDeps{
		SupplyChainDB: scDB,
		Graph:         fakeServiceIntelGraph{workloadID: "workload:checkout", name: "checkout"},
		Logger:        nil,
	}); err != nil {
		t.Fatalf("mount: %v", err)
	}
	rec := doServiceIntelRequest(t, mux, http.MethodGet, serviceIntelRoute, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; want 200; body=%s", rec.Code, rec.Body.String())
	}
	if scConn.dials.Load() == 0 {
		t.Fatal("SupplyChainDB dials = 0; want >= 1 so nil-logger warning path ran without panic")
	}
}
