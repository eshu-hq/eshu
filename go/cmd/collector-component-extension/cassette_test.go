// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseArgsDefaultLiveAndCassetteValidation(t *testing.T) {
	t.Parallel()

	opts, err := parseArgs(nil)
	if err != nil {
		t.Fatalf("parseArgs(nil) error = %v, want nil", err)
	}
	if opts.mode != launchModeLive || opts.cassetteFile != "" {
		t.Fatalf("parseArgs(nil) = %+v, want live mode with empty cassetteFile", opts)
	}

	opts, err = parseArgs([]string{"-mode=cassette", "-cassette-file=/tmp/demo.json"})
	if err != nil {
		t.Fatalf("parseArgs(cassette) error = %v, want nil", err)
	}
	if opts.mode != launchModeCassette || opts.cassetteFile != "/tmp/demo.json" {
		t.Fatalf("parseArgs(cassette) = %+v, want cassette mode with file", opts)
	}

	if _, err := parseArgs([]string{"-mode=cassette"}); err == nil {
		t.Fatal("parseArgs(cassette without file) = nil, want error")
	}
	if _, err := parseArgs([]string{"-mode=unknown"}); err == nil {
		t.Fatal("parseArgs(unknown mode) = nil, want error")
	}
}

func TestBuildCassetteServiceLoadsValidCassetteAndRejectsMissing(t *testing.T) {
	t.Parallel()

	if _, err := buildCassetteService(nil, filepath.Join(t.TempDir(), "missing.json"), nil, nil, nil); err == nil {
		t.Fatal("buildCassetteService(missing) = nil, want error")
	}

	cassettePath := filepath.Join(t.TempDir(), "demo.json")
	raw := `{"collector":"ci_cd_run","schema_version":"1","scopes":[{"scope_id":"s1","source_system":"ci_cd_run","scope_kind":"ci_cd_run","collector_kind":"ci_cd_run","generation_id":"g1","observed_at":"2026-10-24T00:00:00Z","facts":[]}]}`
	if err := os.WriteFile(cassettePath, []byte(raw), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	svc, err := buildCassetteService(nil, cassettePath, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildCassetteService(valid) error = %v, want nil", err)
	}
	if svc.Source == nil {
		t.Fatal("buildCassetteService(valid) returned nil Source")
	}
}
