// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/coreserve"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newStubPrometheusServer(t *testing.T, wantAuth, wantTenant string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if !strings.HasSuffix(r.URL.Path, "/api/v1/query_range") {
			http.NotFound(w, r)
			return
		}
		if wantAuth != "" && r.Header.Get("Authorization") != wantAuth {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if wantTenant != "" && r.Header.Get("X-Scope-OrgID") != wantTenant {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		now := time.Now().UTC().Truncate(time.Minute)
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"values":[[%d,"2"],[%d,"5"]]}]}}`,
			now.Add(-5*time.Minute).Unix(), now.Unix())
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func collectorInstancesJSON(t *testing.T, baseURL, pathPrefix, tokenEnv, tenantEnv string) string {
	t.Helper()
	target := map[string]any{
		"provider":    "mimir",
		"base_url":    baseURL,
		"path_prefix": pathPrefix,
		"enabled":     true,
	}
	if tokenEnv != "" {
		target["token_env"] = tokenEnv
	}
	if tenantEnv != "" {
		target["tenant_id_env"] = tenantEnv
	}
	instances := []map[string]any{{
		"instance_id":    "prometheus-mimir-qa",
		"collector_kind": "prometheus_mimir",
		"mode":           "continuous",
		"enabled":        true,
		"configuration": map[string]any{
			"targets": []any{target},
		},
	}}
	raw, err := json.Marshal(instances)
	if err != nil {
		t.Fatalf("marshal collector instances: %v", err)
	}
	return string(raw)
}

func TestNewPrometheusMetricsTimeSeriesSourceDirectAndErrorLiteralNil(t *testing.T) {
	t.Parallel()

	src, err := coreserve.NewPrometheusMetricsTimeSeriesSource(coreserve.PrometheusMetricsTimeSeriesConfig{
		BaseURL: "http://user:pass@127.0.0.1:9090",
	})
	if err == nil {
		t.Fatal("embedded credentials BaseURL = nil error; want error")
	}
	if src != nil {
		t.Fatalf("failed NewPrometheusMetricsTimeSeriesSource returned non-nil interface (%T)", src)
	}

	prom, hits := newStubPrometheusServer(t, "Bearer direct-tok", "tenant-direct")
	src, err = coreserve.NewPrometheusMetricsTimeSeriesSource(coreserve.PrometheusMetricsTimeSeriesConfig{
		BaseURL:    prom.URL,
		PathPrefix: "/prometheus",
		Token:      "direct-tok",
		TenantID:   "tenant-direct",
		Client:     prom.Client(),
	})
	if err != nil {
		t.Fatalf("NewPrometheusMetricsTimeSeriesSource = %v; want nil", err)
	}
	pts, err := src.RangeQuery(context.Background(), coreserve.MetricsRangeQuery{
		Metric: "queue_depth",
		Window: "1h",
		Step:   "5m",
	})
	if err != nil {
		t.Fatalf("RangeQuery = %v; want nil", err)
	}
	assertMetricPoints := func(got []coreserve.MetricPoint) {
		t.Helper()
		if len(got) != 2 || got[0].V != 2 || got[1].V != 5 || hits.Load() != 1 {
			t.Fatalf("RangeQuery = %+v (hits=%d); want 2 points [2, 5] and 1 hit", got, hits.Load())
		}
	}
	assertMetricPoints(pts)
}

func TestPrometheusMetricsTimeSeriesSourceFromEnvAndHostClientPolicy(t *testing.T) {
	t.Parallel()

	// Empty env returns literal nil source and ok=false with nil error.
	empty := func(string) string { return "" }
	if _, ok, err := coreserve.ResolvePrometheusMetricsTimeSeriesConfigFromEnv(empty); err != nil || ok {
		t.Fatalf("ResolveConfig(empty) = (_, %v, %v); want (false, nil)", ok, err)
	}
	if src, err := coreserve.NewPrometheusMetricsTimeSeriesSourceFromEnv(empty); err != nil || src != nil {
		t.Fatalf("NewSourceFromEnv(empty) = (%v, %v); want (nil, nil)", src, err)
	}

	prom, hits := newStubPrometheusServer(t, "Bearer env-tok", "tenant-env")
	rawJSON := collectorInstancesJSON(t, prom.URL, "/prometheus", "PROM_TOK", "PROM_TENANT")
	env := map[string]string{
		"ESHU_COLLECTOR_INSTANCES_JSON": rawJSON,
		"PROM_TOK":                      "env-tok",
		"PROM_TENANT":                   "tenant-env",
	}
	getenv := func(k string) string { return env[k] }

	cfg, ok, err := coreserve.ResolvePrometheusMetricsTimeSeriesConfigFromEnv(getenv)
	if err != nil || !ok || cfg.BaseURL != prom.URL || cfg.PathPrefix != "/prometheus" || cfg.Token != "env-tok" || cfg.TenantID != "tenant-env" {
		t.Fatalf("ResolveConfig = (%+v, %v, %v); want resolved config", cfg, ok, err)
	}

	// Positive path on NewPrometheusMetricsTimeSeriesSourceFromEnv (default client):
	// kills a no-op forwarder mutant.
	defaultSrc, err := coreserve.NewPrometheusMetricsTimeSeriesSourceFromEnv(getenv)
	if err != nil || defaultSrc == nil {
		t.Fatalf("NewSourceFromEnv(configured) = (%v, %v); want non-nil source", defaultSrc, err)
	}
	defaultPts, err := defaultSrc.RangeQuery(context.Background(), coreserve.MetricsRangeQuery{
		Metric: "queue_depth",
		Window: "1h",
		Step:   "5m",
	})
	if err != nil || len(defaultPts) != 2 || defaultPts[0].V != 2 || defaultPts[1].V != 5 || hits.Load() != 1 {
		t.Fatalf("defaultSrc.RangeQuery = (%+v, %v, hits=%d); want 2 points [2, 5] and 1 hit", defaultPts, err, hits.Load())
	}

	// Custom host HTTP client proves host transport/SSRF/TLS policy is honored.
	var customClientUsed atomic.Bool
	baseTransport := prom.Client().Transport
	hostClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			customClientUsed.Store(true)
			return baseTransport.RoundTrip(r)
		}),
	}
	src, err := coreserve.NewPrometheusMetricsTimeSeriesSourceFromEnvWithClient(getenv, hostClient)
	if err != nil || src == nil {
		t.Fatalf("NewSourceFromEnvWithClient = (%v, %v); want non-nil source", src, err)
	}

	mux, err := coreserve.NewCoreServeMux(coreserve.CoreServeDeps{
		APIKey:     "shared-key",
		Metrics:    src,
		Governance: coreserve.GovernanceStatusConfigFromEnv(empty, true),
	})
	if err != nil {
		t.Fatalf("NewCoreServeMux = %v; want nil", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/metrics/timeseries?metric=queue_depth&window=1h&step=5m", nil)
	req.Header.Set("Authorization", "Bearer shared-key")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v0/metrics/timeseries = %d; want 200; body=%s", rec.Code, rec.Body.String())
	}
	if !customClientUsed.Load() || hits.Load() != 2 {
		t.Fatalf("customClientUsed=%v hits=%d; want true and 2", customClientUsed.Load(), hits.Load())
	}
}
