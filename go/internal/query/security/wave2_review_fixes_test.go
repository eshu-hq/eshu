// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func scopedAccessFilter(scopeIDs ...string) querycontract.RepositoryAccessFilter {
	ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:            auth.AuthModeScoped,
		AllowedScopeIDs: scopeIDs,
	})
	return querycontract.RepositoryAccessFilterFromContext(ctx)
}

func TestBuildAccountNamesByIDQueryScopedAndPriority(t *testing.T) {
	t.Parallel()

	unscoped := querycontract.RepositoryAccessFilterFromContext(context.Background())
	qUnscoped, pUnscoped := buildAccountNamesByIDQuery(unscoped, []string{"111111111111"})
	if strings.Contains(qUnscoped, "$allowed_scope_ids") {
		t.Fatalf("unscoped query unexpectedly contains scope filter: %s", qUnscoped)
	}
	if _, has := pUnscoped["allowed_scope_ids"]; has {
		t.Fatalf("unscoped params unexpectedly contains allowed_scope_ids")
	}
	if !strings.Contains(qUnscoped, "'aws_organizations_account', 'aws_account'") {
		t.Fatalf("expected aws_account fallback in query: %s", qUnscoped)
	}
	if !strings.Contains(qUnscoped, "ORDER BY acct_id ASC, priority ASC, a.name ASC, a.uid ASC") {
		t.Fatalf("expected deterministic tiebreaker in ORDER BY: %s", qUnscoped)
	}
	if !strings.Contains(qUnscoped, "trim(coalesce(a.name, '')) <> acct_id") {
		t.Fatalf("expected name == acct_id suppression predicate: %s", qUnscoped)
	}

	scoped := scopedAccessFilter("scope:aws-prod")
	qScoped, pScoped := buildAccountNamesByIDQuery(scoped, []string{"111111111111"})
	if !strings.Contains(qScoped, "a.scope_id IN $allowed_scope_ids") {
		t.Fatalf("scoped query missing scope isolation predicate: %s", qScoped)
	}
	gotScopes, ok := pScoped["allowed_scope_ids"].([]string)
	if !ok || !slices.Contains(gotScopes, "scope:aws-prod") {
		t.Fatalf("allowed_scope_ids = %#v, want scope:aws-prod", pScoped["allowed_scope_ids"])
	}

	// Empty grant must fail closed without issuing any Neo4j query.
	calls := 0
	h := &Handler{
		Neo4j: &fakeCVEGraph{
			handler: func(_ string, _ map[string]any) ([]map[string]any, error) {
				calls++
				return nil, nil
			},
		},
	}
	emptyAccess := scopedAccessFilter()
	if got := h.hydrateAccountNames(context.Background(), emptyAccess, routeSecurityFindings, []string{"111111111111"}); got != nil {
		t.Fatalf("empty grant hydrateAccountNames = %v, want nil", got)
	}
	if calls != 0 {
		t.Fatalf("empty grant issued %d Neo4j queries, want 0", calls)
	}

	// Priority: first ordered row wins (aws_organizations_account priority 0 beats aws_account priority 1).
	h2 := &Handler{
		Neo4j: &fakeCVEGraph{
			handler: func(_ string, _ map[string]any) ([]map[string]any, error) {
				return []map[string]any{
					{"account_id": "111111111111", "account_name": "acme-org-prod", "priority": int64(0)},
					{"account_id": "111111111111", "account_name": "acme-iam-alias", "priority": int64(1)},
					{"account_id": "222222222222", "account_name": "acme-qa-alias", "priority": int64(1)},
				}, nil
			},
		},
	}
	names := h2.hydrateAccountNames(context.Background(), scoped, routeSecurityFindings, []string{"111111111111", "222222222222"})
	if names["111111111111"] != "acme-org-prod" || names["222222222222"] != "acme-qa-alias" {
		t.Fatalf("hydrateAccountNames = %#v, want org priority + aws_account fallback", names)
	}
}

func TestICMPAllTypesRuleDoesNotFlagSSHOrDBPorts(t *testing.T) {
	t.Parallel()

	minusOne := -1
	icmpRule := SecurityGroupRuleSummary{
		RuleUID:    "rule:icmp",
		Direction:  "ingress",
		IPProtocol: "icmp",
		FromPort:   &minusOne,
		ToPort:     &minusOne,
		IsInternet: true,
	}
	if isAllTrafficRule(icmpRule) {
		t.Fatalf("icmp -1/-1 must not be classified as all-traffic")
	}
	if ruleCoversPort(icmpRule, 22) {
		t.Fatalf("icmp -1/-1 must not match TCP/UDP port 22 (ssh)")
	}
	if ruleCoversAnyDBPort(icmpRule) {
		t.Fatalf("icmp -1/-1 must not match database ports")
	}

	icmpv6Rule := icmpRule
	icmpv6Rule.IPProtocol = "icmpv6"
	if ruleCoversPort(icmpv6Rule, 22) || ruleCoversAnyDBPort(icmpv6Rule) {
		t.Fatalf("icmpv6 -1/-1 must not match ssh or db ports")
	}

	// Verify true all-traffic (-1) and TCP port 22 still fire.
	allTraffic := icmpRule
	allTraffic.IPProtocol = "-1"
	if !ruleCoversPort(allTraffic, 22) || !ruleCoversAnyDBPort(allTraffic) {
		t.Fatalf("protocol -1 must still cover ssh and db ports")
	}
	p22 := 22
	tcpSSH := SecurityGroupRuleSummary{
		IPProtocol: "tcp",
		FromPort:   &p22,
		ToPort:     &p22,
		IsInternet: true,
	}
	if !ruleCoversPort(tcpSSH, 22) || ruleCoversAnyDBPort(tcpSSH) {
		t.Fatalf("tcp 22 should cover ssh only")
	}
}

func TestCloudflareEdgeInventoryPerTypeDoesNotStarveZonesAndReportsOmission(t *testing.T) {
	t.Parallel()

	fg := &fakeCVEGraph{
		handler: func(cypher string, params map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "total_dns_records"):
				return []map[string]any{{"total_dns_records": int64(0)}}, nil
			case strings.Contains(cypher, "r.resource_type = $resource_type"):
				switch params["resource_type"] {
				case "cloudflare_zone":
					return []map[string]any{
						{"uid": "cf:zone:1", "resource_id": "z-1", "resource_type": "cloudflare_zone", "name": "example.com", "account_id": "cf-1", "state": "active"},
					}, nil
				case "cloudflare_waf_ruleset":
					return []map[string]any{
						{"uid": "cf:waf:1", "resource_id": "w-1", "resource_type": "cloudflare_waf_ruleset", "name": "waf-1", "account_id": "cf-1", "state": "active"},
					}, nil
				case "cloudflare_access_app":
					rows := make([]map[string]any, maxCloudflareInventoryItems+1)
					for i := range rows {
						rows[i] = map[string]any{
							"uid":           fmt.Sprintf("cf:app:%03d", i),
							"resource_id":   fmt.Sprintf("app-%03d", i),
							"resource_type": "cloudflare_access_app",
							"name":          fmt.Sprintf("app-%03d", i),
							"account_id":    "cf-1",
							"state":         "active",
						}
					}
					return rows, nil
				}
			}
			return nil, nil
		},
	}

	h := &Handler{Neo4j: fg, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/edge/cloudflare", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var env struct {
		Data  CloudflareEdgeResponse       `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(env.Data.Zones) != 1 || len(env.Data.WAFRulesets) != 1 || len(env.Data.AccessApps) != maxCloudflareInventoryItems {
		t.Fatalf("buckets zones=%d waf=%d apps=%d, want 1/1/%d",
			len(env.Data.Zones), len(env.Data.WAFRulesets), len(env.Data.AccessApps), maxCloudflareInventoryItems)
	}
	if !env.Data.Truncated || env.Truth == nil || !env.Truth.Truncated {
		t.Fatalf("expected truncated=true when access apps exceed cap")
	}
	foundOmission := false
	for _, om := range env.Truth.Omissions {
		if om.Section == "cloudflare_access_apps" {
			foundOmission = true
		}
	}
	if !foundOmission {
		t.Fatalf("expected cloudflare_access_apps omission, got %+v", env.Truth.Omissions)
	}
}

func TestRemediationRollupCypherShapeAndEnrichmentOmissions(t *testing.T) {
	t.Parallel()

	pq := parsedRemediationResourcesQuery{Limit: 25}
	cypher, _ := buildRemediationResourcesRollupQuery(querycontract.RepositoryAccessFilter{}, pq)
	if !strings.Contains(cypher, "WITH DISTINCT r, f") {
		t.Fatalf("rollup query missing WITH DISTINCT r, f deduplication: %s", cypher)
	}
	if !strings.Contains(cypher, "coalesce(min(r.region), min(f.region), '') AS region") {
		t.Fatalf("rollup query must aggregate f.region via min(f.region) so global resources are not split: %s", cypher)
	}
	if !strings.Contains(cypher, "coalesce(min(r.account_id), min(f.account_id), '') AS account_id") {
		t.Fatalf("rollup query must aggregate f.account_id via min(f.account_id): %s", cypher)
	}

	// Verify enrichment failure emits TruthOmission.
	fg := &fakeCVEGraph{
		handler: func(q string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(q, "MATCH (f)-[:AFFECTS]->(r:CloudResource)"):
				return []map[string]any{{
					"resource_uid":   "aws:111111111111:global:aws_s3_bucket:logs",
					"resource_id":    "logs",
					"resource_type":  "aws_s3_bucket",
					"account_id":     "111111111111",
					"total_findings": int64(2),
					"critical_count": int64(1),
					"high_count":     int64(1),
				}}, nil
			case strings.Contains(q, "TerraformStateResource"):
				return nil, errors.New("tf state timeout")
			default:
				return nil, nil
			}
		},
	}
	h := &Handler{Neo4j: fg, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/resources", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var env struct {
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	foundTF := false
	for _, om := range env.Truth.Omissions {
		if om.Section == "terraform_state" {
			foundTF = true
		}
	}
	if !foundTF {
		t.Fatalf("expected terraform_state omission on enrichment failure, got %+v", env.Truth.Omissions)
	}
}

func TestFindingsResourceFilterDeduplicatesBeforePagination(t *testing.T) {
	t.Parallel()

	rows := []map[string]any{
		{
			"uid":                     "f:dup-no-res",
			"dedup_key":               "aws:finding:shared-1",
			"severity_rank":           int64(4),
			"last_seen_at":            "2026-10-01T00:00:00Z",
			"affected_resources_json": "[]",
		},
		{
			"uid":                     "f:dup-with-res",
			"dedup_key":               "aws:finding:shared-1",
			"severity_rank":           int64(4),
			"last_seen_at":            "2026-10-01T00:00:00Z",
			"affected_resources_json": `[{"id":"i-abc"}]`,
		},
		{
			"uid":                     "f:second",
			"dedup_key":               "aws:finding:unique-2",
			"severity_rank":           int64(3),
			"last_seen_at":            "2026-10-01T00:00:00Z",
			"affected_resources_json": `[{"id":"i-abc"}]`,
		},
	}

	page0, trunc0, total0 := mergeAndPaginateFindingRows(rows, 0, 1, false, "severity_desc", true)
	if total0 != 2 || !trunc0 || len(page0) != 1 || stringValue(page0[0]["uid"]) != "f:dup-with-res" {
		t.Fatalf("page0 = %+v trunc=%v total=%d, want 1 row (f:dup-with-res), trunc=true, total=2", page0, trunc0, total0)
	}

	page1, trunc1, total1 := mergeAndPaginateFindingRows(rows, 1, 1, false, "severity_desc", true)
	if total1 != 2 || trunc1 || len(page1) != 1 || stringValue(page1[0]["uid"]) != "f:second" {
		t.Fatalf("page1 = %+v trunc=%v total=%d, want 1 row (f:second), trunc=false, total=2", page1, trunc1, total1)
	}

	// Count query uses count(DISTINCT ...) instead of head(collect(f)).
	countCypher, _ := buildCloudSecurityFindingsCountQuery(querycontract.RepositoryAccessFilter{}, parsedFindingsQuery{Limit: 25})
	if strings.Contains(countCypher, "head(collect(") || !strings.Contains(countCypher, "count(DISTINCT") {
		t.Fatalf("count query should use count(DISTINCT ...) without head(collect): %s", countCypher)
	}
}

func TestWave2RoutesAuthScopeProfileAndLimitEnforcement(t *testing.T) {
	t.Parallel()

	routes := []string{
		"/api/v0/security/remediation/resources",
		"/api/v0/security/network/security-groups",
		"/api/v0/security/edge/cloudflare",
	}

	for _, path := range routes {
		t.Run(path, func(t *testing.T) {
			// 1. ProfileLocalLightweight -> 501 Not Implemented with 0 Neo4j calls.
			calls := 0
			fg := &fakeCVEGraph{
				handler: func(_ string, _ map[string]any) ([]map[string]any, error) {
					calls++
					return nil, nil
				},
			}
			h501 := &Handler{Neo4j: fg, Profile: querycontract.ProfileLocalLightweight}
			mux501 := http.NewServeMux()
			h501.Mount(mux501)
			rec501 := httptest.NewRecorder()
			mux501.ServeHTTP(rec501, httptest.NewRequest(http.MethodGet, path, nil))
			if rec501.Code != http.StatusNotImplemented || calls != 0 {
				t.Fatalf("%s local lightweight: status=%d calls=%d, want 501/0", path, rec501.Code, calls)
			}

			// 2. limit > 100 -> 400 Bad Request with 0 Neo4j calls.
			h := &Handler{Neo4j: fg, Profile: querycontract.ProfileLocalAuthoritative}
			mux := http.NewServeMux()
			h.Mount(mux)
			rec400 := httptest.NewRecorder()
			mux.ServeHTTP(rec400, httptest.NewRequest(http.MethodGet, path+"?limit=101", nil))
			if rec400.Code != http.StatusBadRequest || calls != 0 {
				t.Fatalf("%s limit=101: status=%d calls=%d, want 400/0", path, rec400.Code, calls)
			}

			// 3. Empty scoped grant -> 200 fail-closed with 0 Neo4j calls and TruthBasisNoBackendRead.
			reqEmpty := httptest.NewRequest(http.MethodGet, path, nil)
			reqEmpty.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			reqEmpty = reqEmpty.WithContext(auth.ContextWithAuthContext(
				reqEmpty.Context(),
				auth.AuthContext{Mode: auth.AuthModeScoped},
			))
			recEmpty := httptest.NewRecorder()
			mux.ServeHTTP(recEmpty, reqEmpty)
			if recEmpty.Code != http.StatusOK || calls != 0 {
				t.Fatalf("%s empty_grant: status=%d calls=%d, want 200/0", path, recEmpty.Code, calls)
			}
			var emptyEnv struct {
				Truth *querycontract.TruthEnvelope `json:"truth"`
			}
			if err := json.Unmarshal(recEmpty.Body.Bytes(), &emptyEnv); err != nil {
				t.Fatalf("%s empty_grant unmarshal: %v", path, err)
			}
			if emptyEnv.Truth == nil || emptyEnv.Truth.Basis != querycontract.TruthBasisNoBackendRead {
				t.Fatalf("%s empty_grant truth basis = %+v, want no_backend_read", path, emptyEnv.Truth)
			}

			// 4. Non-empty AuthModeScoped passes allowed_scope_ids into every executed Neo4j query.
			var queries []string
			fgScoped := &fakeCVEGraph{
				handler: func(q string, params map[string]any) ([]map[string]any, error) {
					queries = append(queries, q)
					if _, has := params["allowed_scope_ids"]; !has {
						t.Errorf("%s scoped query missing allowed_scope_ids param: %s", path, q)
					}
					return nil, nil
				},
			}
			hScoped := &Handler{Neo4j: fgScoped, Profile: querycontract.ProfileLocalAuthoritative}
			muxScoped := http.NewServeMux()
			hScoped.Mount(muxScoped)
			reqScoped := httptest.NewRequest(http.MethodGet, path, nil)
			reqScoped = reqScoped.WithContext(auth.ContextWithAuthContext(
				reqScoped.Context(),
				auth.AuthContext{
					Mode:            auth.AuthModeScoped,
					AllowedScopeIDs: []string{"scope:aws-1"},
				},
			))
			recScoped := httptest.NewRecorder()
			muxScoped.ServeHTTP(recScoped, reqScoped)
			if recScoped.Code != http.StatusOK || len(queries) == 0 {
				t.Fatalf("%s scoped: status=%d queries=%d, want 200/>0", path, recScoped.Code, len(queries))
			}
		})
	}
}

func TestScopedToxicHostAndCloudflareOriginHydrationQueries(t *testing.T) {
	t.Parallel()

	emptyFilter := querycontract.RepositoryAccessFilterFromContext(
		auth.ContextWithAuthContext(context.Background(), auth.AuthContext{Mode: auth.AuthModeScoped}),
	)
	scopedFilter := querycontract.RepositoryAccessFilterFromContext(
		auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
			Mode:            auth.AuthModeScoped,
			AllowedScopeIDs: []string{"scope:aws-1"},
		}),
	)

	if cypher, params := buildToxicHostHydrationQuery(emptyFilter, []string{"host-1"}); cypher != "" || params != nil {
		t.Fatalf("empty grant toxic host hydration should fail closed, got %q %v", cypher, params)
	}
	scopedCypher, scopedParams := buildToxicHostHydrationQuery(scopedFilter, []string{"host-1"})
	if !strings.Contains(scopedCypher, "h.scope_id IN $allowed_scope_ids") {
		t.Fatalf("scoped toxic host hydration missing scope filter:\n%s", scopedCypher)
	}
	if _, ok := scopedParams["allowed_scope_ids"]; !ok {
		t.Fatalf("scoped toxic host hydration missing allowed_scope_ids param: %v", scopedParams)
	}

	if cypher, params := buildCloudflareOriginExposedHostsQuery(emptyFilter, []string{"origin-1"}); cypher != "" || params != nil {
		t.Fatalf("empty grant cloudflare origin hydration should fail closed, got %q %v", cypher, params)
	}
	cfCypher, cfParams := buildCloudflareOriginExposedHostsQuery(scopedFilter, []string{"origin-1"})
	if !strings.Contains(cfCypher, "host.scope_id IN $allowed_scope_ids") || !strings.Contains(cfCypher, "AS target_origin_uid") {
		t.Fatalf("scoped cloudflare origin hydration missing scope filter or non-colliding unwind alias:\n%s", cfCypher)
	}
	if _, ok := cfParams["allowed_scope_ids"]; !ok {
		t.Fatalf("scoped cloudflare origin hydration missing allowed_scope_ids param: %v", cfParams)
	}
}
