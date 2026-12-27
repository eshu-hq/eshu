// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fsrepodiscovery

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDiscoverRepositoryIDsSingleGitRepoAtRoot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	mustMkdirAll(t, filepath.Join(root, ".git"))
	mustMkdirAll(t, filepath.Join(root, "nested", ".git"))

	got, err := DiscoverRepositoryIDs(root)
	if err != nil {
		t.Fatalf("DiscoverRepositoryIDs() error = %v", err)
	}
	want := []string{"."}
	if !slices.Equal(got, want) {
		t.Fatalf("DiscoverRepositoryIDs() = %v, want %v", got, want)
	}
}

func TestDiscoverRepositoryIDsMultiRepoWorkspace(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	mustMkdirAll(t, filepath.Join(root, "web", ".git"))
	mustMkdirAll(t, filepath.Join(root, "api", ".git"))

	got, err := DiscoverRepositoryIDs(root)
	if err != nil {
		t.Fatalf("DiscoverRepositoryIDs() error = %v", err)
	}
	want := []string{"api", "web"}
	if !slices.Equal(got, want) {
		t.Fatalf("DiscoverRepositoryIDs() = %v, want %v", got, want)
	}
}

func TestDiscoverRepositoryIDsNestedGitRepos(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, ".envrc"), "layout go\n")
	mustMkdirAll(t, filepath.Join(root, "services", "b", ".git"))
	mustMkdirAll(t, filepath.Join(root, "services", "a", ".git"))

	got, err := DiscoverRepositoryIDs(root)
	if err != nil {
		t.Fatalf("DiscoverRepositoryIDs() error = %v", err)
	}
	want := []string{"services/a", "services/b"}
	if !slices.Equal(got, want) {
		t.Fatalf("DiscoverRepositoryIDs() = %v, want %v", got, want)
	}
}

func TestDiscoverRepositoryIDsWorktreeGitRegularFile(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	wtDir := filepath.Join(root, "worktree-repo")
	mustMkdirAll(t, wtDir)
	mustWriteFile(t, filepath.Join(wtDir, ".git"), "gitdir: /tmp/main/.git/worktrees/wt\n")
	mustWriteFile(t, filepath.Join(wtDir, "main.go"), "package main\n")

	got, err := DiscoverRepositoryIDs(root)
	if err != nil {
		t.Fatalf("DiscoverRepositoryIDs() error = %v", err)
	}
	want := []string{"worktree-repo"}
	if !slices.Equal(got, want) {
		t.Fatalf("DiscoverRepositoryIDs() = %v, want %v", got, want)
	}
}

func TestDiscoverRepositoryIDsSymlinkedGitAndWorkspaceRoot(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	realWorkspace := filepath.Join(base, "real-workspace")
	externalGitDir := filepath.Join(base, "external-git-dir")
	mustMkdirAll(t, externalGitDir)

	repoDir := filepath.Join(realWorkspace, "linked-repo")
	mustMkdirAll(t, repoDir)
	if err := os.Symlink(externalGitDir, filepath.Join(repoDir, ".git")); err != nil {
		t.Fatalf("symlink .git: %v", err)
	}

	workspaceLink := filepath.Join(base, "workspace-link")
	if err := os.Symlink(realWorkspace, workspaceLink); err != nil {
		t.Fatalf("symlink workspace: %v", err)
	}

	got, err := DiscoverRepositoryIDs(workspaceLink)
	if err != nil {
		t.Fatalf("DiscoverRepositoryIDs() error = %v", err)
	}
	want := []string{"linked-repo"}
	if !slices.Equal(got, want) {
		t.Fatalf("DiscoverRepositoryIDs() = %v, want %v", got, want)
	}
}

func TestDiscoverRepositoryIDsSkipsHiddenDotDirectories(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	mustMkdirAll(t, filepath.Join(root, ".hidden", "repo", ".git"))
	mustMkdirAll(t, filepath.Join(root, "platform", ".state", "cache"))
	mustWriteFile(t, filepath.Join(root, "platform", ".state", "cache", "data.json"), "{}\n")
	mustMkdirAll(t, filepath.Join(root, "platform", "service-a", ".git"))

	got, err := DiscoverRepositoryIDs(root)
	if err != nil {
		t.Fatalf("DiscoverRepositoryIDs() error = %v", err)
	}
	want := []string{"platform/service-a"}
	if !slices.Equal(got, want) {
		t.Fatalf("DiscoverRepositoryIDs() = %v, want %v", got, want)
	}
}

func TestDiscoverRepositoryIDsGitBackedChildPriorityOverEnclosingVisibleFiles(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	// Enclosing group dir has visible files alongside git-backed children:
	// git-backed children take priority over collapsing the group dir.
	mustWriteFile(t, filepath.Join(root, "README.md"), "# workspace\n")
	mustMkdirAll(t, filepath.Join(root, "platform", "gitops", ".git"))
	mustWriteFile(t, filepath.Join(root, "platform", "README.md"), "# platform\n")
	// Sibling non-git directory with a visible file is still traversed as a
	// leaf repository root, while the git-backed child prevents the root from
	// collapsing into ".".
	mustMkdirAll(t, filepath.Join(root, "scratch"))
	mustWriteFile(t, filepath.Join(root, "scratch", "notes.txt"), "hello\n")

	got, err := DiscoverRepositoryIDs(root)
	if err != nil {
		t.Fatalf("DiscoverRepositoryIDs() error = %v", err)
	}
	want := []string{"platform/gitops", "scratch"}
	if !slices.Equal(got, want) {
		t.Fatalf("DiscoverRepositoryIDs() = %v, want %v", got, want)
	}
}

func TestDiscoverRepositoryIDsNonGitFileBearingRootFallsBackToDot(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, "main.go"), "package main\n")
	mustMkdirAll(t, filepath.Join(root, "pkg", "util"))
	mustWriteFile(t, filepath.Join(root, "pkg", "util", "util.go"), "package util\n")

	got, err := DiscoverRepositoryIDs(root)
	if err != nil {
		t.Fatalf("DiscoverRepositoryIDs() error = %v", err)
	}
	want := []string{"."}
	if !slices.Equal(got, want) {
		t.Fatalf("DiscoverRepositoryIDs() = %v, want %v", got, want)
	}
}

func TestDiscoverRepositoryIDsEmptyDirectoryAndEmptyNonGitSubdirs(t *testing.T) {
	t.Parallel()

	t.Run("empty root", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		got, err := DiscoverRepositoryIDs(root)
		if err != nil {
			t.Fatalf("DiscoverRepositoryIDs() error = %v", err)
		}
		want := []string{"."}
		if !slices.Equal(got, want) {
			t.Fatalf("DiscoverRepositoryIDs() = %v, want %v", got, want)
		}
	})

	t.Run("only empty non-git subdirs", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		mustMkdirAll(t, filepath.Join(root, "sub-b"))
		mustMkdirAll(t, filepath.Join(root, "sub-a"))
		got, err := DiscoverRepositoryIDs(root)
		if err != nil {
			t.Fatalf("DiscoverRepositoryIDs() error = %v", err)
		}
		want := []string{"sub-a", "sub-b"}
		if !slices.Equal(got, want) {
			t.Fatalf("DiscoverRepositoryIDs() = %v, want %v", got, want)
		}
	})
}

func TestDiscoverRepositoryIDsErrors(t *testing.T) {
	t.Parallel()

	t.Run("missing root", func(t *testing.T) {
		t.Parallel()
		missing := filepath.Join(t.TempDir(), "does-not-exist")
		_, err := DiscoverRepositoryIDs(missing)
		if err == nil {
			t.Fatal("DiscoverRepositoryIDs(missing) error = nil, want error")
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("DiscoverRepositoryIDs(missing) error = %v, want os.ErrNotExist", err)
		}
	})

	t.Run("regular file root", func(t *testing.T) {
		t.Parallel()
		filePath := filepath.Join(t.TempDir(), "README.md")
		mustWriteFile(t, filePath, "not a dir\n")
		_, err := DiscoverRepositoryIDs(filePath)
		if err == nil {
			t.Fatal("DiscoverRepositoryIDs(file) error = nil, want error")
		}
		if !strings.Contains(err.Error(), "is not a directory") {
			t.Fatalf("DiscoverRepositoryIDs(file) error = %v, want 'is not a directory'", err)
		}
	})
}

func TestHasGitMarker(t *testing.T) {
	t.Parallel()

	base := t.TempDir()

	dirRepo := filepath.Join(base, "dir-repo")
	mustMkdirAll(t, filepath.Join(dirRepo, ".git"))
	if !HasGitMarker(dirRepo) {
		t.Error("HasGitMarker(dir .git) = false, want true")
	}

	fileRepo := filepath.Join(base, "file-repo")
	mustMkdirAll(t, fileRepo)
	mustWriteFile(t, filepath.Join(fileRepo, ".git"), "gitdir: /tmp/git\n")
	if !HasGitMarker(fileRepo) {
		t.Error("HasGitMarker(file .git) = false, want true")
	}

	symlinkRepo := filepath.Join(base, "symlink-repo")
	mustMkdirAll(t, symlinkRepo)
	if err := os.Symlink(filepath.Join(dirRepo, ".git"), filepath.Join(symlinkRepo, ".git")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if !HasGitMarker(symlinkRepo) {
		t.Error("HasGitMarker(symlink .git) = false, want true")
	}

	brokenRepo := filepath.Join(base, "broken-symlink-repo")
	mustMkdirAll(t, brokenRepo)
	if err := os.Symlink(filepath.Join(base, "missing-target"), filepath.Join(brokenRepo, ".git")); err != nil {
		t.Fatalf("broken symlink: %v", err)
	}
	if HasGitMarker(brokenRepo) {
		t.Error("HasGitMarker(broken symlink .git) = true, want false")
	}

	plainDir := filepath.Join(base, "plain-dir")
	mustMkdirAll(t, plainDir)
	if HasGitMarker(plainDir) {
		t.Error("HasGitMarker(no .git) = true, want false")
	}
}

func mustMkdirAll(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
