// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/tfstate"
)

type recordedHCLFixture struct {
	SourceFile   string         `json:"source_file"`
	SourceSHA256 string         `json:"source_sha256"`
	Payload      map[string]any `json:"payload"`
}

const backendConfigLocalFixtureHCL = `terraform {
  required_version = ">= 1.5.0"
  backend "local" {}
}

resource "aws_instance" "local_backend_demo" {
  ami = "ami-0localbackend000001"
}
`

// TestEvaluateBackendConfigLocalBackendThroughRealParser closes a gap the
// hand-built-row tests in backend_config_local_test.go cannot see: those
// tests construct a `backend` row map directly, matching the SHAPE the real
// HCL parser is documented to emit, but never exercise the real parser
// output itself. backendConfigLocalCandidate's correctness depends on
// terraform_backend's row["path"] genuinely being an absolute path
// (backendFileDirRelativeToRepo rejects anything else) -- this test proves
// that end to end using a real satellite-recorded HCL fixture verified by
// sha256 against backendConfigLocalFixtureHCL, with {{REPO_ROOT}} substituted
// to the real temp repo root and fed straight into EvaluateBackendConfig
// (issue #5594).
func TestEvaluateBackendConfigLocalBackendThroughRealParser(t *testing.T) {
	t.Parallel()

	recordedPath := filepath.Join("testdata", "backend_config_local_main.recorded.json")
	recordedBytes, err := os.ReadFile(recordedPath)
	if err != nil {
		t.Fatalf("read %s: %v", recordedPath, err)
	}
	var fixture recordedHCLFixture
	if err := json.Unmarshal(recordedBytes, &fixture); err != nil {
		t.Fatalf("unmarshal %s: %v", recordedPath, err)
	}
	sum := sha256.Sum256([]byte(backendConfigLocalFixtureHCL))
	if got := hex.EncodeToString(sum[:]); got != fixture.SourceSHA256 {
		t.Fatalf("backendConfigLocalFixtureHCL sha256 = %s, recorded = %s; re-record with eshu-collector-git-satellite record -file", got, fixture.SourceSHA256)
	}

	repoLocalPath, err := filepath.Abs(t.TempDir())
	if err != nil {
		t.Fatalf("filepath.Abs: %v", err)
	}

	rawBackends, _ := fixture.Payload["terraform_backends"].([]any)
	backends := make([]map[string]any, 0, len(rawBackends))
	for _, item := range rawBackends {
		row, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("terraform_backends entry = %T, want map[string]any", item)
		}
		if p, ok := row["path"].(string); ok {
			row["path"] = filepath.FromSlash(strings.ReplaceAll(p, "{{REPO_ROOT}}", filepath.ToSlash(repoLocalPath)))
		}
		backends = append(backends, row)
	}
	if len(backends) != 1 {
		t.Fatalf("terraform_backends rows = %d, want 1: %#v", len(backends), fixture.Payload)
	}
	if !filepath.IsAbs(backends[0]["path"].(string)) {
		t.Fatalf(`row["path"] = %q, want an absolute path`, backends[0]["path"])
	}
	if _, present := backends[0]["state_path"]; present {
		t.Fatalf(`row["state_path"] present for a bare backend block: %#v`, backends[0])
	}

	result := tfstate.EvaluateBackendConfig("terraform_local_backend_demo", tfstate.BackendConfigContext{
		Backends:      backends,
		RepoLocalPath: repoLocalPath,
	})
	if len(result.Warnings) != 0 {
		t.Fatalf("Warnings = %#v, want none", result.Warnings)
	}
	if len(result.Candidates) != 1 {
		t.Fatalf("Candidates = %d, want 1", len(result.Candidates))
	}

	got := result.Candidates[0]
	wantLocator := filepath.Join(repoLocalPath, "terraform.tfstate")
	if got.State.Locator != wantLocator {
		t.Fatalf("Locator = %q, want %q", got.State.Locator, wantLocator)
	}
	if got.State.BackendKind != tfstate.BackendLocal {
		t.Fatalf("BackendKind = %q, want %q", got.State.BackendKind, tfstate.BackendLocal)
	}
	if !got.LocatorDefaulted {
		t.Fatal("LocatorDefaulted = false, want true for a bare `backend \"local\" {}` block")
	}

	// This locator is exactly what golden-corpus-gate's own
	// -print-local-backend-scope-id mode (go/tools/cmd/golden-corpus-gate/local_backend_scope_id.go)
	// must reproduce for the live gate's config-side/state-side join to
	// agree; TestComputeLocalBackendScopeIDMatchesScopeLocatorHash cross-checks
	// that duplicated formula against tfstate.ScopeLocatorHash
	// directly, so this test does not repeat that check.
}
