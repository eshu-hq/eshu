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

// TestRootRejectsFakeRootWithoutToolsModule pins the go/tools/go.mod
// requirement in isRoot: a directory holding only go/go.mod and specs
// (the layout of a stray parent above a worktree) is not a checkout
// root, even when the working directory is inside it.
func TestRootRejectsFakeRootWithoutToolsModule(t *testing.T) {
	fake := t.TempDir()
	if err := os.MkdirAll(filepath.Join(fake, "go"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(fake, "specs"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fake, "go", "go.mod"), []byte("module example.invalid/fake\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if isRoot(fake) {
		t.Fatalf("isRoot(%q) = true without go/tools/go.mod", fake)
	}
	sub := filepath.Join(fake, "go", "sub")
	if err := os.MkdirAll(sub, 0o750); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	t.Setenv(EnvVar, fake)
	if _, err := Root(); err == nil {
		t.Fatalf("Root() accepted fake root %q without go/tools/go.mod", fake)
	}
	// Completing the marker set makes the same directory a root.
	if err := os.MkdirAll(filepath.Join(fake, "go", "tools"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fake, "go", "tools", "go.mod"), []byte("module example.invalid/fake/tools\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Root()
	if err != nil || got != fake {
		t.Fatalf("Root() = %q, %v; want %q", got, err, fake)
	}
}
