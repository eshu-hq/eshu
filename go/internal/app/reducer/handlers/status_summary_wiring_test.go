// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric/noop"

	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
	statussummary "github.com/eshu-hq/eshu/go/internal/reducer/status/summary"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	snapshots "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/summary"
	statestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/state"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
)

// TestStatusSummaryWriterIsOffByDefault proves the writer is not built, so no
// goroutine starts and no SQL runs, unless the switch is on.
func TestStatusSummaryWriterIsOffByDefault(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"unset":    nil,
		"false":    {statusSummaryWriterEnabledEnv: "false"},
		"garbage":  {statusSummaryWriterEnabledEnv: "maybe"},
		"interval": {statusSummaryWriterIntervalEnv: "10s"},
	} {
		t.Run(name, func(t *testing.T) {
			runner, err := statusSummaryWriterFor(envMap(env), refusingDatabase{t}, nil, nil, nil)
			if err != nil || runner != nil {
				t.Fatalf("statusSummaryWriterFor() = %v, %v; want nil, nil with the switch off", runner, err)
			}
		})
	}
}

// TestStatusSummaryWriterBuiltWhenEnabled proves the enabled writer runs the
// storage package's active-work statement and digest at the configured
// interval.
func TestStatusSummaryWriterBuiltWhenEnabled(t *testing.T) {
	on := envMap(map[string]string{
		statusSummaryWriterEnabledEnv:  "true",
		statusSummaryWriterIntervalEnv: "10s",
	})
	runner, err := statusSummaryWriterFor(on, refusingDatabase{t}, nil, nil, nil)
	if err != nil {
		t.Fatalf("statusSummaryWriterFor() error = %v", err)
	}
	if runner == nil || runner.DB == nil || runner.Statement.Compute == nil {
		t.Fatalf("statusSummaryWriterFor() = %+v, want a wired runner", runner)
	}
	if runner.Interval != 10*time.Second {
		t.Fatalf("interval = %s, want 10s", runner.Interval)
	}
	if runner.Statement.ModelKey != snapshots.ModelActiveWorkSummary {
		t.Fatalf("model key = %q, want %q", runner.Statement.ModelKey, snapshots.ModelActiveWorkSummary)
	}
	if runner.Statement.SourceSHA256 != statusstore.ActiveWorkSummarySourceSHA256() {
		t.Fatalf("source digest = %q, want the storage statement's digest", runner.Statement.SourceSHA256)
	}
	if len(runner.Companions) != 2 {
		t.Fatalf("companions = %d, want the terraform_state and coordinator_snapshot models", len(runner.Companions))
	}
	coordinator := runner.Companions[1]
	if coordinator.ModelKey != snapshots.ModelCoordinatorSnapshot || coordinator.Compute == nil {
		t.Fatalf("second companion = %+v, want a wired coordinator_snapshot statement", coordinator)
	}
	if coordinator.SourceSHA256 != statusstore.CoordinatorSummarySourceSHA256() {
		t.Fatalf("coordinator digest = %q, want the storage statements' digest", coordinator.SourceSHA256)
	}
	if coordinator.SourceSHA256 == runner.Companions[0].SourceSHA256 || coordinator.SourceSHA256 == runner.Statement.SourceSHA256 {
		t.Fatal("the coordinator model shares a digest with another model; each row must carry its own statements'")
	}
	companion := runner.Companions[0]
	if companion.ModelKey != snapshots.ModelTerraformState || companion.Compute == nil {
		t.Fatalf("companion = %+v, want a wired terraform_state statement", companion)
	}
	if companion.SourceSHA256 != statestore.SummarySourceSHA256() {
		t.Fatalf("companion digest = %q, want the Terraform-state statements' digest", companion.SourceSHA256)
	}
	if companion.SourceSHA256 == runner.Statement.SourceSHA256 {
		t.Fatal("the two models share a digest; each row must carry its own statement's")
	}
}

// TestStatusSummaryWriterIntervalDefaultsAndFloor proves the 10 s default and
// that a faster or unparsable interval fails reducer startup instead of
// falling back silently.
func TestStatusSummaryWriterIntervalDefaultsAndFloor(t *testing.T) {
	cfg, err := loadStatusSummaryWriterConfig(envMap(map[string]string{statusSummaryWriterEnabledEnv: "true"}))
	if err != nil || !cfg.Enabled || cfg.Interval != 10*time.Second || statussummary.DefaultInterval != 10*time.Second {
		t.Fatalf("defaults = %+v, %v; want enabled at %s", cfg, err, statussummary.DefaultInterval)
	}
	for _, raw := range []string{"2s", "4999ms", "0s", "-5s", "five seconds"} {
		_, err := loadStatusSummaryWriterConfig(envMap(map[string]string{
			statusSummaryWriterEnabledEnv:  "true",
			statusSummaryWriterIntervalEnv: raw,
		}))
		if err == nil || !strings.Contains(err.Error(), statusSummaryWriterIntervalEnv) {
			t.Fatalf("interval %q: error = %v, want a startup error naming %s", raw, err, statusSummaryWriterIntervalEnv)
		}
	}
	cfg, err = loadStatusSummaryWriterConfig(envMap(map[string]string{statusSummaryWriterIntervalEnv: "5s"}))
	if err != nil || cfg.Interval != 5*time.Second {
		t.Fatalf("interval 5s = %+v, %v; want accepted", cfg, err)
	}
}

// emptyStatusRows is a db.Rows with no rows, for core reads beside the plane.
type emptyStatusRows struct{}

func (emptyStatusRows) Next() bool        { return false }
func (emptyStatusRows) Scan(...any) error { return nil }
func (emptyStatusRows) Err() error        { return nil }
func (emptyStatusRows) Close() error      { return nil }

// emptyStatusQueryer answers every core query with no rows.
type emptyStatusQueryer struct{}

func (emptyStatusQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return emptyStatusRows{}, nil
}

// TestStatusSummaryWriterClaimPlaneSelection proves the claim-plane switch:
// unset keeps the core read (no client), a valid URL builds a client the
// coordinator companion actually calls, and an invalid URL fails startup
// naming the variable (#13558).
func TestStatusSummaryWriterClaimPlaneSelection(t *testing.T) {
	client, err := statusClaimPlaneClientFor(envMap(nil), nil, nil)
	if err != nil || client != nil {
		t.Fatalf("unset = %v, %v; want nil client, nil error", client, err)
	}
	for _, raw := range []string{"ftp://plane", "https://user:pw@plane", "https://plane/path", "https://plane:99999"} {
		_, err := statusClaimPlaneClientFor(envMap(map[string]string{workflowClaimPlaneURLEnv: raw}), nil, nil)
		if err == nil || !strings.Contains(err.Error(), workflowClaimPlaneURLEnv) {
			t.Fatalf("url %q: err = %v, want startup error naming %s", raw, err, workflowClaimPlaneURLEnv)
		}
		_, err = statusSummaryWriterFor(envMap(map[string]string{
			statusSummaryWriterEnabledEnv: "true", workflowClaimPlaneURLEnv: raw,
		}), refusingDatabase{t}, nil, nil, nil)
		if err == nil || !strings.Contains(err.Error(), workflowClaimPlaneURLEnv) {
			t.Fatalf("writer url %q: err = %v, want startup error naming %s", raw, err, workflowClaimPlaneURLEnv)
		}
	}

	hits := 0
	plane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path != "/workflow.v1/CoordinatorStatusSnapshot" {
			t.Errorf("path = %q, want CoordinatorStatusSnapshot", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"run_status_counts": []map[string]any{{"name": "running", "count": 1}},
			"as_of":             time.Now().UTC(),
		})
	}))
	defer plane.Close()
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	instruments, err := telemetry.NewInstruments(noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	clientWithObs, err := statusClaimPlaneClientFor(envMap(map[string]string{workflowClaimPlaneURLEnv: plane.URL}), instruments, logger)
	if err != nil || clientWithObs == nil || clientWithObs.Observe == nil {
		t.Fatalf("clientWithObs = %v (observe=%v), err=%v; want bound observer", clientWithObs, clientWithObs != nil && clientWithObs.Observe != nil, err)
	}
	if !strings.Contains(logBuf.String(), "status_summary_writer.workflow_claim_plane.selected") {
		t.Fatalf("expected startup selection log event, got %q", logBuf.String())
	}
	runner, err := statusSummaryWriterFor(envMap(map[string]string{
		statusSummaryWriterEnabledEnv: "true", workflowClaimPlaneURLEnv: plane.URL,
	}), refusingDatabase{t}, nil, instruments, logger)
	if err != nil || runner == nil {
		t.Fatalf("valid url writer = %v, %v; want runner", runner, err)
	}
	entries, err := runner.Companions[1].Compute(context.Background(), emptyStatusQueryer{}, time.Now().UTC())
	if err != nil {
		t.Fatalf("coordinator compute via plane: %v", err)
	}
	if hits != 1 || len(entries) == 0 {
		t.Fatalf("plane hits=%d entries=%d, want 1 hit with entries", hits, len(entries))
	}
}

// nonTransactionalDatabase is an ExecQueryer that cannot open transactions.
type nonTransactionalDatabase struct{}

func (nonTransactionalDatabase) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, nil
}

func (nonTransactionalDatabase) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

// TestStatusSummaryWriterNeedsTransactions proves an enabled writer refuses a
// database that cannot hold the lock and the upsert in one transaction.
func TestStatusSummaryWriterNeedsTransactions(t *testing.T) {
	on := envMap(map[string]string{statusSummaryWriterEnabledEnv: "true"})
	if _, err := statusSummaryWriterFor(on, nonTransactionalDatabase{}, nil, nil, nil); err == nil {
		t.Fatal("statusSummaryWriterFor() accepted a database without transactions")
	}
}

// TestWithStatusSummaryWriterSetsOnlyTheWriter proves the helper that
// buildObservedReducerService calls leaves the writer nil by default, sets it
// when enabled without touching the rest of the service, and turns a bad
// interval into the startup error.
func TestWithStatusSummaryWriterSetsOnlyTheWriter(t *testing.T) {
	base := engine.Service{PollInterval: 3 * time.Second, Workers: 7}

	off, err := WithStatusSummaryWriter(base, true, envMap(nil), refusingDatabase{t}, nil, nil, nil)
	if err != nil || off.StatusSummaryWriter != nil {
		t.Fatalf("default = writer %v, err %v; want no writer and no error", off.StatusSummaryWriter, err)
	}
	on, err := WithStatusSummaryWriter(base, true, envMap(map[string]string{statusSummaryWriterEnabledEnv: "true"}),
		refusingDatabase{t}, nil, nil, nil)
	if err != nil || on.StatusSummaryWriter == nil {
		t.Fatalf("enabled = writer %v, err %v; want a writer", on.StatusSummaryWriter, err)
	}
	if on.PollInterval != base.PollInterval || on.Workers != base.Workers {
		t.Fatalf("enabled service = %+v; the helper changed fields other than the writer", on)
	}
	if _, err := WithStatusSummaryWriter(base, true, envMap(map[string]string{statusSummaryWriterIntervalEnv: "1s"}),
		refusingDatabase{t}, nil, nil, nil); err == nil {
		t.Fatal("a 1s interval did not fail startup")
	}
}

// TestStatusClaimPlaneClientTypeMatchesExtractedPackage pins the return type
// of statusClaimPlaneClientFor to the extracted workflow/claimplane package.
func TestStatusClaimPlaneClientTypeMatchesExtractedPackage(t *testing.T) {
	var client *claimplane.ClaimPlaneClient
	var err error
	client, err = statusClaimPlaneClientFor(envMap(map[string]string{
		workflowClaimPlaneURLEnv: "http://127.0.0.1:8089",
	}), nil, nil)
	if err != nil || client == nil {
		t.Fatalf("statusClaimPlaneClientFor() = (%v, %v), want non-nil *claimplane.ClaimPlaneClient", client, err)
	}
}
