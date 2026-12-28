// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckInternalDocsChecksCLIFlagsAndIgnoresHarnessEnvVars(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	docDir := filepath.Join(root, "testing")
	if err := os.MkdirAll(docDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	doc := strings.Join([]string{
		"Set `ESHU_REMOTE_E2E_CUSTOM_HARNESS_VAR=1`.",
		"```bash",
		"eshu component list --json",
		"```",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(docDir, "harness.md"), []byte(doc), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	known := map[string]map[string]struct{}{
		"component":      {},
		"component/list": {"--json": {}},
	}
	if err := checkInternalDocs(root, known, 0, 1); err != nil {
		t.Fatalf("checkInternalDocs() error = %v, want nil", err)
	}
}

func TestCheckInternalDocsRejectsUnknownCLIFlag(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	doc := "```bash\neshu component list --unknown-internal-flag\n```\n"
	if err := os.WriteFile(filepath.Join(root, "guide.md"), []byte(doc), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	known := map[string]map[string]struct{}{
		"component":      {},
		"component/list": {"--json": {}},
	}
	err := checkInternalDocs(root, known, 0, 1)
	if err == nil {
		t.Fatal("checkInternalDocs() error = nil, want error for unknown flag")
	}
	if !strings.Contains(err.Error(), "internal documentation CLI reference") {
		t.Fatalf("checkInternalDocs() error = %q, want internal CLI diagnostic", err.Error())
	}
}

func TestCheckInternalDocsEnforcesCoveragePins(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "empty.md"), []byte("# Empty\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	known := map[string]map[string]struct{}{}
	if err := checkInternalDocs(root, known, 0, 1); err == nil {
		t.Fatal("checkInternalDocs() error = nil, want coverage floor failure")
	}
}
