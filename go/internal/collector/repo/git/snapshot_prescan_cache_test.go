// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/prescancache"
	"github.com/eshu-hq/eshu/go/internal/parser"
)

func TestNativeRepositorySnapshotterUsesPrescanCacheOnDelta(t *testing.T) {
	repoRoot := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), prescancache.CacheDirName)

	writeCollectorTestFile(t, filepath.Join(repoRoot, "go.mod"), "module example.com/cached\n\ngo 1.24\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "a.php"), "<?php\nclass Alpha {}\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "b.php"), "<?php\nclass Beta {}\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "c.php"), "<?php\nclass Gamma {}\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "main.go"), "package main\nfunc Main() {}\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "helper.go"), "package main\nfunc Helper() {}\n")

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("DefaultEngine() error = %v", err)
	}
	snapshotter := NativeRepositorySnapshotter{Engine: engine}

	// 1. Full snapshot populates cache with zero derived-language pre-scan dispatches.
	parser.ResetDerivedLanguagePreScanDispatchCountForTest()
	fullSnap, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:        repoRoot,
		PrescanCacheDir: cacheDir,
	})
	if err != nil {
		t.Fatalf("full SnapshotRepository() error = %v", err)
	}
	if dispatches := parser.DerivedLanguagePreScanDispatchCountForTest(); dispatches != 0 {
		t.Fatalf("full snapshot derived-language dispatches = %d, want 0", dispatches)
	}
	if _, ok := fullSnap.ImportsMap["Alpha"]; !ok {
		t.Fatalf("full ImportsMap missing Alpha: %#v", fullSnap.ImportsMap)
	}
	if _, err := os.Stat(prescancache.CachePath(cacheDir, repoRoot)); err != nil {
		t.Fatalf("prescan cache file not written: %v", err)
	}

	// 2. Edit a.php and delete c.php; delta snapshot must only pre-scan a.php (1 derived dispatch, NOT b.php!).
	writeCollectorTestFile(t, filepath.Join(repoRoot, "a.php"), "<?php\nclass AlphaV2 {}\n")
	if err := os.Remove(filepath.Join(repoRoot, "c.php")); err != nil {
		t.Fatal(err)
	}

	parser.ResetDerivedLanguagePreScanDispatchCountForTest()
	deltaSnap, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:             repoRoot,
		FileTargets:          []string{filepath.Join(repoRoot, "a.php")},
		DeletedRelativePaths: []string{"c.php"},
		Delta:                true,
		PrescanCacheDir:      cacheDir,
	})
	if err != nil {
		t.Fatalf("delta SnapshotRepository() error = %v", err)
	}
	if dispatches := parser.DerivedLanguagePreScanDispatchCountForTest(); dispatches != 1 {
		t.Fatalf("cached delta derived-language dispatches = %d, want 1 (only changed a.php, not unchanged b.php)", dispatches)
	}

	// Compare cached delta ImportsMap against a fresh uncached full snapshot.
	refSnap, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath: repoRoot,
	})
	if err != nil {
		t.Fatalf("reference full SnapshotRepository() error = %v", err)
	}
	if !reflect.DeepEqual(deltaSnap.ImportsMap, refSnap.ImportsMap) {
		t.Fatalf("cached delta ImportsMap != reference full ImportsMap:\ngot:  %#v\nwant: %#v", deltaSnap.ImportsMap, refSnap.ImportsMap)
	}
}

func TestFilesystemEndToEndSingleFileEditUsesDeltaAndPrescanCache(t *testing.T) {
	fsRoot := t.TempDir()
	reposDir := t.TempDir()
	repoDir := filepath.Join(fsRoot, "eshu-hq", "demo")
	writeCollectorTestFile(t, filepath.Join(repoDir, "go.mod"), "module example.com/demo\n\ngo 1.24\n")
	for _, name := range []string{"a.php", "b.php", "c.php", "d.php"} {
		writeCollectorTestFile(t, filepath.Join(repoDir, name), "<?php\nclass C_"+name[:1]+" {}\n")
	}

	selector := NativeRepositorySelector{
		Config: RepoSyncConfig{
			ReposDir:       reposDir,
			SourceMode:     "filesystem",
			FilesystemRoot: fsRoot,
			RepoLimit:      4000,
			GitAuthMethod:  "none",
		},
	}
	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatal(err)
	}
	snapshotter := NativeRepositorySnapshotter{Engine: engine}

	// Cycle 1: full sync + full snapshot.
	batch1, err := selector.SelectRepositories(context.Background())
	if err != nil || len(batch1.Repositories) != 1 {
		t.Fatalf("cycle 1 SelectRepositories() = (%+v, %v)", batch1.Repositories, err)
	}
	if batch1.Repositories[0].PrescanCacheDir == "" {
		t.Fatal("cycle 1 PrescanCacheDir is empty, want <ReposDir>/.eshu-prescan-cache")
	}
	snap1, err := snapshotter.SnapshotRepository(context.Background(), batch1.Repositories[0])
	if err != nil {
		t.Fatalf("cycle 1 SnapshotRepository() error = %v", err)
	}
	if snap1.Delta || snap1.FileCount != 5 {
		t.Fatalf("cycle 1 snapshot = delta:%v fileCount:%d, want false, 5", snap1.Delta, snap1.FileCount)
	}
	commitSelectionBatchFSManifests(t, batch1)

	// Cycle 2: edit 1 PHP file -> selector emits 1-file delta, snapshotter parses 1 file and pre-scans 1 PHP file.
	writeCollectorTestFile(t, filepath.Join(repoDir, "a.php"), "<?php\nclass C_a_v2 {}\n")
	batch2, err := selector.SelectRepositories(context.Background())
	if err != nil || len(batch2.Repositories) != 1 {
		t.Fatalf("cycle 2 SelectRepositories() = (%+v, %v)", batch2.Repositories, err)
	}
	parser.ResetDerivedLanguagePreScanDispatchCountForTest()
	snap2, err := snapshotter.SnapshotRepository(context.Background(), batch2.Repositories[0])
	if err != nil {
		t.Fatalf("cycle 2 SnapshotRepository() error = %v", err)
	}
	if !snap2.Delta || snap2.FileCount != 1 {
		t.Fatalf("cycle 2 snapshot = delta:%v fileCount:%d, want true, 1", snap2.Delta, snap2.FileCount)
	}
	if dispatches := parser.DerivedLanguagePreScanDispatchCountForTest(); dispatches != 1 {
		t.Fatalf("cycle 2 derived-language pre-scan dispatches = %d, want 1", dispatches)
	}
	if _, ok := snap2.ImportsMap["C_a_v2"]; !ok {
		t.Fatalf("cycle 2 ImportsMap missing C_a_v2: %#v", snap2.ImportsMap)
	}
	if _, ok := snap2.ImportsMap["C_b"]; !ok {
		t.Fatalf("cycle 2 ImportsMap missing cached C_b: %#v", snap2.ImportsMap)
	}
}

func TestNativeRepositorySnapshotterDeleteOnlyDeltaNoDuplicateImportsMap(t *testing.T) {
	repoRoot := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), prescancache.CacheDirName)

	writeCollectorTestFile(t, filepath.Join(repoRoot, "go.mod"), "module example.com/delonly\n\ngo 1.24\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "a.ts"), "export class AlphaTS {}\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "b.js"), "export function betaJS() {}\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "c.php"), "<?php\nclass GammaPHP {}\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "del.ts"), "export class DeletedTS {}\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "main.go"), "package main\nfunc Main() {}\n")

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("DefaultEngine() error = %v", err)
	}
	snapshotter := NativeRepositorySnapshotter{Engine: engine}

	// 1. Full snapshot populates cache.
	if _, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:        repoRoot,
		PrescanCacheDir: cacheDir,
	}); err != nil {
		t.Fatalf("full SnapshotRepository() error = %v", err)
	}

	// 2. Delete del.ts only (delete-only delta: Delta=true, FileTargets=nil).
	if err := os.Remove(filepath.Join(repoRoot, "del.ts")); err != nil {
		t.Fatal(err)
	}
	deltaSnap, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:             repoRoot,
		DeletedRelativePaths: []string{"del.ts"},
		Delta:                true,
		PrescanCacheDir:      cacheDir,
	})
	if err != nil {
		t.Fatalf("delete-only delta SnapshotRepository() error = %v", err)
	}

	// 3. Fresh uncached full snapshot must have exact ImportsMap equality (no duplicate paths).
	refSnap, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath: repoRoot,
	})
	if err != nil {
		t.Fatalf("reference full SnapshotRepository() error = %v", err)
	}
	if !reflect.DeepEqual(deltaSnap.ImportsMap, refSnap.ImportsMap) {
		t.Fatalf("delete-only delta ImportsMap != reference full ImportsMap:\ngot:  %#v\nwant: %#v", deltaSnap.ImportsMap, refSnap.ImportsMap)
	}
	for _, sym := range []string{"AlphaTS", "betaJS", "GammaPHP"} {
		if len(deltaSnap.ImportsMap[sym]) != 1 {
			t.Fatalf("ImportsMap[%q] = %v, want exactly 1 path", sym, deltaSnap.ImportsMap[sym])
		}
	}
	if _, exists := deltaSnap.ImportsMap["DeletedTS"]; exists {
		t.Fatalf("ImportsMap still contains deleted symbol DeletedTS: %v", deltaSnap.ImportsMap["DeletedTS"])
	}
}

func TestStartSnapshotPrescanSessionLogsWarnOnGoModDigestError(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), prescancache.CacheDirName)
	badGoMod := filepath.Join(repoRoot, "sub", "go.mod")
	if err := os.MkdirAll(badGoMod, 0o750); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	session := startSnapshotPrescanSession(
		context.Background(), logger, cacheDir, repoRoot, []string{badGoMod}, true, "", nil, nil,
	)
	if session.cache != nil {
		t.Fatalf("session.cache = %+v, want nil when go.mod digest fails", session.cache)
	}
	output := logBuf.String()
	if !strings.Contains(output, "level=WARN") || !strings.Contains(output, "compute prescan cache go.mod digest failed") {
		t.Fatalf("expected WARN log on go.mod digest failure, got %q", output)
	}
}
