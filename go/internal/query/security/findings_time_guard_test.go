// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func testFindingRow(uid, lastSeen, firstSeen string, sevRank int64, sevLabel string) map[string]any {
	return map[string]any{
		"uid":            uid,
		"provider":       "aws",
		"source_service": "guardduty",
		"account_id":     "111122223333",
		"region":         "us-east-1",
		"finding_id":     uid,
		"dedup_key":      "dk:" + uid,
		"finding_type":   "UnauthorizedAccess:IAMUser/MaliciousIPCaller",
		"severity_label": sevLabel,
		"severity_rank":  sevRank,
		"record_state":   "ACTIVE",
		"category":       "threat",
		"first_seen_at":  firstSeen,
		"last_seen_at":   lastSeen,
	}
}

// simulateWidenedCypherFilter evaluates the exact lexicographical Cypher
// predicates emitted by buildFindingPredicates against candidate rows so tests
// prove both the ±15h indexed Cypher seek AND the exact-instant Go guard.
func simulateWidenedCypherFilter(rows []map[string]any, params map[string]any) []map[string]any {
	since, hasSince := params["since"].(string)
	until, hasUntil := params["until"].(string)
	fsSince, hasFSSince := params["first_seen_since"].(string)
	fsUntil, hasFSUntil := params["first_seen_until"].(string)

	var out []map[string]any
	for _, row := range rows {
		last := stringValue(row["last_seen_at"])
		first := stringValue(row["first_seen_at"])
		if hasSince && (last == "" || last < since) {
			continue
		}
		if hasUntil && (last == "" || last > until) {
			continue
		}
		if hasFSSince && (first == "" || first < fsSince) {
			continue
		}
		if hasFSUntil && (first == "" || first > fsUntil) {
			continue
		}
		out = append(out, row)
	}
	return out
}

func TestCloudSecurityFindingsTimeGuardLegacyAndCanonicalRows(t *testing.T) {
	t.Parallel()

	t.Run("legacy whole-second and fractional until bounds", func(t *testing.T) {
		t.Parallel()
		corpus := []map[string]any{
			testFindingRow("csf:legacy-equal", "2026-12-15T12:00:00Z", "2026-12-15T11:00:00Z", 4, "HIGH"),
			testFindingRow("csf:legacy-after-ms", "2026-12-15T12:00:00.123Z", "2026-12-15T11:00:00Z", 5, "CRITICAL"),
			testFindingRow("csf:canonical-equal", "2026-12-15T12:00:00.000000000Z", "2026-12-15T11:00:00.000000000Z", 3, "MEDIUM"),
			testFindingRow("csf:canonical-after-ns", "2026-12-15T12:00:00.000000001Z", "2026-12-15T11:00:00.000000000Z", 3, "MEDIUM"),
			testFindingRow("csf:legacy-plus14-equal", "2026-12-16T02:00:00+14:00", "2026-12-15T11:00:00Z", 2, "LOW"),
		}

		var capturedParams map[string]any
		graph := &scriptedSecurityGraph{
			run: func(cypher string, params map[string]any) ([]map[string]any, error) {
				if strings.Contains(cypher, "MATCH (f:CloudSecurityFinding)") {
					capturedParams = params
					return simulateWidenedCypherFilter(corpus, params), nil
				}
				return nil, nil
			},
		}
		h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?until=2026-12-15T12:00:00Z", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if capturedParams["until"] != "2026-12-16T03:00:00Z" {
			t.Fatalf("widened params[until] = %q, want 2026-12-16T03:00:00Z", capturedParams["until"])
		}

		var env struct {
			Data SecurityFindingsResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		gotUIDs := make([]string, 0, len(env.Data.Findings))
		for _, item := range env.Data.Findings {
			gotUIDs = append(gotUIDs, item.UID)
		}
		wantUIDs := []string{"csf:legacy-equal", "csf:canonical-equal", "csf:legacy-plus14-equal"}
		if strings.Join(gotUIDs, ",") != strings.Join(wantUIDs, ",") {
			t.Fatalf("findings UIDs = %v, want %v", gotUIDs, wantUIDs)
		}
		if env.Data.Pagination.TotalCount != 3 || env.Data.Pagination.TotalCountAccuracy != pagination.AccuracyExact {
			t.Fatalf("pagination = %+v, want exact total 3", env.Data.Pagination)
		}
		if env.Data.Filters.Until != "2026-12-15T12:00:00.000000000Z" {
			t.Fatalf("echoed Filters.Until = %q, want canonical UTC nanos", env.Data.Filters.Until)
		}
	})

	t.Run("legacy non-UTC offset since bounds exclude 08:00Z and include 09:30Z and -12:00 equal", func(t *testing.T) {
		t.Parallel()
		corpus := []map[string]any{
			testFindingRow("csf:offset-0800z", "2026-12-08T10:00:00+02:00", "2026-12-08T07:00:00Z", 5, "CRITICAL"),
			testFindingRow("csf:offset-0930z", "2026-12-08T11:30:00+02:00", "2026-12-08T07:00:00Z", 4, "HIGH"),
			testFindingRow("csf:offset-minus12-equal", "2026-12-07T21:00:00-12:00", "2026-12-08T07:00:00Z", 3, "MEDIUM"),
			testFindingRow("csf:canonical-equal", "2026-12-08T09:00:00.000000000Z", "2026-12-08T07:00:00.000000000Z", 2, "LOW"),
			testFindingRow("csf:invalid-ts", "not-a-timestamp", "2026-12-08T07:00:00Z", 5, "CRITICAL"),
		}

		var capturedParams map[string]any
		graph := &scriptedSecurityGraph{
			run: func(cypher string, params map[string]any) ([]map[string]any, error) {
				if strings.Contains(cypher, "MATCH (f:CloudSecurityFinding)") {
					capturedParams = params
					return simulateWidenedCypherFilter(corpus, params), nil
				}
				return nil, nil
			},
		}
		h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?since=2026-12-08T09:00:00Z", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if capturedParams["since"] != "2026-12-07T18:00:00" {
			t.Fatalf("widened params[since] = %q, want 2026-12-07T18:00:00", capturedParams["since"])
		}

		var env struct {
			Data SecurityFindingsResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		gotUIDs := make([]string, 0, len(env.Data.Findings))
		for _, item := range env.Data.Findings {
			gotUIDs = append(gotUIDs, item.UID)
		}
		wantUIDs := []string{"csf:offset-0930z", "csf:offset-minus12-equal", "csf:canonical-equal"}
		if strings.Join(gotUIDs, ",") != strings.Join(wantUIDs, ",") {
			t.Fatalf("findings UIDs = %v, want %v", gotUIDs, wantUIDs)
		}
	})

	t.Run("all four canonical and legacy bounds work identically", func(t *testing.T) {
		t.Parallel()
		corpus := []map[string]any{
			testFindingRow("csf:canonical-in", "2026-12-15T12:00:00.000000000Z", "2026-12-10T08:00:00.000000000Z", 5, "CRITICAL"),
			testFindingRow("csf:legacy-in", "2026-12-15T12:00:00Z", "2026-12-10T10:00:00+02:00", 4, "HIGH"),
			testFindingRow("csf:first-before", "2026-12-15T12:00:00.000000000Z", "2026-12-10T09:59:59+02:00", 5, "CRITICAL"),
			testFindingRow("csf:first-after", "2026-12-15T12:00:00.000000000Z", "2026-12-10T08:00:00.000000001Z", 5, "CRITICAL"),
			testFindingRow("csf:last-before", "2026-12-15T11:59:59.999999999Z", "2026-12-10T08:00:00.000000000Z", 5, "CRITICAL"),
			testFindingRow("csf:last-after", "2026-12-15T12:00:00.000000001Z", "2026-12-10T08:00:00.000000000Z", 5, "CRITICAL"),
		}

		graph := &scriptedSecurityGraph{
			run: func(cypher string, params map[string]any) ([]map[string]any, error) {
				if strings.Contains(cypher, "MATCH (f:CloudSecurityFinding)") {
					return simulateWidenedCypherFilter(corpus, params), nil
				}
				return nil, nil
			},
		}
		h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		h.Mount(mux)

		url := "/api/v0/security/findings?since=2026-12-15T12:00:00Z&until=2026-12-15T12:00:00Z" +
			"&first_seen_since=2026-12-10T08:00:00Z&first_seen_until=2026-12-10T08:00:00Z"
		req := httptest.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data SecurityFindingsResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(env.Data.Findings) != 2 || env.Data.Findings[0].UID != "csf:canonical-in" || env.Data.Findings[1].UID != "csf:legacy-in" {
			t.Fatalf("findings = %+v, want [csf:canonical-in csf:legacy-in]", env.Data.Findings)
		}
	})
}

func TestCloudSecurityFindingsTimeGuardPaginationAndResourceFilter(t *testing.T) {
	t.Parallel()

	// 2 false-positive widened rows (08:00Z via +02:00) + 4 exact matches;
	// paginating with limit=2 must never underfill a page and must report
	// exact total_count=4 across pages.
	corpus := []map[string]any{
		testFindingRow("csf:drop-1", "2026-12-08T10:00:00+02:00", "2026-12-08T07:00:00Z", 5, "CRITICAL"),
		testFindingRow("csf:drop-2", "2026-12-08T10:30:00+02:00", "2026-12-08T07:00:00Z", 5, "CRITICAL"),
		testFindingRow("csf:keep-1", "2026-12-08T11:30:00+02:00", "2026-12-08T07:00:00Z", 4, "HIGH"),
		testFindingRow("csf:keep-2", "2026-12-08T09:15:00Z", "2026-12-08T07:00:00Z", 3, "MEDIUM"),
		testFindingRow("csf:keep-3", "2026-12-08T09:00:00.000000000Z", "2026-12-08T07:00:00Z", 2, "LOW"),
		testFindingRow("csf:keep-4", "2026-12-08T09:05:00Z", "2026-12-08T07:00:00Z", 1, "INFORMATIONAL"),
	}
	for _, row := range corpus {
		row["affected_resources_json"] = `[{"resource_type":"aws_ec2_instance","resource_id":"i-target99"}]`
	}

	graph := &scriptedSecurityGraph{
		run: func(cypher string, params map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "MATCH (f:CloudSecurityFinding)") {
				return simulateWidenedCypherFilter(corpus, params), nil
			}
			return nil, nil
		},
	}
	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	for _, tc := range []struct {
		name        string
		url         string
		wantUIDs    []string
		wantHasMore bool
		wantTotal   int
	}{
		{
			name:        "page 1 is full after dropping widened rows",
			url:         "/api/v0/security/findings?since=2026-12-08T09:00:00Z&limit=2&offset=0",
			wantUIDs:    []string{"csf:keep-1", "csf:keep-2"},
			wantHasMore: true,
			wantTotal:   4,
		},
		{
			name:        "page 2 returns remaining rows with has_more=false",
			url:         "/api/v0/security/findings?since=2026-12-08T09:00:00Z&limit=2&offset=2",
			wantUIDs:    []string{"csf:keep-3", "csf:keep-4"},
			wantHasMore: false,
			wantTotal:   4,
		},
		{
			name:        "resource filter also applies exact-instant time guard",
			url:         "/api/v0/security/findings?resource=i-target99&since=2026-12-08T09:00:00Z&limit=2&offset=0",
			wantUIDs:    []string{"csf:keep-1", "csf:keep-2"},
			wantHasMore: true,
			wantTotal:   4,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.url, nil)
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
			}
			var env struct {
				Data SecurityFindingsResponse `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			gotUIDs := make([]string, 0, len(env.Data.Findings))
			for _, item := range env.Data.Findings {
				gotUIDs = append(gotUIDs, item.UID)
			}
			if strings.Join(gotUIDs, ",") != strings.Join(tc.wantUIDs, ",") {
				t.Fatalf("UIDs = %v, want %v", gotUIDs, tc.wantUIDs)
			}
			if env.Data.Truncated != tc.wantHasMore || env.Data.Pagination.HasMore != tc.wantHasMore {
				t.Fatalf("truncated=%v has_more=%v, want %v", env.Data.Truncated, env.Data.Pagination.HasMore, tc.wantHasMore)
			}
			if env.Data.Pagination.TotalCount != tc.wantTotal || env.Data.Pagination.TotalCountAccuracy != pagination.AccuracyExact {
				t.Fatalf("pagination = %+v, want exact total %d", env.Data.Pagination, tc.wantTotal)
			}
		})
	}
}

func TestCloudSecurityFindingsSummaryTimeGuardLegacyRows(t *testing.T) {
	t.Parallel()

	corpus := []map[string]any{
		{
			"uid":                    "csf:legacy-equal",
			"dedup_key":              "dk:1",
			"has_affected_resources": true,
			"severity_rank":          int64(4),
			"severity_label":         "HIGH",
			"first_seen_at":          "2026-12-08T08:00:00Z",
			"last_seen_at":           "2026-12-15T12:00:00Z",
			"category":               "vulnerability",
			"exploit_available":      true,
			"fix_available":          true,
			"source_service":         "inspector2",
			"source_services":        []string{"inspector2", "securityhub"},
			"group_key":              "111111111111",
			"group_keys":             []string{"aws_ec2_instance", "aws_ecr_image"},
		},
		{
			"uid":                    "csf:legacy-after-ms",
			"dedup_key":              "dk:2",
			"has_affected_resources": true,
			"severity_rank":          int64(5),
			"severity_label":         "CRITICAL",
			"first_seen_at":          "2026-12-08T08:00:00Z",
			"last_seen_at":           "2026-12-15T12:00:00.123Z",
			"category":               "vulnerability",
			"exploit_available":      true,
			"fix_available":          false,
			"source_service":         "inspector2",
			"source_services":        []string{"inspector2"},
			"group_key":              "222222222222",
			"group_keys":             []string{"aws_s3_bucket"},
		},
		{
			"uid":                    "csf:offset-before-since",
			"dedup_key":              "dk:3",
			"has_affected_resources": true,
			"severity_rank":          int64(5),
			"severity_label":         "CRITICAL",
			"first_seen_at":          "2026-12-08T08:00:00Z",
			"last_seen_at":           "2026-12-08T10:00:00+02:00",
			"category":               "threat",
			"source_service":         "guardduty",
			"source_services":        []string{"guardduty"},
			"group_key":              "222222222222",
			"group_keys":             []string{"aws_iam_role"},
		},
		{
			"uid":                    "csf:offset-after-since",
			"dedup_key":              "dk:4",
			"has_affected_resources": false,
			"severity_rank":          int64(3),
			"severity_label":         "MEDIUM",
			"first_seen_at":          "2026-12-08T08:00:00Z",
			"last_seen_at":           "2026-12-08T11:30:00+02:00",
			"category":               "threat",
			"source_service":         "guardduty",
			"source_services":        []string{"guardduty"},
			"group_key":              "111111111111",
			"group_keys":             []string{"aws_iam_role"},
		},
	}

	graph := &scriptedSecurityGraph{
		run: func(cypher string, params map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "MATCH (f:CloudSecurityFinding)") {
				return simulateWidenedCypherFilter(corpus, params), nil
			}
			return nil, nil
		},
	}
	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/security/findings/summary?group_by=account_id&since=2026-12-08T09:00:00Z&until=2026-12-15T12:00:00Z",
		nil,
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data SecurityFindingsSummaryResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if env.Data.TotalFindings != 2 {
		t.Fatalf("TotalFindings = %d, want 2 (legacy-equal + offset-after-since)", env.Data.TotalFindings)
	}
	if len(env.Data.Groups) != 1 || env.Data.Groups[0].Key != "111111111111" || env.Data.Groups[0].Count != 2 {
		t.Fatalf("Groups = %+v, want [{Key:111111111111 Count:2}]", env.Data.Groups)
	}
	if env.Data.Totals.ExploitAvailable != 1 || env.Data.Totals.FixAvailable != 1 || env.Data.Totals.CrossToolDeduped != 1 {
		t.Fatalf("Totals = %+v, want {1 1 1}", env.Data.Totals)
	}

	// Verify resource_type fan-out keeps distinct finding totals = 2 across 3 resource_type groups.
	reqRT := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/security/findings/summary?group_by=resource_type&since=2026-12-08T09:00:00Z&until=2026-12-15T12:00:00Z",
		nil,
	)
	reqRT.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	recRT := httptest.NewRecorder()
	mux.ServeHTTP(recRT, reqRT)
	if recRT.Code != http.StatusOK {
		t.Fatalf("resource_type status = %d, want 200; body=%s", recRT.Code, recRT.Body.String())
	}
	var envRT struct {
		Data SecurityFindingsSummaryResponse `json:"data"`
	}
	if err := json.Unmarshal(recRT.Body.Bytes(), &envRT); err != nil {
		t.Fatalf("unmarshal resource_type: %v", err)
	}
	if envRT.Data.TotalFindings != 2 || len(envRT.Data.Groups) != 3 {
		t.Fatalf("resource_type summary = total:%d groups:%+v, want total 2 and 3 groups", envRT.Data.TotalFindings, envRT.Data.Groups)
	}
}
