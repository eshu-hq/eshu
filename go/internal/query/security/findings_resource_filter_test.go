// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

// TestListCloudSecurityFindingsResourceFilterRejectsUnrelatedJSONSubstrings
// proves the JSON fallback branch checks structured resource identifiers
// (resource_uid, resource_arn, resource_id) rather than returning false-positive
// matches on serialized JSON keys or resource_type names.
func TestListCloudSecurityFindingsResourceFilterRejectsUnrelatedJSONSubstrings(t *testing.T) {
	t.Parallel()

	unrelatedJSON := `[{"resource_type":"aws_ec2_instance","resource_arn":"arn:aws:ec2:us-east-1:111122223333:instance/i-other","resource_id":"i-other"}]`
	matchingJSON := `[{"resource_type":"aws_ec2_instance","resource_arn":"arn:aws:ec2:us-east-1:111122223333:instance/i-target99","resource_id":"i-target99"}]`

	unrelatedRow := map[string]any{
		"uid":                     "cloud_security_finding:unrelated",
		"provider":                "aws",
		"source_service":          "guardduty",
		"account_id":              "111122223333",
		"region":                  "us-east-1",
		"finding_id":              "gd-unrelated",
		"dedup_key":               "dk-unrelated",
		"finding_type":            "Recon:EC2/Portscan",
		"severity_label":          "HIGH",
		"severity_rank":           int64(4),
		"record_state":            "ACTIVE",
		"affected_resources_json": unrelatedJSON,
	}
	matchingRow := map[string]any{
		"uid":                     "cloud_security_finding:matching",
		"provider":                "aws",
		"source_service":          "guardduty",
		"account_id":              "111122223333",
		"region":                  "us-east-1",
		"finding_id":              "gd-matching",
		"dedup_key":               "dk-matching",
		"finding_type":            "Recon:EC2/Portscan",
		"severity_label":          "CRITICAL",
		"severity_rank":           int64(5),
		"record_state":            "ACTIVE",
		"affected_resources_json": matchingJSON,
	}

	graph := &scriptedSecurityGraph{
		run: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "coalesce(f.affected_resources_json, '') CONTAINS $resource") {
				return []map[string]any{unrelatedRow, matchingRow}, nil
			}
			return nil, nil
		},
	}

	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	// Substring matching only a JSON key name or resource_type must return 0 findings.
	for _, bogus := range []string{"resource_arn", "aws_ec2_instance"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?resource="+bogus, nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("resource=%q status = %d, want 200", bogus, rec.Code)
		}
		var env struct {
			Data SecurityFindingsResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("resource=%q unmarshal: %v", bogus, err)
		}
		if len(env.Data.Findings) != 0 {
			t.Fatalf("resource=%q falsely matched %d findings via JSON key/resource_type substring", bogus, len(env.Data.Findings))
		}
	}

	// Real resource_id substring must match only the target finding.
	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?resource=i-target99", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var env struct {
		Data SecurityFindingsResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(env.Data.Findings) != 1 || env.Data.Findings[0].UID != "cloud_security_finding:matching" {
		t.Fatalf("resource=i-target99 findings = %+v, want only matching", env.Data.Findings)
	}

	// Worst-case offset=100000 + limit=200 + resource filter must cap resource_fetch_limit.
	var capturedFetchLimit int
	boundedGraph := &scriptedSecurityGraph{
		run: func(_ string, params map[string]any) ([]map[string]any, error) {
			if fl, ok := params["resource_fetch_limit"].(int); ok && fl > capturedFetchLimit {
				capturedFetchLimit = fl
			}
			return nil, nil
		},
	}
	bh := &Handler{Neo4j: boundedGraph, Profile: querycontract.ProfileLocalAuthoritative}
	bmux := http.NewServeMux()
	bh.Mount(bmux)
	reqBounded := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?resource=i-target99&offset=100000&limit=200", nil)
	reqBounded.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	recBounded := httptest.NewRecorder()
	bmux.ServeHTTP(recBounded, reqBounded)
	if recBounded.Code != http.StatusOK {
		t.Fatalf("worst-case offset status = %d, want 200", recBounded.Code)
	}
	if capturedFetchLimit <= 0 || capturedFetchLimit > maxResourceFetchLimit {
		t.Fatalf("resource_fetch_limit = %d, want 1..%d", capturedFetchLimit, maxResourceFetchLimit)
	}
}

func TestCloudSecurityFindingsTimeActorAndSampleFilters(t *testing.T) {
	t.Parallel()

	t.Run("list applies index-friendly time actor and default sample filters and decodes session fields", func(t *testing.T) {
		t.Parallel()
		var capturedCypher string
		var capturedParams map[string]any
		graph := &scriptedSecurityGraph{
			run: func(cypher string, params map[string]any) ([]map[string]any, error) {
				if strings.Contains(cypher, "MATCH (f:CloudSecurityFinding)") && capturedCypher == "" {
					capturedCypher = cypher
					capturedParams = params
					return []map[string]any{
						{
							"uid":                "csf:real-1",
							"provider":           "aws",
							"source_service":     "guardduty",
							"account_id":         "123456789012",
							"region":             "us-east-1",
							"finding_id":         "gd-1",
							"dedup_key":          "dk-1",
							"finding_type":       "UnauthorizedAccess:IAMUser/MaliciousIPCaller",
							"severity_label":     "HIGH",
							"severity_rank":      int64(4),
							"record_state":       "ACTIVE",
							"first_seen_at":      "2026-11-15T10:00:00.000000000Z",
							"last_seen_at":       "2026-12-05T10:00:00.000000000Z",
							"is_sample":          false,
							"actor_summary_json": `{"principal_arn":"arn:aws:sts::123456789012:assumed-role/app/alice@example.com","principal_id":"AROAEXAMPLE:alice@example.com","role_session_name":"alice@example.com","user_name":"app","access_key_id":"ASIAEXAMPLE123","remote_ip":"198.51.100.42"}`,
						},
						{
							"uid":            "csf:legacy-nil-sample",
							"provider":       "aws",
							"source_service": "securityhub",
							"account_id":     "123456789012",
							"region":         "us-east-1",
							"finding_id":     "sh-1",
							"dedup_key":      "dk-2",
							"finding_type":   "SoftwareChecks",
							"severity_label": "MEDIUM",
							"severity_rank":  int64(3),
							"record_state":   "ACTIVE",
							"first_seen_at":  "2026-11-20T08:00:00Z",
							"last_seen_at":   "2026-12-06T08:00:00Z",
						},
					}, nil
				}
				return nil, nil
			},
		}

		h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		h.Mount(mux)

		reqURL := "/api/v0/security/findings?since=2026-12-01T00:00:00Z&until=2026-12-10T12:30:00.500Z" +
			"&first_seen_since=2026-11-01T00:00:00Z&first_seen_until=2026-12-05T00:00:00Z" +
			"&remote_ip=198.51.100.42" +
			"&principal_arn=arn:aws:sts::123456789012:assumed-role/app/alice@example.com" +
			"&access_key_id=ASIAEXAMPLE123&role_session_name=alice@example.com"
		req := httptest.NewRequest(http.MethodGet, reqURL, nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if strings.Contains(capturedCypher, "coalesce(f.last_seen_at, '') >= $since") {
			t.Fatalf("since predicate must be index-friendly without coalesce:\n%s", capturedCypher)
		}
		for _, want := range []string{
			"f.last_seen_at >= $since_index",
			"f.last_seen_at <= $until_index",
			"datetime(toUpper(f.last_seen_at)) >= datetime($since)",
			"datetime(toUpper(f.last_seen_at)) <= datetime($until)",
			"f.first_seen_at >= $first_seen_since_index",
			"f.first_seen_at <= $first_seen_until_index",
			"datetime(toUpper(f.first_seen_at)) >= datetime($first_seen_since)",
			"datetime(toUpper(f.first_seen_at)) <= datetime($first_seen_until)",
			"f.actor_remote_ip = $remote_ip",
			"f.actor_principal_arn = $principal_arn",
			"f.actor_access_key_id = $access_key_id",
			"f.actor_role_session_name = $role_session_name",
			"coalesce(f.is_sample, false) = false",
			"f.is_sample AS is_sample",
		} {
			if !strings.Contains(capturedCypher, want) {
				t.Fatalf("findings cypher missing %q:\n%s", want, capturedCypher)
			}
		}
		if capturedParams["since_index"] != "2026-11-30T09:00:00" ||
			capturedParams["since"] != "2026-12-01T00:00:00.000000000Z" ||
			capturedParams["until_index"] != "2026-12-11T03:30:00Z" ||
			capturedParams["until"] != "2026-12-10T12:30:00.500000000Z" ||
			capturedParams["first_seen_since_index"] != "2026-10-31T09:00:00" ||
			capturedParams["first_seen_since"] != "2026-11-01T00:00:00.000000000Z" ||
			capturedParams["first_seen_until_index"] != "2026-12-05T15:00:00Z" ||
			capturedParams["first_seen_until"] != "2026-12-05T00:00:00.000000000Z" ||
			capturedParams["remote_ip"] != "198.51.100.42" ||
			capturedParams["role_session_name"] != "alice@example.com" {
			t.Fatalf("unexpected params: %#v", capturedParams)
		}

		var env struct {
			Data SecurityFindingsResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(env.Data.Findings) != 2 {
			t.Fatalf("len(findings) = %d, want 2", len(env.Data.Findings))
		}
		first := env.Data.Findings[0]
		if first.IsSample == nil || *first.IsSample {
			t.Fatalf("first.IsSample = %v, want false", first.IsSample)
		}
		if first.ActorSummary == nil ||
			first.ActorSummary.PrincipalID != "AROAEXAMPLE:alice@example.com" ||
			first.ActorSummary.RoleSessionName != "alice@example.com" ||
			first.ActorSummary.UserName != "app" {
			t.Fatalf("first.ActorSummary = %+v", first.ActorSummary)
		}
		if env.Data.Findings[1].IsSample != nil {
			t.Fatalf("second.IsSample = %v, want nil", *env.Data.Findings[1].IsSample)
		}
		if env.Data.Filters.Until != "2026-12-10T12:30:00.500000000Z" ||
			env.Data.Filters.RoleSessionName != "alice@example.com" ||
			env.Data.Filters.RemoteIP != "198.51.100.42" {
			t.Fatalf("echoed filters = %+v", env.Data.Filters)
		}
	})

	t.Run("include_samples true disables sample exclusion on list and summary", func(t *testing.T) {
		t.Parallel()
		for _, endpoint := range []string{
			"/api/v0/security/findings?include_samples=true",
			"/api/v0/security/findings/summary?include_samples=true&remote_ip=198.51.100.42&until=2026-12-10T00:00:00Z",
		} {
			var seenCyphers []string
			graph := &scriptedSecurityGraph{
				run: func(cypher string, _ map[string]any) ([]map[string]any, error) {
					seenCyphers = append(seenCyphers, cypher)
					if strings.Contains(cypher, "AS total_findings") {
						return []map[string]any{{"total_findings": int64(1), "total_groups": int64(1)}}, nil
					}
					return nil, nil
				},
			}
			h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
			mux := http.NewServeMux()
			h.Mount(mux)

			req := httptest.NewRequest(http.MethodGet, endpoint, nil)
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s status = %d, want 200; body=%s", endpoint, rec.Code, rec.Body.String())
			}
			if len(seenCyphers) == 0 {
				t.Fatalf("%s executed no cypher queries", endpoint)
			}
			for _, c := range seenCyphers {
				if strings.Contains(c, "coalesce(f.is_sample, false) = false") {
					t.Fatalf("%s should not exclude samples when include_samples=true:\n%s", endpoint, c)
				}
			}
		}
	})

	t.Run("summary applies default sample exclusion and new filters", func(t *testing.T) {
		t.Parallel()
		var totalsCypher string
		graph := &scriptedSecurityGraph{
			run: func(cypher string, _ map[string]any) ([]map[string]any, error) {
				totalsCypher = cypher
				return []map[string]any{{"total_findings": int64(0), "total_groups": int64(0)}}, nil
			},
		}
		h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet,
			"/api/v0/security/findings/summary?since=2026-12-01T00:00:00Z&until=2026-12-10T00:00:00Z&first_seen_since=2026-11-01T00:00:00Z&first_seen_until=2026-12-02T00:00:00Z&remote_ip=198.51.100.42&principal_arn=arn:aws:iam::123:role/a&access_key_id=ASIA1&role_session_name=bob",
			nil,
		)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		for _, want := range []string{
			"f.last_seen_at >= $since_index",
			"f.last_seen_at <= $until_index",
			"datetime(toUpper(f.last_seen_at)) >= datetime($since)",
			"datetime(toUpper(f.last_seen_at)) <= datetime($until)",
			"f.first_seen_at >= $first_seen_since_index",
			"f.first_seen_at <= $first_seen_until_index",
			"datetime(toUpper(f.first_seen_at)) >= datetime($first_seen_since)",
			"datetime(toUpper(f.first_seen_at)) <= datetime($first_seen_until)",
			"f.actor_remote_ip = $remote_ip",
			"f.actor_principal_arn = $principal_arn",
			"f.actor_access_key_id = $access_key_id",
			"f.actor_role_session_name = $role_session_name",
			"coalesce(f.is_sample, false) = false",
		} {
			if !strings.Contains(totalsCypher, want) {
				t.Fatalf("summary cypher missing %q:\n%s", want, totalsCypher)
			}
		}
	})

	t.Run("validation rejects bad timestamps inverted ranges invalid bool and empty actor filters", func(t *testing.T) {
		t.Parallel()
		h := &Handler{Neo4j: &scriptedSecurityGraph{}, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		h.Mount(mux)

		badQueries := []string{
			"until=not-a-timestamp",
			"first_seen_since=bad",
			"first_seen_until=bad",
			"since=2026-12-10T00:00:00Z&until=2026-12-01T00:00:00Z",
			"first_seen_since=2026-12-10T00:00:00Z&first_seen_until=2026-12-01T00:00:00Z",
			"include_samples=maybe",
			"remote_ip=",
			"principal_arn=",
			"access_key_id=",
			"role_session_name=",
		}
		for _, base := range []string{"/api/v0/security/findings?", "/api/v0/security/findings/summary?"} {
			for _, q := range badQueries {
				req := httptest.NewRequest(http.MethodGet, base+q, nil)
				req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("%s%s status = %d, want 400; body=%s", base, q, rec.Code, rec.Body.String())
				}
			}
		}
	})
}

func TestCloudSecurityFindingsTimestampLexicographicalBoundaryOrder(t *testing.T) {
	t.Parallel()

	// Regression test for #12855 P1: Cypher range bounds are widened by ±15h
	// so pre-migration whole-second and non-UTC-offset rows are never skipped
	// by range index seeks, while CASE-guarded Cypher datetime() predicates
	// enforce exact-instant bounds directly in Neo4j.
	t.Run("fractional stored vs whole-second until widens index bound and pushes exact datetime", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?until=2026-12-15T12:00:00Z", nil)
		pq, err := parseFindingsQueryParams(req)
		if err != nil {
			t.Fatalf("parseFindingsQueryParams: %v", err)
		}
		preds, params := buildFindingPredicates(querycontract.RepositoryAccessFilter{}, pq)
		untilIndex, _ := params["until_index"].(string)
		if untilIndex != "2026-12-16T03:00:00Z" || params["until"] != "2026-12-15T12:00:00.000000000Z" {
			t.Fatalf("params = %#v, want until_index=2026-12-16T03:00:00Z until=2026-12-15T12:00:00.000000000Z", params)
		}
		if "2026-12-15T12:00:00Z" > untilIndex {
			t.Fatalf("legacy whole-second equal instant must satisfy widened <= %q", untilIndex)
		}
		if secfinding.CanonicalizeTimestamp("2026-12-15T12:00:00.123Z") <= pq.Filters.Until {
			t.Fatalf("canonical 123ms after until should sort after %q", pq.Filters.Until)
		}
		where := strings.Join(preds, " AND ")
		if !strings.Contains(where, "f.last_seen_at <= $until_index AND CASE WHEN f.last_seen_at =~ '") ||
			!strings.Contains(where, "datetime(toUpper(f.last_seen_at)) <= datetime($until)") {
			t.Fatalf("missing widened+exact until predicates:\n%s", where)
		}
	})

	t.Run("whole-second stored vs fractional since widens index bound and pushes exact datetime", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?since=2026-12-15T12:00:00.123Z", nil)
		pq, err := parseFindingsQueryParams(req)
		if err != nil {
			t.Fatalf("parseFindingsQueryParams: %v", err)
		}
		preds, params := buildFindingPredicates(querycontract.RepositoryAccessFilter{}, pq)
		sinceIndex, _ := params["since_index"].(string)
		if sinceIndex != "2026-12-14T21:00:00" || params["since"] != "2026-12-15T12:00:00.123000000Z" {
			t.Fatalf("params = %#v, want since_index=2026-12-14T21:00:00 since=2026-12-15T12:00:00.123000000Z", params)
		}
		if secfinding.CanonicalizeTimestamp("2026-12-15T12:00:00Z") >= pq.Filters.Since {
			t.Fatalf("canonical 123ms before since should sort before %q", pq.Filters.Since)
		}
		where := strings.Join(preds, " AND ")
		if !strings.Contains(where, "f.last_seen_at >= $since_index AND CASE WHEN f.last_seen_at =~ '") ||
			!strings.Contains(where, "datetime(toUpper(f.last_seen_at)) >= datetime($since)") {
			t.Fatalf("missing widened+exact since predicates:\n%s", where)
		}
	})

	t.Run("positive timezone offset stored vs UTC first_seen bounds widen index and push exact datetime", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?first_seen_since=2026-12-08T09:00:00Z&first_seen_until=2026-12-08T12:00:00%2B02:00", nil)
		pq, err := parseFindingsQueryParams(req)
		if err != nil {
			t.Fatalf("parseFindingsQueryParams: %v", err)
		}
		preds, params := buildFindingPredicates(querycontract.RepositoryAccessFilter{}, pq)
		if params["first_seen_since_index"] != "2026-12-07T18:00:00" ||
			params["first_seen_since"] != "2026-12-08T09:00:00.000000000Z" ||
			params["first_seen_until_index"] != "2026-12-09T01:00:00Z" ||
			params["first_seen_until"] != "2026-12-08T10:00:00.000000000Z" {
			t.Fatalf("unexpected first_seen params: %#v", params)
		}
		if secfinding.CanonicalizeTimestamp("2026-12-08T10:00:00+02:00") >= pq.Filters.FirstSeenSince {
			t.Fatalf("canonical 08:00Z should sort before %q", pq.Filters.FirstSeenSince)
		}
		where := strings.Join(preds, " AND ")
		if !strings.Contains(where, "f.first_seen_at >= $first_seen_since_index AND f.first_seen_at <= $first_seen_until_index") ||
			!strings.Contains(where, "datetime(toUpper(f.first_seen_at)) >= datetime($first_seen_since) AND datetime(toUpper(f.first_seen_at)) <= datetime($first_seen_until)") {
			t.Fatalf("missing widened+exact first_seen predicates:\n%s", where)
		}
	})
}
