// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"
)

func TestLoadContentSearchIndexFinalizeConfig(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		env     map[string]string
		want    maintenance.ContentSearchIndexFinalizeConfig
		wantErr string
	}{
		{"defaults on", nil, maintenance.ContentSearchIndexFinalizeConfig{Enabled: true, PollInterval: 30 * time.Second}, ""},
		{"disabled", map[string]string{"ESHU_CONTENT_SEARCH_INDEX_FINALIZE_ENABLED": "false"}, maintenance.ContentSearchIndexFinalizeConfig{Enabled: false, PollInterval: 30 * time.Second}, ""},
		{"poll", map[string]string{"ESHU_CONTENT_SEARCH_INDEX_FINALIZE_POLL_INTERVAL": "2s"}, maintenance.ContentSearchIndexFinalizeConfig{Enabled: true, PollInterval: 2 * time.Second}, ""},
		{"defer flag does not subordinate", map[string]string{"ESHU_DEFER_CONTENT_SEARCH_INDEXES": "false"}, maintenance.ContentSearchIndexFinalizeConfig{Enabled: true, PollInterval: 30 * time.Second}, ""},
		{"bad bool", map[string]string{"ESHU_CONTENT_SEARCH_INDEX_FINALIZE_ENABLED": "maybe"}, maintenance.ContentSearchIndexFinalizeConfig{}, "ESHU_CONTENT_SEARCH_INDEX_FINALIZE_ENABLED"},
		{"bad duration", map[string]string{"ESHU_CONTENT_SEARCH_INDEX_FINALIZE_POLL_INTERVAL": "soon"}, maintenance.ContentSearchIndexFinalizeConfig{}, "ESHU_CONTENT_SEARCH_INDEX_FINALIZE_POLL_INTERVAL"},
		{"too short", map[string]string{"ESHU_CONTENT_SEARCH_INDEX_FINALIZE_POLL_INTERVAL": "100ms"}, maintenance.ContentSearchIndexFinalizeConfig{}, "ESHU_CONTENT_SEARCH_INDEX_FINALIZE_POLL_INTERVAL"},
	}
	for _, tc := range cases {
		got, err := maintenance.LoadContentSearchIndexFinalizeConfig(func(key string) string { return tc.env[key] })
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("%s: err = %v, want one naming %s", tc.name, err, tc.wantErr)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: got %+v, %v; want %+v", tc.name, got, err, tc.want)
		}
	}
}

func TestLoadMaintenanceStartupConfigsCarriesContentSearchIndexFinalize(t *testing.T) {
	t.Parallel()

	cfg, err := loadMaintenanceStartupConfigs(func(key string) string {
		if key == "ESHU_CONTENT_SEARCH_INDEX_FINALIZE_ENABLED" {
			return "false"
		}
		return ""
	})
	if err != nil {
		t.Fatalf("loadMaintenanceStartupConfigs() error = %v", err)
	}
	if cfg.finalizeConfig.Enabled {
		t.Fatal("finalizeConfig.Enabled = true, want the env override to reach the startup config")
	}
	if _, err := loadMaintenanceStartupConfigs(func(key string) string {
		if key == "ESHU_IAC_REACHABILITY_REFRESH_INTERVAL" {
			return "banana"
		}
		return ""
	}); err == nil || !strings.Contains(err.Error(), "ESHU_IAC_REACHABILITY_REFRESH_INTERVAL") {
		t.Fatalf("loadMaintenanceStartupConfigs invalid iac interval error = %v, want error naming ESHU_IAC_REACHABILITY_REFRESH_INTERVAL", err)
	}
}

func TestStartContentSearchIndexFinalizeRunsUntilShutdown(t *testing.T) {
	t.Parallel()

	runner := fakeRepairRunner{started: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	wait := maintenance.StartContentSearchIndexFinalize(ctx, maintenance.ContentSearchIndexFinalizeConfig{Enabled: true}, runner, slog.New(slog.DiscardHandler))
	select {
	case <-runner.started:
	case <-time.After(5 * time.Second):
		t.Fatal("finalizer runner did not start")
	}
	cancel()
	waited := make(chan struct{})
	go func() { wait(); close(waited) }()
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("wait did not return after shutdown")
	}
}

func TestStartContentSearchIndexFinalizeDisabledRunsNothing(t *testing.T) {
	t.Parallel()

	runner := fakeRepairRunner{started: make(chan struct{})}
	var logs strings.Builder
	wait := maintenance.StartContentSearchIndexFinalize(context.Background(), maintenance.ContentSearchIndexFinalizeConfig{Enabled: false}, runner,
		slog.New(slog.NewTextHandler(&logs, nil)))
	wait()
	select {
	case <-runner.started:
		t.Fatal("disabled finalizer runner started")
	default:
	}
	if !strings.Contains(logs.String(), "content_search_index_finalize.disabled") {
		t.Fatalf("disabled log = %q, want event content_search_index_finalize.disabled", logs.String())
	}
}

// TestRunWiresTheContentSearchIndexFinalizeIntoTheShutdownOrder pins the
// wiring the helper tests cannot reach (#9964): run must start the finalizer,
// and the shutdown defer that begins with stop() must wait for it, so it stops
// before the deferred database close (registered earlier, so run later).
func TestRunWiresTheContentSearchIndexFinalizeIntoTheShutdownOrder(t *testing.T) {
	t.Parallel()

	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller() failed")
	}
	source, err := os.ReadFile(filepath.Join(filepath.Dir(filename), "run.go"))
	if err != nil {
		t.Fatal(err)
	}
	body, ok := extractFuncBody(string(source), "func Run(")
	if !ok {
		t.Fatal("func run( not found in run.go")
	}
	startAt := strings.Index(body, "maintenance.StartContentSearchIndexFinalize(")
	if startAt == -1 {
		t.Fatal("run does not call maintenance.StartContentSearchIndexFinalize(: the content search index finalizer is never started")
	}
	if dbClose := strings.Index(body, "defer func() { _ = db.Close() }()"); dbClose == -1 || dbClose > startAt {
		t.Fatal("the database close defer must be registered before the finalizer starts, so it runs after the finalizer stops")
	}
	const deferHead = "defer func() {\n\t\tstop()\n"
	start := strings.Index(body, deferHead)
	if start == -1 {
		t.Fatalf("run has no shutdown defer that begins with stop():\n%s", deferHead)
	}
	block := body[start:]
	if end := strings.Index(block, "\n\t}()"); end != -1 {
		block = block[:end]
	}
	if !strings.Contains(block, "waitContentSearchIndexFinalize()") {
		t.Fatalf("the shutdown defer does not call waitContentSearchIndexFinalize() after stop():\n%s", block)
	}
}
