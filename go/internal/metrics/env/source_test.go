// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package env

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/metrics"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func envLookup(values map[string]string) func(string) string {
	return func(key string) string {
		return values[key]
	}
}

func testCollectorInstance(kind scope.CollectorKind, id string, enabled bool) workflow.DesiredCollectorInstance {
	return workflow.DesiredCollectorInstance{
		CollectorKind: kind,
		InstanceID:    id,
		Enabled:       enabled,
		Configuration: `{"targets":[]}`,
	}
}

func TestSelectCollectorInstance(t *testing.T) {
	t.Parallel()
	prom := testCollectorInstance(scope.CollectorPrometheusMimir, "mimir-1", true)
	cases := map[string]struct {
		instances []workflow.DesiredCollectorInstance
		requested string
		wantID    string
		wantOK    bool
		wantErr   string
	}{
		"none configured": {nil, "", "", false, ""},
		"only disabled": {
			[]workflow.DesiredCollectorInstance{testCollectorInstance(scope.CollectorPrometheusMimir, "mimir-1", false)},
			"", "", false, "",
		},
		"wrong kind ignored": {
			[]workflow.DesiredCollectorInstance{
				testCollectorInstance("loki", "loki-1", true),
				testCollectorInstance("vulnerability_intelligence", "vuln-1", true),
			},
			"", "", false, "",
		},
		"single enabled wins alongside other kinds": {
			[]workflow.DesiredCollectorInstance{
				testCollectorInstance("vulnerability_intelligence", "vuln-1", true),
				prom,
			},
			"", "mimir-1", true, "",
		},
		"explicit request matches with whitespace": {
			[]workflow.DesiredCollectorInstance{
				prom,
				testCollectorInstance(scope.CollectorPrometheusMimir, "mimir-2", true),
			},
			"  mimir-2  ", "mimir-2", true, "",
		},
		"explicit request matching disabled returns false without error": {
			[]workflow.DesiredCollectorInstance{
				testCollectorInstance(scope.CollectorPrometheusMimir, "mimir-disabled", false),
			},
			"mimir-disabled", "", false, "",
		},
		"explicit request unknown": {
			[]workflow.DesiredCollectorInstance{prom},
			"mimir-9", "", false, "not found",
		},
		"ambiguous without request": {
			[]workflow.DesiredCollectorInstance{
				prom,
				testCollectorInstance(scope.CollectorPrometheusMimir, "mimir-2", true),
			},
			"", "", false, "multiple",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok, err := selectCollectorInstance(tc.instances, tc.requested)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if ok && got.InstanceID != tc.wantID {
				t.Fatalf("instance = %q, want %q", got.InstanceID, tc.wantID)
			}
		})
	}
}

func TestSelectTimeSeriesTarget(t *testing.T) {
	t.Parallel()
	base := workflow.DesiredCollectorInstance{
		CollectorKind: scope.CollectorPrometheusMimir,
		InstanceID:    "mimir-1",
		Enabled:       true,
	}
	cases := map[string]struct {
		config     string
		env        map[string]string
		wantConfig metrics.PrometheusTimeSeriesConfig
		wantOK     bool
		wantErr    string
	}{
		"malformed config": {
			config:  `{`,
			wantErr: "decode",
		},
		"no enabled targets": {
			config: `{"targets":[{"provider":"mimir","base_url":"http://m:8080","enabled":false}]}`,
			wantOK: false,
		},
		"single enabled mimir target": {
			config: `{"targets":[{"provider":"mimir","base_url":"http://m:8080/","path_prefix":"api/v1","tenant_id":"team-a","enabled":true}]}`,
			wantConfig: metrics.PrometheusTimeSeriesConfig{
				BaseURL:    "http://m:8080",
				PathPrefix: "api/v1",
				TenantID:   "team-a",
			},
			wantOK: true,
		},
		"token env must resolve": {
			config:  `{"targets":[{"provider":"prometheus","base_url":"http://p:9090","token_env":"MISSING_TOKEN","enabled":true}]}`,
			wantErr: "token_env MISSING_TOKEN did not resolve",
		},
		"tenant id env must resolve": {
			config:  `{"targets":[{"provider":"mimir","base_url":"http://m:8080","tenant_id_env":"MISSING_TENANT","enabled":true}]}`,
			wantErr: "tenant_id_env MISSING_TENANT did not resolve",
		},
		"token env and tenant id env override resolved": {
			config: `{"targets":[{"provider":"prometheus","base_url":"http://p:9090","token_env":"P_TOKEN","tenant_id":"ignored","tenant_id_env":"P_TENANT","enabled":true}]}`,
			env: map[string]string{
				"P_TOKEN":  "secret-token",
				"P_TENANT": "tenant-override",
			},
			wantConfig: metrics.PrometheusTimeSeriesConfig{
				BaseURL:  "http://p:9090",
				Token:    "secret-token",
				TenantID: "tenant-override",
			},
			wantOK: true,
		},
		"ambiguous targets": {
			config:  `{"targets":[{"provider":"mimir","base_url":"http://a:8080","enabled":true},{"provider":"mimir","base_url":"http://b:8080","enabled":true}]}`,
			wantErr: "multiple",
		},
		"unknown provider": {
			config:  `{"targets":[{"provider":"thanos","base_url":"http://t:10902","enabled":true}]}`,
			wantErr: "provider must be",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			inst := base
			inst.Configuration = tc.config
			got, ok, err := selectTimeSeriesTarget(inst, envLookup(tc.env))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if ok && (got.BaseURL != tc.wantConfig.BaseURL ||
				got.PathPrefix != tc.wantConfig.PathPrefix ||
				got.Token != tc.wantConfig.Token ||
				got.TenantID != tc.wantConfig.TenantID) {
				t.Fatalf("config = %+v, want %+v", got, tc.wantConfig)
			}
		})
	}
}

func TestNewSourceHandlesUnconfiguredAndErrors(t *testing.T) {
	t.Parallel()
	t.Run("nil getenv yields nil source and nil error", func(t *testing.T) {
		t.Parallel()
		source, err := NewSource(nil)
		if err != nil {
			t.Fatalf("NewSource(nil) error = %v, want nil", err)
		}
		if source != nil {
			t.Fatalf("NewSource(nil) = %#v, want literal nil", source)
		}
	})
	t.Run("malformed instances JSON returns parse error", func(t *testing.T) {
		t.Parallel()
		_, err := NewSource(envLookup(map[string]string{
			CollectorInstancesVar: `[invalid`,
		}))
		if err == nil || !strings.Contains(err.Error(), CollectorInstancesVar) {
			t.Fatalf("err = %v, want mentioning %s", err, CollectorInstancesVar)
		}
	})
	t.Run("embedded credentials in base_url fail closed", func(t *testing.T) {
		t.Parallel()
		instancesJSON := `[{
			"instance_id": "prom-1",
			"collector_kind": "prometheus_mimir",
			"mode": "continuous",
			"enabled": true,
			"configuration": {"targets": [{
				"provider": "prometheus",
				"base_url": "http://user:pass@127.0.0.1:9090",
				"enabled": true
			}]}
		}]`
		_, err := NewSource(envLookup(map[string]string{
			CollectorInstancesVar: instancesJSON,
		}))
		if err == nil || !strings.Contains(err.Error(), "credentials") {
			t.Fatalf("err = %v, want credentials rejection", err)
		}
	})
}

func TestNewSourceWithClientQueriesPrometheusEndpoint(t *testing.T) {
	t.Parallel()
	var gotPath string
	var gotAuth string
	var gotTenant string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotTenant = r.Header.Get("X-Scope-OrgID")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "matrix",
				"result": []any{
					map[string]any{
						"values": [][]any{
							{1700000000, "42.5"},
						},
					},
				},
			},
		})
	}))
	defer server.Close()

	instancesJSON := fmt.Sprintf(`[{
		"instance_id": "prometheus-mimir-primary",
		"collector_kind": "prometheus_mimir",
		"mode": "continuous",
		"enabled": true,
		"configuration": {
			"targets": [{
				"provider": "mimir",
				"base_url": %q,
				"path_prefix": "/prometheus",
				"token_env": "MIMIR_TOKEN",
				"tenant_id_env": "MIMIR_TENANT",
				"enabled": true
			}]
		}
	}]`, server.URL)

	source, err := NewSourceWithClient(envLookup(map[string]string{
		CollectorInstancesVar:                 instancesJSON,
		PrometheusMimirCollectorInstanceIDVar: "prometheus-mimir-primary",
		"MIMIR_TOKEN":                         "token-value",
		"MIMIR_TENANT":                        "tenant-prod",
	}), server.Client())
	if err != nil {
		t.Fatalf("NewSourceWithClient() error = %v", err)
	}
	if source == nil {
		t.Fatal("NewSourceWithClient() = nil, want configured source")
	}
	points, err := source.RangeQuery(context.Background(), metrics.RangeQuery{
		Metric: "queue_depth",
		Window: "1h",
		Step:   "30m",
	})
	if err != nil {
		t.Fatalf("RangeQuery() error = %v", err)
	}
	if gotPath != "/prometheus/api/v1/query_range" {
		t.Fatalf("path = %q, want /prometheus/api/v1/query_range", gotPath)
	}
	if gotAuth != "Bearer token-value" {
		t.Fatalf("Authorization = %q, want Bearer token-value", gotAuth)
	}
	if gotTenant != "tenant-prod" {
		t.Fatalf("X-Scope-OrgID = %q, want tenant-prod", gotTenant)
	}
	if len(points) != 1 || points[0].V != 42.5 {
		t.Fatalf("points = %+v, want one point with value 42.5", points)
	}
}
