// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reporoot

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRootFindsCheckout(t *testing.T) {
	root, err := Root()
	if err != nil {
		t.Fatalf("Root() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "go", "tools", "go.mod")); err != nil {
		t.Fatalf("Root() = %q missing go/tools/go.mod: %v", root, err)
	}
}

func TestRootHonorsEnvVar(t *testing.T) {
	root, err := Root()
	if err != nil {
		t.Fatalf("Root() error = %v", err)
	}
	t.Setenv(EnvVar, root)
	got, err := Root()
	if err != nil || got != root {
		t.Fatalf("Root() with env = %q, %v; want %q", got, err, root)
	}
	t.Setenv(EnvVar, t.TempDir())
	if _, err := Root(); err == nil {
		t.Fatal("Root() with bogus env succeeded; want error")
	}
}
