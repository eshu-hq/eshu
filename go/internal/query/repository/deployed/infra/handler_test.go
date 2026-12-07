// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type recordedCypherCall struct {
	cypher string
	params map[string]any
}

type fakeGraphReader struct {
	mu       sync.Mutex
	calls    []recordedCypherCall
	runFn    func(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
	singleFn func(ctx context.Context, cypher string, params map[string]any) (map[string]any, error)
}

func (f *fakeGraphReader) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	f.mu.Lock()
	f.calls = append(f.calls, recordedCypherCall{cypher: cypher, params: querycontract.CopyMap(params)})
	f.mu.Unlock()
	if f.runFn != nil {
		return f.runFn(ctx, cypher, params)
	}
	return nil, nil
}

func (f *fakeGraphReader) RunSingle(ctx context.Context, cypher string, params map[string]any) (map[string]any, error) {
	f.mu.Lock()
	f.calls = append(f.calls, recordedCypherCall{cypher: cypher, params: querycontract.CopyMap(params)})
	f.mu.Unlock()
	if f.singleFn != nil {
		return f.singleFn(ctx, cypher, params)
	}
	return nil, nil
}

func (f *fakeGraphReader) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func newDefaultDeployedInfraGraph() *fakeGraphReader {
	return &fakeGraphReader{
		singleFn: func(_ context.Context, cypher string, params map[string]any) (map[string]any, error) {
			if strings.Contains(cypher, "MATCH (r:Repository {id: $repo_id})") {
				if params["repo_id"] == "repo-payments" {
					return map[string]any{"id": "repo-payments", "name": "payments-api"}, nil
				}
				return nil, nil
			}
			return nil, nil
		},
		runFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			scoped, _ := params["scoped"].(bool)
			allowed, _ := params["granted_repo_ids"].([]string)
			allowRepo := func(id string) bool {
				if !scoped || id == "" {
					return true
				}
				for _, g := range allowed {
					if g == id {
						return true
					}
				}
				return false
			}

			switch {
			case strings.Contains(cypher, "MATCHES_STATE") || strings.Contains(cypher, "TRACKS_STATE"):
				rows := []map[string]any{
					{
						"hop_type":          "iac_state_apply",
						"tf_resource_name":  "aws_lb.payments",
						"tf_resource_path":  "infra/alb.tf",
						"state_uid":         "state-alb",
						"state_address":     "aws_lb.payments",
						"state_type":        "aws_lb",
						"state_name":        "payments",
						"state_provider":    "aws",
						"state_region":      "us-east-1",
						"state_env":         "prod",
						"backend_uid":       "backend-prod",
						"backend_kind":      "s3",
						"backend_path":      "infra/backend.tf",
						"cloud_uid":         "cr-alb",
						"cloud_name":        "payments-alb",
						"cloud_type":        "aws_lb",
						"cloud_provider":    "aws",
						"cloud_collector":   "aws_cloud",
						"cloud_account":     "123456789012",
						"cloud_region":      "us-east-1",
						"cloud_env":         "prod",
						"cloud_arn":         "arn:aws:elasticloadbalancing:us-east-1:123456789012:loadbalancer/app/payments/1",
						"cloud_resource_id": "payments-alb",
						"cloud_state":       "active",
						"cloud_service":     "payments-api",
						"cloud_service_k":   "alb",
						"cloud_workload":    "workload:payments-api",
						"cloud_owner_repo":  "repo-payments",
						"cloud_tf_addr":     "aws_lb.payments",
					},
					{
						"hop_type":       "iac_backend_tracks",
						"state_uid":      "state-unapplied",
						"state_address":  "aws_rds_cluster.pending",
						"state_type":     "aws_rds_cluster",
						"state_name":     "pending",
						"state_provider": "aws",
						"state_region":   "us-east-1",
						"state_env":      "prod",
						"backend_uid":    "backend-prod",
						"backend_kind":   "s3",
						"backend_path":   "infra/backend.tf",
					},
				}
				return rows, nil

			case strings.Contains(cypher, "CloudResource {owning_repo_id: $repo_id}"):
				return []map[string]any{
					{
						"hop_type":          "cloud_resource_owner",
						"cloud_uid":         "cr-owned",
						"cloud_name":        "payments-audit-logs",
						"cloud_type":        "aws_s3_bucket",
						"cloud_provider":    "aws",
						"cloud_collector":   "aws_cloud",
						"cloud_account":     "123456789012",
						"cloud_region":      "us-east-1",
						"cloud_env":         "prod",
						"cloud_arn":         "arn:aws:s3:::payments-audit-logs",
						"cloud_resource_id": "payments-audit-logs",
						"cloud_state":       "active",
						"cloud_owner_repo":  "repo-payments",
					},
				}, nil

			case strings.Contains(cypher, "BUILT_FROM"):
				rows := []map[string]any{
					{
						"hop_type":          "image_runtime_build",
						"image_uid":         "img-payments",
						"image_digest":      "sha256:paymentsv1",
						"image_ref":         "ghcr.io/acme/payments:v1",
						"cloud_uid":         "cr-lambda",
						"cloud_name":        "payments-fn",
						"cloud_type":        "aws_lambda_function",
						"cloud_provider":    "aws",
						"cloud_collector":   "aws_cloud",
						"cloud_account":     "123456789012",
						"cloud_region":      "us-west-2",
						"cloud_env":         "staging",
						"cloud_arn":         "arn:aws:lambda:us-west-2:123456789012:function:payments-fn",
						"cloud_resource_id": "payments-fn",
						"cloud_state":       "active",
						"cloud_image_ref":   "ghcr.io/acme/payments:v1",
						"cloud_image_dig":   "sha256:paymentsv1",
						"cloud_owner_repo":  "repo-payments",
					},
				}
				if allowRepo("repo-secret") {
					rows = append(rows, map[string]any{
						"hop_type":         "image_workload_instance_use",
						"image_uid":        "img-payments",
						"image_digest":     "sha256:paymentsv1",
						"image_ref":        "ghcr.io/acme/payments:v1",
						"instance_uid":     "wi-secret",
						"instance_name":    "secret-worker",
						"instance_env":     "prod",
						"instance_repo_id": "repo-secret",
						"workload_id":      "workload:secret",
						"workload_name":    "secret-service",
						"cloud_uid":        "cr-secret",
						"cloud_name":       "secret-cluster",
						"cloud_type":       "aws_ecs_cluster",
						"cloud_provider":   "aws",
						"cloud_account":    "999999999999",
						"cloud_region":     "us-east-1",
						"cloud_env":        "prod",
						"cloud_owner_repo": "repo-secret",
					})
				}
				return rows, nil

			case strings.Contains(cypher, "-[:DEFINES]->(w:Workload)"):
				return []map[string]any{
					{
						"hop_type":          "workload_instance_use",
						"workload_id":       "workload:payments-api",
						"workload_name":     "payments-api",
						"instance_uid":      "wi-direct",
						"instance_name":     "payments-api-prod",
						"instance_env":      "prod",
						"instance_repo_id":  "repo-payments",
						"cloud_uid":         "cr-rds",
						"cloud_name":        "payments-db",
						"cloud_type":        "aws_db_instance",
						"cloud_provider":    "aws",
						"cloud_collector":   "aws_cloud",
						"cloud_account":     "123456789012",
						"cloud_region":      "us-east-1",
						"cloud_arn":         "arn:aws:rds:us-east-1:123456789012:db:payments-db",
						"cloud_resource_id": "payments-db",
						"cloud_state":       "active",
						"cloud_owner_repo":  "repo-payments",
					},
				}, nil

			case strings.Contains(cypher, "DNSRecord"):
				return []map[string]any{
					{
						"hop_type":             "dns_routes_to",
						"dns_uid":              "dns-api",
						"dns_name":             "api.payments.example.com",
						"dns_normalized":       "api.payments.example.com",
						"dns_record_type":      "A",
						"dns_provider":         "aws",
						"dns_account_id":       "123456789012",
						"dns_region":           "us-east-1",
						"dns_hosted_zone_id":   "Z123",
						"dns_hosted_zone_name": "payments.example.com",
						"dns_targets":          []string{"payments-alb.us-east-1.elb.amazonaws.com"},
						"dns_alias_target":     "payments-alb.us-east-1.elb.amazonaws.com",
						"dns_target_cloud_uid": "cr-alb",
						"dns_zone_cloud_uid":   "cr-zone",
						"dns_owner_repo":       "repo-payments",
						"linked_cloud_uid":     "cr-alb",
					},
					{
						"hop_type":             "dns_owner",
						"dns_uid":              "dns-apex",
						"dns_name":             "payments.example.com",
						"dns_normalized":       "payments.example.com",
						"dns_record_type":      "NS",
						"dns_provider":         "aws",
						"dns_account_id":       "123456789012",
						"dns_region":           "us-east-1",
						"dns_hosted_zone_id":   "Z123",
						"dns_hosted_zone_name": "payments.example.com",
						"dns_targets":          []string{"ns-1.awsdns.org"},
						"dns_owner_repo":       "repo-payments",
					},
				}, nil
			}
			return nil, nil
		},
	}
}

func TestGetRepositoryDeployedInfrastructureTracesMultiHopGraphPaths(t *testing.T) {
	t.Parallel()

	h := &Handler{
		Neo4j:   newDefaultDeployedInfraGraph(),
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	truth := querycontract.MapValue(env, "truth")
	if got := querycontract.StringVal(truth, "capability"); got != Capability {
		t.Fatalf("truth.capability = %q, want %q", got, Capability)
	}
	data := querycontract.MapValue(env, "data")
	if got, want := querycontract.StringVal(data, "repository_id"), "repo-payments"; got != want {
		t.Fatalf("repository_id = %q, want %q", got, want)
	}
	if got, want := querycontract.StringVal(data, "repository_name"), "payments-api"; got != want {
		t.Fatalf("repository_name = %q, want %q", got, want)
	}
	summary := querycontract.MapValue(data, "summary")
	if got := querycontract.IntVal(summary, "cloud_resource_count"); got != 5 {
		t.Fatalf("summary.cloud_resource_count = %d, want 5; summary=%v", got, summary)
	}
	if got := querycontract.IntVal(summary, "terraform_state_resource_count"); got != 2 {
		t.Fatalf("summary.terraform_state_resource_count = %d, want 2", got)
	}
	if got := querycontract.IntVal(summary, "dns_record_count"); got != 2 {
		t.Fatalf("summary.dns_record_count = %d, want 2", got)
	}
	items := querycontract.MapSliceValue(data, "items")
	if len(items) != 9 {
		t.Fatalf("len(items) = %d, want 9", len(items))
	}
	// Verify CloudResource environment inherited from WorkloadInstance when node lacked own environment.
	foundRDS := false
	for _, item := range items {
		if querycontract.StringVal(item, "uid") == "cr-rds" {
			foundRDS = true
			if got := querycontract.StringVal(item, "environment"); got != "prod" {
				t.Fatalf("cr-rds environment = %q, want prod inherited from WorkloadInstance", got)
			}
		}
	}
	if !foundRDS {
		t.Fatal("missing cr-rds in deployed infrastructure items")
	}
}

func TestGetRepositoryDeployedInfrastructureFiltersAndPagination(t *testing.T) {
	t.Parallel()

	h := &Handler{
		Neo4j:   newDefaultDeployedInfraGraph(),
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	// 1. include_dns=false excludes DNSRecord nodes
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure?include_dns=false&environment=prod", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var env map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	data := querycontract.MapValue(env, "data")
	summary := querycontract.MapValue(data, "summary")
	if got := querycontract.IntVal(summary, "dns_record_count"); got != 0 {
		t.Fatalf("dns_record_count with include_dns=false = %d, want 0", got)
	}

	// 2. Paginate with limit=2 across the filtered items
	var collected []string
	cursor := ""
	for page := 0; page < 10; page++ {
		target := "/api/v0/repositories/repo-payments/deployed-infrastructure?limit=2"
		if cursor != "" {
			target += "&cursor=" + cursor
		}
		preq := httptest.NewRequest(http.MethodGet, target, nil)
		preq.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		pw := httptest.NewRecorder()
		mux.ServeHTTP(pw, preq)
		if pw.Code != http.StatusOK {
			t.Fatalf("page %d status = %d, want 200; body=%s", page, pw.Code, pw.Body.String())
		}
		var penv map[string]any
		_ = json.Unmarshal(pw.Body.Bytes(), &penv)
		pdata := querycontract.MapValue(penv, "data")
		for _, item := range querycontract.MapSliceValue(pdata, "items") {
			collected = append(collected, querycontract.StringVal(item, "kind")+":"+querycontract.StringVal(item, "uid"))
		}
		cursor = querycontract.StringVal(pdata, "next_cursor")
		if cursor == "" {
			if querycontract.BoolVal(pdata, "truncated") {
				t.Fatalf("last page has truncated=true without next_cursor")
			}
			break
		}
		if page == 0 && !querycontract.BoolVal(pdata, "truncated") {
			t.Fatalf("page 0 with next_cursor should report truncated=true")
		}
	}
	if len(collected) != 9 {
		t.Fatalf("paginated collected = %d items %v, want 9", len(collected), collected)
	}
}

func TestGetRepositoryDeployedInfrastructureRejectsInvalidParametersAndCursors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		query string
	}{
		{name: "limit zero", query: "?limit=0"},
		{name: "limit negative", query: "?limit=-5"},
		{name: "limit over max", query: "?limit=201"},
		{name: "limit non-integer", query: "?limit=abc"},
		{name: "include_dns invalid", query: "?include_dns=maybe"},
		{name: "empty cursor param", query: "?cursor="},
		{name: "literal empty object cursor", query: "?cursor=%7B%7D"},
		{name: "base64 empty object cursor", query: "?cursor=" + base64.RawURLEncoding.EncodeToString([]byte("{}"))},
		{name: "malformed base64 cursor", query: "?cursor=!!!invalid!!!"},
		{name: "unknown fields cursor", query: "?cursor=" + base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"repo_id":"repo-payments","kind":"cloud_resource","uid":"cr-1","extra":1}`))},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			graph := newDefaultDeployedInfraGraph()
			h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
			mux := http.NewServeMux()
			h.Mount(mux)

			req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure"+tc.query, nil)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)

			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
			}
			if got := graph.callCount(); got != 0 {
				t.Fatalf("backend calls = %d, want 0 on validation error", got)
			}
		})
	}
}

func TestGetRepositoryDeployedInfrastructureEnforcesScopedGrants(t *testing.T) {
	t.Parallel()

	t.Run("empty grant fails closed with zero backend reads", func(t *testing.T) {
		t.Parallel()
		graph := newDefaultDeployedInfraGraph()
		h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure", nil)
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
			Mode:                 auth.AuthModeScoped,
			AllowedRepositoryIDs: []string{},
		}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
		}
		if got := graph.callCount(); got != 0 {
			t.Fatalf("backend calls = %d, want 0 for empty grant", got)
		}
	})

	t.Run("ungranted repo returns 404", func(t *testing.T) {
		t.Parallel()
		graph := newDefaultDeployedInfraGraph()
		h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure", nil)
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
			Mode:                 auth.AuthModeScoped,
			AllowedRepositoryIDs: []string{"repo-other"},
		}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("cross-tenant shared image consumer excluded for scoped caller", func(t *testing.T) {
		t.Parallel()
		graph := newDefaultDeployedInfraGraph()
		h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalAuthoritative}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure", nil)
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
			Mode:                 auth.AuthModeScoped,
			AllowedRepositoryIDs: []string{"repo-payments"},
		}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "cr-secret") || strings.Contains(w.Body.String(), "repo-secret") {
			t.Fatalf("leaked cross-tenant node/repo to scoped caller: %s", w.Body.String())
		}
	})
}

func TestGetRepositoryDeployedInfrastructureUnsupportedProfileReturns501(t *testing.T) {
	t.Parallel()

	graph := newDefaultDeployedInfraGraph()
	h := &Handler{Neo4j: graph, Profile: querycontract.ProfileLocalLightweight}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501; body=%s", w.Code, w.Body.String())
	}
	if got := graph.callCount(); got != 0 {
		t.Fatalf("backend calls = %d, want 0 when capability unsupported", got)
	}
}

func TestGetRepositoryDeployedInfrastructureRecordsTelemetry(t *testing.T) {
	spanRecorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder))
	prevTP := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	defer otel.SetTracerProvider(prevTP)

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	prevMP := otel.GetMeterProvider()
	otel.SetMeterProvider(mp)
	defer otel.SetMeterProvider(prevMP)

	resetTelemetryInstrumentsForTest()

	h := &Handler{
		Neo4j:   newDefaultDeployedInfraGraph(),
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	reqBad := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure?limit=999", nil)
	wBad := httptest.NewRecorder()
	mux.ServeHTTP(wBad, reqBad)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("bad status = %d, want 400", wBad.Code)
	}

	ended := spanRecorder.Ended()
	if len(ended) == 0 || ended[0].Name() != telemetry.SpanQueryRepositoryDeployedInfrastructure {
		t.Fatalf("ended spans = %v, want %q", ended, telemetry.SpanQueryRepositoryDeployedInfrastructure)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	var seenDuration, seenError bool
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch m.Name {
			case metricDurationName:
				seenDuration = true
			case metricErrorsName:
				seenError = true
			}
		}
	}
	if !seenDuration {
		t.Fatalf("missing metric %q", metricDurationName)
	}
	if !seenError {
		t.Fatalf("missing metric %q", metricErrorsName)
	}
}
