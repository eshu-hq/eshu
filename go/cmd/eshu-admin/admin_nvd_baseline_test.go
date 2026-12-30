// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAdminNVDBaselineCommandsWired(t *testing.T) {
	t.Parallel()
	lockCommandTree(t)

	var (
		gotMethod string
		gotPath   string
		gotQuery  string
		gotBody   map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotBody = nil
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer srv.Close()

	// Verify command tree registration under `eshu-admin nvd-baseline` (hidden `admin` alias).
	nvdCmd, _, err := adminCmd.Find([]string{"nvd-baseline"})
	if err != nil || nvdCmd == nil || nvdCmd.Name() != "nvd-baseline" {
		t.Fatalf("adminCmd.Find(nvd-baseline) = (%v, %v), want nvd-baseline", nvdCmd, err)
	}
	for _, sub := range []string{"pause", "resume", "status"} {
		found, _, err := nvdCmd.Find([]string{sub})
		if err != nil || found == nil || found.Name() != sub {
			t.Fatalf("nvd-baseline missing subcommand %q: (%v, %v)", sub, found, err)
		}
	}

	// Execute pause command against stub server.
	pauseCmd := newAdminNVDBaselinePauseCmd()
	pauseCmd.SetArgs([]string{
		"--service-url", srv.URL,
		"--api-key", "test-key",
		"--run-id", "run-1",
		"--reason", "soak pause",
		"--actor", "oncall-alice",
	})
	if err := pauseCmd.Execute(); err != nil {
		t.Fatalf("pauseCmd.Execute() error = %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/api/v0/admin/nvd-baseline/pause" {
		t.Fatalf("pause request = %s %s", gotMethod, gotPath)
	}
	if gotBody["baseline_run_id"] != "run-1" || gotBody["reason"] != "soak pause" || gotBody["actor"] != "oncall-alice" {
		t.Fatalf("pause body = %v", gotBody)
	}

	// Execute resume command against stub server.
	resumeCmd := newAdminNVDBaselineResumeCmd()
	resumeCmd.SetArgs([]string{
		"--service-url", srv.URL,
		"--api-key", "test-key",
		"--run-id", "run-1",
		"--reason", "recovered",
		"--actor", "oncall-bob",
	})
	if err := resumeCmd.Execute(); err != nil {
		t.Fatalf("resumeCmd.Execute() error = %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/api/v0/admin/nvd-baseline/resume" {
		t.Fatalf("resume request = %s %s", gotMethod, gotPath)
	}
	if gotBody["baseline_run_id"] != "run-1" || gotBody["reason"] != "recovered" || gotBody["actor"] != "oncall-bob" {
		t.Fatalf("resume body = %v", gotBody)
	}

	// Execute status command against stub server.
	statusCmd := newAdminNVDBaselineStatusCmd()
	statusCmd.SetArgs([]string{
		"--service-url", srv.URL,
		"--api-key", "test-key",
		"--run-id", "run-1",
	})
	if err := statusCmd.Execute(); err != nil {
		t.Fatalf("statusCmd.Execute() error = %v", err)
	}
	if gotMethod != http.MethodGet || gotPath != "/api/v0/admin/nvd-baseline/status" || gotQuery != "baseline_run_id=run-1" {
		t.Fatalf("status request = %s %s?%s", gotMethod, gotPath, gotQuery)
	}
}
