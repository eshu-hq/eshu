// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type readRouteStubRows struct {
	rows [][]any
	idx  int
}

func (r *readRouteStubRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *readRouteStubRows) Scan(dest ...any) error {
	row := r.rows[r.idx-1]
	if len(dest) != len(row) {
		return fmt.Errorf("scan column count %d != %d", len(dest), len(row))
	}
	for i := range dest {
		if err := assignReadRouteStubValue(dest[i], row[i]); err != nil {
			return err
		}
	}
	return nil
}

func (r *readRouteStubRows) Err() error   { return nil }
func (r *readRouteStubRows) Close() error { return nil }

type readRouteStubRow struct{ values []any }

func (r *readRouteStubRow) Scan(dest ...any) error {
	if len(dest) != len(r.values) {
		return fmt.Errorf("scan column count %d != %d", len(dest), len(r.values))
	}
	for i := range dest {
		if err := assignReadRouteStubValue(dest[i], r.values[i]); err != nil {
			return err
		}
	}
	return nil
}

func assignReadRouteStubValue(dst, src any) error {
	switch d := dst.(type) {
	case *bool:
		*d = src.(bool)
	case *string:
		*d = src.(string)
	case *[]byte:
		*d = append((*d)[:0], src.([]byte)...)
	case *time.Time:
		*d = src.(time.Time)
	case *sql.NullInt64:
		*d = src.(sql.NullInt64)
	default:
		return fmt.Errorf("unsupported scan destination %T", dst)
	}
	return nil
}

// readRouteStubStore implements db.ReadStore for real impact Postgres stores so
// handler tests execute production route selection and countRoute end-to-end.
type readRouteStubStore struct {
	supportsReady bool
	explainRows   [][]any
	onExplainCall func(call int, query string) [][]any
	explainCalls  int
}

func (s *readRouteStubStore) query(query string, inSnapshot bool) (db.Rows, error) {
	switch {
	case strings.Contains(query, "set_config('jit'"):
		return &readRouteStubRows{rows: [][]any{{"off"}}}, nil
	case strings.Contains(query, "supply_chain_impact_finding_supports_backfill"):
		return &readRouteStubRows{rows: [][]any{{s.supportsReady}}}, nil
	case query == impact.SelectWinnersWatermarkQuery:
		return &readRouteStubRows{rows: [][]any{{time.Now().UTC()}}}, nil
	default:
		if inSnapshot && (s.onExplainCall != nil || len(s.explainRows) > 0) {
			s.explainCalls++
			if s.onExplainCall != nil {
				return &readRouteStubRows{rows: s.onExplainCall(s.explainCalls, query)}, nil
			}
			return &readRouteStubRows{rows: s.explainRows}, nil
		}
		return &readRouteStubRows{}, nil
	}
}

func (s *readRouteStubStore) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	return s.query(query, false)
}

func (s *readRouteStubStore) QueryRowContext(_ context.Context, query string, _ ...any) db.Row {
	if strings.Contains(query, "set_config('jit'") {
		return &readRouteStubRow{values: []any{"off"}}
	}
	return &readRouteStubRow{values: []any{
		sql.NullInt64{Valid: true},
		sql.NullInt64{Valid: true},
		sql.NullInt64{Valid: true},
		sql.NullInt64{Valid: true},
		sql.NullInt64{Valid: true},
		sql.NullInt64{Valid: true},
		[]byte(`[]`), []byte(`[]`),
		sql.NullInt64{Valid: true},
		sql.NullInt64{Valid: true},
	}}
}

func (s *readRouteStubStore) BeginReadOnlySnapshot(context.Context) (db.ReadTransaction, error) {
	return &readRouteStubTx{store: s}, nil
}

type readRouteStubTx struct{ store *readRouteStubStore }

func (tx *readRouteStubTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	return tx.store.query(query, true)
}

func (tx *readRouteStubTx) QueryRowContext(ctx context.Context, query string, args ...any) db.Row {
	return tx.store.QueryRowContext(ctx, query, args...)
}

func (tx *readRouteStubTx) Commit() error   { return nil }
func (tx *readRouteStubTx) Rollback() error { return nil }

func newRealImpactHandler(reader *readRouteStubStore, gate bool, logBuf *bytes.Buffer) *Handler {
	findings := impact.NewPostgresFindingStoreWithReadStore(reader, gate)
	aggregates := impact.NewPostgresAggregateStoreWithReadStore(reader, gate)
	grouped := impact.NewPostgresGroupedInventoryStoreWithReadStore(reader, gate, nil)
	grouped.Now = func() time.Time { return time.Now().UTC() }
	return &Handler{
		ImpactFindings:         findings,
		ImpactExplanations:     findings,
		ImpactAggregates:       aggregates,
		ImpactGroupedInventory: grouped,
		PacketResponder:        stubImpactPacketResponder{},
		Logger:                 slog.New(slog.NewJSONHandler(logBuf, nil)),
	}
}

func serveReadRouteRequest(t *testing.T, handler *Handler, target string, granted bool) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if granted {
		ctx := auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
			Mode:            auth.AuthModeScoped,
			AllowedScopeIDs: []string{"scope:a"},
		})
		req = req.WithContext(ctx)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func explainCandidateRow(factID, findingID string) []any {
	payload := fmt.Sprintf(
		`{"finding_id":%q,"cve_id":"CVE-2026-0001","advisory_id":"GHSA-aaaa-bbbb-cccc","package_id":"pkg:npm/example@1.0.0","repository_id":"repository:r1","impact_status":"affected_exact"}`,
		findingID,
	)
	return []any{factID, "high", []byte(payload)}
}

func stageCompletedRecord(t *testing.T, records []map[string]any, stage string) map[string]any {
	t.Helper()
	var matched map[string]any
	for _, rec := range recordsWithEvent(records, "supply_chain_query.stage_completed") {
		if rec["stage"] == stage {
			if matched != nil {
				t.Fatalf("duplicate stage_completed record for stage %q", stage)
			}
			matched = rec
		}
	}
	if matched == nil {
		t.Fatalf("missing stage_completed record for stage %q; records=%#v", stage, records)
	}
	return matched
}

// TestSupplyChainImpactDoneLogsCarryReadRoute pins #11493: list, count,
// inventory, grouped-inventory, explain, and impact-packet stage_completed logs
// carry read_route matching the route recorded in countRoute, and sibling stages
// never carry read_route.
func TestSupplyChainImpactDoneLogsCarryReadRoute(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		target        string
		gate          bool
		granted       bool
		supportsReady bool
		wantStatus    int
		stage         string
		wantRoute     impact.ReadRoute
		wantErrAttr   bool
	}{
		{"list winners", "/api/v0/supply-chain/impact/findings?cve_id=CVE-2026-0001&limit=10&profile=comprehensive", true, false, true, http.StatusOK, "impact_findings_query", impact.RouteWinners, false},
		{"list winners_supplement", "/api/v0/supply-chain/impact/findings?cve_id=CVE-2026-0001&limit=10&profile=precise", true, false, true, http.StatusOK, "impact_findings_query", impact.RouteWinnersSupplement, false},
		{"list supports_grant", "/api/v0/supply-chain/impact/findings?cve_id=CVE-2026-0001&limit=10", true, true, true, http.StatusOK, "impact_findings_query", impact.RouteSupportsGrant, false},
		{"list supports_image", "/api/v0/supply-chain/impact/findings?image_ref=registry.example/app:1&limit=10", true, false, true, http.StatusOK, "impact_findings_query", impact.RouteSupportsImage, false},
		{"list legacy", "/api/v0/supply-chain/impact/findings?cve_id=CVE-2026-0001&limit=10", false, false, true, http.StatusOK, "impact_findings_query", impact.RouteLegacy, false},
		{"list supports_unavailable", "/api/v0/supply-chain/impact/findings?cve_id=CVE-2026-0001&limit=10&profile=precise", true, false, false, http.StatusServiceUnavailable, "impact_findings_query", impact.RouteWinnersSupplement, true},
		{"count winners", "/api/v0/supply-chain/impact/findings/count?cve_id=CVE-2026-0001&profile=comprehensive", true, false, true, http.StatusOK, "impact_aggregate_count", impact.RouteWinners, false},
		{"count supports_grant", "/api/v0/supply-chain/impact/findings/count?cve_id=CVE-2026-0001", true, true, true, http.StatusOK, "impact_aggregate_count", impact.RouteSupportsGrant, false},
		{"count supports_unavailable", "/api/v0/supply-chain/impact/findings/count?cve_id=CVE-2026-0001&profile=precise", true, false, false, http.StatusServiceUnavailable, "impact_aggregate_count", impact.RouteWinnersSupplement, true},
		{"inventory winners", "/api/v0/supply-chain/impact/inventory?group_by=impact_status&profile=comprehensive", true, false, true, http.StatusOK, "impact_aggregate_inventory", impact.RouteWinners, false},
		{"inventory supports_image", "/api/v0/supply-chain/impact/inventory?group_by=impact_status&image_ref=registry.example/app:1", true, false, true, http.StatusOK, "impact_aggregate_inventory", impact.RouteSupportsImage, false},
		{"grouped inventory winners", "/api/v0/supply-chain/impact/inventory?group_by=service_id&profile=comprehensive", true, false, true, http.StatusOK, impactGroupedInventoryStage, impact.RouteWinners, false},
		{"grouped inventory supports_grant", "/api/v0/supply-chain/impact/inventory?group_by=service_id", true, true, true, http.StatusOK, impactGroupedInventoryStage, impact.RouteSupportsGrant, false},
		{"explain not-found supports_selector", "/api/v0/supply-chain/impact/explain?cve_id=CVE-2026-0001&package_id=pkg:npm/example", true, false, true, http.StatusOK, "impact_explanation_query", impact.RouteSupportsSelector, false},
		{"explain not-found legacy", "/api/v0/supply-chain/impact/explain?cve_id=CVE-2026-0001&package_id=pkg:npm/example", false, false, true, http.StatusOK, "impact_explanation_query", impact.RouteLegacy, false},
		{"packet not-found supports_selector", "/api/v0/investigations/supply-chain/impact/packet?cve_id=CVE-2026-0001&package_id=pkg:npm/example", true, false, true, http.StatusOK, "impact_explanation_query", impact.RouteSupportsSelector, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logBuf bytes.Buffer
			reader := &readRouteStubStore{supportsReady: tc.supportsReady}
			handler := newRealImpactHandler(reader, tc.gate, &logBuf)
			rec := serveReadRouteRequest(t, handler, tc.target, tc.granted)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			records := decodeLogRecords(t, &logBuf)
			stageRec := stageCompletedRecord(t, records, tc.stage)
			if got := stageRec["read_route"]; got != string(tc.wantRoute) {
				t.Fatalf("stage %q read_route = %v, want %q; record = %#v", tc.stage, got, tc.wantRoute, stageRec)
			}
			if got := stageRec["error"]; got != tc.wantErrAttr {
				t.Fatalf("stage %q error = %v, want %v; record = %#v", tc.stage, got, tc.wantErrAttr, stageRec)
			}
			for _, other := range recordsWithEvent(records, "supply_chain_query.stage_completed") {
				if other["stage"] == tc.stage {
					continue
				}
				if _, present := other["read_route"]; present {
					t.Errorf("sibling stage %v unexpectedly carried read_route: %#v", other["stage"], other)
				}
			}
		})
	}
}

// TestExplainDoneLogBranchesCarryReadRoute pins all three explain Done branches
// (found, ambiguous, and public-id miss falling back to selector) plus a refused
// supports probe omitting read_route across both /explain and /packet handlers.
func TestExplainDoneLogBranchesCarryReadRoute(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		target        string
		supportsReady bool
		explainRows   [][]any
		onExplainCall func(call int, query string) [][]any
		wantStatus    int
		wantRoute     impact.ReadRoute
		wantOmitted   bool
		wantErrAttr   bool
	}{
		{
			name:          "explain public_id hit logs supports_finding_id",
			target:        "/api/v0/supply-chain/impact/explain?finding_id=finding:a",
			supportsReady: true,
			explainRows:   [][]any{explainCandidateRow("fact:1", "finding:a")},
			wantStatus:    http.StatusOK,
			wantRoute:     impact.RouteSupportsFindingID,
		},
		{
			name:          "explain public_id miss fallback logs final supports_selector",
			target:        "/api/v0/supply-chain/impact/explain?finding_id=finding:a",
			supportsReady: true,
			onExplainCall: func(call int, _ string) [][]any {
				if call == 1 {
					return nil
				}
				return [][]any{explainCandidateRow("fact:1", "finding:a")}
			},
			wantStatus: http.StatusOK,
			wantRoute:  impact.RouteSupportsSelector,
		},
		{
			name:          "explain ambiguous logs supports_selector",
			target:        "/api/v0/supply-chain/impact/explain?cve_id=CVE-2026-0001&package_id=pkg:npm/example",
			supportsReady: true,
			explainRows:   [][]any{explainCandidateRow("fact:1", "finding:a"), explainCandidateRow("fact:2", "finding:b")},
			wantStatus:    http.StatusOK,
			wantRoute:     impact.RouteSupportsSelector,
		},
		{
			name:          "explain refused supports probe omits read_route",
			target:        "/api/v0/supply-chain/impact/explain?finding_id=finding:a",
			supportsReady: false,
			wantStatus:    http.StatusServiceUnavailable,
			wantOmitted:   true,
			wantErrAttr:   true,
		},
		{
			name:          "packet public_id hit logs supports_finding_id",
			target:        "/api/v0/investigations/supply-chain/impact/packet?finding_id=finding:a",
			supportsReady: true,
			explainRows:   [][]any{explainCandidateRow("fact:1", "finding:a")},
			wantStatus:    http.StatusOK,
			wantRoute:     impact.RouteSupportsFindingID,
		},
		{
			name:          "packet public_id miss fallback logs final supports_selector",
			target:        "/api/v0/investigations/supply-chain/impact/packet?finding_id=finding:a",
			supportsReady: true,
			onExplainCall: func(call int, _ string) [][]any {
				if call == 1 {
					return nil
				}
				return [][]any{explainCandidateRow("fact:1", "finding:a")}
			},
			wantStatus: http.StatusOK,
			wantRoute:  impact.RouteSupportsSelector,
		},
		{
			name:          "packet ambiguous logs supports_selector",
			target:        "/api/v0/investigations/supply-chain/impact/packet?cve_id=CVE-2026-0001&package_id=pkg:npm/example",
			supportsReady: true,
			explainRows:   [][]any{explainCandidateRow("fact:1", "finding:a"), explainCandidateRow("fact:2", "finding:b")},
			wantStatus:    http.StatusOK,
			wantRoute:     impact.RouteSupportsSelector,
		},
		{
			name:          "packet refused supports probe omits read_route",
			target:        "/api/v0/investigations/supply-chain/impact/packet?finding_id=finding:a",
			supportsReady: false,
			wantStatus:    http.StatusServiceUnavailable,
			wantOmitted:   true,
			wantErrAttr:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logBuf bytes.Buffer
			reader := &readRouteStubStore{
				supportsReady: tc.supportsReady,
				explainRows:   tc.explainRows,
				onExplainCall: tc.onExplainCall,
			}
			handler := newRealImpactHandler(reader, true, &logBuf)
			rec := serveReadRouteRequest(t, handler, tc.target, false)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			records := decodeLogRecords(t, &logBuf)
			stageRec := stageCompletedRecord(t, records, "impact_explanation_query")
			if got := stageRec["error"]; got != tc.wantErrAttr {
				t.Fatalf("error = %v, want %v; record = %#v", got, tc.wantErrAttr, stageRec)
			}
			got, present := stageRec["read_route"]
			if tc.wantOmitted {
				if present {
					t.Fatalf("read_route = %v, want omitted when no explain statement ran", got)
				}
				return
			}
			if !present || got != string(tc.wantRoute) {
				t.Fatalf("read_route = %v (present=%v), want %q; record = %#v", got, present, tc.wantRoute, stageRec)
			}
		})
	}
}

// TestSupplyChainImpactDoneLogsOmitReadRouteWhenUnrecorded verifies that a test
// double or custom store that never calls countRoute omits read_route instead of
// logging an empty string.
func TestSupplyChainImpactDoneLogsOmitReadRouteWhenUnrecorded(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	row := failedStageRow()
	handler := &Handler{
		ImpactFindings: &graph.FakeRuntimeContextFindingStore{
			Rows: []impact.FindingRow{row}, ByRepo: map[string]impact.RuntimeContext{},
		},
		ImpactAggregates:       &countingAggregateStore{},
		ImpactGroupedInventory: &fakeGroupedInventoryStore{},
		ImpactExplanations:     &evidenceExplanationStore{row: impact.ExplanationRow{Finding: row}},
		PacketResponder:        stubImpactPacketResponder{},
		Logger:                 slog.New(slog.NewJSONHandler(&logBuf, nil)),
	}
	for _, target := range []string{
		failedStageRoute,
		"/api/v0/supply-chain/impact/findings/count?cve_id=CVE-2026-0001",
		"/api/v0/supply-chain/impact/inventory?group_by=impact_status",
		"/api/v0/supply-chain/impact/inventory?group_by=service_id",
		"/api/v0/supply-chain/impact/explain?finding_id=finding-1",
		"/api/v0/investigations/supply-chain/impact/packet?finding_id=finding-1",
	} {
		rec := serveReadRouteRequest(t, handler, target, false)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200; body = %s", target, rec.Code, rec.Body.String())
		}
	}
	for _, completed := range recordsWithEvent(decodeLogRecords(t, &logBuf), "supply_chain_query.stage_completed") {
		if _, present := completed["read_route"]; present {
			t.Fatalf("unrecorded store unexpectedly logged read_route: %#v", completed)
		}
	}
}
