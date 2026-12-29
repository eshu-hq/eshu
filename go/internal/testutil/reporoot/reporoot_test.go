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
	if got := MustRoot(t); got != root {
		t.Fatalf("MustRoot() = %q, want %q", got, root)
	}
	if got, want := Join(t, "go", "go.mod"), filepath.Join(root, "go", "go.mod"); got != want {
		t.Fatalf("Join() = %q, want %q", got, want)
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

func TestRootFailsOutsideCheckoutWithoutEnv(t *testing.T) {
	isolated := t.TempDir()
	t.Setenv(EnvVar, "")
	t.Chdir(isolated)
	if got, err := Root(); err == nil {
		t.Fatalf("Root() outside checkout = %q, want error (must not fall back to runtime.Caller)", got)
	}
}

func TestRootMarkerRules(t *testing.T) {
	t.Run("rejects missing go/tools/go.mod", func(t *testing.T) {
		fake := t.TempDir()
		mustMkdir(t, filepath.Join(fake, "go"))
		mustMkdir(t, filepath.Join(fake, "specs"))
		mustWrite(t, filepath.Join(fake, "go", "go.mod"), "module example.invalid/fake\n")

		if isRoot(fake) {
			t.Fatalf("isRoot(%q) = true without go/tools/go.mod", fake)
		}
		t.Setenv(EnvVar, fake)
		if _, err := Root(); err == nil {
			t.Fatalf("Root() accepted %q without go/tools/go.mod", fake)
		}

		mustMkdir(t, filepath.Join(fake, "go", "tools"))
		mustWrite(t, filepath.Join(fake, "go", "tools", "go.mod"), "module example.invalid/fake/tools\n")
		got, err := Root()
		if err != nil || got != fake {
			t.Fatalf("Root() = %q, %v; want %q", got, err, fake)
		}
	})

	t.Run("accepts .git file worktree layout via cwd walk-up", func(t *testing.T) {
		fake := t.TempDir()
		mustMkdir(t, filepath.Join(fake, "go", "tools"))
		mustWrite(t, filepath.Join(fake, "go", "go.mod"), "module example.invalid/fake\n")
		mustWrite(t, filepath.Join(fake, "go", "tools", "go.mod"), "module example.invalid/fake/tools\n")
		mustWrite(t, filepath.Join(fake, ".git"), "gitdir: /tmp/worktree\n")

		nested := filepath.Join(fake, "go", "internal", "sub")
		mustMkdir(t, nested)
		t.Setenv(EnvVar, "")
		t.Chdir(nested)
		got, err := Root()
		if err != nil || got != fake {
			t.Fatalf("Root() from nested dir = %q, %v; want %q", got, err, fake)
		}
	})

	t.Run("rejects specs file when .git absent", func(t *testing.T) {
		fake := t.TempDir()
		mustMkdir(t, filepath.Join(fake, "go", "tools"))
		mustWrite(t, filepath.Join(fake, "go", "go.mod"), "module example.invalid/fake\n")
		mustWrite(t, filepath.Join(fake, "go", "tools", "go.mod"), "module example.invalid/fake/tools\n")
		mustWrite(t, filepath.Join(fake, "specs"), "not a directory\n")

		if isRoot(fake) {
			t.Fatalf("isRoot(%q) = true with regular file specs and no .git", fake)
		}
	})
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o750); err != nil {
		t.Fatalf("mkdir %q: %v", path, err)
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %q: %v", path, err)
	}
}
