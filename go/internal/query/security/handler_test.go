// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type recordedGraphCall struct {
	cypher string
	params map[string]any
}

type fakeGraphQuery struct {
	calls []recordedGraphCall
	rows  []map[string]any
	err   error
}

func (f *fakeGraphQuery) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	cp := make(map[string]any, len(params))
	for k, v := range params {
		cp[k] = v
	}
	f.calls = append(f.calls, recordedGraphCall{cypher: cypher, params: cp})
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

func (f *fakeGraphQuery) RunSingle(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := f.Run(context.Background(), cypher, params)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return rows[0], nil
}

func TestHandlerHasNoDBField(t *testing.T) {
	t.Parallel()

	typ := reflect.TypeOf(Handler{})
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if strings.EqualFold(field.Name, "DB") || strings.Contains(strings.ToLower(field.Type.String()), "sql.db") || strings.Contains(strings.ToLower(field.Type.String()), "readstore") {
			t.Fatalf("security.Handler must remain strictly graph-only, found field %s (%s)", field.Name, field.Type)
		}
	}
}

func TestCapabilityRegistration(t *testing.T) {
	t.Parallel()

	support, ok := querycontract.CapabilitySupportFor(CapabilityToxicCombinationsList)
	if !ok {
		t.Fatalf("capability %q not registered", CapabilityToxicCombinationsList)
	}
	if support.LocalLightweightMax != nil {
		t.Fatalf("LocalLightweightMax = %v, want nil", *support.LocalLightweightMax)
	}
	if support.RequiredProfile != querycontract.ProfileLocalAuthoritative {
		t.Fatalf("RequiredProfile = %q, want %q", support.RequiredProfile, querycontract.ProfileLocalAuthoritative)
	}
	for name, lvl := range map[string]*querycontract.TruthLevel{
		"LocalAuthoritativeMax": support.LocalAuthoritativeMax,
		"LocalFullStackMax":     support.LocalFullStackMax,
		"ProductionMax":         support.ProductionMax,
	} {
		if lvl == nil || *lvl != querycontract.TruthLevelDerived {
			t.Fatalf("%s = %v, want %q", name, lvl, querycontract.TruthLevelDerived)
		}
	}
}

func TestListToxicCombinationsUnsupportedProfile(t *testing.T) {
	t.Parallel()

	h := &Handler{Profile: querycontract.ProfileLocalLightweight}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/toxic-combinations", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501; body=%s", rec.Code, rec.Body.String())
	}
}

func TestListToxicCombinationsValidation400(t *testing.T) {
	t.Parallel()

	h := &Handler{Neo4j: &fakeGraphQuery{}, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	badURLs := []string{
		"/api/v0/security/toxic-combinations?severity=urgent",
		"/api/v0/security/toxic-combinations?severity=",
		"/api/v0/security/toxic-combinations?min_factors=0",
		"/api/v0/security/toxic-combinations?min_factors=21",
		"/api/v0/security/toxic-combinations?min_factors=abc",
		"/api/v0/security/toxic-combinations?min_factors=",
		"/api/v0/security/toxic-combinations?limit=0",
		"/api/v0/security/toxic-combinations?limit=101",
		"/api/v0/security/toxic-combinations?limit=abc",
		"/api/v0/security/toxic-combinations?offset=-1",
		"/api/v0/security/toxic-combinations?offset=xyz",
		"/api/v0/security/toxic-combinations?account=" + strings.Repeat("a", 129),
		"/api/v0/security/toxic-combinations?environment=" + strings.Repeat("b", 129),
	}
	for _, rawURL := range badURLs {
		req := httptest.NewRequest(http.MethodGet, rawURL, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400; body=%s", rawURL, rec.Code, rec.Body.String())
		}
	}
}

func TestListToxicCombinationsEmptyGrantShortCircuitsZeroGraphCalls(t *testing.T) {
	t.Parallel()

	graph := &fakeGraphQuery{}
	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/toxic-combinations", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	ctx := auth.ContextWithAuthContext(req.Context(), auth.AuthContext{Mode: auth.AuthModeScoped})
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if len(graph.calls) != 0 {
		t.Fatalf("expected 0 graph calls on empty grant, got %d", len(graph.calls))
	}

	var env struct {
		Data  ListResponse                 `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
		Error *querycontract.ErrorEnvelope `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if env.Truth == nil || env.Truth.Basis != querycontract.TruthBasisNoBackendRead {
		t.Fatalf("truth = %+v, want basis=%q", env.Truth, querycontract.TruthBasisNoBackendRead)
	}
	if env.Truth.Reason != querycontract.ReasonEmptyGrantNoBackendRead {
		t.Fatalf("truth.Reason = %q, want %q", env.Truth.Reason, querycontract.ReasonEmptyGrantNoBackendRead)
	}
	if !env.Data.Scoped || len(env.Data.Findings) != 0 || env.Data.Count != 0 {
		t.Fatalf("unexpected data payload: %+v", env.Data)
	}

	// Nonzero offset on empty grant must preserve exact zero total_count (never fabricate offset).
	reqOffset := httptest.NewRequest(http.MethodGet, "/api/v0/security/toxic-combinations?limit=25&offset=50", nil)
	reqOffset.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	reqOffset = reqOffset.WithContext(auth.ContextWithAuthContext(reqOffset.Context(), auth.AuthContext{Mode: auth.AuthModeScoped}))
	recOffset := httptest.NewRecorder()
	mux.ServeHTTP(recOffset, reqOffset)
	if recOffset.Code != http.StatusOK {
		t.Fatalf("offset empty-grant status = %d, want 200; body=%s", recOffset.Code, recOffset.Body.String())
	}
	var envOffset struct {
		Data ListResponse `json:"data"`
	}
	if err := json.Unmarshal(recOffset.Body.Bytes(), &envOffset); err != nil {
		t.Fatalf("unmarshal offset empty-grant: %v", err)
	}
	p := envOffset.Data.Pagination
	if p.TotalCount != 0 || p.TotalCountAccuracy != pagination.AccuracyExact ||
		p.TotalPages != 0 || p.CurrentPage != 3 || p.HasMore || len(p.NextArgs) != 0 {
		t.Fatalf("empty grant with offset=50 fabricated pagination: %+v", p)
	}
}

func TestListToxicCombinationsIndexedAnchorsAndEnvelope(t *testing.T) {
	t.Parallel()

	sampleFactorsJSON := `[{"id":"internet_exposed","label":"network_exposure","weight":35,"summary":"Public IP attached to ALB","evidence_ids":["ev-1"],"provenance":"ec2_internet_exposure"}]`
	graph := &fakeGraphQuery{
		rows: []map[string]any{
			{
				"uid":                "tcf:1",
				"rule_id":            "internet_exposed_high_priv_ssm_cve",
				"title":              "Internet-exposed EC2 host with wildcard IAM",
				"severity":           "critical",
				"risk_score":         int64(90),
				"factor_count":       int64(3),
				"factors_json":       sampleFactorsJSON,
				"evidence_ids":       []any{"ev-1", "ev-2"},
				"omitted_collectors": []any{"ssm", "code_or_iac"},
				"host_uid":           "aws:111122223333:us-east-1:aws_ec2_instance:i-1",
				"host_arn":           "arn:aws:ec2:us-east-1:111122223333:instance/i-1",
				"host_resource_id":   "i-1",
				"host_name":          "api-edge-1",
				"account_id":         "111122223333",
				"region":             "us-east-1",
				"environment":        "prod",
			},
			{
				"uid":                "tcf:2",
				"rule_id":            "lateral_rds_unrestricted",
				"title":              "Reachable DB path",
				"severity":           "high",
				"risk_score":         int64(60),
				"factor_count":       int64(2),
				"factors_json":       `[]`,
				"evidence_ids":       []any{"ev-3"},
				"omitted_collectors": []any{"wafv2_or_cloudflare", "ssm"},
				"host_uid":           "aws:111122223333:us-east-1:aws_ec2_instance:i-2",
				"host_arn":           "arn:aws:ec2:us-east-1:111122223333:instance/i-2",
				"host_resource_id":   "i-2",
				"host_name":          "worker-2",
				"account_id":         "111122223333",
				"region":             "us-east-1",
				"environment":        "prod",
			},
		},
	}

	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	// 1) Scoped caller anchors on f.scope_id IN $allowed_scope_ids
	reqScoped := httptest.NewRequest(http.MethodGet, "/api/v0/security/toxic-combinations?limit=1&offset=0&min_factors=2&environment=prod", nil)
	reqScoped.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	reqScoped = reqScoped.WithContext(auth.ContextWithAuthContext(reqScoped.Context(), auth.AuthContext{
		Mode:            auth.AuthModeScoped,
		AllowedScopeIDs: []string{"aws-account-scope:111122223333"},
	}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqScoped)

	if rec.Code != http.StatusOK {
		t.Fatalf("scoped status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if len(graph.calls) != 4 {
		t.Fatalf("graph calls = %d, want 4 (page + count + host hydration + account_name hydration)", len(graph.calls))
	}
	call := graph.calls[0]
	if !strings.Contains(call.cypher, "f.scope_id IN $allowed_scope_ids") {
		t.Fatalf("scoped query missing scope_id index predicate:\n%s", call.cypher)
	}
	if !strings.Contains(call.cypher, "ORDER BY f.risk_score DESC, f.factor_count DESC, f.uid ASC") {
		t.Fatalf("query missing deterministic ORDER BY:\n%s", call.cypher)
	}
	if got := call.params["limit_plus_one"]; got != 2 {
		t.Fatalf("limit_plus_one = %v, want 2", got)
	}
	countCall := graph.calls[1]
	if !strings.Contains(countCall.cypher, "RETURN count(f) AS total") || !strings.Contains(countCall.cypher, "f.scope_id IN $allowed_scope_ids") {
		t.Fatalf("scoped count query missing indexed count clause:\n%s", countCall.cypher)
	}

	var env struct {
		Data  ListResponse                 `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !env.Data.Truncated || env.Data.Count != 1 || len(env.Data.Findings) != 1 {
		t.Fatalf("pagination mismatch: %+v", env.Data)
	}
	got := env.Data.Findings[0]
	if got.UID != "tcf:1" || len(got.Factors) != 1 || got.Factors[0].FactorID != "internet_exposed" || got.Factors[0].Category != "network_exposure" {
		t.Fatalf("unexpected finding shape: %+v", got)
	}
	if got.Host.ResourceID != "i-1" || got.Host.AccountID != "111122223333" {
		t.Fatalf("unexpected host summary: %+v", got.Host)
	}
	if env.Truth == nil || len(env.Truth.Omissions) != 2 {
		t.Fatalf("expected 2 truth.omissions for ssm & code_or_iac on truncated page of 1 finding, got %+v", env.Truth)
	}

	// 2) Unscoped + account filter anchors on f.account_id = $account
	graph.calls = nil
	reqAcct := httptest.NewRequest(http.MethodGet, "/api/v0/security/toxic-combinations?account=111122223333", nil)
	recAcct := httptest.NewRecorder()
	mux.ServeHTTP(recAcct, reqAcct)
	if recAcct.Code != http.StatusOK {
		t.Fatalf("account status = %d, want 200", recAcct.Code)
	}
	if !strings.Contains(graph.calls[0].cypher, "WHERE f.account_id = $account") {
		t.Fatalf("account query missing account_id index anchor:\n%s", graph.calls[0].cypher)
	}

	// 3) Unscoped without account anchors on f.severity IN $severities
	graph.calls = nil
	reqSev := httptest.NewRequest(http.MethodGet, "/api/v0/security/toxic-combinations?severity=critical", nil)
	recSev := httptest.NewRecorder()
	mux.ServeHTTP(recSev, reqSev)
	if recSev.Code != http.StatusOK {
		t.Fatalf("severity status = %d, want 200", recSev.Code)
	}
	if !strings.Contains(graph.calls[0].cypher, "WHERE f.severity IN $severities") {
		t.Fatalf("severity query missing severity index anchor:\n%s", graph.calls[0].cypher)
	}
	if sevs, ok := graph.calls[0].params["severities"].([]string); !ok || len(sevs) != 1 || sevs[0] != "critical" {
		t.Fatalf("severities param = %#v, want [critical]", graph.calls[0].params["severities"])
	}

	// 4) Repo-only scoped caller uses GrantIDs union instead of empty AllowedScopeIDs
	//    and skips redundant count(f) on a non-truncated first page.
	graph.calls = nil
	reqRepoOnly := httptest.NewRequest(http.MethodGet, "/api/v0/security/toxic-combinations", nil)
	reqRepoOnly = reqRepoOnly.WithContext(auth.ContextWithAuthContext(reqRepoOnly.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-only-1"},
	}))
	recRepoOnly := httptest.NewRecorder()
	mux.ServeHTTP(recRepoOnly, reqRepoOnly)
	if recRepoOnly.Code != http.StatusOK {
		t.Fatalf("repo-only status = %d, want 200; body=%s", recRepoOnly.Code, recRepoOnly.Body.String())
	}
	if len(graph.calls) != 3 {
		t.Fatalf("repo-only single-page graph calls = %d, want 3 (page + host hydration + account_name hydration, skips redundant count)", len(graph.calls))
	}
	gotScopeIDs, _ := graph.calls[0].params["allowed_scope_ids"].([]string)
	if len(gotScopeIDs) != 1 || gotScopeIDs[0] != "repo-only-1" {
		t.Fatalf("repo-only allowed_scope_ids = %#v, want [repo-only-1]", graph.calls[0].params["allowed_scope_ids"])
	}

	// Truncated repo-only page issues 2 queries and propagates allowed_scope_ids to count(f).
	graph.calls = nil
	reqRepoTrunc := httptest.NewRequest(http.MethodGet, "/api/v0/security/toxic-combinations?limit=1", nil)
	reqRepoTrunc = reqRepoTrunc.WithContext(auth.ContextWithAuthContext(reqRepoTrunc.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-only-1"},
	}))
	recRepoTrunc := httptest.NewRecorder()
	mux.ServeHTTP(recRepoTrunc, reqRepoTrunc)
	if recRepoTrunc.Code != http.StatusOK {
		t.Fatalf("repo-only truncated status = %d, want 200; body=%s", recRepoTrunc.Code, recRepoTrunc.Body.String())
	}
	if len(graph.calls) != 4 {
		t.Fatalf("repo-only truncated graph calls = %d, want 4 (page + count + host hydration + account_name hydration)", len(graph.calls))
	}
	gotCountScopeIDs, _ := graph.calls[1].params["allowed_scope_ids"].([]string)
	if len(gotCountScopeIDs) != 1 || gotCountScopeIDs[0] != "repo-only-1" {
		t.Fatalf("repo-only count allowed_scope_ids = %#v, want [repo-only-1]", graph.calls[1].params["allowed_scope_ids"])
	}
}

func TestListToxicCombinationsGraphReadErrorMapsToBoundedStatus(t *testing.T) {
	t.Parallel()

	graph := &fakeGraphQuery{err: errors.New("neo4j timeout: context deadline exceeded")}
	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/toxic-combinations", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusGatewayTimeout && rec.Code != http.StatusServiceUnavailable && rec.Code != http.StatusInternalServerError {
		t.Fatalf("unexpected error status = %d; body=%s", rec.Code, rec.Body.String())
	}
}

func TestListToxicCombinationsPayloadUnder256KiBAndEmitsSpan(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	prev := queryHandlerTracer
	queryHandlerTracer = tp.Tracer("test")
	t.Cleanup(func() {
		queryHandlerTracer = prev
		_ = tp.Shutdown(context.Background())
	})

	longText := strings.Repeat("detailed summary text ", 100)
	bigFactors, _ := json.Marshal([]map[string]any{
		{"id": "f1", "label": "cat", "weight": 20, "summary": longText, "evidence_ids": make([]string, 50), "provenance": "p"},
	})
	rows := make([]map[string]any, 100)
	ev := make([]any, 50)
	for i := range ev {
		ev[i] = fmt.Sprintf("ev-%d", i)
	}
	for i := range rows {
		rows[i] = map[string]any{
			"uid":                fmt.Sprintf("tcf:%d", i),
			"rule_id":            "rule-1",
			"title":              "Finding " + fmt.Sprint(i),
			"severity":           "high",
			"risk_score":         int64(80),
			"factor_count":       int64(3),
			"factors_json":       string(bigFactors),
			"evidence_ids":       ev,
			"omitted_collectors": []any{"ssm"},
			"host_uid":           fmt.Sprintf("host:%d", i),
			"host_resource_id":   fmt.Sprintf("i-%d", i),
			"account_id":         "111122223333",
		}
	}

	h := &Handler{Neo4j: &fakeGraphQuery{rows: rows}, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/toxic-combinations?limit=100", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() >= MaxResponseBytes {
		t.Fatalf("response size = %d bytes, want < %d", rec.Body.Len(), MaxResponseBytes)
	}
	ended := exp.GetSpans()
	if len(ended) == 0 || ended[0].Name != telemetry.SpanQueryToxicCombinations {
		t.Fatalf("ended spans = %v, want %q", ended, telemetry.SpanQueryToxicCombinations)
	}
}

func TestListToxicCombinationsCanonicalPagination(t *testing.T) {
	t.Parallel()

	row := func(uid string) map[string]any {
		return map[string]any{
			"uid":                uid,
			"rule_id":            "rule-1",
			"title":              "Finding " + uid,
			"severity":           "high",
			"risk_score":         int64(80),
			"factor_count":       int64(2),
			"factors_json":       `[]`,
			"evidence_ids":       []any{"ev-1"},
			"omitted_collectors": []any{},
			"host_uid":           "host:" + uid,
			"account_id":         "111122223333",
		}
	}

	cases := []struct {
		name           string
		query          string
		rows           []map[string]any
		total          int64
		wantCountCalls int
		wantRet        int
		wantTotal      int
		wantPages      int
		wantPage       int
		wantMore       bool
		wantNext       int
	}{
		{name: "empty", query: "?limit=2&offset=0", rows: nil, total: 0, wantCountCalls: 0, wantRet: 0, wantTotal: 0, wantPages: 0, wantPage: 1, wantMore: false},
		{name: "exact multiple", query: "?limit=2&offset=0", rows: []map[string]any{row("1"), row("2")}, total: 2, wantCountCalls: 0, wantRet: 2, wantTotal: 2, wantPages: 1, wantPage: 1, wantMore: false},
		{name: "truncated first page", query: "?limit=2&offset=0", rows: []map[string]any{row("1"), row("2"), row("3")}, total: 5, wantCountCalls: 1, wantRet: 2, wantTotal: 5, wantPages: 3, wantPage: 1, wantMore: true, wantNext: 2},
		{name: "last page", query: "?limit=2&offset=4", rows: []map[string]any{row("5")}, total: 5, wantCountCalls: 0, wantRet: 1, wantTotal: 5, wantPages: 3, wantPage: 3, wantMore: false},
		{name: "past-end offset", query: "?limit=2&offset=50", rows: nil, total: 5, wantCountCalls: 1, wantRet: 0, wantTotal: 5, wantPages: 3, wantPage: 26, wantMore: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			countCalls := 0
			graph := &scriptedSecurityGraph{
				run: func(cypher string, _ map[string]any) ([]map[string]any, error) {
					if strings.Contains(strings.ToLower(cypher), "count(f)") {
						countCalls++
						return []map[string]any{{"total": tc.total}}, nil
					}
					return tc.rows, nil
				},
			}
			h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
			mux := http.NewServeMux()
			h.Mount(mux)

			req := httptest.NewRequest(http.MethodGet, "/api/v0/security/toxic-combinations"+tc.query, nil)
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
			}
			if countCalls != tc.wantCountCalls {
				t.Fatalf("count(f) queries = %d, want %d", countCalls, tc.wantCountCalls)
			}
			var env struct {
				Data ListResponse `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			p := env.Data.Pagination
			if p.Mode != pagination.ModeOffset || p.Returned != tc.wantRet || p.TotalCount != tc.wantTotal ||
				p.TotalCountAccuracy != pagination.AccuracyExact || p.TotalPages != tc.wantPages ||
				p.CurrentPage != tc.wantPage || p.HasMore != tc.wantMore {
				t.Fatalf("pagination = %+v, want ret=%d total=%d pages=%d page=%d more=%v",
					p, tc.wantRet, tc.wantTotal, tc.wantPages, tc.wantPage, tc.wantMore)
			}
			if tc.wantMore {
				if got, _ := p.NextArgs["offset"].(float64); int(got) != tc.wantNext {
					t.Fatalf("next_args.offset = %#v, want %d", p.NextArgs, tc.wantNext)
				}
			} else if len(p.NextArgs) != 0 {
				t.Fatalf("expected omitted next_args, got %#v", p.NextArgs)
			}
		})
	}
}

func TestFitResponseBudgetRecomputesTotalPagesOnLowerBoundTrim(t *testing.T) {
	t.Parallel()

	bigTitle := strings.Repeat("y", 30*1024)
	findings := make([]Finding, 10)
	for i := range findings {
		findings[i] = Finding{
			UID:      fmt.Sprintf("tcf:%d", i),
			RuleID:   "rule-1",
			Title:    bigTitle,
			Severity: "high",
		}
	}
	resp := ListResponse{
		Findings:   findings,
		Count:      len(findings),
		Limit:      10,
		Offset:     0,
		Truncated:  true,
		Pagination: pagination.OffsetLowerBound(10, 10, 0, true, ""),
	}
	truth := querycontract.BuildTruthEnvelope(querycontract.ProfileLocalAuthoritative, CapabilityToxicCombinationsList, querycontract.TruthBasisAuthoritativeGraph, "test")
	trimmed, _ := fitResponseBudget(resp, truth)

	if !trimmed.Truncated || trimmed.Count >= 10 || trimmed.Count == 0 {
		t.Fatalf("expected budget trim to 1..9 rows, got count=%d truncated=%v", trimmed.Count, trimmed.Truncated)
	}
	p := trimmed.Pagination
	if p.TotalCount != 11 || p.TotalCountAccuracy != pagination.AccuracyLowerBound ||
		p.TotalPages != 2 || !p.HasMore || p.NextArgs["offset"] != trimmed.Count {
		t.Fatalf("post-trim lower_bound pagination = %+v, want total=11 acc=lower_bound pages=2 has_more=true next_offset=%d", p, trimmed.Count)
	}
}

func TestListToxicCombinationsCountQueryErrorDegradesToLowerBound(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	prev := queryHandlerTracer
	queryHandlerTracer = tp.Tracer("toxic-combinations-count-error-test")
	t.Cleanup(func() {
		queryHandlerTracer = prev
		_ = tp.Shutdown(context.Background())
	})

	row := func(uid string) map[string]any {
		return map[string]any{
			"uid":                uid,
			"rule_id":            "rule-1",
			"title":              "Finding " + uid,
			"severity":           "high",
			"risk_score":         int64(80),
			"factor_count":       int64(2),
			"factors_json":       `[]`,
			"evidence_ids":       []any{"ev-1"},
			"omitted_collectors": []any{},
			"host_uid":           "host:" + uid,
			"account_id":         "111122223333",
		}
	}

	t.Run("truncated page degrades to lower_bound with warn log and span error", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
		graph := &scriptedSecurityGraph{
			run: func(cypher string, _ map[string]any) ([]map[string]any, error) {
				if strings.Contains(strings.ToLower(cypher), "count(f)") {
					return nil, errors.New("neo4j count query timed out")
				}
				return []map[string]any{row("1"), row("2"), row("3")}, nil
			},
		}
		h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative, Logger: logger}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/toxic-combinations?limit=2&offset=0", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data ListResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		p := env.Data.Pagination
		if p.Mode != pagination.ModeOffset || p.Returned != 2 || p.Limit != 2 ||
			p.TotalCount != 3 || p.TotalCountAccuracy != pagination.AccuracyLowerBound ||
			p.TotalPages != 2 || p.CurrentPage != 1 || !p.HasMore {
			t.Fatalf("unexpected degraded pagination: %+v", p)
		}
		if gotNext, _ := p.NextArgs["offset"].(float64); int(gotNext) != 2 {
			t.Fatalf("next_args = %#v, want offset=2", p.NextArgs)
		}
		if !strings.Contains(logBuf.String(), `"level":"WARN"`) || !strings.Contains(logBuf.String(), `"stage":"toxic_combinations_count"`) {
			t.Fatalf("expected WARN log for toxic_combinations_count, got:\n%s", logBuf.String())
		}
		foundSpanErr := false
		for _, sp := range recorder.Ended() {
			if sp.Name() != telemetry.SpanQueryToxicCombinations {
				continue
			}
			for _, ev := range sp.Events() {
				if ev.Name == "exception" {
					foundSpanErr = true
				}
			}
		}
		if !foundSpanErr {
			t.Fatalf("expected span RecordError exception event on toxic combinations count failure")
		}
	})

	t.Run("past-end offset degrades to zero lower_bound", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
		graph := &scriptedSecurityGraph{
			run: func(cypher string, _ map[string]any) ([]map[string]any, error) {
				if strings.Contains(strings.ToLower(cypher), "count(f)") {
					return nil, errors.New("neo4j count unavailable")
				}
				return nil, nil
			},
		}
		h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative, Logger: logger}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/toxic-combinations?limit=2&offset=50", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data ListResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		p := env.Data.Pagination
		if p.Mode != pagination.ModeOffset || p.Returned != 0 || p.Limit != 2 ||
			p.TotalCount != 0 || p.TotalCountAccuracy != pagination.AccuracyLowerBound ||
			p.TotalPages != 0 || p.CurrentPage != 26 || p.HasMore || len(p.NextArgs) != 0 {
			t.Fatalf("unexpected degraded past-end pagination: %+v", p)
		}
		if !strings.Contains(logBuf.String(), `"level":"WARN"`) || !strings.Contains(logBuf.String(), `"stage":"toxic_combinations_count"`) {
			t.Fatalf("expected WARN log for toxic_combinations_count, got:\n%s", logBuf.String())
		}
	})
}

func TestHandlerMountsCloudTrailActivityRoute(t *testing.T) {
	t.Parallel()

	h := &Handler{Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cloudtrail/activity?anchor_kind=invalid", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for invalid anchor_kind (body=%s)", rec.Code, rec.Body.String())
	}
}
