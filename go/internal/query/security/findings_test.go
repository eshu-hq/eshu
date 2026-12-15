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
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/fields"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestSecurityFindingsCapabilityRegistration(t *testing.T) {
	t.Parallel()

	support, ok := querycontract.CapabilitySupportFor(CapabilitySecurityFindingsList)
	if !ok {
		t.Fatalf("capability %q not registered", CapabilitySecurityFindingsList)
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

func TestListCloudSecurityFindingsUnsupportedProfile(t *testing.T) {
	t.Parallel()

	h := &Handler{Profile: querycontract.ProfileLocalLightweight}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501; body=%s", rec.Code, rec.Body.String())
	}
}

func TestListCloudSecurityFindingsValidation400(t *testing.T) {
	t.Parallel()

	h := &Handler{Neo4j: &fakeGraphQuery{}, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	badURLs := []string{
		"/api/v0/security/findings?severity=urgent",
		"/api/v0/security/findings?severity=",
		"/api/v0/security/findings?status=OPEN",
		"/api/v0/security/findings?status=",
		"/api/v0/security/findings?limit=0",
		"/api/v0/security/findings?limit=201",
		"/api/v0/security/findings?limit=abc",
		"/api/v0/security/findings?offset=-1",
		"/api/v0/security/findings?offset=xyz",
		"/api/v0/security/findings?account_id=" + strings.Repeat("a", 129),
		"/api/v0/security/findings?region=" + strings.Repeat("r", 65),
		"/api/v0/security/findings?source_service=" + strings.Repeat("s", 65),
		"/api/v0/security/findings?category=" + strings.Repeat("c", 65),
		"/api/v0/security/findings?resource=" + strings.Repeat("x", 513),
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

func TestListCloudSecurityFindingsEmptyGrantShortCircuitsZeroGraphCalls(t *testing.T) {
	t.Parallel()

	graph := &fakeGraphQuery{}
	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{Mode: auth.AuthModeScoped}))

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if len(graph.calls) != 0 {
		t.Fatalf("expected 0 graph calls on empty grant, got %d", len(graph.calls))
	}

	var env struct {
		Data  SecurityFindingsResponse     `json:"data"`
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
	reqOffset := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?limit=25&offset=50", nil)
	reqOffset.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	reqOffset = reqOffset.WithContext(auth.ContextWithAuthContext(reqOffset.Context(), auth.AuthContext{Mode: auth.AuthModeScoped}))
	recOffset := httptest.NewRecorder()
	mux.ServeHTTP(recOffset, reqOffset)
	if recOffset.Code != http.StatusOK {
		t.Fatalf("offset empty-grant status = %d, want 200; body=%s", recOffset.Code, recOffset.Body.String())
	}
	var envOffset struct {
		Data SecurityFindingsResponse `json:"data"`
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

func TestListCloudSecurityFindingsIndexedAnchorsFiltersAndOmissions(t *testing.T) {
	t.Parallel()

	sampleAction := `{"service_name":"ec2","operation":"RunInstances","direction":"OUTBOUND","protocol":"TCP","remote_port":443,"blocked":false}`
	sampleActor := `{"principal_arn":"arn:aws:iam::111122223333:role/app","principal_type":"AssumedRole","remote_ip":"198.51.100.7"}`
	sampleResources := `[{"resource_uid":"aws:111122223333:us-east-1:aws_ec2_instance:i-1","resource_type":"aws_ec2_instance","resource_arn":"arn:aws:ec2:us-east-1:111122223333:instance/i-1","resource_id":"i-1"}]`

	graph := &fakeGraphQuery{
		rows: []map[string]any{
			{
				"uid":                     "cloud_security_finding:f1",
				"provider":                "aws",
				"source_service":          "guardduty",
				"source_services":         []any{"guardduty", "securityhub"},
				"account_id":              "111122223333",
				"region":                  "us-east-1",
				"finding_id":              "gd-1",
				"dedup_key":               "dk-1",
				"finding_type":            "UnauthorizedAccess:EC2/TorIPCaller",
				"severity_label":          "CRITICAL",
				"severity_rank":           int64(5),
				"record_state":            "ACTIVE",
				"product_name":            "GuardDuty",
				"finding_arn":             "arn:aws:guardduty:us-east-1:111122223333:detector/d1/finding/gd-1",
				"detector_id":             "d1",
				"category":                "threat",
				"title":                   "EC2 host communicated with Tor relay",
				"severity_score":          float64(9.0),
				"workflow_status":         "NEW",
				"first_seen_at":           "2026-12-08T10:00:00Z",
				"last_seen_at":            "2026-12-08T11:00:00Z",
				"event_count":             int64(3),
				"action_type":             "NETWORK_CONNECTION",
				"action_summary_json":     sampleAction,
				"actor_summary_json":      sampleActor,
				"affected_resources_json": sampleResources,
				"console_url":             "https://console.aws.amazon.com/guardduty/findings?fId=gd-1",
				"linked_resources": []any{
					map[string]any{
						"uid":           "aws:111122223333:us-east-1:aws_ec2_instance:i-1",
						"arn":           "arn:aws:ec2:us-east-1:111122223333:instance/i-1",
						"resource_id":   "i-1",
						"resource_type": "aws_ec2_instance",
					},
				},
			},
			{
				"uid":            "cloud_security_finding:f2",
				"provider":       "aws",
				"source_service": "securityhub",
				"account_id":     "111122223333",
				"region":         "us-east-1",
				"finding_id":     "sh-2",
				"dedup_key":      "dk-2",
				"finding_type":   "Software and Configuration Checks",
				"severity_label": "HIGH",
				"severity_rank":  int64(4),
				"record_state":   "ACTIVE",
			},
		},
	}

	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	// 1) Scoped caller anchors on f.scope_id IN $allowed_scope_ids and propagates filters & pagination
	reqScoped := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/security/findings?account_id=111122223333&region=us-east-1&source_service=guardduty&category=threat&severity=critical&status=ACTIVE&resource=i-1&limit=1&offset=0",
		nil,
	)
	reqScoped.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	reqScoped = reqScoped.WithContext(auth.ContextWithAuthContext(reqScoped.Context(), auth.AuthContext{
		Mode:            auth.AuthModeScoped,
		AllowedScopeIDs: []string{"aws:111122223333:us-east-1:guardduty"},
	}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, reqScoped)

	if rec.Code != http.StatusOK {
		t.Fatalf("scoped status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if len(graph.calls) < 2 {
		t.Fatalf("graph calls = %d, want >= 2 (finding query + separate AFFECTS UNWIND hydration)", len(graph.calls))
	}
	for _, c := range graph.calls {
		if strings.Contains(c.cypher, "OPTIONAL MATCH") {
			t.Fatalf("query must NOT contain OPTIONAL MATCH (NornicDB WITH ... OPTIONAL MATCH pitfall):\n%s", c.cypher)
		}
	}
	call := graph.calls[0]
	for _, wantClause := range []string{
		"f.scope_id IN $allowed_scope_ids",
		"any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids)",
		"f.account_id = $account_id",
		"f.region = $region",
		"(f.source_service = $source_service OR $source_service IN coalesce(f.source_services, []))",
		"f.category = $category",
		"f.severity_label = $severity",
		"f.record_state IN $record_states",
		"ORDER BY coalesce(f.severity_rank, 0) DESC, coalesce(f.last_seen_at, '') DESC, f.uid ASC",
	} {
		if !strings.Contains(call.cypher, wantClause) {
			t.Fatalf("scoped query missing %q:\n%s", wantClause, call.cypher)
		}
	}
	// The page hydration runs as separate UNWIND queries after the list
	// read: AFFECTS resources first, then the #12857 TRIGGERED_BY_FINDING
	// incident linkage.
	hydration := graph.calls[1:]
	sawAffects, sawIncidents := false, false
	for _, hc := range hydration {
		if strings.Contains(hc.cypher, "MATCH (f:CloudSecurityFinding {uid: target_finding_uid})-[:AFFECTS]->(r:CloudResource)") {
			sawAffects = true
		}
		if strings.Contains(hc.cypher, "MATCH (i:Incident)-[e:TRIGGERED_BY_FINDING]->(f:CloudSecurityFinding {uid: target_finding_uid})") {
			sawIncidents = true
		}
	}
	if !sawAffects || !sawIncidents {
		t.Fatalf("expected separate UNWIND AFFECTS and TRIGGERED_BY_FINDING hydration queries, got %d hydration calls", len(hydration))
	}
	if _, hasLimitPlusOne := call.params["resource_fetch_limit"]; !hasLimitPlusOne {
		if got := call.params["limit_plus_one"]; got != 2 {
			t.Fatalf("limit_plus_one = %v, want 2", got)
		}
	}
	if got := call.params["severity"]; got != "CRITICAL" {
		t.Fatalf("severity = %v, want CRITICAL", got)
	}

	var env struct {
		Data  SecurityFindingsResponse     `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !env.Data.Truncated || env.Data.Count != 1 || len(env.Data.Findings) != 1 || env.Data.Limit != 1 {
		t.Fatalf("pagination mismatch: %+v", env.Data)
	}
	got := env.Data.Findings[0]
	if got.UID != "cloud_security_finding:f1" || got.ActionSummary == nil || got.ActorSummary == nil {
		t.Fatalf("unexpected decoded finding: %+v", got)
	}
	if len(got.AffectedResources) != 1 || got.AffectedResources[0].ResourceID != "i-1" {
		t.Fatalf("affected_resources = %+v, want i-1", got.AffectedResources)
	}
	if len(got.SourceServices) != 2 || got.SourceServices[0] != "guardduty" {
		t.Fatalf("source_services = %v, want [guardduty securityhub]", got.SourceServices)
	}
	if env.Truth == nil || !env.Truth.Truncated || len(env.Truth.Omissions) == 0 {
		t.Fatalf("expected truth.Truncated and omission when page truncated, got %+v", env.Truth)
	}

	// 2) Unscoped + account_id anchors on f.account_id = $account_id
	graph.calls = nil
	reqAcct := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?account_id=111122223333", nil)
	recAcct := httptest.NewRecorder()
	mux.ServeHTTP(recAcct, reqAcct)
	if recAcct.Code != http.StatusOK {
		t.Fatalf("account status = %d, want 200", recAcct.Code)
	}
	if !strings.Contains(graph.calls[0].cypher, "WHERE f.account_id = $account_id") {
		t.Fatalf("account query missing account_id anchor:\n%s", graph.calls[0].cypher)
	}
	if gotLimit := graph.calls[0].params["limit_plus_one"]; gotLimit != DefaultFindingsLimit+1 {
		t.Fatalf("default limit_plus_one = %v, want %d", gotLimit, DefaultFindingsLimit+1)
	}

	// 3) Unscoped default anchors on f.record_state IN $record_states (ACTIVE by default)
	graph.calls = nil
	reqDefault := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil)
	recDefault := httptest.NewRecorder()
	mux.ServeHTTP(recDefault, reqDefault)
	if recDefault.Code != http.StatusOK {
		t.Fatalf("default status = %d, want 200", recDefault.Code)
	}
	if !strings.Contains(graph.calls[0].cypher, "WHERE f.record_state IN $record_states") {
		t.Fatalf("default query missing record_state index anchor:\n%s", graph.calls[0].cypher)
	}

	// 4) Unscoped + source_service only anchors on indexed f.record_state IN $record_states
	//    and matches both primary source_service and coalesced source_services list.
	graph.calls = nil
	reqSrc := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?source_service=securityhub", nil)
	recSrc := httptest.NewRecorder()
	mux.ServeHTTP(recSrc, reqSrc)
	if recSrc.Code != http.StatusOK {
		t.Fatalf("source_service status = %d, want 200", recSrc.Code)
	}
	if !strings.Contains(graph.calls[0].cypher, "f.record_state IN $record_states") ||
		!strings.Contains(graph.calls[0].cypher, "(f.source_service = $source_service OR $source_service IN coalesce(f.source_services, []))") {
		t.Fatalf("unscoped source_service query missing coalesced source_services match:\n%s", graph.calls[0].cypher)
	}

	// 5) Empty result emits explicit TruthOmission disclosing absent findings
	emptyGraph := &fakeGraphQuery{}
	hEmpty := &Handler{Neo4j: emptyGraph, Profile: querycontract.ProfileLocalAuthoritative}
	muxEmpty := http.NewServeMux()
	hEmpty.Mount(muxEmpty)
	reqEmpty := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil)
	reqEmpty.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	recEmpty := httptest.NewRecorder()
	muxEmpty.ServeHTTP(recEmpty, reqEmpty)
	if recEmpty.Code != http.StatusOK {
		t.Fatalf("empty status = %d, want 200", recEmpty.Code)
	}
	var emptyEnv struct {
		Data  SecurityFindingsResponse     `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(recEmpty.Body.Bytes(), &emptyEnv); err != nil {
		t.Fatalf("unmarshal empty response: %v", err)
	}
	if emptyEnv.Truth == nil || len(emptyEnv.Truth.Omissions) == 0 {
		t.Fatalf("expected explicit TruthOmission when findings absent, got %+v", emptyEnv.Truth)
	}
}

func TestListCloudSecurityFindingsGraphErrorAndBudgetCapAndSpan(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	prev := queryHandlerTracer
	queryHandlerTracer = tp.Tracer("test")
	t.Cleanup(func() {
		queryHandlerTracer = prev
		_ = tp.Shutdown(context.Background())
	})

	// Timeout error maps cleanly
	errH := &Handler{
		Neo4j:   &fakeGraphQuery{err: errors.New("neo4j timeout: context deadline exceeded")},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	errMux := http.NewServeMux()
	errH.Mount(errMux)
	reqErr := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings", nil)
	recErr := httptest.NewRecorder()
	errMux.ServeHTTP(recErr, reqErr)
	if recErr.Code != http.StatusGatewayTimeout && recErr.Code != http.StatusServiceUnavailable && recErr.Code != http.StatusInternalServerError {
		t.Fatalf("unexpected error status = %d; body=%s", recErr.Code, recErr.Body.String())
	}

	// Oversized 200-row response trims safely below 256 KiB and emits SpanQuerySecurityFindings
	longTitle := strings.Repeat("Detailed security finding narrative ", 80)
	longLinked := make([]any, 25)
	for j := range longLinked {
		longLinked[j] = map[string]any{
			"uid":           fmt.Sprintf("aws:111122223333:us-east-1:aws_ec2_instance:i-%02d-%s", j, strings.Repeat("x", 80)),
			"arn":           fmt.Sprintf("arn:aws:ec2:us-east-1:111122223333:instance/i-%02d-%s", j, strings.Repeat("y", 80)),
			"resource_id":   fmt.Sprintf("i-%02d", j),
			"resource_type": "aws_ec2_instance",
		}
	}
	rows := make([]map[string]any, MaxFindingsLimit)
	for i := range rows {
		rows[i] = map[string]any{
			"uid":              fmt.Sprintf("cloud_security_finding:%d", i),
			"provider":         "aws",
			"source_service":   "guardduty",
			"account_id":       "111122223333",
			"region":           "us-east-1",
			"finding_id":       fmt.Sprintf("gd-%d", i),
			"dedup_key":        fmt.Sprintf("dk-%d", i),
			"finding_type":     "Recon:EC2/Portscan",
			"severity_label":   "MEDIUM",
			"severity_rank":    int64(3),
			"record_state":     "ACTIVE",
			"finding_arn":      "arn:aws:guardduty:us-east-1:111122223333:detector/d1/finding/" + strings.Repeat("z", 120),
			"title":            longTitle,
			"linked_resources": longLinked,
		}
	}
	h := &Handler{Neo4j: &fakeGraphQuery{rows: rows}, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?limit=200", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() >= MaxResponseBytes {
		t.Fatalf("response size = %d bytes, want < %d", rec.Body.Len(), MaxResponseBytes)
	}
	var env struct {
		Data  SecurityFindingsResponse     `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal trimmed response: %v", err)
	}
	if !env.Data.Truncated || env.Truth == nil || !env.Truth.Truncated || len(env.Truth.Omissions) == 0 {
		t.Fatalf("expected truncated budget flag + omission, got data.truncated=%v truth=%+v", env.Data.Truncated, env.Truth)
	}

	ended := exp.GetSpans()
	foundSpan := false
	for _, s := range ended {
		if s.Name == telemetry.SpanQuerySecurityFindings {
			foundSpan = true
			break
		}
	}
	if !foundSpan {
		t.Fatalf("ended spans = %v, want %q", ended, telemetry.SpanQuerySecurityFindings)
	}
}

type scriptedSecurityGraph struct {
	calls []recordedGraphCall
	run   func(cypher string, params map[string]any) ([]map[string]any, error)
}

func (g *scriptedSecurityGraph) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	cp := make(map[string]any, len(params))
	for k, v := range params {
		cp[k] = v
	}
	g.calls = append(g.calls, recordedGraphCall{cypher: cypher, params: cp})
	return g.run(cypher, params)
}

func (g *scriptedSecurityGraph) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	rows, err := g.Run(ctx, cypher, params)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func TestListCloudSecurityFindingsCoalescedVisibilityHydrationAndBudgetMargin(t *testing.T) {
	t.Parallel()

	gdScope := "aws:111122223333:us-east-1:guardduty"
	shScope := "aws:111122223333:us-east-1:securityhub"
	coalescedRow := map[string]any{
		"uid":             "cloud_security_finding:coalesced-1",
		"provider":        "aws",
		"source_service":  "guardduty",
		"source_services": []any{"guardduty", "securityhub"},
		"scope_id":        gdScope,
		"scope_ids":       []any{gdScope, shScope},
		"account_id":      "111122223333",
		"region":          "us-east-1",
		"finding_id":      "gd-1",
		"dedup_key":       "dk-1",
		"finding_type":    "Recon:EC2/Portscan",
		"severity_label":  "CRITICAL",
		"severity_rank":   int64(5),
		"record_state":    "ACTIVE",
	}

	graph := &scriptedSecurityGraph{
		run: func(cypher string, params map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "UNWIND $finding_uids AS target_finding_uid") {
				return []map[string]any{{
					"finding_uid":   "cloud_security_finding:coalesced-1",
					"uid":           "aws:111122223333:us-east-1:aws_ec2_instance:i-hyd",
					"arn":           "arn:aws:ec2:us-east-1:111122223333:instance/i-hyd",
					"resource_id":   "i-hyd",
					"resource_type": "aws_ec2_instance",
				}}, nil
			}
			// Simulate Cypher engine matching coalesced scope_ids + source_services.
			if strings.Contains(cypher, "any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids)") &&
				strings.Contains(cypher, "$source_service IN coalesce(f.source_services, [])") {
				return []map[string]any{coalescedRow}, nil
			}
			return nil, nil
		},
	}

	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	// Scoped caller granted ONLY Security Hub scope still sees GuardDuty+SecurityHub coalesced finding!
	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?source_service=securityhub", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:            auth.AuthModeScoped,
		AllowedScopeIDs: []string{shScope},
	}))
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
	if len(env.Data.Findings) != 1 || env.Data.Findings[0].UID != "cloud_security_finding:coalesced-1" {
		t.Fatalf("coalesced finding not visible to secondary scope grant: %+v", env.Data.Findings)
	}
	if len(env.Data.Findings[0].AffectedResources) != 1 || env.Data.Findings[0].AffectedResources[0].ResourceID != "i-hyd" {
		t.Fatalf("separate UNWIND AFFECTS hydration failed: %+v", env.Data.Findings[0].AffectedResources)
	}

	// Verify budget trimming respects the 2048-byte margin (MaxResponseBytes - 2048).
	resp := SecurityFindingsResponse{
		Findings: []CloudSecurityFindingItem{{
			UID:           "cloud_security_finding:big",
			Title:         strings.Repeat("a", MaxResponseBytes-2048),
			RecordState:   "ACTIVE",
			SeverityLabel: "HIGH",
		}},
		Count: 1,
		Limit: DefaultFindingsLimit,
	}
	truth := querycontract.BuildTruthEnvelope(querycontract.ProfileLocalAuthoritative, CapabilitySecurityFindingsList, querycontract.TruthBasisAuthoritativeGraph, "test")
	trimmed, updatedTruth := fitFindingsResponseBudgetWithFields(resp, truth, fields.Set{})
	if !updatedTruth.Truncated || !trimmed.Truncated || len(trimmed.Findings) != 0 {
		t.Fatalf("expected budget cap to trim item exceeding MaxResponseBytes-2048 margin; trimmed=%+v truth=%+v", trimmed, updatedTruth)
	}
}

func TestListCloudSecurityFindingsTruthOmissionTotalReportsTrueTotal(t *testing.T) {
	t.Parallel()

	pageRows := []map[string]any{
		{
			"uid":            "cloud_security_finding:f1",
			"provider":       "aws",
			"source_service": "guardduty",
			"account_id":     "111122223333",
			"region":         "us-east-1",
			"finding_id":     "gd-1",
			"dedup_key":      "dk-1",
			"finding_type":   "Recon:EC2/Portscan",
			"severity_label": "CRITICAL",
			"severity_rank":  int64(5),
			"record_state":   "ACTIVE",
		},
		{
			"uid":            "cloud_security_finding:f2",
			"provider":       "aws",
			"source_service": "securityhub",
			"account_id":     "111122223333",
			"region":         "us-east-1",
			"finding_id":     "sh-2",
			"dedup_key":      "dk-2",
			"finding_type":   "Software and Configuration Checks",
			"severity_label": "HIGH",
			"severity_rank":  int64(4),
			"record_state":   "ACTIVE",
		},
	}

	graph := &scriptedSecurityGraph{
		run: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "UNWIND $finding_uids AS target_finding_uid"):
				return nil, nil
			case strings.Contains(strings.ToLower(cypher), " as total"):
				return []map[string]any{{"total": int64(28047)}}, nil
			default:
				return pageRows, nil
			}
		},
	}

	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?limit=1&offset=0", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	var env struct {
		Data  SecurityFindingsResponse     `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if !env.Data.Truncated || env.Data.Count != 1 {
		t.Fatalf("expected truncated page of 1 finding, got %+v", env.Data)
	}
	if env.Truth == nil || !env.Truth.Truncated {
		t.Fatalf("expected truth.Truncated=true, got %+v", env.Truth)
	}
	var found bool
	for _, om := range env.Truth.Omissions {
		if om.Section == "findings" {
			found = true
			if om.Total != 28047 {
				t.Fatalf("truth.omissions[findings].total = %d, want 28047 (true matching total, never page length %d)", om.Total, env.Data.Count)
			}
		}
	}
	if !found {
		t.Fatalf("expected findings omission in truth.omissions, got %+v", env.Truth.Omissions)
	}
	p := env.Data.Pagination
	if p.Mode != pagination.ModeOffset || p.Returned != 1 || p.Limit != 1 ||
		p.TotalCount != 28047 || p.TotalCountAccuracy != pagination.AccuracyExact ||
		p.TotalPages != 28047 || p.CurrentPage != 1 || !p.HasMore ||
		p.SuggestedRollupTool != "count_security_findings" {
		t.Fatalf("unexpected canonical pagination metadata: %+v", p)
	}
	if gotOffset, _ := p.NextArgs["offset"].(float64); gotOffset != 1 {
		t.Fatalf("pagination.next_args.offset = %#v, want 1", p.NextArgs)
	}
}

func TestListCloudSecurityFindingsPaginationBoundaries(t *testing.T) {
	t.Parallel()

	makeRow := func(uid string) map[string]any {
		return map[string]any{
			"uid":            uid,
			"provider":       "aws",
			"source_service": "guardduty",
			"account_id":     "111122223333",
			"region":         "us-east-1",
			"finding_id":     uid,
			"dedup_key":      uid,
			"finding_type":   "Recon:EC2/Portscan",
			"severity_label": "HIGH",
			"severity_rank":  int64(4),
			"record_state":   "ACTIVE",
		}
	}

	cases := []struct {
		name              string
		query             string
		rows              []map[string]any
		total             int64
		wantCountCalls    int
		wantRet           int
		wantTotal         int
		wantPages         int
		wantPage          int
		wantMore          bool
		wantNext          int
		wantNotObservedOm bool
	}{
		{
			name:              "empty",
			query:             "?limit=2&offset=0",
			rows:              nil,
			total:             0,
			wantCountCalls:    0,
			wantRet:           0,
			wantTotal:         0,
			wantPages:         0,
			wantPage:          1,
			wantMore:          false,
			wantNotObservedOm: true,
		},
		{
			name:           "exact multiple total == limit",
			query:          "?limit=2&offset=0",
			rows:           []map[string]any{makeRow("f1"), makeRow("f2")},
			total:          2,
			wantCountCalls: 0,
			wantRet:        2,
			wantTotal:      2,
			wantPages:      1,
			wantPage:       1,
			wantMore:       false,
		},
		{
			name:           "total == limit + 1 first page",
			query:          "?limit=2&offset=0",
			rows:           []map[string]any{makeRow("f1"), makeRow("f2"), makeRow("f3")},
			total:          3,
			wantCountCalls: 1,
			wantRet:        2,
			wantTotal:      3,
			wantPages:      2,
			wantPage:       1,
			wantMore:       true,
			wantNext:       2,
		},
		{
			name:           "total == limit + 1 last page",
			query:          "?limit=2&offset=2",
			rows:           []map[string]any{makeRow("f3")},
			total:          3,
			wantCountCalls: 0,
			wantRet:        1,
			wantTotal:      3,
			wantPages:      2,
			wantPage:       2,
			wantMore:       false,
		},
		{
			name:              "past-end offset preserves exact total and suppresses NOT_OBSERVED omission",
			query:             "?limit=2&offset=50",
			rows:              nil,
			total:             3,
			wantCountCalls:    1,
			wantRet:           0,
			wantTotal:         3,
			wantPages:         2,
			wantPage:          26,
			wantMore:          false,
			wantNotObservedOm: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			countCalls := 0
			graph := &scriptedSecurityGraph{
				run: func(cypher string, _ map[string]any) ([]map[string]any, error) {
					switch {
					case strings.Contains(cypher, "UNWIND $finding_uids"):
						return nil, nil
					case strings.Contains(strings.ToLower(cypher), " as total"):
						countCalls++
						return []map[string]any{{"total": tc.total}}, nil
					default:
						return tc.rows, nil
					}
				},
			}
			h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
			mux := http.NewServeMux()
			h.Mount(mux)

			req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings"+tc.query, nil)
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
				Data  SecurityFindingsResponse     `json:"data"`
				Truth *querycontract.TruthEnvelope `json:"truth"`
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
				t.Fatalf("expected omitted next_args when has_more=false, got %#v", p.NextArgs)
			}
			hasNotObserved := false
			if env.Truth != nil {
				for _, om := range env.Truth.Omissions {
					if strings.Contains(om.Detail, "NOT_OBSERVED") {
						hasNotObserved = true
					}
				}
			}
			if hasNotObserved != tc.wantNotObservedOm {
				t.Fatalf("NOT_OBSERVED omission = %v, want %v (omissions=%+v)", hasNotObserved, tc.wantNotObservedOm, env.Truth.Omissions)
			}
		})
	}
}

func TestFitFindingsResponseBudgetRecomputesTotalPagesAndOmitsNonAdvancingNextArgs(t *testing.T) {
	t.Parallel()

	t.Run("lower_bound budget trim recomputes total_pages for preserved knownTotal", func(t *testing.T) {
		t.Parallel()
		bigTitle := strings.Repeat("x", 30*1024)
		findings := make([]CloudSecurityFindingItem, 10)
		for i := range findings {
			findings[i] = CloudSecurityFindingItem{
				UID:           fmt.Sprintf("cloud_security_finding:%d", i),
				Title:         bigTitle,
				RecordState:   "ACTIVE",
				SeverityLabel: "HIGH",
			}
		}
		resp := SecurityFindingsResponse{
			Findings:   findings,
			Count:      len(findings),
			Limit:      10,
			Offset:     0,
			Truncated:  true,
			Pagination: pagination.OffsetLowerBound(10, 10, 0, true, suggestedRollupToolSecurityFindings),
		}
		truth := querycontract.BuildTruthEnvelope(querycontract.ProfileLocalAuthoritative, CapabilitySecurityFindingsList, querycontract.TruthBasisAuthoritativeGraph, "test")
		trimmed, _ := fitFindingsResponseBudgetWithFields(resp, truth, fields.Set{})

		if !trimmed.Truncated || trimmed.Count >= 10 || trimmed.Count == 0 {
			t.Fatalf("expected budget trim to 1..9 rows, got count=%d truncated=%v", trimmed.Count, trimmed.Truncated)
		}
		p := trimmed.Pagination
		if p.TotalCount != 11 || p.TotalCountAccuracy != pagination.AccuracyLowerBound ||
			p.TotalPages != 2 || !p.HasMore || p.NextArgs["offset"] != trimmed.Count {
			t.Fatalf("post-trim lower_bound pagination = %+v, want total=11 acc=lower_bound pages=2 has_more=true next_offset=%d", p, trimmed.Count)
		}
	})

	t.Run("budget trim to zero items omits non-advancing next_args", func(t *testing.T) {
		t.Parallel()
		resp := SecurityFindingsResponse{
			Findings: []CloudSecurityFindingItem{{
				UID:           "cloud_security_finding:huge",
				Title:         strings.Repeat("a", MaxResponseBytes-2048),
				RecordState:   "ACTIVE",
				SeverityLabel: "HIGH",
			}},
			Count:      1,
			Limit:      50,
			Offset:     0,
			Truncated:  true,
			Pagination: pagination.OffsetLowerBound(1, 50, 0, true, suggestedRollupToolSecurityFindings),
		}
		truth := querycontract.BuildTruthEnvelope(querycontract.ProfileLocalAuthoritative, CapabilitySecurityFindingsList, querycontract.TruthBasisAuthoritativeGraph, "test")
		trimmed, _ := fitFindingsResponseBudgetWithFields(resp, truth, fields.Set{})

		if trimmed.Count != 0 || !trimmed.Truncated {
			t.Fatalf("expected trimmed to 0 rows, got count=%d truncated=%v", trimmed.Count, trimmed.Truncated)
		}
		p := trimmed.Pagination
		if p.TotalCount != 2 || p.TotalCountAccuracy != pagination.AccuracyLowerBound ||
			p.TotalPages != 1 || !p.HasMore || len(p.NextArgs) != 0 {
			t.Fatalf("trimmed-to-zero pagination = %+v, want total=2 acc=lower_bound pages=1 has_more=true next_args=nil", p)
		}
	})
}

func TestListCloudSecurityFindingsResourceFilterPagination(t *testing.T) {
	t.Parallel()

	makeResourceRow := func(idx int) map[string]any {
		return map[string]any{
			"uid":                     fmt.Sprintf("cloud_security_finding:res-%02d", idx),
			"provider":                "aws",
			"source_service":          "guardduty",
			"account_id":              "111122223333",
			"region":                  "us-east-1",
			"finding_id":              fmt.Sprintf("gd-%02d", idx),
			"dedup_key":               fmt.Sprintf("dk-%02d", idx),
			"finding_type":            "Recon:EC2/Portscan",
			"severity_label":          "HIGH",
			"severity_rank":           int64(4),
			"record_state":            "ACTIVE",
			"affected_resources_json": `[{"resource_uid":"aws:111122223333:us-east-1:aws_ec2_instance:i-target","resource_id":"i-target"}]`,
		}
	}

	t.Run("not hit fetch cap reports exact total", func(t *testing.T) {
		t.Parallel()
		edgeRows := []map[string]any{makeResourceRow(1), makeResourceRow(2), makeResourceRow(3)}
		graph := &scriptedSecurityGraph{
			run: func(cypher string, _ map[string]any) ([]map[string]any, error) {
				switch {
				case strings.Contains(cypher, "UNWIND $finding_uids"):
					return nil, nil
				case strings.Contains(cypher, "[:AFFECTS]->(rf:CloudResource)"):
					return edgeRows, nil
				default:
					return nil, nil
				}
			},
		}
		h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?resource=i-target&limit=2&offset=0", nil)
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
		p := env.Data.Pagination
		if p.Returned != 2 || p.TotalCount != 3 || p.TotalCountAccuracy != pagination.AccuracyExact ||
			p.TotalPages != 2 || p.CurrentPage != 1 || !p.HasMore || int(p.NextArgs["offset"].(float64)) != 2 {
			t.Fatalf("unexpected resource exact pagination: %+v", p)
		}
	})

	t.Run("hit fetch cap preserves matchedTotal floor in lower_bound", func(t *testing.T) {
		t.Parallel()
		// For limit=2, offset=0: fetchLimit = (0+2+1)*4 = 12. Return 12 rows so hitFetchCap == true.
		edgeRows := make([]map[string]any, 12)
		for i := range edgeRows {
			edgeRows[i] = makeResourceRow(i)
		}
		graph := &scriptedSecurityGraph{
			run: func(cypher string, _ map[string]any) ([]map[string]any, error) {
				switch {
				case strings.Contains(cypher, "UNWIND $finding_uids"):
					return nil, nil
				case strings.Contains(cypher, "[:AFFECTS]->(rf:CloudResource)"):
					return edgeRows, nil
				default:
					return nil, nil
				}
			},
		}
		h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?resource=i-target&limit=2&offset=0", nil)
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
		p := env.Data.Pagination
		if p.Returned != 2 || p.TotalCount != 12 || p.TotalCountAccuracy != pagination.AccuracyLowerBound ||
			p.TotalPages != 6 || p.CurrentPage != 1 || !p.HasMore || int(p.NextArgs["offset"].(float64)) != 2 {
			t.Fatalf("unexpected resource hitFetchCap pagination: %+v", p)
		}
	})

	t.Run("hit fetch cap with offset past matched rows omits next_args and preserves matchedTotal floor", func(t *testing.T) {
		t.Parallel()
		// For limit=2, offset=10: fetchLimit = (10+2+1)*4 = 52.
		// jsonRows returns 52 rows (only 3 match structured filter) -> hitFetchCap=true, matchedTotal=3, offset=10 >= 3 -> returned=0, hasMore=true.
		jsonRows := make([]map[string]any, 52)
		for i := range jsonRows {
			if i < 3 {
				jsonRows[i] = makeResourceRow(i)
			} else {
				jsonRows[i] = map[string]any{
					"uid":                     fmt.Sprintf("cloud_security_finding:nonmatch-%02d", i),
					"provider":                "aws",
					"source_service":          "guardduty",
					"account_id":              "111122223333",
					"region":                  "us-east-1",
					"finding_id":              fmt.Sprintf("nm-%02d", i),
					"dedup_key":               fmt.Sprintf("nmdk-%02d", i),
					"finding_type":            "Recon:EC2/Portscan",
					"severity_label":          "LOW",
					"severity_rank":           int64(2),
					"record_state":            "ACTIVE",
					"affected_resources_json": `[{"resource_type":"i-target-type-only","resource_id":"other"}]`,
				}
			}
		}
		graph := &scriptedSecurityGraph{
			run: func(cypher string, _ map[string]any) ([]map[string]any, error) {
				switch {
				case strings.Contains(cypher, "UNWIND $finding_uids"):
					return nil, nil
				case strings.Contains(cypher, "[:AFFECTS]->(rf:CloudResource)"):
					return nil, nil
				default:
					return jsonRows, nil
				}
			},
		}
		h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?resource=i-target&limit=2&offset=10", nil)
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
		p := env.Data.Pagination
		if p.Returned != 0 || p.TotalCount != 3 || p.TotalCountAccuracy != pagination.AccuracyLowerBound ||
			p.TotalPages != 2 || p.CurrentPage != 6 || !p.HasMore || len(p.NextArgs) != 0 {
			t.Fatalf("unexpected resource hitFetchCap past-end pagination: %+v", p)
		}
	})
}

func TestListCloudSecurityFindingsCountQueryErrorDegradesToLowerBound(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	prev := queryHandlerTracer
	queryHandlerTracer = tp.Tracer("security-findings-count-error-test")
	t.Cleanup(func() {
		queryHandlerTracer = prev
		_ = tp.Shutdown(context.Background())
	})

	makeRow := func(uid string) map[string]any {
		return map[string]any{
			"uid":            uid,
			"provider":       "aws",
			"source_service": "guardduty",
			"account_id":     "111122223333",
			"region":         "us-east-1",
			"finding_id":     uid,
			"dedup_key":      uid,
			"finding_type":   "Recon:EC2/Portscan",
			"severity_label": "HIGH",
			"severity_rank":  int64(4),
			"record_state":   "ACTIVE",
		}
	}

	t.Run("truncated page degrades to lower_bound with warn log and span error", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
		graph := &scriptedSecurityGraph{
			run: func(cypher string, _ map[string]any) ([]map[string]any, error) {
				switch {
				case strings.Contains(cypher, "UNWIND $finding_uids"):
					return nil, nil
				case strings.Contains(strings.ToLower(cypher), " as total"):
					return nil, errors.New("neo4j count query timed out")
				default:
					return []map[string]any{makeRow("f1"), makeRow("f2"), makeRow("f3")}, nil
				}
			},
		}
		h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative, Logger: logger}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?limit=2&offset=0", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data  SecurityFindingsResponse     `json:"data"`
			Truth *querycontract.TruthEnvelope `json:"truth"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		p := env.Data.Pagination
		if p.Mode != pagination.ModeOffset || p.Returned != 2 || p.Limit != 2 ||
			p.TotalCount != 3 || p.TotalCountAccuracy != pagination.AccuracyLowerBound ||
			p.TotalPages != 2 || p.CurrentPage != 1 || !p.HasMore ||
			p.SuggestedRollupTool != suggestedRollupToolSecurityFindings {
			t.Fatalf("unexpected degraded pagination: %+v", p)
		}
		if gotNext, _ := p.NextArgs["offset"].(float64); int(gotNext) != 2 {
			t.Fatalf("next_args = %#v, want offset=2", p.NextArgs)
		}
		if !strings.Contains(logBuf.String(), `"level":"WARN"`) || !strings.Contains(logBuf.String(), `"stage":"cloud_security_findings_count"`) {
			t.Fatalf("expected WARN log for cloud_security_findings_count, got:\n%s", logBuf.String())
		}
		foundSpanErr := false
		for _, sp := range recorder.Ended() {
			if sp.Name() != telemetry.SpanQuerySecurityFindings {
				continue
			}
			for _, ev := range sp.Events() {
				if ev.Name == "exception" {
					foundSpanErr = true
				}
			}
		}
		if !foundSpanErr {
			t.Fatalf("expected span RecordError exception event on findings count failure")
		}
	})

	t.Run("past-end offset degrades to zero lower_bound without false NOT_OBSERVED omission", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
		graph := &scriptedSecurityGraph{
			run: func(cypher string, _ map[string]any) ([]map[string]any, error) {
				if strings.Contains(strings.ToLower(cypher), " as total") {
					return nil, errors.New("neo4j count unavailable")
				}
				return nil, nil
			},
		}
		h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative, Logger: logger}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?limit=2&offset=50", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data  SecurityFindingsResponse     `json:"data"`
			Truth *querycontract.TruthEnvelope `json:"truth"`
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
		if env.Truth != nil {
			for _, om := range env.Truth.Omissions {
				if strings.Contains(om.Detail, "NOT_OBSERVED") {
					t.Fatalf("unexpected false NOT_OBSERVED omission when past-end count failed: %+v", env.Truth.Omissions)
				}
			}
		}
		if !strings.Contains(logBuf.String(), `"level":"WARN"`) || !strings.Contains(logBuf.String(), `"stage":"cloud_security_findings_count"`) {
			t.Fatalf("expected WARN log for cloud_security_findings_count, got:\n%s", logBuf.String())
		}
	})
}

// TestFindingsFieldsBeforeBudgetAndCompactView12853 covers #12853 C2:
// ?fields= is projected before the 256 KiB trim and view=compact drops
// bulky fields while invalid view values are rejected.
func TestFindingsFieldsBeforeBudgetAndCompactView12853(t *testing.T) {
	t.Parallel()
	refs := "["
	for i := 0; i < 25; i++ {
		if i > 0 {
			refs += ","
		}
		refs += fmt.Sprintf(`{"resource_uid":"r-%d","resource_arn":"arn:aws:ec2:us-east-1:111122223333:instance/i-%s","resource_id":"i-%d"}`, i, strings.Repeat("a", 120), i)
	}
	refs += "]"
	rows := make([]map[string]any, 0, 200)
	for i := 0; i < 200; i++ {
		rows = append(rows, map[string]any{
			"uid": fmt.Sprintf("uid-%03d", i), "finding_id": fmt.Sprintf("f-%03d", i),
			"severity_label": "HIGH", "severity_rank": int64(4), "category": "threat",
			"source_service": "guardduty", "source_services": []any{"guardduty"},
			"account_id": "111122223333", "region": "us-east-1", "finding_type": "T",
			"title": "t", "dedup_key": fmt.Sprintf("dk-%03d", i), "record_state": "ACTIVE",
			"finding_arn": "arn:finding", "console_url": "https://console.example/x",
			"affected_resources_json": refs,
		})
	}
	newMux := func() *http.ServeMux {
		fg := &fakeCVEGraph{handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "AFFECTS") {
				return nil, nil
			}
			return rows, nil
		}}
		h := &Handler{Neo4j: fg, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		h.Mount(mux)
		return mux
	}
	get := func(url string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		newMux().ServeHTTP(rec, req)
		return rec
	}
	full := get("/api/v0/security/findings?limit=200")
	narrow := get("/api/v0/security/findings?limit=200&fields=finding_id,severity_label")
	if full.Code != 200 || narrow.Code != 200 {
		t.Fatalf("status full=%d narrow=%d bodies %s / %s", full.Code, narrow.Code, full.Body.String()[:200], narrow.Body.String()[:200])
	}
	fullCount := strings.Count(full.Body.String(), `"finding_id"`)
	narrowCount := strings.Count(narrow.Body.String(), `"finding_id"`)
	if narrowCount <= fullCount || narrowCount != 200 {
		t.Fatalf("fields projection fit narrow=%d full=%d, want narrow=200 > full", narrowCount, fullCount)
	}
	compact := get("/api/v0/security/findings?limit=1&view=compact")
	if compact.Code != 200 {
		t.Fatalf("compact status=%d body=%s", compact.Code, compact.Body.String())
	}
	for _, bulky := range []string{"https://console.example/x", "arn:finding", `"dedup_key":"dk-`, "arn:aws:ec2:us-east-1:111122223333:instance/i-aaa"} {
		if strings.Contains(compact.Body.String(), bulky) {
			t.Fatalf("compact response still carries bulky %q: %s", bulky, compact.Body.String())
		}
	}
	for _, keep := range []string{`"finding_id":"f-000"`, `"severity_label":"HIGH"`, `"source_service":"guardduty"`, `"category":"threat"`} {
		if !strings.Contains(compact.Body.String(), keep) {
			t.Fatalf("compact response missing %q: %s", keep, compact.Body.String())
		}
	}
	if rec := get("/api/v0/security/findings?view=wide"); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid view status=%d want 400 body=%s", rec.Code, rec.Body.String())
	}
}
