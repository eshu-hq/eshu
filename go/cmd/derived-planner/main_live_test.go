// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #13294 live PostgreSQL contract proof for eshu-derived-planner: NVD baseline pause/resume control round-trip, rolling cursor reads, plan-row recording without touching workflow_work_items, and workflow.v1 HTTP submission through ClaimPlaneClient
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric/noop"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	vulnerabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
	derivedplanner "github.com/eshu-hq/eshu/go/internal/workflow/planner"
	derivedvuln "github.com/eshu-hq/eshu/go/internal/workflow/planner/vulnerability"
)

func TestDerivedPlannerVulnerabilityLivePostgresContract(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #13294 derived-planner live Postgres contract test")
	}
	database := postgresproof.OpenIsolatedSchema(t, dsn, "derived_planner_13294", func(ctx context.Context, db *sql.DB) error {
		return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db})
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	pgDB := postgres.SQLDB{DB: database}
	var now time.Time
	if err := database.QueryRowContext(ctx, `SELECT now()`).Scan(&now); err != nil {
		t.Fatalf("read postgres clock: %v", err)
	}
	now = now.UTC().Truncate(time.Second)
	const (
		instanceID = "vuln-live-1"
		runID      = "nvdb-live-13294"
	)

	// Seed a shut, fresh trip latch and an NVD rolling cursor in core Postgres.
	latchStore := vulnerabilitystore.NewNVDBaselineTripLatchStore(pgDB)
	if applied, err := latchStore.WriteNVDBaselineTripLatch(ctx, runID, vulnerabilitystore.NVDBaselineTripLatchRow{
		Open:      false,
		SampledAt: now.Add(-10 * time.Minute),
	}, 0); err != nil || !applied {
		t.Fatalf("seed trip latch: applied=%v err=%v", applied, err)
	}
	if err := vulnerabilitystore.AdvanceNVDWindowCursor(ctx, pgDB, instanceID, now.Add(-2*time.Hour).UnixMicro(), now.Add(-1*time.Hour).UnixMicro(), now.Add(-15*time.Minute)); err != nil {
		t.Fatalf("seed NVD window cursor: %v", err)
	}

	instanceCfg := `{
		"targets":[
			{"source":"cisa_kev","scope_id":"vuln-intel://cisa_kev/catalog"},
			{"source":"nvd","scope_id":"vuln-intel://nvd/anchor","modified_start":"2026-03-01T00:00:00Z","modified_end":"2026-03-02T00:00:00Z","results_per_page":200}
		],
		"derive_nvd_rolling_windows":{"enabled":true},
		"derive_nvd_baseline":{"enabled":true,"baseline_run_id":"` + runID + `","last_year":2002,"max_in_flight_years":1}
	}`

	var (
		mu        sync.Mutex
		openRuns  []map[string]any
		submitted []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/workflow.v1/ListCollectorInstances":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"instances": []map[string]any{{
					"instance_id":      instanceID,
					"collector_kind":   string(scope.CollectorVulnerabilityIntelligence),
					"mode":             string(workflow.CollectorModeScheduled),
					"enabled":          true,
					"claims_enabled":   true,
					"configuration":    instanceCfg,
					"last_observed_at": now,
					"created_at":       now,
					"updated_at":       now,
				}},
			})
		case "/workflow.v1/ListRuns":
			mu.Lock()
			runsCopy := append([]map[string]any(nil), openRuns...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"runs": runsCopy, "as_of": now})
		case "/workflow.v1/CreateRun":
			_ = json.NewEncoder(w).Encode(map[string]any{"run_id": "ok"})
		case "/workflow.v1/EnqueueWorkItems":
			var body struct {
				Items []struct {
					ScopeID string `json:"scope_id"`
				} `json:"items"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			for _, item := range body.Items {
				submitted = append(submitted, item.ScopeID)
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"accepted": len(body.Items), "inserted_work_items": len(body.Items)})
		default:
			http.Error(w, "unknown route", http.StatusNotFound)
		}
	}))
	defer server.Close()

	instruments, err := telemetry.NewInstruments(noop.NewMeterProvider().Meter("live-test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	vulnPlanner := &derivedvuln.Planner{Instruments: instruments}
	buildVulnerabilityAdapters(database, vulnPlanner)

	registry, err := derivedplanner.NewRegistry(vulnPlanner)
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}
	service := derivedplanner.Service{
		ClaimPlane: claimplane.NewClaimPlaneClient(server.URL, server.Client()),
		Registry:   registry,
	}

	// Pass 1: running (unpaused) -> submits NVD rolling window + NVD baseline 2002 chunk (never static cisa_kev)
	// and persists the 2002 plan row in vulnerability_nvd_baseline_plans.
	if err := service.ReconcileOnce(ctx, now); err != nil {
		t.Fatalf("ReconcileOnce(pass 1) error = %v", err)
	}
	mu.Lock()
	pass1 := append([]string(nil), submitted...)
	submitted = nil
	mu.Unlock()
	var sawWindow, sawBaseline bool
	for _, s := range pass1 {
		if strings.Contains(s, "cisa_kev") {
			t.Fatalf("static cisa_kev must not be admitted by core derived-planner: %v", pass1)
		}
		if strings.HasPrefix(s, "vuln-intel://nvd/_window/") {
			sawWindow = true
		}
		if strings.HasPrefix(s, "vuln-intel://nvd/_baseline/"+runID+"/2002/") {
			sawBaseline = true
		}
	}
	if !sawWindow || !sawBaseline {
		t.Fatalf("pass 1 submitted = %v, want both NVD rolling window and NVD baseline chunk", pass1)
	}
	planRows, err := vulnerabilitystore.NewNVDBaselinePlanStore(pgDB).ReadNVDBaselinePlanRows(ctx, runID)
	if err != nil || len(planRows) != 1 || planRows[2002].LastPlannedScopeID == "" {
		t.Fatalf("ReadNVDBaselinePlanRows() = (%+v, %v), want persisted 2002 plan row", planRows, err)
	}

	// Pass 2: pause via vulnerability_nvd_baseline_controls (same store `eshu admin nvd-baseline pause` writes).
	controlStore := vulnerabilitystore.NewNVDBaselineControlStore(pgDB)
	if _, changed, err := controlStore.PauseNVDBaseline(ctx, runID, "live contract test pause", "test-operator"); err != nil || !changed {
		t.Fatalf("PauseNVDBaseline() = (changed=%v, err=%v)", changed, err)
	}
	if err := service.ReconcileOnce(ctx, now.Add(time.Minute)); err != nil {
		t.Fatalf("ReconcileOnce(pass 2 paused) error = %v", err)
	}
	mu.Lock()
	pass2 := append([]string(nil), submitted...)
	submitted = nil
	mu.Unlock()
	for _, s := range pass2 {
		if strings.HasPrefix(s, "vuln-intel://nvd/_baseline/") {
			t.Fatalf("paused baseline emitted chunk %q", s)
		}
	}

	// Pass 3: resume via ResumeNVDBaseline -> after retry wait elapses, baseline resumes from exact checkpoint.
	if _, changed, err := controlStore.ResumeNVDBaseline(ctx, runID, "live contract test resume", "test-operator"); err != nil || !changed {
		t.Fatalf("ResumeNVDBaseline() = (changed=%v, err=%v)", changed, err)
	}
	// Refresh latch sample so it stays fresh at now + 45m.
	if applied, err := latchStore.WriteNVDBaselineTripLatch(ctx, runID, vulnerabilitystore.NVDBaselineTripLatchRow{
		Open:      false,
		SampledAt: now.Add(40 * time.Minute),
	}, 1); err != nil || !applied {
		t.Fatalf("refresh trip latch: applied=%v err=%v", applied, err)
	}
	if err := service.ReconcileOnce(ctx, now.Add(45*time.Minute)); err != nil {
		t.Fatalf("ReconcileOnce(pass 3 resumed) error = %v", err)
	}
	mu.Lock()
	pass3 := append([]string(nil), submitted...)
	mu.Unlock()
	resumedBaseline := false
	for _, s := range pass3 {
		if strings.HasPrefix(s, "vuln-intel://nvd/_baseline/"+runID+"/2002/") {
			resumedBaseline = true
		}
	}
	if !resumedBaseline {
		t.Fatalf("pass 3 after resume submitted = %v, want NVD baseline chunk resumed", pass3)
	}
}
