// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates_test

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

type binaryPermissionJob struct {
	Permissions map[string]string `yaml:"permissions"`
}

type binaryPermissionWorkflow struct {
	Permissions map[string]string              `yaml:"permissions"`
	Jobs        map[string]binaryPermissionJob `yaml:"jobs"`
}

// TestBinaryBuildReusablePermissions checks GitHub's caller permission ceiling
// without giving the ordinary binary build the release job's write token.
func TestBinaryBuildReusablePermissions(t *testing.T) {
	t.Parallel()
	read := func(name string) binaryPermissionWorkflow {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", ".github", "workflows", name))
		if err != nil {
			t.Fatal(err)
		}
		var workflow binaryPermissionWorkflow
		if err := yaml.Unmarshal(raw, &workflow); err != nil {
			t.Fatal(err)
		}
		return workflow
	}
	ci := read("ci.yml")
	if got := ci.Jobs["build"].Permissions["contents"]; got != "read" {
		t.Errorf("binary build contents permission = %q, want explicit read permission", got)
	}
	if got := ci.Jobs["release"].Permissions["contents"]; got != "write" {
		t.Errorf("release job contents permission = %q, want write permission", got)
	}
}
