// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

var compiledFindingRFC3339Regex = regexp.MustCompile(findingRFC3339Regex)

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

// simulateCypherTimePushdown evaluates the exact widened index bounds PLUS
// CASE-guarded RFC 3339 regex + exact datetime() predicates emitted by
// appendFindingTimePredicates, then sorts by exact-instant severity/last_seen/uid.
func simulateCypherTimePushdown(t *testing.T, cypher string, rows []map[string]any, params map[string]any) []map[string]any {
	t.Helper()

	checkPair := func(field, sinceKey, untilKey string, val string) bool {
		sinceIdx, hasSince := params[sinceKey+"_index"].(string)
		untilIdx, hasUntil := params[untilKey+"_index"].(string)
		if hasSince {
			if !strings.Contains(cypher, field+" >= $"+sinceKey+"_index") ||
				!strings.Contains(cypher, "datetime(toUpper("+field+")) >= datetime($"+sinceKey+")") {
				t.Fatalf("missing widened+exact %s predicates in cypher:\n%s", sinceKey, cypher)
			}
			if val == "" || val < sinceIdx {
				return false
			}
		}
		if hasUntil {
			if !strings.Contains(cypher, field+" <= $"+untilKey+"_index") ||
				!strings.Contains(cypher, "datetime(toUpper("+field+")) <= datetime($"+untilKey+")") {
				t.Fatalf("missing widened+exact %s predicates in cypher:\n%s", untilKey, cypher)
			}
			if val == "" || val > untilIdx {
				return false
			}
		}
		if !hasSince && !hasUntil {
			return true
		}
		if !compiledFindingRFC3339Regex.MatchString(val) {
			return false
		}
		rowTime, err := time.Parse(time.RFC3339Nano, strings.ToUpper(val))
		if err != nil {
			t.Fatalf("findingRFC3339Regex accepted unparseable timestamp %q: %v", val, err)
		}
		if hasSince {
			bound, _ := time.Parse(time.RFC3339Nano, params[sinceKey].(string))
			if rowTime.Before(bound) {
				return false
			}
		}
		if hasUntil {
			bound, _ := time.Parse(time.RFC3339Nano, params[untilKey].(string))
			if rowTime.After(bound) {
				return false
			}
		}
		return true
	}

	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if !checkPair("f.last_seen_at", "since", "until", stringValue(row["last_seen_at"])) {
			continue
		}
		if !checkPair("f.first_seen_at", "first_seen_since", "first_seen_until", stringValue(row["first_seen_at"])) {
			continue
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := intValue(out[i]["severity_rank"]), intValue(out[j]["severity_rank"])
		if ri != rj {
			return ri > rj
		}
		li := canonicalTimestampSortKey(stringValue(out[i]["last_seen_at"]))
		lj := canonicalTimestampSortKey(stringValue(out[j]["last_seen_at"]))
		if li != lj {
			return li > lj
		}
		return stringValue(out[i]["uid"]) < stringValue(out[j]["uid"])
	})
	return out
}

func TestFindingRFC3339RegexSafety(t *testing.T) {
	t.Parallel()

	valid := []string{
		"2026-12-15T12:00:00Z",
		"2026-12-15T12:00:00.000000000Z",
		"2026-12-15T12:00:00.123Z",
		"2026-12-15t12:00:00z",
		"2026-12-08T10:00:00+02:00",
		"2026-12-07T21:00:00-12:00",
		"2026-12-16T02:00:00+14:00",
		"2026-12-15T12:00:00-00:00",
		"2000-02-29T00:00:00Z",
		"2024-02-29T23:59:59.999999999Z",
		"2028-02-29T12:00:00+05:30",
	}
	for _, s := range valid {
		if !compiledFindingRFC3339Regex.MatchString(s) {
			t.Errorf("regex rejected valid RFC 3339 timestamp %q", s)
		}
		if _, err := time.Parse(time.RFC3339Nano, strings.ToUpper(s)); err != nil {
			t.Errorf("valid fixture %q failed time.Parse: %v", s, err)
		}
	}

	invalid := []string{
		"",
		"not-a-timestamp",
		"2026-12-15Tinvalid",
		"2026-12-15T12:00:00",
		"2026-12-15T25:00:00Z",
		"2026-02-29T12:00:00Z",
		"2100-02-29T12:00:00Z",
		"2026-02-30T12:00:00Z",
		"2026-04-31T12:00:00Z",
		"2026-12-15T12:00:00+15:00",
		"2026-12-15T12:00:00+25:00",
		"2026-12-15T12:00:00.1234567890Z",
	}
	for _, s := range invalid {
		if compiledFindingRFC3339Regex.MatchString(s) {
			t.Errorf("regex accepted invalid/out-of-window timestamp %q", s)
		}
	}
}

func TestCloudSecurityFindingsOrderClauseAndDedupExactInstant(t *testing.T) {
	t.Parallel()

	for _, sortKey := range []string{"", "severity", "last_seen_desc", "event_count_desc"} {
		clause := findingsOrderClause(sortKey)
		if !strings.Contains(clause, findingLastSeenSortExpr+" DESC") {
			t.Fatalf("findingsOrderClause(%q) missing exact datetime sort expr:\n%s", sortKey, clause)
		}
		if strings.Contains(clause, "ELSE null") {
			t.Fatalf("findingsOrderClause(%q) must not use ELSE null (sorts NULL first under DESC):\n%s", sortKey, clause)
		}
	}
	for name, clause := range map[string]string{
		"dedup":              delegatedAdminDedupClause,
		"dedup_with_service": delegatedAdminDedupClauseWithServices,
	} {
		if !strings.Contains(clause, findingLastSeenSortExpr+" DESC") {
			t.Fatalf("%s missing exact datetime sort expr:\n%s", name, clause)
		}
	}

	// Verify Go merge/dedup sort order matches Cypher: fractional .500Z sorts
	// ahead of whole-second Z (fixing ASCII 'Z' > '.'), UTC 09:00Z sorts ahead
	// of 10:00+02:00 (08:00Z), and invalid/empty strings sort last.
	rows := []map[string]any{
		testFindingRow("csf:corrupt", "not-a-timestamp", "2026-12-15T00:00:00Z", 4, "HIGH"),
		testFindingRow("csf:empty", "", "2026-12-15T00:00:00Z", 4, "HIGH"),
		testFindingRow("csf:offset-0800z", "2026-12-15T10:00:00+02:00", "2026-12-15T00:00:00Z", 4, "HIGH"),
		testFindingRow("csf:whole-1200z", "2026-12-15T12:00:00Z", "2026-12-15T00:00:00Z", 4, "HIGH"),
		testFindingRow("csf:frac-1200-500ms", "2026-12-15T12:00:00.500Z", "2026-12-15T00:00:00Z", 4, "HIGH"),
		testFindingRow("csf:canonical-1200z", "2026-12-15T12:00:00.000000000Z", "2026-12-15T00:00:00Z", 4, "HIGH"),
	}
	ordered, truncated, total := mergeAndPaginateFindingRows(rows, 0, 10, false, "last_seen_desc", false)
	if truncated || total != 6 {
		t.Fatalf("truncated=%v total=%d, want false, 6", truncated, total)
	}
	gotUIDs := make([]string, 0, len(ordered))
	for _, r := range ordered {
		gotUIDs = append(gotUIDs, stringValue(r["uid"]))
	}
	wantUIDs := []string{
		"csf:frac-1200-500ms",
		"csf:canonical-1200z",
		"csf:whole-1200z",
		"csf:offset-0800z",
		"csf:corrupt",
		"csf:empty",
	}
	if strings.Join(gotUIDs, ",") != strings.Join(wantUIDs, ",") {
		t.Fatalf("ordered UIDs = %v, want %v", gotUIDs, wantUIDs)
	}
}

func TestCloudSecurityFindingsTimePushdownLegacyAndCanonicalRows(t *testing.T) {
	t.Parallel()

	corpus := []map[string]any{
		testFindingRow("csf:legacy-equal", "2026-12-15T12:00:00Z", "2026-12-10T08:00:00Z", 4, "HIGH"),
		testFindingRow("csf:legacy-after-ms", "2026-12-15T12:00:00.123Z", "2026-12-10T08:00:00Z", 5, "CRITICAL"),
		testFindingRow("csf:canonical-equal", "2026-12-15T12:00:00.000000000Z", "2026-12-10T08:00:00.000000000Z", 3, "MEDIUM"),
		testFindingRow("csf:canonical-after-ns", "2026-12-15T12:00:00.000000001Z", "2026-12-10T08:00:00.000000000Z", 3, "MEDIUM"),
		testFindingRow("csf:legacy-plus14-equal", "2026-12-16T02:00:00+14:00", "2026-12-10T10:00:00+02:00", 2, "LOW"),
		testFindingRow("csf:offset-before-since", "2026-12-08T10:00:00+02:00", "2026-12-10T08:00:00Z", 5, "CRITICAL"),
		testFindingRow("csf:offset-minus12-equal", "2026-12-07T21:00:00-12:00", "2026-12-10T08:00:00Z", 1, "INFORMATIONAL"),
		testFindingRow("csf:invalid-ts", "not-a-timestamp", "2026-12-10T08:00:00Z", 5, "CRITICAL"),
	}

	graph := &scriptedSecurityGraph{
		run: func(cypher string, params map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "MATCH (f:CloudSecurityFinding)") {
				if strings.Contains(cypher, "$time_fetch_limit") {
					t.Fatalf("findings query must not use capped Go prefetch:\n%s", cypher)
				}
				matched := simulateCypherTimePushdown(t, cypher, corpus, params)
				if strings.Contains(cypher, "AS total") {
					return []map[string]any{{"total": int64(len(matched))}}, nil
				}
				return matched, nil
			}
			return nil, nil
		},
	}
	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/security/findings?since=2026-12-08T09:00:00Z&until=2026-12-15T12:00:00Z&first_seen_since=2026-12-10T08:00:00Z&first_seen_until=2026-12-10T08:00:00Z",
		nil,
	)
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
	wantUIDs := []string{
		"csf:legacy-equal",
		"csf:canonical-equal",
		"csf:legacy-plus14-equal",
		"csf:offset-minus12-equal",
	}
	if strings.Join(gotUIDs, ",") != strings.Join(wantUIDs, ",") {
		t.Fatalf("findings UIDs = %v, want %v", gotUIDs, wantUIDs)
	}
	if env.Data.Pagination.TotalCount != 4 || env.Data.Pagination.TotalCountAccuracy != pagination.AccuracyExact {
		t.Fatalf("pagination = %+v, want exact total 4", env.Data.Pagination)
	}
}

func TestCloudSecurityFindingsTimePushdownBacklogBeyond10kCap(t *testing.T) {
	t.Parallel()

	// Regression test for P1 eshu-reviewd finding: 12,000 widened false-positive
	// CRITICAL rows (inside ±15h widened window, higher severity than every exact
	// match) plus 4 LOW exact matches. Because exact-instant filtering runs in
	// Cypher with zero prefetch or summary row cap, both /findings pagination and
	// /findings/summary return exact pages and exact totals without truncation.
	const widenedFalsePositives = 12000
	corpus := make([]map[string]any, 0, widenedFalsePositives+4)
	for i := 0; i < widenedFalsePositives; i++ {
		corpus = append(corpus, testFindingRow(
			fmt.Sprintf("csf:fp-%05d", i),
			"2026-12-08T10:00:00+02:00", // 08:00Z — inside widened >= 2026-12-07T18:00:00, outside exact >= 09:00Z
			"2026-12-08T07:00:00Z",
			5,
			"CRITICAL",
		))
	}
	exactMatches := []map[string]any{
		testFindingRow("csf:match-1-frac", "2026-12-08T12:00:00.500Z", "2026-12-08T07:00:00Z", 2, "LOW"),
		testFindingRow("csf:match-2-whole", "2026-12-08T12:00:00Z", "2026-12-08T07:00:00Z", 2, "LOW"),
		testFindingRow("csf:match-3-offset", "2026-12-08T11:30:00+02:00", "2026-12-08T07:00:00Z", 2, "LOW"),
		testFindingRow("csf:match-4-min12", "2026-12-07T21:00:00-12:00", "2026-12-08T07:00:00Z", 2, "LOW"),
	}
	for _, r := range exactMatches {
		r["affected_resources_json"] = `[{"resource_type":"aws_ec2_instance","resource_id":"i-backlog"}]`
		corpus = append(corpus, r)
	}

	graph := &scriptedSecurityGraph{
		run: func(cypher string, params map[string]any) ([]map[string]any, error) {
			if !strings.Contains(cypher, "MATCH (f:CloudSecurityFinding)") {
				return nil, nil
			}
			if strings.Contains(cypher, "$time_fetch_limit") || strings.Contains(cypher, "$time_summary_fetch_limit") {
				t.Fatalf("cypher must not use capped Go time prefetch:\n%s", cypher)
			}
			matched := simulateCypherTimePushdown(t, cypher, corpus, params)
			switch {
			case strings.Contains(cypher, "AS total_findings"):
				return []map[string]any{{
					"total_findings": int64(len(matched)),
					"total_groups":   int64(1),
				}}, nil
			case strings.Contains(cypher, "RETURN group_key AS key"):
				return []map[string]any{{
					"key":       "111122223333",
					"count":     int64(len(matched)),
					"low_count": int64(len(matched)),
				}}, nil
			case strings.Contains(cypher, "AS total"):
				return []map[string]any{{"total": int64(len(matched))}}, nil
			default:
				offset, _ := params["offset"].(int)
				limitPlusOne, _ := params["limit_plus_one"].(int)
				if limitPlusOne > 0 {
					if offset >= len(matched) {
						return nil, nil
					}
					end := min(offset+limitPlusOne, len(matched))
					return matched[offset:end], nil
				}
				return matched, nil
			}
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
	}{
		{
			name:        "page 1 returns exact LOW matches despite 12k CRITICAL widened false positives",
			url:         "/api/v0/security/findings?since=2026-12-08T09:00:00Z&until=2026-12-08T12:00:00.500Z&limit=2&offset=0",
			wantUIDs:    []string{"csf:match-1-frac", "csf:match-2-whole"},
			wantHasMore: true,
		},
		{
			name:        "page 2 returns remaining exact matches with exact total 4",
			url:         "/api/v0/security/findings?since=2026-12-08T09:00:00Z&until=2026-12-08T12:00:00.500Z&limit=2&offset=2",
			wantUIDs:    []string{"csf:match-3-offset", "csf:match-4-min12"},
			wantHasMore: false,
		},
		{
			name:        "resource filter inherits Cypher exact-instant pushdown",
			url:         "/api/v0/security/findings?resource=i-backlog&since=2026-12-08T09:00:00Z&until=2026-12-08T12:00:00.500Z&limit=2&offset=0",
			wantUIDs:    []string{"csf:match-1-frac", "csf:match-2-whole"},
			wantHasMore: true,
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
			if env.Data.Pagination.TotalCount != 4 || env.Data.Pagination.TotalCountAccuracy != pagination.AccuracyExact {
				t.Fatalf("pagination = %+v, want exact total 4", env.Data.Pagination)
			}
		})
	}

	// Summary under the same 12k widened false-positive backlog reports exact
	// totals directly from Neo4j with zero 10k-row cap truncation or omission.
	reqSum := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/security/findings/summary?group_by=account_id&since=2026-12-08T09:00:00Z&until=2026-12-08T12:00:00.500Z",
		nil,
	)
	reqSum.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	recSum := httptest.NewRecorder()
	mux.ServeHTTP(recSum, reqSum)
	if recSum.Code != http.StatusOK {
		t.Fatalf("summary status = %d, want 200; body=%s", recSum.Code, recSum.Body.String())
	}
	var envSum struct {
		Data  SecurityFindingsSummaryResponse `json:"data"`
		Truth *querycontract.TruthEnvelope    `json:"truth"`
	}
	if err := json.Unmarshal(recSum.Body.Bytes(), &envSum); err != nil {
		t.Fatalf("unmarshal summary: %v", err)
	}
	if envSum.Data.TotalFindings != 4 || envSum.Data.Truncated || len(envSum.Data.Groups) != 1 || envSum.Data.Groups[0].Count != 4 {
		t.Fatalf("summary = %+v, want exact total 4 with 1 group and truncated=false", envSum.Data)
	}
	if envSum.Truth != nil && len(envSum.Truth.Omissions) > 0 {
		t.Fatalf("unexpected summary omissions under backlog: %+v", envSum.Truth.Omissions)
	}
}
