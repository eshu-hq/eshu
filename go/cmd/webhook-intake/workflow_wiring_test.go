// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestBuildIntakeStoresRoutesWorkflowFamiliesToClaimPlane(t *testing.T) {
	if previous, ok := os.LookupEnv("OTEL_EXPORTER_OTLP_ENDPOINT"); ok {
		t.Cleanup(func() { _ = os.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", previous) })
	}
	_ = os.Unsetenv("OTEL_EXPORTER_OTLP_ENDPOINT")

	now := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var createdRuns []string
	var enqueuedItems []string
	failServer := false

	mux := http.NewServeMux()
	mux.HandleFunc("/workflow.v1/ListCollectorInstances", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		fail := failServer
		mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"code":"internal","message":"db down"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"instances": []map[string]any{
				{
					"instance_id": "aws-1", "collector_kind": "aws", "mode": "scheduled",
					"enabled": true, "claims_enabled": true,
					"configuration": `{"target_scopes":[{"account_id":"123456789012","allowed_regions":["us-east-1"],"allowed_services":["ec2"]}]}`,
					"created_at":    now, "updated_at": now, "last_observed_at": now,
				},
				{
					"instance_id": "gcp-1", "collector_kind": "gcp", "mode": "scheduled",
					"enabled": true, "claims_enabled": true,
					"configuration": `{"live_collection_enabled":true,"scopes":[{"parent_scope_kind":"project","parent_scope_id":"p-1","asset_type_family":"compute","content_family":"resource","location_bucket":"us-central1","credential_ref":"cred-1","enabled":true}]}`,
					"created_at":    now, "updated_at": now, "last_observed_at": now,
				},
				{
					"instance_id": "pd-1", "collector_kind": "pagerduty", "mode": "scheduled",
					"enabled": true, "claims_enabled": true,
					"configuration": `{"targets":[{"provider":"pagerduty","scope_id":"pagerduty:account:example","account_id":"example","token_env":"PD_TOKEN"}]}`,
					"created_at":    now, "updated_at": now, "last_observed_at": now,
				},
				{
					"instance_id": "cicd-1", "collector_kind": "ci_cd_run", "mode": "scheduled",
					"enabled": true, "claims_enabled": true,
					"configuration": `{"targets":[{"provider":"github_actions","scope_id":"cicd:github:example/repo","repository":"example/repo","allowed_repositories":["example/repo"],"token_env":"GH_TOKEN","max_jobs":10,"max_artifacts":10,"api_base_url":"https://api.github.com"}]}`,
					"created_at":    now, "updated_at": now, "last_observed_at": now,
				},
			},
		})
	})
	mux.HandleFunc("/workflow.v1/ListRuns", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"runs": []any{}, "as_of": now})
	})
	mux.HandleFunc("/workflow.v1/CreateRun", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Run struct {
				RunID string `json:"run_id"`
			} `json:"run"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		createdRuns = append(createdRuns, req.Run.RunID)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"run_id": req.Run.RunID})
	})
	mux.HandleFunc("/workflow.v1/EnqueueWorkItems", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Items []struct {
				WorkItemID string `json:"work_item_id"`
			} `json:"items"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		for _, item := range req.Items {
			enqueuedItems = append(enqueuedItems, item.WorkItemID)
		}
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"accepted": len(req.Items), "inserted_work_items": len(req.Items)})
	})
	claimPlane := httptest.NewServer(mux)
	t.Cleanup(claimPlane.Close)

	bootstrap, err := telemetry.NewBootstrap("webhook-intake")
	if err != nil {
		t.Fatalf("NewBootstrap() error = %v", err)
	}
	providers, err := telemetry.NewProviders(context.Background(), bootstrap)
	if err != nil {
		t.Fatalf("NewProviders() error = %v", err)
	}
	t.Cleanup(func() { _ = providers.Shutdown(context.Background()) })
	instruments, err := telemetry.NewInstruments(providers.MeterProvider.Meter(telemetry.DefaultSignalName))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	cfg := webhookIntakeConfig{
		IntakeToken:         "serve-token",
		MaxRequestBodyBytes: defaultMaxWebhookIntakeBodyBytes,
		ClaimPlaneURL:       claimPlane.URL,
	}
	stores, submitter, err := buildIntakeStores(cfg, fakeIntakeRepositoryStore{}, logger, instruments)
	if err != nil {
		t.Fatalf("buildIntakeStores() error = %v", err)
	}
	if submitter == nil {
		t.Fatal("buildIntakeStores() submitter = nil, want non-nil when claim plane configured")
	}
	if strings.Contains(logBuf.String(), claimPlane.URL) {
		t.Fatalf("startup log echoed claim-plane URL: %s", logBuf.String())
	}
	if !strings.Contains(logBuf.String(), `"claim_plane_configured":true`) {
		t.Fatalf("startup log missing claim_plane_configured flag: %s", logBuf.String())
	}
	server, err := buildIntakeServer(cfg, stores, nil, instruments, nil)
	if err != nil {
		t.Fatalf("buildIntakeServer() error = %v", err)
	}

	for _, tc := range []struct {
		route string
		body  string
	}{
		{"/api/v1/webhook/intake/aws", `{"api_version":"v1","event_id":"evt-aws","kind":"config_change","account_id":"123456789012","region":"us-east-1","service_kind":"ec2","resource_type":"AWS::EC2::Instance","resource_id":"i-1","observed_at":"2026-10-31T00:00:00Z"}`},
		{"/api/v1/webhook/intake/gcp", `{"api_version":"v1","event_id":"evt-gcp","kind":"asset_change","parent_scope_kind":"project","parent_scope_id":"p-1","asset_type":"compute.googleapis.com/Instance","location":"us-central1","observed_at":"2026-10-31T00:00:00Z"}`},
		{"/api/v1/webhook/intake/incident", `{"api_version":"v1","provider":"pagerduty","event_kind":"incident.triggered","event_id":"evt-pd","scope_id":"pagerduty:account:example"}`},
		{"/api/v1/webhook/intake/actions", `{"api_version":"v1","provider":"github","delivery_id":"deliv-1","event_kind":"workflow_run","action":"completed","repository_id":"42","repository":"example/repo","run_id":"123"}`},
	} {
		rec := postIntake(t, server.Mux(), tc.route, []byte(tc.body), "serve-token")
		if rec.Code != http.StatusAccepted {
			t.Fatalf("POST %s = %d (%s), want 202", tc.route, rec.Code, rec.Body.String())
		}
	}

	mu.Lock()
	gotRuns := len(createdRuns)
	gotItems := len(enqueuedItems)
	failServer = true
	mu.Unlock()
	if gotRuns != 4 || gotItems != 4 {
		t.Fatalf("workflow.v1 calls: runs=%d items=%d, want 4/4", gotRuns, gotItems)
	}

	rec := postIntake(t, server.Mux(), "/api/v1/webhook/intake/aws", []byte(`{"api_version":"v1","event_id":"evt-aws-2","kind":"config_change","account_id":"123456789012","region":"us-east-1","service_kind":"ec2","resource_type":"AWS::EC2::Instance","resource_id":"i-1","observed_at":"2026-10-31T00:00:00Z"}`), "serve-token")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("claim plane error status = %d (%s), want 503", rec.Code, rec.Body.String())
	}

	scrape := httptest.NewRecorder()
	providers.PrometheusHandler.ServeHTTP(scrape, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	metricsBody := scrape.Body.String()
	for _, metricName := range []string{
		"eshu_dp_workflow_claim_plane_requests_total{",
		"eshu_dp_workflow_claim_plane_request_duration_seconds_count{",
	} {
		if !strings.Contains(metricsBody, metricName) {
			t.Fatalf("metrics scrape missing %s", metricName)
		}
	}
}

func TestBuildIntakeStoresWithoutClaimPlaneURLFailsClosedOnWorkflowRoutes(t *testing.T) {
	t.Parallel()

	cfg := webhookIntakeConfig{
		IntakeToken:         "serve-token",
		MaxRequestBodyBytes: defaultMaxWebhookIntakeBodyBytes,
	}
	stores, submitter, err := buildIntakeStores(cfg, fakeIntakeRepositoryStore{}, nil, nil)
	if err != nil {
		t.Fatalf("buildIntakeStores() error = %v", err)
	}
	if submitter != nil {
		t.Fatal("buildIntakeStores() submitter != nil, want nil when claim plane URL unset")
	}
	server, err := buildIntakeServer(cfg, stores, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildIntakeServer() error = %v", err)
	}

	repoRec := postIntake(t, server.Mux(), "/api/v1/webhook/intake/repository", []byte(repositoryIntakeBody), "serve-token")
	if repoRec.Code != http.StatusAccepted {
		t.Fatalf("repository without claim plane = %d, want 202", repoRec.Code)
	}

	for _, tc := range []struct {
		route string
		body  string
	}{
		{"/api/v1/webhook/intake/aws", `{"api_version":"v1","event_id":"evt-aws","kind":"config_change","account_id":"123456789012","region":"us-east-1","service_kind":"ec2","resource_type":"AWS::EC2::Instance","resource_id":"i-1","observed_at":"2026-10-31T00:00:00Z"}`},
		{"/api/v1/webhook/intake/gcp", `{"api_version":"v1","event_id":"evt-gcp","kind":"asset_change","parent_scope_kind":"project","parent_scope_id":"p-1","asset_type":"compute.googleapis.com/Instance","location":"us-central1","observed_at":"2026-10-31T00:00:00Z"}`},
		{"/api/v1/webhook/intake/incident", `{"api_version":"v1","provider":"pagerduty","event_kind":"incident.triggered","event_id":"evt-pd","scope_id":"pagerduty:account:example"}`},
		{"/api/v1/webhook/intake/actions", `{"api_version":"v1","provider":"github","delivery_id":"deliv-1","event_kind":"workflow_run","action":"completed","repository_id":"42","repository":"example/repo","run_id":"123"}`},
	} {
		rec := postIntake(t, server.Mux(), tc.route, []byte(tc.body), "serve-token")
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s without claim plane = %d (%s), want 503", tc.route, rec.Code, rec.Body.String())
		}
	}
}
