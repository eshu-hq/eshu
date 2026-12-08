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
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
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
	if len(graph.calls) != 1 {
		t.Fatalf("graph calls = %d, want 1", len(graph.calls))
	}
	call := graph.calls[0]
	for _, wantClause := range []string{
		"f.scope_id IN $allowed_scope_ids",
		"f.account_id = $account_id",
		"f.region = $region",
		"f.category = $category",
		"f.severity_label = $severity",
		"f.record_state IN $record_states",
		"ORDER BY coalesce(f.severity_rank, 0) DESC, coalesce(f.last_seen_at, '') DESC, f.uid ASC",
	} {
		if !strings.Contains(call.cypher, wantClause) {
			t.Fatalf("scoped query missing %q:\n%s", wantClause, call.cypher)
		}
	}
	if got := call.params["limit_plus_one"]; got != 2 {
		t.Fatalf("limit_plus_one = %v, want 2", got)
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

	// 4) Unscoped + source_service only anchors on f.source_service = $source_service
	graph.calls = nil
	reqSrc := httptest.NewRequest(http.MethodGet, "/api/v0/security/findings?source_service=inspector2", nil)
	recSrc := httptest.NewRecorder()
	mux.ServeHTTP(recSrc, reqSrc)
	if recSrc.Code != http.StatusOK {
		t.Fatalf("source_service status = %d, want 200", recSrc.Code)
	}
	if !strings.Contains(graph.calls[0].cypher, "WHERE f.source_service = $source_service") {
		t.Fatalf("source_service query missing source_service anchor:\n%s", graph.calls[0].cypher)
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
