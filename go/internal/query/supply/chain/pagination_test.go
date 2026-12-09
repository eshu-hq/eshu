// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type stubImpactPaginationFindingsStore struct {
	rows []impact.FindingRow
}

func (s stubImpactPaginationFindingsStore) ListSupplyChainImpactFindings(_ context.Context, _ impact.FindingFilter) ([]impact.FindingRow, error) {
	return s.rows, nil
}

type stubImpactPaginationAggregateStore struct {
	total int
	calls int
	err   error
}

func (s *stubImpactPaginationAggregateStore) CountSupplyChainImpactFindings(_ context.Context, _ impact.AggregateFilter) (impact.AggregateCount, error) {
	s.calls++
	if s.err != nil {
		return impact.AggregateCount{}, s.err
	}
	return impact.AggregateCount{TotalFindings: s.total}, nil
}

func (s *stubImpactPaginationAggregateStore) SupplyChainImpactInventory(_ context.Context, _ impact.AggregateFilter, _ impact.InventoryDimension, _, _ int) (impact.AggregateInventoryPage, error) {
	return impact.AggregateInventoryPage{}, nil
}

type stubAlertPaginationStore struct {
	rows []SecurityAlertReconciliationRow
}

func (s stubAlertPaginationStore) ListSecurityAlertReconciliations(_ context.Context, _ SecurityAlertReconciliationFilter) ([]SecurityAlertReconciliationRow, error) {
	return s.rows, nil
}

type stubAlertPaginationAggregateStore struct {
	total int
	calls int
	err   error
}

func (s *stubAlertPaginationAggregateStore) CountSecurityAlertReconciliations(_ context.Context, _ SecurityAlertReconciliationAggregateFilter) (SecurityAlertReconciliationAggregateCount, error) {
	s.calls++
	if s.err != nil {
		return SecurityAlertReconciliationAggregateCount{}, s.err
	}
	return SecurityAlertReconciliationAggregateCount{TotalReconciliations: s.total}, nil
}

func (s *stubAlertPaginationAggregateStore) SecurityAlertReconciliationInventory(_ context.Context, _ SecurityAlertReconciliationAggregateFilter, _ SecurityAlertReconciliationInventoryDimension, _, _ int) ([]SecurityAlertReconciliationInventoryRow, error) {
	return nil, nil
}

func TestListImpactFindingsCanonicalPagination(t *testing.T) {
	t.Parallel()

	row := func(id string) impact.FindingRow {
		return impact.FindingRow{FindingID: id, CVEID: "CVE-2026-0001", Status: "affected_exact"}
	}

	t.Run("single page exact without calling aggregate store", func(t *testing.T) {
		t.Parallel()
		agg := &stubImpactPaginationAggregateStore{total: 99}
		h := &Handler{
			ImpactFindings:   stubImpactPaginationFindingsStore{rows: []impact.FindingRow{row("f1"), row("f2")}},
			ImpactAggregates: agg,
		}
		mux := http.NewServeMux()
		h.Mount(mux)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/findings?cve_id=CVE-2026-0001&limit=2", nil)
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if agg.calls != 0 {
			t.Fatalf("aggregate store calls = %d, want 0 for non-truncated first page", agg.calls)
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		p := body["pagination"].(map[string]any)
		if p["mode"] != "cursor" || int(p["total_count"].(float64)) != 2 || p["total_count_accuracy"] != "exact" ||
			int(p["total_pages"].(float64)) != 1 || int(p["current_page"].(float64)) != 1 || p["has_more"] != false ||
			p["suggested_rollup_tool"] != "count_supply_chain_impact_findings" {
			t.Fatalf("unexpected pagination: %#v", p)
		}
		if _, hasNext := p["next_args"]; hasNext {
			t.Fatalf("expected omitted next_args, got %#v", p["next_args"])
		}
	})

	t.Run("truncated with aggregate store emits exact total and cursor next_args", func(t *testing.T) {
		t.Parallel()
		agg := &stubImpactPaginationAggregateStore{total: 5}
		h := &Handler{
			ImpactFindings:   stubImpactPaginationFindingsStore{rows: []impact.FindingRow{row("f1"), row("f2"), row("f3")}},
			ImpactAggregates: agg,
		}
		mux := http.NewServeMux()
		h.Mount(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/findings?cve_id=CVE-2026-0001&limit=2", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		p := body["pagination"].(map[string]any)
		if p["mode"] != "cursor" || int(p["returned"].(float64)) != 2 || int(p["total_count"].(float64)) != 5 ||
			p["total_count_accuracy"] != "exact" || int(p["total_pages"].(float64)) != 3 ||
			int(p["current_page"].(float64)) != 1 || p["has_more"] != true {
			t.Fatalf("unexpected pagination: %#v", p)
		}
		next := p["next_args"].(map[string]any)
		if next["after_finding_id"] != "f2" {
			t.Fatalf("next_args = %#v, want after_finding_id=f2", next)
		}
	})

	t.Run("truncated without aggregate store falls back to lower_bound and cursor page sets current_page 0", func(t *testing.T) {
		t.Parallel()
		h := &Handler{
			ImpactFindings: stubImpactPaginationFindingsStore{rows: []impact.FindingRow{row("f3"), row("f4"), row("f5")}},
		}
		mux := http.NewServeMux()
		h.Mount(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/findings?cve_id=CVE-2026-0001&limit=2&after_finding_id=f2", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		p := body["pagination"].(map[string]any)
		if int(p["total_count"].(float64)) != 3 || p["total_count_accuracy"] != "lower_bound" ||
			int(p["current_page"].(float64)) != 0 || p["has_more"] != true {
			t.Fatalf("unexpected pagination: %#v", p)
		}
	})

	t.Run("empty scoped grant emits canonical pagination", func(t *testing.T) {
		t.Parallel()
		h := &Handler{}
		mux := http.NewServeMux()
		h.Mount(mux)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/findings?cve_id=CVE-2026-0001&limit=10", nil)
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{Mode: auth.AuthModeScoped}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		p := body["pagination"].(map[string]any)
		if int(p["total_count"].(float64)) != 0 || int(p["total_pages"].(float64)) != 0 || p["total_count_accuracy"] != "exact" {
			t.Fatalf("unexpected empty-grant pagination: %#v", p)
		}
	})
}

func TestListSecurityAlertReconciliationsCanonicalPagination(t *testing.T) {
	t.Parallel()

	row := func(id string) SecurityAlertReconciliationRow {
		return SecurityAlertReconciliationRow{ReconciliationID: id, ReconciliationStatus: "matched"}
	}

	t.Run("truncated with aggregate store emits exact total and cursor next_args", func(t *testing.T) {
		t.Parallel()
		agg := &stubAlertPaginationAggregateStore{total: 7}
		h := &Handler{
			SecurityAlerts:          stubAlertPaginationStore{rows: []SecurityAlertReconciliationRow{row("r1"), row("r2"), row("r3")}},
			SecurityAlertAggregates: agg,
		}
		mux := http.NewServeMux()
		h.Mount(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/security-alerts/reconciliations?cve_id=CVE-2026-0001&limit=2", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		p := body["pagination"].(map[string]any)
		if p["mode"] != "cursor" || int(p["returned"].(float64)) != 2 || int(p["total_count"].(float64)) != 7 ||
			p["total_count_accuracy"] != "exact" || int(p["total_pages"].(float64)) != 4 ||
			int(p["current_page"].(float64)) != 1 || p["has_more"] != true ||
			p["suggested_rollup_tool"] != "count_security_alert_reconciliations" {
			t.Fatalf("unexpected pagination: %#v", p)
		}
		next := p["next_args"].(map[string]any)
		if next["after_reconciliation_id"] != "r2" {
			t.Fatalf("next_args = %#v, want after_reconciliation_id=r2", next)
		}
	})

	t.Run("truncated without aggregate store falls back to lower_bound", func(t *testing.T) {
		t.Parallel()
		h := &Handler{
			SecurityAlerts: stubAlertPaginationStore{rows: []SecurityAlertReconciliationRow{row("r3"), row("r4"), row("r5")}},
		}
		mux := http.NewServeMux()
		h.Mount(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/security-alerts/reconciliations?cve_id=CVE-2026-0001&limit=2&after_reconciliation_id=r2", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		p := body["pagination"].(map[string]any)
		if int(p["total_count"].(float64)) != 3 || p["total_count_accuracy"] != "lower_bound" ||
			int(p["current_page"].(float64)) != 0 || p["has_more"] != true {
			t.Fatalf("unexpected pagination: %#v", p)
		}
	})

	t.Run("empty scoped grant emits canonical pagination", func(t *testing.T) {
		t.Parallel()
		h := &Handler{}
		mux := http.NewServeMux()
		h.Mount(mux)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/security-alerts/reconciliations?cve_id=CVE-2026-0001&limit=10", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{Mode: auth.AuthModeScoped}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var env querycontract.ResponseEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		data := env.Data.(map[string]any)
		p := data["pagination"].(map[string]any)
		if int(p["total_count"].(float64)) != 0 || int(p["total_pages"].(float64)) != 0 || p["total_count_accuracy"] != "exact" {
			t.Fatalf("unexpected empty-grant pagination: %#v", p)
		}
	})
}

func TestSupplyChainPaginationAggregateCountErrorDegradesAndRecordsTelemetry(t *testing.T) {
	// Not parallel: swaps package-global queryHandlerTracer.
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	prevTracer := queryHandlerTracer
	queryHandlerTracer = provider.Tracer("supply-chain-pagination-count-error-test")
	t.Cleanup(func() { queryHandlerTracer = prevTracer })

	t.Run("impact findings aggregate error degrades to lower_bound with warn log and span error", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
		agg := &stubImpactPaginationAggregateStore{err: errors.New("aggregate count timeout")}
		h := &Handler{
			ImpactFindings: stubImpactPaginationFindingsStore{rows: []impact.FindingRow{
				{FindingID: "f1", CVEID: "CVE-2026-0001", Status: "affected_exact"},
				{FindingID: "f2", CVEID: "CVE-2026-0001", Status: "affected_exact"},
				{FindingID: "f3", CVEID: "CVE-2026-0001", Status: "affected_exact"},
			}},
			ImpactAggregates: agg,
			Logger:           logger,
		}
		mux := http.NewServeMux()
		h.Mount(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/findings?cve_id=CVE-2026-0001&limit=2", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		p := body["pagination"].(map[string]any)
		if int(p["total_count"].(float64)) != 3 || p["total_count_accuracy"] != "lower_bound" || p["has_more"] != true {
			t.Fatalf("unexpected degraded pagination: %#v", p)
		}
		if !strings.Contains(logBuf.String(), `"stage":"impact_findings_count"`) || !strings.Contains(logBuf.String(), `"level":"WARN"`) {
			t.Fatalf("expected WARN stage log for impact_findings_count, got:\n%s", logBuf.String())
		}
		foundSpanErr := false
		for _, sp := range recorder.Ended() {
			for _, ev := range sp.Events() {
				if ev.Name == "exception" {
					foundSpanErr = true
				}
			}
		}
		if !foundSpanErr {
			t.Fatalf("expected span RecordError exception event on impact findings count failure")
		}
	})

	t.Run("security alert aggregate error degrades to lower_bound with warn log and span error", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
		agg := &stubAlertPaginationAggregateStore{err: errors.New("alert count timeout")}
		h := &Handler{
			SecurityAlerts: stubAlertPaginationStore{rows: []SecurityAlertReconciliationRow{
				{ReconciliationID: "r1", ReconciliationStatus: "matched"},
				{ReconciliationID: "r2", ReconciliationStatus: "matched"},
				{ReconciliationID: "r3", ReconciliationStatus: "matched"},
			}},
			SecurityAlertAggregates: agg,
			Logger:                  logger,
		}
		mux := http.NewServeMux()
		h.Mount(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/security-alerts/reconciliations?cve_id=CVE-2026-0001&limit=2", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		p := body["pagination"].(map[string]any)
		if int(p["total_count"].(float64)) != 3 || p["total_count_accuracy"] != "lower_bound" || p["has_more"] != true {
			t.Fatalf("unexpected degraded pagination: %#v", p)
		}
		if !strings.Contains(logBuf.String(), `"stage":"security_alert_reconciliation_count"`) || !strings.Contains(logBuf.String(), `"level":"WARN"`) {
			t.Fatalf("expected WARN stage log for security_alert_reconciliation_count, got:\n%s", logBuf.String())
		}
		foundSpanErr := false
		for _, sp := range recorder.Ended() {
			if sp.Name() != "query.supply_chain_security_alerts" {
				continue
			}
			for _, ev := range sp.Events() {
				if ev.Name == "exception" {
					foundSpanErr = true
				}
			}
		}
		if !foundSpanErr {
			t.Fatalf("expected span RecordError exception event on security alert count failure")
		}
	})
}
