// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package model

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestRepositoryRelativePathNonexistentFileUnderSymlinkedRoot proves both
// sides of the relative path share one spelling when the file does not
// exist on disk (#8077). The repository root exists, so it resolves through
// symlinks; a deleted file under a symlinked checkout directory must resolve
// its longest existing parent the same way instead of keeping the
// symlink spelling, which made Rel return ../ segments (macOS
// /var -> /private/var shape from #7998, reproduced here on every OS with
// an explicit symlink).
func TestRepositoryRelativePathNonexistentFileUnderSymlinkedRoot(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve temp root: %v", err)
	}
	realDir := filepath.Join(base, "real")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatalf("mkdir real dir: %v", err)
	}
	linkedDir := filepath.Join(base, "link")
	if err := os.Symlink(realDir, linkedDir); err != nil {
		t.Fatalf("symlink checkout: %v", err)
	}

	mustWriteFile(t, realDir, "present.py")

	tests := []struct {
		name     string
		repoPath string
		filePath string
		want     string
	}{
		{
			name:     "missing file under symlinked root",
			repoPath: linkedDir,
			filePath: filepath.Join(linkedDir, "app.py"),
			want:     "app.py",
		},
		{
			name:     "missing file in missing subdirectory under symlinked root",
			repoPath: linkedDir,
			filePath: filepath.Join(linkedDir, "sub", "missing.go"),
			want:     "sub/missing.go",
		},
		{
			name:     "existing file reached through symlinked root",
			repoPath: linkedDir,
			filePath: filepath.Join(linkedDir, "present.py"),
			want:     "present.py",
		},
		{
			name:     "missing file without symlink",
			repoPath: realDir,
			filePath: filepath.Join(realDir, "app.py"),
			want:     "app.py",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got := RepositoryRelativePath(test.repoPath, test.filePath)
			if got != test.want {
				t.Fatalf("RepositoryRelativePath = %q, want %q", got, test.want)
			}
			if slices.Contains(strings.Split(got, "/"), "..") {
				t.Fatalf("RepositoryRelativePath = %q, want no ../ segment", got)
			}
		})
	}
}

// TestRepositoryRelativePathPreservesInRepoSymlink proves that an admitted
// in-repo file symlink keeps its own repository-relative path instead of being
// dereferenced onto its target (#11829), both when repoPath and filePath share
// a root spelling and when they cross a symlinked checkout root (#7998).
func TestRepositoryRelativePathPreservesInRepoSymlink(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve temp root: %v", err)
	}
	realDir := filepath.Join(base, "real")
	sharedDir := filepath.Join(realDir, "shared")
	envADir := filepath.Join(realDir, "environments", "env-a")
	for _, dir := range []string{sharedDir, envADir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	mustWriteFile(t, sharedDir, "resources.tf")
	mustWriteFile(t, realDir, "present.py")
	if err := os.Symlink(filepath.Join("..", "..", "shared", "resources.tf"), filepath.Join(envADir, "resources.tf")); err != nil {
		t.Fatalf("symlink env-a/resources.tf: %v", err)
	}
	if err := os.Symlink(filepath.Join("shared", "resources.tf"), filepath.Join(realDir, "root-link.tf")); err != nil {
		t.Fatalf("symlink root-link.tf: %v", err)
	}
	linkedDir := filepath.Join(base, "link")
	if err := os.Symlink(realDir, linkedDir); err != nil {
		t.Fatalf("symlink checkout: %v", err)
	}
	linkedDir2 := filepath.Join(base, "link-two")
	if err := os.Symlink(realDir, linkedDir2); err != nil {
		t.Fatalf("symlink second checkout: %v", err)
	}

	tests := []struct {
		name     string
		repoPath string
		filePath string
		want     string
	}{
		{
			name:     "direct root with in-repo file symlink",
			repoPath: realDir,
			filePath: filepath.Join(realDir, "environments", "env-a", "resources.tf"),
			want:     "environments/env-a/resources.tf",
		},
		{
			name:     "symlinked root with in-repo file symlink",
			repoPath: linkedDir,
			filePath: filepath.Join(linkedDir, "environments", "env-a", "resources.tf"),
			want:     "environments/env-a/resources.tf",
		},
		{
			name:     "direct repo root with symlinked-root in-repo file symlink",
			repoPath: realDir,
			filePath: filepath.Join(linkedDir, "environments", "env-a", "resources.tf"),
			want:     "environments/env-a/resources.tf",
		},
		{
			name:     "symlinked repo root with direct-root in-repo file symlink",
			repoPath: linkedDir,
			filePath: filepath.Join(realDir, "environments", "env-a", "resources.tf"),
			want:     "environments/env-a/resources.tf",
		},
		{
			name:     "symlinked repo root with direct-root regular file",
			repoPath: linkedDir,
			filePath: filepath.Join(realDir, "present.py"),
			want:     "present.py",
		},
		{
			name:     "two distinct symlinked roots with in-repo file symlink",
			repoPath: linkedDir,
			filePath: filepath.Join(linkedDir2, "environments", "env-a", "resources.tf"),
			want:     "environments/env-a/resources.tf",
		},
		{
			name:     "root-level in-repo symlink under mixed direct-repo and linked-file root",
			repoPath: realDir,
			filePath: filepath.Join(linkedDir, "root-link.tf"),
			want:     "root-link.tf",
		},
		{
			name:     "root-level in-repo symlink under mixed linked-repo and direct-file root",
			repoPath: linkedDir,
			filePath: filepath.Join(realDir, "root-link.tf"),
			want:     "root-link.tf",
		},
		{
			name:     "nonexistent file under mixed direct-repo and linked-file root",
			repoPath: realDir,
			filePath: filepath.Join(linkedDir, "sub", "missing.go"),
			want:     "sub/missing.go",
		},
		{
			name:     "nonexistent file under mixed linked-repo and direct-file root",
			repoPath: linkedDir,
			filePath: filepath.Join(realDir, "sub", "missing.go"),
			want:     "sub/missing.go",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got := RepositoryRelativePath(test.repoPath, test.filePath)
			if got != test.want {
				t.Fatalf("RepositoryRelativePath(%q, %q) = %q, want %q", test.repoPath, test.filePath, got, test.want)
			}
			if slices.Contains(strings.Split(got, "/"), "..") {
				t.Fatalf("RepositoryRelativePath = %q, want no ../ segment", got)
			}
		})
	}
}

func mustWriteFile(t *testing.T, dir string, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("x\n"), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}
