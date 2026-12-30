// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fsmanifest "github.com/eshu-hq/eshu/go/internal/collector/discovery/manifest"
	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func runHostGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestCumulativeGitDeltaIncrementalAndHalfValve(t *testing.T) {
	t.Parallel()

	repoDir := t.TempDir()
	runHostGit(t, repoDir, "init", "-b", "main")
	for _, name := range []string{"a.go", "b.go", "c.go", "d.go"} {
		if err := os.WriteFile(filepath.Join(repoDir, name), []byte("package p // "+name+"\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	runHostGit(t, repoDir, "add", "-A")
	runHostGit(t, repoDir, "commit", "-m", "base")
	fullSHA := runHostGit(t, repoDir, "rev-parse", "HEAD")

	// D1 edits a.go (1/4 = 25%).
	if err := os.WriteFile(filepath.Join(repoDir, "a.go"), []byte("package p // d1\n"), 0o600); err != nil {
		t.Fatalf("edit a.go: %v", err)
	}
	runHostGit(t, repoDir, "add", "a.go")
	runHostGit(t, repoDir, "commit", "-m", "d1")
	d1SHA := runHostGit(t, repoDir, "rev-parse", "HEAD")

	// D2 edits a.go again (still 1/4 = 25% cumulative) -> incremental diff only has a.go.
	if err := os.WriteFile(filepath.Join(repoDir, "a.go"), []byte("package p // d2\n"), 0o600); err != nil {
		t.Fatalf("edit a.go d2: %v", err)
	}
	runHostGit(t, repoDir, "add", "a.go")
	runHostGit(t, repoDir, "commit", "-m", "d2")
	d2SHA := runHostGit(t, repoDir, "rev-parse", "HEAD")

	cfg := RepoSyncConfig{}
	delta, reason, err := cumulativeGitDelta(context.Background(), cfg, repoDir, "", d1SHA, fullSHA, d2SHA)
	if err != nil {
		t.Fatalf("cumulativeGitDelta(d1->d2) error = %v", err)
	}
	if reason != "" {
		t.Fatalf("cumulativeGitDelta(d1->d2) reason = %q, want empty", reason)
	}
	if len(delta.ChangedFileTargets) != 1 || filepath.Base(delta.ChangedFileTargets[0]) != "a.go" {
		t.Fatalf("d1->d2 changed = %v, want [a.go]", delta.ChangedFileTargets)
	}

	// D3 edits b.go -> active..D3 is 1 file, but cumulative full..D3 is 2/4 = 50% -> half-valve triggers.
	if err := os.WriteFile(filepath.Join(repoDir, "b.go"), []byte("package p // d3\n"), 0o600); err != nil {
		t.Fatalf("edit b.go: %v", err)
	}
	runHostGit(t, repoDir, "add", "b.go")
	runHostGit(t, repoDir, "commit", "-m", "d3")
	d3SHA := runHostGit(t, repoDir, "rev-parse", "HEAD")

	_, valveReason, err := cumulativeGitDelta(context.Background(), cfg, repoDir, "", d2SHA, fullSHA, d3SHA)
	if err != nil {
		t.Fatalf("cumulativeGitDelta(d2->d3) error = %v", err)
	}
	if valveReason != deltaFallbackDeltaExceedsBaseHalf {
		t.Fatalf("cumulativeGitDelta(d2->d3) reason = %q, want %q", valveReason, deltaFallbackDeltaExceedsBaseHalf)
	}
}

func TestUpdateRepositoryWithChainDepthFallsBackAt32(t *testing.T) {
	t.Parallel()

	originDir := t.TempDir()
	runHostGit(t, originDir, "init", "--bare", "-b", "main")

	workDir := t.TempDir()
	runHostGit(t, workDir, "clone", originDir, ".")
	for _, name := range []string{"a.go", "b.go", "c.go", "d.go"} {
		if err := os.WriteFile(filepath.Join(workDir, name), []byte("package p // "+name+"\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	runHostGit(t, workDir, "add", "-A")
	runHostGit(t, workDir, "commit", "-m", "base")
	runHostGit(t, workDir, "push", "-u", "origin", "main")
	baseSHA := runHostGit(t, workDir, "rev-parse", "HEAD")

	cloneDir := t.TempDir()
	runHostGit(t, cloneDir, "clone", originDir, ".")

	// Push 1 new commit on origin.
	if err := os.WriteFile(filepath.Join(workDir, "a.go"), []byte("package p // v2\n"), 0o600); err != nil {
		t.Fatalf("edit a.go: %v", err)
	}
	runHostGit(t, workDir, "add", "a.go")
	runHostGit(t, workDir, "commit", "-m", "v2")
	runHostGit(t, workDir, "push", "origin", "main")

	var fallbackReason string
	updated, delta, _, err := updateRepositoryWithChainDepth(
		context.Background(),
		RepoSyncConfig{CloneDepth: 50},
		cloneDir,
		"",
		nil,
		gitSyncLogEvent{},
		scope.DeltaSyncBaseline{
			ActiveCommitSHA:              baseSHA,
			ActiveIsDelta:                true,
			NewestActivatedFullCommitSHA: baseSHA,
		},
		func(reason string) { fallbackReason = reason },
		"",
		func() (int, error) { return maxDeltaChainDepth, nil },
	)
	if err != nil {
		t.Fatalf("updateRepositoryWithChainDepth() error = %v", err)
	}
	if !updated || !delta.IsEmpty() {
		t.Fatalf("expected full fallback (updated=true, empty delta), got updated=%v delta=%+v", updated, delta)
	}
	if fallbackReason != deltaFallbackDeltaChainDepthExceeded {
		t.Fatalf("fallbackReason = %q, want %q", fallbackReason, deltaFallbackDeltaChainDepthExceeded)
	}
}

func TestGitSourceFilesystemIncrementalOnCommittedAndDeltaFlag(t *testing.T) {
	t.Parallel()

	fsRoot := t.TempDir()
	reposDir := t.TempDir()
	repoSrc := filepath.Join(fsRoot, "demo")
	if err := os.MkdirAll(repoSrc, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	for _, name := range []string{"a.go", "b.go", "c.go", "d.go"} {
		if err := os.WriteFile(filepath.Join(repoSrc, name), []byte("package demo // "+name+"\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	sat := &fakeSatellite{}
	cfg := RepoSyncConfig{
		SourceMode:     "filesystem",
		FilesystemRoot: fsRoot,
		ReposDir:       reposDir,
	}
	selector := &NativeRepositorySelector{
		Config: cfg,
		Now:    func() time.Time { return time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC) },
	}
	source := &GitSource{
		Component:       "collector-git",
		Selector:        selector,
		Satellite:       sat,
		SnapshotOptions: SatelliteOptions{ReposDir: reposDir},
		SnapshotWorkers: 1,
	}

	// Cycle 1: full snapshot; OnCommitted must persist fsmanifest only when called.
	gen1, ok, err := source.Next(context.Background())
	if err != nil || !ok {
		t.Fatalf("Next(1) = (%v, %v), want (true, nil)", ok, err)
	}
	for range gen1.Facts {
	}
	if _, ok, err := source.Next(context.Background()); err != nil || ok {
		t.Fatalf("Next(1-end) = (%v, %v), want (false, nil)", ok, err)
	}
	if _, exists, err := fsmanifest.LoadRepoManifest(reposDir, "demo"); err != nil || exists {
		t.Fatalf("manifest should not exist before OnCommitted: exists=%v err=%v", exists, err)
	}
	if gen1.OnCommitted == nil {
		t.Fatal("expected OnCommitted callback on filesystem generation")
	}
	if err := gen1.OnCommitted(context.Background()); err != nil {
		t.Fatalf("OnCommitted(1) error = %v", err)
	}
	if _, exists, err := fsmanifest.LoadRepoManifest(reposDir, "demo"); err != nil || !exists {
		t.Fatalf("manifest missing after OnCommitted: exists=%v err=%v", exists, err)
	}
	if len(sat.streamReqs) != 1 || sat.streamReqs[0].DeltaIncremental || sat.streamReqs[0].ReposDir != reposDir {
		t.Fatalf("first satellite req = %+v, want DeltaIncremental=false ReposDir=%q", sat.streamReqs[0], reposDir)
	}

	// Cycle 2: edit a.go -> 1-file incremental delta with DeltaIncremental=true.
	if err := os.WriteFile(filepath.Join(repoSrc, "a.go"), []byte("package demo // edited\n"), 0o600); err != nil {
		t.Fatalf("edit a.go: %v", err)
	}
	gen2, ok, err := source.Next(context.Background())
	if err != nil || !ok {
		t.Fatalf("Next(2) = (%v, %v), want (true, nil)", ok, err)
	}
	for range gen2.Facts {
	}
	if _, ok, err := source.Next(context.Background()); err != nil || ok {
		t.Fatalf("Next(2-end) = (%v, %v), want (false, nil)", ok, err)
	}
	if err := gen2.OnCommitted(context.Background()); err != nil {
		t.Fatalf("OnCommitted(2) error = %v", err)
	}
	if len(sat.streamReqs) != 2 {
		t.Fatalf("streamReqs len = %d, want 2", len(sat.streamReqs))
	}
	req2 := sat.streamReqs[1]
	if !req2.DeltaIncremental || len(req2.FileTargets) != 1 || filepath.Base(req2.FileTargets[0]) != "a.go" {
		t.Fatalf("delta req = %+v, want DeltaIncremental=true FileTargets=[a.go]", req2)
	}
}

func TestGitSourceRealSatelliteIncrementalEndToEnd(t *testing.T) {
	binPath := strings.TrimSpace(os.Getenv("ESHU_TEST_GIT_SATELLITE_BIN"))
	if binPath == "" {
		t.Log("ESHU_TEST_GIT_SATELLITE_BIN not set; skipping external satellite binary subprocess check")
		return
	}

	fsRoot := t.TempDir()
	reposDir := t.TempDir()
	repoSrc := filepath.Join(fsRoot, "orders")
	if err := os.MkdirAll(repoSrc, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	files := map[string]string{
		"main.go":    "package main\nfunc Hello() string { return \"v1\" }\n",
		"service.py": "def handle_order(x: str) -> str:\n    return x\n",
		"util.py":    "def helper() -> int:\n    return 1\n",
		"extra.py":   "def extra() -> int:\n    return 2\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(repoSrc, name), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	selector := &NativeRepositorySelector{
		Config: RepoSyncConfig{
			SourceMode:     "filesystem",
			FilesystemRoot: fsRoot,
			ReposDir:       reposDir,
		},
	}
	source := &GitSource{
		Component:       "collector-git",
		Selector:        selector,
		Satellite:       gitsatellite.Client{BinaryPath: binPath},
		SnapshotOptions: SatelliteOptions{BinaryPath: binPath, ReposDir: reposDir},
		SnapshotWorkers: 1,
	}

	collectOne := func() (map[string]any, error) {
		gen, ok, err := source.Next(context.Background())
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, nil
		}
		var repoPayload map[string]any
		for f := range gen.Facts {
			if f.FactKind == "repository" {
				repoPayload = f.Payload
			}
		}
		if gen.FactStreamErr != nil {
			if err := gen.FactStreamErr(); err != nil {
				return nil, err
			}
		}
		if _, more, err := source.Next(context.Background()); err != nil || more {
			t.Fatalf("drain Next = (%v, %v), want (false, nil)", more, err)
		}
		if gen.OnCommitted != nil {
			if err := gen.OnCommitted(context.Background()); err != nil {
				return nil, err
			}
		}
		return repoPayload, nil
	}

	// Cycle 1: Full snapshot warms .eshu-prescan-cache and persists fsmanifest.
	p1, err := collectOne()
	if err != nil || p1 == nil {
		t.Fatalf("cycle 1 = (%v, %v), want repo payload", p1, err)
	}
	if _, present := p1["delta_incremental"]; present {
		t.Fatalf("full snapshot unexpectedly stamped delta_incremental: %#v", p1["delta_incremental"])
	}
	if entries, err := os.ReadDir(filepath.Join(reposDir, ".eshu-prescan-cache")); err != nil || len(entries) == 0 {
		t.Fatalf("expected warmed .eshu-prescan-cache under %q: entries=%v err=%v", reposDir, entries, err)
	}

	// Cycle 2: Single-file edit -> real satellite emits delta_generation=true & delta_incremental=true.
	if err := os.WriteFile(filepath.Join(repoSrc, "service.py"), []byte("def handle_order_v2(x: str) -> str:\n    return x\n"), 0o600); err != nil {
		t.Fatalf("edit service.py: %v", err)
	}
	p2, err := collectOne()
	if err != nil || p2 == nil {
		t.Fatalf("cycle 2 = (%v, %v), want repo payload", p2, err)
	}
	if p2["delta_generation"] != true || p2["delta_incremental"] != true {
		t.Fatalf("cycle 2 repo payload flags = (delta=%v, incremental=%v), want (true, true)",
			p2["delta_generation"], p2["delta_incremental"])
	}

	// Cycle 3: Unchanged poll -> no generation emitted.
	p3, err := collectOne()
	if err != nil || p3 != nil {
		t.Fatalf("cycle 3 unchanged = (%v, %v), want (nil, nil)", p3, err)
	}
}
