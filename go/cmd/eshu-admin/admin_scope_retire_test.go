// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminScopeRetireDefaultsToDryRun(t *testing.T) {
	var body map[string]any
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"dry_run","dry_run":true,"previews":[]}`))
	}))
	defer server.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ESHU_SERVICE_URL", server.URL)

	cmd := newAdminScopeRetireCmd()
	if err := cmd.ParseFlags([]string{"--scope", "aws-account:123456789012"}); err != nil {
		t.Fatalf("ParseFlags() error = %v", err)
	}
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	if err := runAdminScopeRetire(cmd, nil); err != nil {
		t.Fatalf("runAdminScopeRetire() error = %v", err)
	}
	if path != "/api/v0/admin/scope-retirements" {
		t.Fatalf("path = %q, want /api/v0/admin/scope-retirements", path)
	}
	if dryRun, ok := body["dry_run"].(bool); !ok || !dryRun {
		t.Fatalf("dry_run = %v, want true", body["dry_run"])
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty on dry-run", stderr.String())
	}
}

func TestAdminScopeRetireExecutePrintsGeneratedKeyAndConfirm(t *testing.T) {
	var body map[string]any
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"status":"accepted","retirements":[]}`))
	}))
	defer server.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ESHU_SERVICE_URL", server.URL)

	cmd := newAdminScopeRetireCmd()
	if err := cmd.ParseFlags([]string{
		"--scope", "aws-account:123456789012",
		"--reason", "decommissioned account",
		"--dry-run=false",
		"--confirm",
	}); err != nil {
		t.Fatalf("ParseFlags() error = %v", err)
	}
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	if err := runAdminScopeRetire(cmd, nil); err != nil {
		t.Fatalf("runAdminScopeRetire() error = %v", err)
	}
	if path != "/api/v0/admin/scope-retirements" {
		t.Fatalf("path = %q, want /api/v0/admin/scope-retirements", path)
	}
	if dryRun, ok := body["dry_run"].(bool); !ok || dryRun {
		t.Fatalf("dry_run = %v, want false", body["dry_run"])
	}
	posted, ok := body["idempotency_key"].(string)
	if !ok || !strings.HasPrefix(posted, "cli-retire-") {
		t.Fatalf("posted idempotency_key = %v, want cli-retire- prefix", body["idempotency_key"])
	}
	if !strings.Contains(stderr.String(), posted) {
		t.Fatalf("stderr = %q, want it to print generated key %q", stderr.String(), posted)
	}
	confirmIDs, ok := body["confirm_scope_ids"].([]any)
	if !ok || len(confirmIDs) != 1 || confirmIDs[0] != "aws-account:123456789012" {
		t.Fatalf("confirm_scope_ids = %#v, want [aws-account:123456789012]", body["confirm_scope_ids"])
	}
}

func TestAdminScopeRetireStatusCallsStatusRoute(t *testing.T) {
	var gotMethod, gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"retirement_id":"sr_123","scope_id":"aws-account:123456789012","state":"pending","phase":"fenced"}`))
	}))
	defer server.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ESHU_SERVICE_URL", server.URL)

	cmd := newAdminScopeRetireStatusCmd()
	if err := cmd.ParseFlags([]string{"--id", "sr_123"}); err != nil {
		t.Fatalf("ParseFlags() error = %v", err)
	}
	if err := runAdminScopeRetireStatus(cmd, nil); err != nil {
		t.Fatalf("runAdminScopeRetireStatus() error = %v", err)
	}
	if gotMethod != http.MethodGet || gotPath != "/api/v0/admin/scope-retirements/sr_123" {
		t.Fatalf("request = %s %s, want GET /api/v0/admin/scope-retirements/sr_123", gotMethod, gotPath)
	}
}
