// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestSecurityFindingsSummaryCapabilityRegistration(t *testing.T) {
	t.Parallel()

	support, ok := querycontract.CapabilitySupportFor(CapabilitySecurityFindingsSummary)
	if !ok {
		t.Fatalf("capability %q not registered", CapabilitySecurityFindingsSummary)
	}
	if support.LocalLightweightMax != nil {
		t.Fatalf("LocalLightweightMax = %v, want nil", *support.LocalLightweightMax)
	}
	if support.RequiredProfile != querycontract.ProfileLocalAuthoritative {
		t.Fatalf("RequiredProfile = %q, want %q", support.RequiredProfile, querycontract.ProfileLocalAuthoritative)
	}
}

func TestFindingsFilterParityExploitFixDeduped(t *testing.T) {
	t.Parallel()

	fg := &fakeGraphQuery{}
	h := &Handler{Neo4j: fg, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/security/findings?account_id=111122223333&exploit_available=true&fix_available=false&deduped_only=true",
		nil,
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if len(fg.calls) != 1 {
		t.Fatalf("graph calls = %d, want 1", len(fg.calls))
	}
	cypher := fg.calls[0].cypher
	for _, want := range []string{
		"coalesce(f.exploit_available, false) = $exploit_available",
		"coalesce(f.fix_available, false) = $fix_available",
		"size(coalesce(f.source_services, [])) > 1",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("findings cypher missing %q:\n%s", want, cypher)
		}
	}
	if fg.calls[0].params["exploit_available"] != true {
		t.Fatalf("exploit_available param = %v, want true", fg.calls[0].params["exploit_available"])
	}
	if fg.calls[0].params["fix_available"] != false {
		t.Fatalf("fix_available param = %v, want false", fg.calls[0].params["fix_available"])
	}

	// Invalid bool filters must return 400 on both /findings and /findings/summary.
	for _, bad := range []string{
		"/api/v0/security/findings?exploit_available=maybe",
		"/api/v0/security/findings?fix_available=2",
		"/api/v0/security/findings?deduped_only=yes",
		"/api/v0/security/findings/summary?group_by=unknown_dim",
		"/api/v0/security/findings/summary?exploit_available=nope",
		"/api/v0/security/findings/summary?fix_available=",
		"/api/v0/security/findings/summary?deduped_only=bad",
	} {
		req := httptest.NewRequest(http.MethodGet, bad, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GET %s status = %d, want 400; body=%s", bad, rec.Code, rec.Body.String())
		}
	}
}

func TestSummarizeCloudSecurityFindingsAllGroupByDimensions(t *testing.T) {
	t.Parallel()

	cases := []struct {
		groupBy     string
		wantGroupBy string
		wantSnippet string
	}{
		{"", "account_id", "coalesce(f.account_id, 'unknown')"},
		{"account_id", "account_id", "coalesce(f.account_id, 'unknown')"},
		{"source_service", "source_service", "coalesce(f.source_service, 'unknown')"},
		{"severity", "severity", "coalesce(f.severity_label, 'UNKNOWN')"},
		{"finding_type", "finding_type", "coalesce(f.finding_type, 'unknown')"},
		{"category", "category", "coalesce(f.category, 'uncategorized')"},
		{"resource_type", "resource_type", "OPTIONAL MATCH (f)-[rel:AFFECTS]->(r:CloudResource)"},
	}

	for _, tc := range cases {
		tc := tc
		t.Run("group_by_"+tc.wantGroupBy, func(t *testing.T) {
			t.Parallel()

			fg := &fakeGraphQuery{
				rows: []map[string]any{
					{
						"key":                      "group-a",
						"count":                    int64(7),
						"critical_count":           int64(2),
						"high_count":               int64(5),
						"medium_count":             int64(0),
						"low_count":                int64(0),
						"informational_count":      int64(0),
						"exploit_available_count":  int64(1),
						"fix_available_count":      int64(4),
						"cross_tool_deduped_count": int64(2),
						"exploit_populated_count":  int64(7),
						"fix_populated_count":      int64(7),
					},
				},
			}
			h := &Handler{Neo4j: fg, Profile: querycontract.ProfileLocalAuthoritative}
			mux := http.NewServeMux()
			h.Mount(mux)

			url := "/api/v0/security/findings/summary"
			if tc.groupBy != "" {
				url += "?group_by=" + tc.groupBy
			}
			req := httptest.NewRequest(http.MethodGet, url, nil)
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
			}
			if len(fg.calls) != 1 {
				t.Fatalf("graph calls = %d, want 1", len(fg.calls))
			}
			if !strings.Contains(fg.calls[0].cypher, tc.wantSnippet) {
				t.Fatalf("cypher for %s missing %q:\n%s", tc.wantGroupBy, tc.wantSnippet, fg.calls[0].cypher)
			}

			var env struct {
				Data  SecurityFindingsSummaryResponse `json:"data"`
				Truth querycontract.TruthEnvelope     `json:"truth"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if env.Data.GroupBy != tc.wantGroupBy {
				t.Fatalf("group_by = %q, want %q", env.Data.GroupBy, tc.wantGroupBy)
			}
			if env.Data.TotalFindings != 7 {
				t.Fatalf("total_findings = %d, want 7", env.Data.TotalFindings)
			}
			if env.Data.Totals.ExploitAvailable != 1 || env.Data.Totals.FixAvailable != 4 || env.Data.Totals.CrossToolDeduped != 2 {
				t.Fatalf("totals = %+v, want exploit=1 fix=4 deduped=2", env.Data.Totals)
			}
			if len(env.Data.Groups) != 1 || env.Data.Groups[0].BySeverity["CRITICAL"] != 2 || env.Data.Groups[0].BySeverity["HIGH"] != 5 {
				t.Fatalf("groups = %+v", env.Data.Groups)
			}
			if len(env.Truth.Omissions) != 0 {
				t.Fatalf("omissions = %+v, want empty when exploit/fix are populated", env.Truth.Omissions)
			}
		})
	}
}

func TestSecurityFindingsSummaryUnpopulatedExploitFixOmissions(t *testing.T) {
	t.Parallel()

	fg := &fakeGraphQuery{
		rows: []map[string]any{
			{
				"key":                      "inspector2",
				"count":                    int64(10),
				"critical_count":           int64(3),
				"high_count":               int64(7),
				"exploit_available_count":  int64(0),
				"fix_available_count":      int64(0),
				"cross_tool_deduped_count": int64(1),
				"exploit_populated_count":  int64(0),
				"fix_populated_count":      int64(2),
			},
		},
	}
	h := &Handler{Neo4j: fg, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings/summary?group_by=source_service", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data  SecurityFindingsSummaryResponse `json:"data"`
		Truth querycontract.TruthEnvelope     `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	seenSections := map[string]int{}
	for _, om := range env.Truth.Omissions {
		seenSections[om.Section] = om.Total
	}
	if seenSections["exploit_available"] != 10 {
		t.Fatalf("exploit_available omission total = %d, want 10 (omissions=%+v)", seenSections["exploit_available"], env.Truth.Omissions)
	}
	if seenSections["fix_available"] != 8 {
		t.Fatalf("fix_available omission total = %d, want 8 (omissions=%+v)", seenSections["fix_available"], env.Truth.Omissions)
	}
}

func TestSecurityFindingsSummaryScopedAndEmptyGrant(t *testing.T) {
	t.Parallel()

	// Empty grant short-circuits with zero graph reads.
	fg := &fakeGraphQuery{}
	h := &Handler{Neo4j: fg, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	emptyCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode: auth.AuthModeScoped,
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings/summary", nil).WithContext(emptyCtx)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("empty grant status = %d, want 200", rec.Code)
	}
	if len(fg.calls) != 0 {
		t.Fatalf("empty grant made %d graph calls, want 0", len(fg.calls))
	}

	// Non-empty grant pushes allowed_scope_ids into Cypher.
	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:            auth.AuthModeScoped,
		AllowedScopeIDs: []string{"scope:aws:111122223333"},
	})
	req2 := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings/summary?severity=CRITICAL", nil).WithContext(scopedCtx)
	req2.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("scoped status = %d, want 200", rec2.Code)
	}
	if len(fg.calls) != 1 || !strings.Contains(fg.calls[0].cypher, "f.scope_id IN $allowed_scope_ids") {
		t.Fatalf("expected scoped predicate in Cypher, got calls=%+v", fg.calls)
	}
}

func TestSecurityFindingsSummaryEmitsSpan(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	origTracer := queryHandlerTracer
	queryHandlerTracer = tp.Tracer("test")
	t.Cleanup(func() {
		queryHandlerTracer = origTracer
		_ = tp.Shutdown(context.Background())
	})

	h := &Handler{Neo4j: &fakeGraphQuery{}, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings/summary", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	found := false
	for _, s := range recorder.Ended() {
		if s.Name() == telemetry.SpanQuerySecurityFindingsSummary {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected span %q to be recorded", telemetry.SpanQuerySecurityFindingsSummary)
	}
}
