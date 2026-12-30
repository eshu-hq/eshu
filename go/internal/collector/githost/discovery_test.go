// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	fsrepodiscovery "github.com/eshu-hq/eshu/go/internal/collector/discovery/repo"
)

func TestDiscoverFilesystemRepositoryIDsParityWithFSRepoDiscovery(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		setup   func(t *testing.T) string
		wantErr bool
	}{
		{
			name: "single git repo at root",
			setup: func(t *testing.T) string {
				root := t.TempDir()
				mustMkdirAllDiscovery(t, filepath.Join(root, ".git"))
				return root
			},
		},
		{
			name: "multi-repo workspace",
			setup: func(t *testing.T) string {
				root := t.TempDir()
				mustMkdirAllDiscovery(t, filepath.Join(root, "api", ".git"))
				mustMkdirAllDiscovery(t, filepath.Join(root, "web", ".git"))
				return root
			},
		},
		{
			name: "nested git repos with hidden dirs and worktree file",
			setup: func(t *testing.T) string {
				root := t.TempDir()
				mustMkdirAllDiscovery(t, filepath.Join(root, "services", "a", ".git"))
				wtDir := filepath.Join(root, "services", "b")
				mustMkdirAllDiscovery(t, wtDir)
				mustWriteFileDiscovery(t, filepath.Join(wtDir, ".git"), "gitdir: /tmp/b/.git/worktrees/wt\n")
				mustMkdirAllDiscovery(t, filepath.Join(root, ".hidden", "repo", ".git"))
				return root
			},
		},
		{
			name: "symlinked git marker and workspace root",
			setup: func(t *testing.T) string {
				base := t.TempDir()
				realRoot := filepath.Join(base, "real")
				gitTarget := filepath.Join(base, "git-target")
				mustMkdirAllDiscovery(t, gitTarget)
				repoDir := filepath.Join(realRoot, "linked")
				mustMkdirAllDiscovery(t, repoDir)
				if err := os.Symlink(gitTarget, filepath.Join(repoDir, ".git")); err != nil {
					t.Fatalf("symlink .git: %v", err)
				}
				linkRoot := filepath.Join(base, "link")
				if err := os.Symlink(realRoot, linkRoot); err != nil {
					t.Fatalf("symlink root: %v", err)
				}
				return linkRoot
			},
		},
		{
			name: "git-backed child priority over group visible file",
			setup: func(t *testing.T) string {
				root := t.TempDir()
				mustMkdirAllDiscovery(t, filepath.Join(root, "platform", "service-a", ".git"))
				mustWriteFileDiscovery(t, filepath.Join(root, "platform", "README.md"), "# platform\n")
				return root
			},
		},
		{
			name: "non-git file-bearing root fallback",
			setup: func(t *testing.T) string {
				root := t.TempDir()
				mustWriteFileDiscovery(t, filepath.Join(root, "main.go"), "package main\n")
				return root
			},
		},
		{
			name: "empty root",
			setup: func(t *testing.T) string {
				return t.TempDir()
			},
		},
		{
			name: "only empty non-git subdirs",
			setup: func(t *testing.T) string {
				root := t.TempDir()
				mustMkdirAllDiscovery(t, filepath.Join(root, "alpha"))
				mustMkdirAllDiscovery(t, filepath.Join(root, "beta"))
				return root
			},
		},
		{
			name: "missing root error",
			setup: func(t *testing.T) string {
				return filepath.Join(t.TempDir(), "missing")
			},
			wantErr: true,
		},
		{
			name: "regular file root error",
			setup: func(t *testing.T) string {
				filePath := filepath.Join(t.TempDir(), "not-a-dir")
				mustWriteFileDiscovery(t, filePath, "content\n")
				return filePath
			},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := tc.setup(t)
			gotGithost, errGithost := DiscoverFilesystemRepositoryIDs(root)
			gotFS, errFS := fsrepodiscovery.DiscoverRepositoryIDs(root)
			if tc.wantErr {
				if errGithost == nil || errFS == nil {
					t.Fatalf("want errors from both callers, got githost=%v fs=%v", errGithost, errFS)
				}
				return
			}
			if errGithost != nil {
				t.Fatalf("githost.DiscoverFilesystemRepositoryIDs() error = %v", errGithost)
			}
			if errFS != nil {
				t.Fatalf("fsrepodiscovery.DiscoverRepositoryIDs() error = %v", errFS)
			}
			if !slices.Equal(gotGithost, gotFS) {
				t.Fatalf("parity mismatch: githost=%v vs fsrepodiscovery=%v", gotGithost, gotFS)
			}
		})
	}
}

func mustMkdirAllDiscovery(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
}

func mustWriteFileDiscovery(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
