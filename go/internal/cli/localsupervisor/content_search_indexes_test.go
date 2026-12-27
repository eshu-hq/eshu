// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localsupervisor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
)

func TestLocalContentSearchIndexesReadyRequiresExpectedProjectors(t *testing.T) {
	state := localContentSearchIndexDrainState{
		TotalWork:                9,
		OpenWork:                 0,
		CompletedProjectorWork:   1,
		OpenSharedProjectionWork: 0,
	}

	if localContentSearchIndexesReadyFromState(state, 2) {
		t.Fatal("ready = true with only one completed projector, want false")
	}

	state.CompletedProjectorWork = 2
	if !localContentSearchIndexesReadyFromState(state, 2) {
		t.Fatal("ready = false after expected projectors completed, want true")
	}
}

func TestLocalContentSearchIndexesReadyStillRequiresCleanDrain(t *testing.T) {
	state := localContentSearchIndexDrainState{
		TotalWork:                9,
		OpenWork:                 1,
		CompletedProjectorWork:   2,
		OpenSharedProjectionWork: 0,
	}
	if localContentSearchIndexesReadyFromState(state, 2) {
		t.Fatal("ready = true with open work, want false")
	}

	state.OpenWork = 0
	state.OpenSharedProjectionWork = 1
	if localContentSearchIndexesReadyFromState(state, 2) {
		t.Fatal("ready = true with open shared projection work, want false")
	}

	state.OpenSharedProjectionWork = 0
	state.TotalWork = 0
	if localContentSearchIndexesReadyFromState(state, 2) {
		t.Fatal("ready = true with no queue evidence, want false")
	}
}

func TestLocalContentSearchIndexExpectedProjectorsUsesFilesystemDiscovery(t *testing.T) {
	originalDiscover := localContentSearchDiscoverRepos
	t.Cleanup(func() {
		localContentSearchDiscoverRepos = originalDiscover
	})

	localContentSearchDiscoverRepos = func(root string) ([]string, error) {
		if root != "/workspace" {
			t.Fatalf("root = %q, want /workspace", root)
		}
		return []string{"api", "web"}, nil
	}

	got, err := localContentSearchIndexExpectedProjectors("/workspace")
	if err != nil {
		t.Fatalf("localContentSearchIndexExpectedProjectors() error = %v, want nil", err)
	}
	if got != 2 {
		t.Fatalf("localContentSearchIndexExpectedProjectors() = %d, want 2", got)
	}
}

func TestLocalContentSearchIndexDrainQueryUsesOutstandingStatuses(t *testing.T) {
	t.Parallel()

	probe := "IN (" + queuestore.OutstandingStatusesSQL + ")"
	if !strings.Contains(localContentSearchIndexDrainQuery, probe) {
		t.Fatalf("localContentSearchIndexDrainQuery %q does not contain %q", localContentSearchIndexDrainQuery, probe)
	}
	if strings.Contains(localContentSearchIndexDrainQuery, "status <> 'succeeded'") {
		t.Fatalf("localContentSearchIndexDrainQuery %q still excludes by non-succeeded status", localContentSearchIndexDrainQuery)
	}
}

func TestLocalContentSearchIndexExpectedProjectorsDiscoversRealWorkspace(t *testing.T) {
	t.Parallel()

	workspace := t.TempDir()
	for _, repo := range []string{"service-a", "service-b"} {
		if err := os.MkdirAll(filepath.Join(workspace, repo, ".git"), 0o750); err != nil {
			t.Fatalf("mkdir %s: %v", repo, err)
		}
	}
	got, err := localContentSearchIndexExpectedProjectors(workspace)
	if err != nil {
		t.Fatalf("localContentSearchIndexExpectedProjectors() error = %v", err)
	}
	if got != 2 {
		t.Fatalf("localContentSearchIndexExpectedProjectors() = %d, want 2", got)
	}
}

func TestLocalContentSearchIndexExpectedProjectorsParityCases(t *testing.T) {
	t.Parallel()

	t.Run("multi-repo with worktree and hidden dir exclusion", func(t *testing.T) {
		t.Parallel()
		workspace := t.TempDir()
		if err := os.MkdirAll(filepath.Join(workspace, "api", ".git"), 0o750); err != nil {
			t.Fatalf("mkdir api/.git: %v", err)
		}
		wtDir := filepath.Join(workspace, "web-wt")
		if err := os.MkdirAll(wtDir, 0o750); err != nil {
			t.Fatalf("mkdir web-wt: %v", err)
		}
		if err := os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: /tmp/web/.git/worktrees/wt\n"), 0o600); err != nil {
			t.Fatalf("write web-wt/.git: %v", err)
		}
		if err := os.MkdirAll(filepath.Join(workspace, ".hidden", "ignored", ".git"), 0o750); err != nil {
			t.Fatalf("mkdir .hidden/ignored/.git: %v", err)
		}

		got, err := localContentSearchIndexExpectedProjectors(workspace)
		if err != nil {
			t.Fatalf("localContentSearchIndexExpectedProjectors() error = %v", err)
		}
		if got != 2 {
			t.Fatalf("localContentSearchIndexExpectedProjectors() = %d, want 2", got)
		}
	})

	t.Run("single non-git file-bearing repo fallback", func(t *testing.T) {
		t.Parallel()
		workspace := t.TempDir()
		if err := os.WriteFile(filepath.Join(workspace, "main.go"), []byte("package main\n"), 0o600); err != nil {
			t.Fatalf("write main.go: %v", err)
		}
		if err := os.MkdirAll(filepath.Join(workspace, "pkg", "sub"), 0o750); err != nil {
			t.Fatalf("mkdir pkg/sub: %v", err)
		}

		got, err := localContentSearchIndexExpectedProjectors(workspace)
		if err != nil {
			t.Fatalf("localContentSearchIndexExpectedProjectors() error = %v", err)
		}
		if got != 1 {
			t.Fatalf("localContentSearchIndexExpectedProjectors() = %d, want 1", got)
		}
	})

	t.Run("single git repo at root", func(t *testing.T) {
		t.Parallel()
		workspace := t.TempDir()
		if err := os.MkdirAll(filepath.Join(workspace, ".git"), 0o750); err != nil {
			t.Fatalf("mkdir .git: %v", err)
		}

		got, err := localContentSearchIndexExpectedProjectors(workspace)
		if err != nil {
			t.Fatalf("localContentSearchIndexExpectedProjectors() error = %v", err)
		}
		if got != 1 {
			t.Fatalf("localContentSearchIndexExpectedProjectors() = %d, want 1", got)
		}
	})
}
