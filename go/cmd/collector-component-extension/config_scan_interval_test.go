// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestLoadComponentRuntimeFileIgnoresTopLevelScanInterval pins the #12470
// rollout order: the coordinator reads an activation file's top-level
// scan_interval, and a worker reading the same file ignores the key, so the
// file can gain it before or after the worker image rolls. The config block
// the worker hands the component stays exactly the file's config block.
func TestLoadComponentRuntimeFileIgnoresTopLevelScanInterval(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "activation.yaml")
	raw := `host:
  sourceSystem: aws
  scope:
    id: aws:123456789012:us-east-1:core
    kind: aws
scan_interval: 24h
process:
  command: /usr/local/bin/collector-aws-cloud
config:
  target_scopes:
    - account_id: "123456789012"
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatalf("write activation file: %v", err)
	}
	file, err := loadComponentRuntimeFile(path)
	if err != nil {
		t.Fatalf("loadComponentRuntimeFile() error = %v, want nil", err)
	}
	if file.Host.Scope.ID != "aws:123456789012:us-east-1:core" {
		t.Fatalf("host scope = %q, want the activation host scope", file.Host.Scope.ID)
	}
	if _, ok := file.Config["scan_interval"]; ok {
		t.Fatalf("config block = %v, want no scan_interval: the key is top-level only", file.Config)
	}
	if _, ok := file.Config["target_scopes"]; !ok {
		t.Fatalf("config block = %v, want target_scopes passed through", file.Config)
	}
}
