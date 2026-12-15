// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"encoding/json"
	"fmt"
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
		"f.exploit_available = $exploit_available",
		"f.fix_available = $fix_available",
		"size(coalesce(f.source_services, [])) > 1",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("findings cypher missing %q:\n%s", want, cypher)
		}
	}
	for _, forbidden := range []string{
		"coalesce(f.exploit_available, false)",
		"coalesce(f.fix_available, false)",
	} {
		if strings.Contains(cypher, forbidden) {
			t.Fatalf("findings cypher must not coalesce null bool filter %q:\n%s", forbidden, cypher)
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

			fg := &fakeCVEGraph{
				handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
					if strings.Contains(cypher, "AS total_findings") {
						return []map[string]any{
							{
								"total_findings":           int64(7),
								"exploit_available_count":  int64(1),
								"fix_available_count":      int64(4),
								"cross_tool_deduped_count": int64(2),
								"exploit_populated_count":  int64(7),
								"fix_populated_count":      int64(7),
								"total_groups":             int64(1),
							},
						}, nil
					}
					return []map[string]any{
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
						},
					}, nil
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
			wantCalls := 2
			if tc.wantGroupBy == "account_id" {
				wantCalls = 3
			}
			if len(fg.calls) != wantCalls {
				t.Fatalf("graph calls = %d, want %d", len(fg.calls), wantCalls)
			}
			if !strings.Contains(fg.calls[1].cypher, tc.wantSnippet) {
				t.Fatalf("cypher for %s missing %q:\n%s", tc.wantGroupBy, tc.wantSnippet, fg.calls[1].cypher)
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

	fg := &fakeCVEGraph{
		handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "AS total_findings") {
				return []map[string]any{
					{
						"total_findings":           int64(10),
						"exploit_available_count":  int64(0),
						"fix_available_count":      int64(0),
						"cross_tool_deduped_count": int64(1),
						"vuln_total":               int64(10),
						"vuln_exploit_populated":   int64(0),
						"vuln_fix_populated":       int64(2),
						"total_groups":             int64(1),
					},
				}, nil
			}
			return []map[string]any{
				{
					"key":                      "inspector2",
					"count":                    int64(10),
					"critical_count":           int64(3),
					"high_count":               int64(7),
					"exploit_available_count":  int64(0),
					"fix_available_count":      int64(0),
					"cross_tool_deduped_count": int64(1),
				},
			}, nil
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

func TestSecurityFindingsSummaryMultiResourceTypeTruncationAndByteBudget(t *testing.T) {
	t.Parallel()

	t.Run("resource_type_trims_empty_strings_and_preserves_distinct_finding_totals", func(t *testing.T) {
		t.Parallel()
		fg := &fakeCVEGraph{
			handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
				if strings.Contains(cypher, "AS total_findings") {
					return []map[string]any{
						{
							"total_findings":           int64(1),
							"exploit_available_count":  int64(1),
							"fix_available_count":      int64(1),
							"cross_tool_deduped_count": int64(1),
							"exploit_populated_count":  int64(1),
							"fix_populated_count":      int64(1),
							"total_groups":             int64(2),
						},
					}, nil
				}
				return []map[string]any{
					{
						"key":                      "aws_ec2_instance",
						"count":                    int64(1),
						"critical_count":           int64(1),
						"exploit_available_count":  int64(1),
						"fix_available_count":      int64(1),
						"cross_tool_deduped_count": int64(1),
					},
					{
						"key":                      "aws_ebs_volume",
						"count":                    int64(1),
						"critical_count":           int64(1),
						"exploit_available_count":  int64(1),
						"fix_available_count":      int64(1),
						"cross_tool_deduped_count": int64(1),
					},
				}, nil
			},
		}
		h := &Handler{Neo4j: fg, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings/summary?group_by=resource_type", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if len(fg.calls) < 2 {
			t.Fatalf("expected totals + grouped graph calls, got %d", len(fg.calls))
		}
		if !strings.Contains(fg.calls[1].cypher, "trim(coalesce(rel.resource_type, '')) <> ''") {
			t.Fatalf("resource_type query must guard empty strings with trim(coalesce(...)):\n%s", fg.calls[1].cypher)
		}
		var env struct {
			Data SecurityFindingsSummaryResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		// One finding touching 2 resource types must keep total_findings == 1 (not 2!).
		if env.Data.TotalFindings != 1 {
			t.Fatalf("total_findings = %d, want 1 (distinct findings across resource types)", env.Data.TotalFindings)
		}
		if env.Data.Totals.ExploitAvailable != 1 || env.Data.Totals.FixAvailable != 1 || env.Data.Totals.CrossToolDeduped != 1 {
			t.Fatalf("totals = %+v, want distinct totals 1/1/1", env.Data.Totals)
		}
		if len(env.Data.Groups) != 2 {
			t.Fatalf("groups len = %d, want 2", len(env.Data.Groups))
		}
	})

	t.Run("over_200_groups_preserves_exact_totals_omission_total_and_byte_ceiling", func(t *testing.T) {
		t.Parallel()
		manyGroups := make([]map[string]any, 0, maxSummaryGroups+1)
		for i := 0; i < maxSummaryGroups+1; i++ {
			manyGroups = append(manyGroups, map[string]any{
				"key":                      fmt.Sprintf("PACKAGE_VULNERABILITY/CVE-2026-%05d", i),
				"count":                    int64(10),
				"critical_count":           int64(2),
				"high_count":               int64(8),
				"exploit_available_count":  int64(1),
				"fix_available_count":      int64(5),
				"cross_tool_deduped_count": int64(1),
			})
		}
		fg := &fakeCVEGraph{
			handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
				if strings.Contains(cypher, "AS total_findings") {
					return []map[string]any{
						{
							"total_findings":           int64(2500),
							"exploit_available_count":  int64(250),
							"fix_available_count":      int64(1250),
							"cross_tool_deduped_count": int64(250),
							"exploit_populated_count":  int64(2500),
							"fix_populated_count":      int64(2500),
							"total_groups":             int64(250),
						},
					}, nil
				}
				return manyGroups, nil
			},
		}
		h := &Handler{Neo4j: fg, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings/summary?group_by=finding_type", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rec.Body.Len() > maxSummaryResponseBytes {
			t.Fatalf("serialized summary response = %d bytes, want <= %d bytes", rec.Body.Len(), maxSummaryResponseBytes)
		}
		var env struct {
			Data  SecurityFindingsSummaryResponse `json:"data"`
			Truth querycontract.TruthEnvelope     `json:"truth"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.TotalFindings != 2500 {
			t.Fatalf("total_findings = %d, want 2500 (must not undercount when truncated)", env.Data.TotalFindings)
		}
		if env.Data.Totals.ExploitAvailable != 250 || env.Data.Totals.FixAvailable != 1250 || env.Data.Totals.CrossToolDeduped != 250 {
			t.Fatalf("totals = %+v, want 250/1250/250", env.Data.Totals)
		}
		if !env.Data.Truncated || !env.Truth.Truncated {
			t.Fatalf("expected truncated=true on data and truth")
		}
		if len(env.Data.Groups) == 0 || len(env.Data.Groups) >= maxSummaryGroups {
			t.Fatalf("groups len = %d, expected non-empty trimmed prefix under byte budget", len(env.Data.Groups))
		}
		groupOmissionTotal := -1
		for _, om := range env.Truth.Omissions {
			if om.Section == "groups" {
				groupOmissionTotal = om.Total
			}
		}
		if groupOmissionTotal != 250 {
			t.Fatalf("groups omission Total = %d, want 250 (totalGroupCount); omissions=%+v", groupOmissionTotal, env.Truth.Omissions)
		}
	})
}

// TestSummaryExploitFixOmissionsScopedToVulnerabilities12853 is the #12853 A4
// regression: exploit/fix population is only meaningful for vulnerability
// findings, so threat/posture summaries must emit zero NOT_OBSERVED omissions
// for them, while unpopulated vulnerability findings still emit them.
func TestSummaryExploitFixOmissionsScopedToVulnerabilities12853(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		totals      map[string]any
		wantExploit int // -1 means no omission
		wantFix     int
	}{
		{"threat_only", map[string]any{"total_findings": int64(10), "vuln_total": int64(0), "vuln_exploit_populated": int64(0), "vuln_fix_populated": int64(0), "total_groups": int64(1)}, -1, -1},
		{"vuln_unpopulated", map[string]any{"total_findings": int64(10), "vuln_total": int64(4), "vuln_exploit_populated": int64(1), "vuln_fix_populated": int64(4), "total_groups": int64(1)}, 3, -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fg := &fakeCVEGraph{handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
				if strings.Contains(cypher, "AS total_findings") {
					return []map[string]any{tc.totals}, nil
				}
				return []map[string]any{{"key": "guardduty", "count": int64(10), "critical_count": int64(1)}}, nil
			}}
			h := &Handler{Neo4j: fg, Profile: querycontract.ProfileLocalAuthoritative}
			mux := http.NewServeMux()
			h.Mount(mux)
			req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings/summary?group_by=source_service", nil)
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(fg.calls[0].cypher, "vuln_total") || !strings.Contains(fg.calls[0].cypher, "= 'vulnerability'") {
				t.Fatalf("totals cypher must scope exploit/fix population to vulnerabilities:\n%s", fg.calls[0].cypher)
			}
			var env struct {
				Truth querycontract.TruthEnvelope `json:"truth"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatal(err)
			}
			seen := map[string]int{"exploit_available": -1, "fix_available": -1}
			for _, om := range env.Truth.Omissions {
				if _, ok := seen[om.Section]; ok {
					seen[om.Section] = om.Total
				}
			}
			if seen["exploit_available"] != tc.wantExploit || seen["fix_available"] != tc.wantFix {
				t.Fatalf("omissions=%+v want exploit=%d fix=%d", env.Truth.Omissions, tc.wantExploit, tc.wantFix)
			}
		})
	}
}

// TestSummarySortAndFieldsBeforeBudget12853 covers #12853 C3: summary sort
// validation/ordering and ?fields= applied before the byte-budget trim.
func TestSummarySortAndFieldsBeforeBudget12853(t *testing.T) {
	t.Parallel()
	many := make([]map[string]any, 0, 60)
	for i := 0; i < 60; i++ {
		many = append(many, map[string]any{
			"key":   fmt.Sprintf("PACKAGE_VULNERABILITY/CVE-2026-%05d-%s", i, strings.Repeat("x", 160)),
			"count": int64(10), "critical_count": int64(2), "high_count": int64(8),
			"exploit_available_count": int64(1), "fix_available_count": int64(5), "cross_tool_deduped_count": int64(1),
		})
	}
	newMux := func() (*fakeCVEGraph, *http.ServeMux) {
		fg := &fakeCVEGraph{handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "AS total_findings") {
				return []map[string]any{{"total_findings": int64(600), "vuln_total": int64(600), "vuln_exploit_populated": int64(600), "vuln_fix_populated": int64(600), "total_groups": int64(60)}}, nil
			}
			return many, nil
		}}
		h := &Handler{Neo4j: fg, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		h.Mount(mux)
		return fg, mux
	}
	get := func(mux *http.ServeMux, url string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	for sort, want := range map[string]string{
		"count_desc": "ORDER BY count DESC", "critical_desc": "critical_count DESC", "key_asc": "ORDER BY key ASC",
	} {
		fg, mux := newMux()
		rec := get(mux, "/api/v0/security/findings/summary?group_by=finding_type&sort="+sort)
		if rec.Code != 200 {
			t.Fatalf("sort=%s status=%d body=%s", sort, rec.Code, rec.Body.String())
		}
		// Summary sort lives on parsedFindingsSummaryQuery, not echoed into
		// SecurityFindingsFilters.Sort (that field carries list sorts).
		if strings.Contains(rec.Body.String(), `"sort":"`+sort+`"`) {
			t.Fatalf("sort=%s must not echo into filters.sort: %s", sort, rec.Body.String())
		}
		if len(fg.calls) < 2 || !strings.Contains(fg.calls[1].cypher, want) {
			t.Fatalf("sort=%s cypher missing %q:\n%v", sort, want, fg.calls)
		}
	}
	_, mux := newMux()
	if rec := get(mux, "/api/v0/security/findings/summary?sort=bogus"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid sort status=%d want 400", rec.Code)
	}
	countGroups := func(url string) int {
		_, m := newMux()
		rec := get(m, url)
		if rec.Code != 200 {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		return strings.Count(rec.Body.String(), `"key"`)
	}
	full := countGroups("/api/v0/security/findings/summary?group_by=finding_type&limit=60")
	narrow := countGroups("/api/v0/security/findings/summary?group_by=finding_type&limit=60&fields=key,count")
	if narrow <= full {
		t.Fatalf("fields=key,count fit %d groups, want > full %d", narrow, full)
	}
	if maxSummaryResponseBytes <= 4096 {
		t.Fatalf("maxSummaryResponseBytes=%d want >4096", maxSummaryResponseBytes)
	}
}

// TestBuildFindingsSummaryOmissionsMixedAndNullCategory12853 pins #12853 A4
// for mixed threat+vulnerability and null-category corpora: exploit/fix
// NOT_OBSERVED totals count only vulnerability findings, and a corpus with
// no vulnerability findings (threat-only or null category, which the totals
// Cypher coalesces to ”) emits none.
func TestBuildFindingsSummaryOmissionsMixedAndNullCategory12853(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		agg       decodedSummaryAggregate
		wantSect  []string
		wantTotal []int
	}{
		"mixed_threat_and_vulnerability": {
			agg: decodedSummaryAggregate{
				TotalFindings: 10, VulnTotal: 4, VulnExploitPopulated: 1, VulnFixPopulated: 4,
			},
			wantSect: []string{"exploit_available"}, wantTotal: []int{3},
		},
		"null_category_only": {
			agg: decodedSummaryAggregate{
				TotalFindings: 6, VulnTotal: 0, VulnExploitPopulated: 0, VulnFixPopulated: 0,
			},
			wantSect: nil, wantTotal: nil,
		},
		"mixed_both_missing": {
			agg: decodedSummaryAggregate{
				TotalFindings: 9, VulnTotal: 5, VulnExploitPopulated: 2, VulnFixPopulated: 0,
			},
			wantSect: []string{"exploit_available", "fix_available"}, wantTotal: []int{3, 5},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := buildFindingsSummaryOmissions(tc.agg, nil)
			if len(got) != len(tc.wantSect) {
				t.Fatalf("omissions=%+v want sections %v", got, tc.wantSect)
			}
			for i := range got {
				if got[i].Section != tc.wantSect[i] || got[i].Total != tc.wantTotal[i] {
					t.Fatalf("omission[%d]=%+v want section=%s total=%d", i, got[i], tc.wantSect[i], tc.wantTotal[i])
				}
			}
		})
	}
	// Null category must stay out of vuln_total in Cypher (coalesce to '').
	cypher, _ := buildCloudSecurityFindingsSummaryTotalsQuery(
		querycontract.RepositoryAccessFilter{},
		parsedFindingsSummaryQuery{GroupBy: summaryGroupByAccountID, Filters: SecurityFindingsFilters{Status: "ACTIVE"}},
	)
	if !strings.Contains(cypher, "toLower(coalesce(f.category, '')) = 'vulnerability'") {
		t.Fatalf("totals cypher must scope vuln counts null-safely by category:\n%s", cypher)
	}
}

// TestDelegatedAdminDedupCypherUnionsSourceServices12853 pins the Cypher
// dedup clause unioning source_services across duplicate dedup_key copies
// and decode surfacing that unioned column.
func TestDelegatedAdminDedupCypherUnionsSourceServices12853(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"collect(f) AS dedup_copies",
		"deduped_source_services",
		"coalesce(copy.source_services, [])",
		"s IN acc",
	} {
		if !strings.Contains(delegatedAdminDedupClauseWithServices, want) {
			t.Fatalf("delegatedAdminDedupClauseWithServices missing %q:\n%s", want, delegatedAdminDedupClauseWithServices)
		}
	}
	if strings.Contains(delegatedAdminDedupClause, "deduped_source_services") ||
		strings.Contains(delegatedAdminDedupClause, "UNWIND") {
		t.Fatalf("winner-only delegatedAdminDedupClause must not add union/UNWIND work:\n%s", delegatedAdminDedupClause)
	}
	cypher, _ := buildCloudSecurityFindingsQuery(
		querycontract.RepositoryAccessFilter{},
		parsedFindingsQuery{Limit: 10, Filters: SecurityFindingsFilters{Status: "ACTIVE"}},
	)
	if !strings.Contains(cypher, "deduped_source_services") ||
		!strings.Contains(cypher, "AS source_services") {
		t.Fatalf("list cypher must return unioned source_services when dedup is on:\n%s", cypher)
	}
	summaryCypher, _ := buildCloudSecurityFindingsSummaryTotalsQuery(
		querycontract.RepositoryAccessFilter{},
		parsedFindingsSummaryQuery{GroupBy: summaryGroupByAccountID, Filters: SecurityFindingsFilters{Status: "ACTIVE"}},
	)
	if strings.Contains(summaryCypher, "deduped_source_services") || strings.Contains(summaryCypher, "UNWIND") {
		t.Fatalf("summary cypher must keep winner-only dedup without union overhead:\n%s", summaryCypher)
	}
	item := decodeCloudSecurityFindingRow(map[string]any{
		"uid": "f-1", "source_service": "guardduty",
		"source_services": []any{"guardduty", "securityhub"},
	})
	if len(item.SourceServices) != 2 || item.SourceServices[0] != "guardduty" || item.SourceServices[1] != "securityhub" {
		t.Fatalf("decoded SourceServices=%v want unioned [guardduty securityhub]", item.SourceServices)
	}
}
