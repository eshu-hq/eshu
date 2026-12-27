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
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/discovery"
	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/prescancache"
	"github.com/eshu-hq/eshu/go/internal/parser"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
	"github.com/eshu-hq/eshu/go/internal/repositoryidentity"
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
	repoMeta, err := repositoryidentity.MetadataFor(filepath.Base(repoRoot), repoRoot, "")
	if err != nil {
		t.Fatal(err)
	}
	scopeID := buildScope(repoMeta, "").ScopeID
	if _, err := os.Stat(prescancache.CachePath(cacheDir, scopeID, repoRoot)); err != nil {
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
	if deltaSnap.FileCount != 0 || len(deltaSnap.FileData) != 0 {
		t.Fatalf("delete-only delta FileCount=%d len(FileData)=%d, want 0 and 0", deltaSnap.FileCount, len(deltaSnap.FileData))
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
		context.Background(), logger, cacheDir, "git:repo:test", repoRoot, []string{badGoMod}, "cfg-digest", false, true, "", nil, nil,
	)
	if session.cache != nil {
		t.Fatalf("session.cache = %+v, want nil when go.mod digest fails", session.cache)
	}
	output := logBuf.String()
	if !strings.Contains(output, "level=WARN") || !strings.Contains(output, "compute prescan cache go.mod digest failed") {
		t.Fatalf("expected WARN log on go.mod digest failure, got %q", output)
	}
}

func withDiscoveryWalkCounter(t *testing.T) *atomic.Int64 {
	t.Helper()
	var count atomic.Int64
	orig := resolveNativeSnapshotFileSetFn
	resolveNativeSnapshotFileSetFn = func(
		repoPath string,
		registry parser.Registry,
		opts discovery.Options,
	) (discovery.RepoFileSet, discovery.DiscoveryStats, bool, error) {
		count.Add(1)
		return orig(repoPath, registry, opts)
	}
	t.Cleanup(func() {
		resolveNativeSnapshotFileSetFn = orig
	})
	return &count
}

func scopeIDForTestRepo(t *testing.T, repoRoot, remoteURL, ref string) string {
	t.Helper()
	resolved := repoRoot
	if eval, err := filepath.EvalSymlinks(repoRoot); err == nil {
		resolved = eval
	}
	meta, err := repositoryidentity.MetadataFor(filepath.Base(resolved), resolved, remoteURL)
	if err != nil {
		t.Fatalf("MetadataFor() error = %v", err)
	}
	return buildScope(meta, ref).ScopeID
}

func TestNativeRepositorySnapshotterWarmFencedDeltaSkipsFullDiscoveryWalkAndMatchesColdFull(t *testing.T) {
	walkCount := withDiscoveryWalkCounter(t)
	repoRoot := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), prescancache.CacheDirName)

	writeCollectorTestFile(t, filepath.Join(repoRoot, "go.mod"), "module example.com/warmfenced\n\ngo 1.24\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "pkg", "dep", "dep.go"), "package dep\ntype Client struct{}\nfunc (Client) Ping() {}\nfunc (Client) Pong() {}\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "pkg", "svc", "iface.go"), "package svc\nimport \"example.com/warmfenced/pkg/dep\"\ntype Provider interface{ Client() *dep.Client }\n")
	callerPath := filepath.Join(repoRoot, "pkg", "svc", "caller.go")
	writeCollectorTestFile(t, callerPath, "package svc\nfunc Use1(p Provider) { p.Client().Ping() }\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "app.php"), "<?php\nclass AppPHP {}\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "util.py"), "class UtilPy:\n    pass\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, ".eshuignore"), ".github/workflows/ignored.yml\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, ".github", "workflows", "ci.yml"), workflowImageDeltaFixture("ghcr.io/acme/ci:v1"))
	writeCollectorTestFile(t, filepath.Join(repoRoot, ".github", "workflows", "ignored.yml"), workflowImageDeltaFixture("ghcr.io/acme/ignored:v1"))

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	snapshotter := NativeRepositorySnapshotter{Engine: engine, Logger: logger}

	// 1. Full snapshot warms cache at commit-1.
	if _, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:        repoRoot,
		SourceCommitSHA: "commit-1",
		PrescanCacheDir: cacheDir,
	}); err != nil {
		t.Fatalf("full SnapshotRepository() error = %v", err)
	}
	if walkCount.Load() != 1 {
		t.Fatalf("full snapshot walkCount = %d, want 1", walkCount.Load())
	}

	// 2. Edit 1 Go file with exact same byte length & restored mtime (tests SHA-256 detection on fenced delta!).
	origInfo, err := os.Stat(callerPath)
	if err != nil {
		t.Fatal(err)
	}
	writeCollectorTestFile(t, callerPath, "package svc\nfunc Use2(p Provider) { p.Client().Pong() }\n")
	if err := os.Chtimes(callerPath, origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}

	logBuf.Reset()
	deltaSnap, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:               repoRoot,
		FileTargets:            []string{callerPath},
		Delta:                  true,
		DeltaBaselineCommitSHA: "commit-1",
		SourceCommitSHA:        "commit-2",
		PrescanCacheDir:        cacheDir,
	})
	if err != nil {
		t.Fatalf("warm fenced delta SnapshotRepository() error = %v", err)
	}
	if walkCount.Load() != 1 {
		t.Fatalf("warm fenced delta triggered full discovery walk! walkCount = %d, want 1", walkCount.Load())
	}
	logs := logBuf.String()
	if !strings.Contains(logs, "prescan_discovery_walk_skipped=true") {
		t.Fatalf("expected prescan_discovery_walk_skipped=true in logs, got:\n%s", logs)
	}
	if !strings.Contains(logs, "stage=pre_scan") || !strings.Contains(logs, "file_count=1") {
		t.Fatalf("expected pre_scan file_count=1 in logs, got:\n%s", logs)
	}
	if !strings.Contains(logs, "go_pass1_scanned=1") {
		t.Fatalf("expected go_pass1_scanned=1 in logs, got:\n%s", logs)
	}

	// Verify exact ImportsMap and workflow metas parity vs cold full / cold delta!
	coldFull, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:        repoRoot,
		SourceCommitSHA: "commit-2",
	})
	if err != nil {
		t.Fatalf("cold full SnapshotRepository() error = %v", err)
	}
	if !reflect.DeepEqual(deltaSnap.ImportsMap, coldFull.ImportsMap) {
		t.Fatalf("warm fenced delta ImportsMap != cold full:\ngot:  %#v\nwant: %#v", deltaSnap.ImportsMap, coldFull.ImportsMap)
	}
	if len(deltaSnap.WorkflowImageFileMetas) != 1 || deltaSnap.WorkflowImageFileMetas[0].RelativePath != ".github/workflows/ci.yml" {
		t.Fatalf("WorkflowImageFileMetas = %#v, want only .github/workflows/ci.yml (eshuignored excluded)", deltaSnap.WorkflowImageFileMetas)
	}

	// Verify Go semantic root parity on parsed caller.go!
	var deltaCaller, coldCaller map[string]any
	for _, fd := range deltaSnap.FileData {
		if filepath.Base(fd["path"].(string)) == "caller.go" {
			deltaCaller = fd
		}
	}
	for _, fd := range coldFull.FileData {
		if filepath.Base(fd["path"].(string)) == "caller.go" {
			coldCaller = fd
		}
	}
	delete(deltaCaller, "fingerprint_stats")
	delete(coldCaller, "fingerprint_stats")
	if !reflect.DeepEqual(deltaCaller, coldCaller) {
		t.Fatalf("parsed caller.go mismatch between warm fenced delta and cold full:\ngot:  %#v\nwant: %#v", deltaCaller, coldCaller)
	}
}

func TestNativeRepositorySnapshotterWarmFencedDeltaControlFileFallbacks(t *testing.T) {
	controlFiles := []struct {
		name    string
		relPath string
		content string
		delete  bool
	}{
		{name: "nested gitignore", relPath: "sub/.gitignore", content: "*.tmp\n"},
		{name: "nested eshuignore", relPath: "sub/.eshuignore", content: "*.skip\n"},
		{name: "nested go.mod", relPath: "sub/go.mod", content: "module example.com/sub\n\ngo 1.24\n"},
		{name: "eshu discovery json", relPath: ".eshu/discovery.json", content: `{"ignored_path_globs":[{"path":"gen/**","reason":"gen"}]}`},
		{name: "root CODEOWNERS", relPath: "CODEOWNERS", content: "* @acme/core\n"},
		{name: "github CODEOWNERS deleted", relPath: ".github/CODEOWNERS", content: "* @acme/sec\n", delete: true},
		{name: "gitmodules", relPath: ".gitmodules", content: "[submodule \"lib\"]\n\tpath = lib\n\turl = https://example.com/lib.git\n"},
	}

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range controlFiles {
		t.Run(tc.name, func(t *testing.T) {
			walkCount := withDiscoveryWalkCounter(t)
			repoRoot := t.TempDir()
			cacheDir := filepath.Join(t.TempDir(), prescancache.CacheDirName)
			writeCollectorTestFile(t, filepath.Join(repoRoot, "main.go"), "package main\nfunc Main() {}\n")
			if tc.delete {
				writeCollectorTestFile(t, filepath.Join(repoRoot, filepath.FromSlash(tc.relPath)), tc.content)
			}

			var logBuf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
			snapshotter := NativeRepositorySnapshotter{Engine: engine, Logger: logger}

			if _, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
				RepoPath:        repoRoot,
				SourceCommitSHA: "commit-1",
				PrescanCacheDir: cacheDir,
			}); err != nil {
				t.Fatalf("full snapshot error = %v", err)
			}
			if walkCount.Load() != 1 {
				t.Fatalf("full walkCount = %d, want 1", walkCount.Load())
			}

			ctrlAbs := filepath.Join(repoRoot, filepath.FromSlash(tc.relPath))
			sel := SelectedRepository{
				RepoPath:               repoRoot,
				Delta:                  true,
				DeltaBaselineCommitSHA: "commit-1",
				SourceCommitSHA:        "commit-2",
				PrescanCacheDir:        cacheDir,
			}
			if tc.delete {
				if err := os.Remove(ctrlAbs); err != nil {
					t.Fatal(err)
				}
				sel.DeletedRelativePaths = []string{tc.relPath}
			} else {
				writeCollectorTestFile(t, ctrlAbs, tc.content)
				sel.FileTargets = []string{ctrlAbs}
			}

			logBuf.Reset()
			if _, err := snapshotter.SnapshotRepository(context.Background(), sel); err != nil {
				t.Fatalf("control-file delta snapshot error = %v", err)
			}
			if walkCount.Load() != 2 {
				t.Fatalf("control file %q did NOT fall back to full discovery walk! walkCount = %d, want 2", tc.relPath, walkCount.Load())
			}
			if !strings.Contains(logBuf.String(), "prescan_discovery_walk_skipped=false") {
				t.Fatalf("expected prescan_discovery_walk_skipped=false for %q, got:\n%s", tc.relPath, logBuf.String())
			}
		})
	}
}

func TestNativeRepositorySnapshotterDeleteOnlyDeltaFullContract(t *testing.T) {
	walkCount := withDiscoveryWalkCounter(t)
	repoRoot := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), prescancache.CacheDirName)

	writeCollectorTestFile(t, filepath.Join(repoRoot, "go.mod"), "module example.com/delcontract\n\ngo 1.24\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "keep.go"), "package main\nfunc Keep() {}\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "src", "A.kt"), "package demo\nclass AlphaKt\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "src", "B.kt"), "package demo\nclass BetaKt\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "other", "C.kt"), "package other\nclass GammaKt\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "CODEOWNERS"), "* @acme/root\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, ".github", "CODEOWNERS"), "* @acme/github\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, ".github", "workflows", "ci.yml"), workflowImageDeltaFixture("ghcr.io/acme/ci:v1"))
	writeCollectorTestFile(t, filepath.Join(repoRoot, ".github", "workflows", "deploy.yml"), workflowImageDeltaFixture("ghcr.io/acme/deploy:v1"))

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	snapshotter := NativeRepositorySnapshotter{Engine: engine, Logger: logger}

	// 1. Full snapshot warms cache at commit-1.
	if _, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:        repoRoot,
		SourceCommitSHA: "commit-1",
		PrescanCacheDir: cacheDir,
	}); err != nil {
		t.Fatalf("full snapshot error = %v", err)
	}
	if walkCount.Load() != 1 {
		t.Fatalf("full walkCount = %d, want 1", walkCount.Load())
	}

	// 2. Delete-only delta deleting deploy.yml (warm fenced fast path): keeps sibling ci.yml, 0 files parsed, 0 walks, HeadCommitSHA advanced!
	if err := os.Remove(filepath.Join(repoRoot, ".github", "workflows", "deploy.yml")); err != nil {
		t.Fatal(err)
	}
	delWfSnap, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:               repoRoot,
		Delta:                  true,
		DeletedRelativePaths:   []string{".github/workflows/deploy.yml"},
		DeltaBaselineCommitSHA: "commit-1",
		SourceCommitSHA:        "commit-2",
		PrescanCacheDir:        cacheDir,
	})
	if err != nil {
		t.Fatalf("workflow delete-only delta error = %v", err)
	}
	if walkCount.Load() != 1 {
		t.Fatalf("workflow delete-only delta walked repo! walkCount = %d, want 1", walkCount.Load())
	}
	if delWfSnap.FileCount != 0 || len(delWfSnap.FileData) != 0 {
		t.Fatalf("workflow delete-only delta FileCount=%d len(FileData)=%d, want 0, 0", delWfSnap.FileCount, len(delWfSnap.FileData))
	}
	if len(delWfSnap.WorkflowImageFileMetas) != 1 || delWfSnap.WorkflowImageFileMetas[0].RelativePath != ".github/workflows/ci.yml" {
		t.Fatalf("WorkflowImageFileMetas = %#v, want sibling ci.yml preserved", delWfSnap.WorkflowImageFileMetas)
	}
	if !reflect.DeepEqual(delWfSnap.DeletedRelativePaths, []string{".github/workflows/deploy.yml"}) {
		t.Fatalf("DeletedRelativePaths = %#v, want [.github/workflows/deploy.yml]", delWfSnap.DeletedRelativePaths)
	}

	// 3. Delete-only delta deleting src/A.kt (fenced against commit-2!): refreshes sibling src/B.kt only (ScannedCount=1), advances cache to commit-3!
	if err := os.Remove(filepath.Join(repoRoot, "src", "A.kt")); err != nil {
		t.Fatal(err)
	}
	logBuf.Reset()
	delKtSnap, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:               repoRoot,
		Delta:                  true,
		DeletedRelativePaths:   []string{"src/A.kt"},
		DeltaBaselineCommitSHA: "commit-2",
		SourceCommitSHA:        "commit-3",
		PrescanCacheDir:        cacheDir,
	})
	if err != nil {
		t.Fatalf("kotlin delete-only delta error = %v", err)
	}
	if walkCount.Load() != 1 {
		t.Fatalf("kotlin delete-only delta walked repo! walkCount = %d, want 1", walkCount.Load())
	}
	if delKtSnap.FileCount != 0 || len(delKtSnap.FileData) != 0 {
		t.Fatalf("kotlin delete-only delta FileCount=%d len(FileData)=%d, want 0, 0", delKtSnap.FileCount, len(delKtSnap.FileData))
	}
	if !strings.Contains(logBuf.String(), "stage=pre_scan") || !strings.Contains(logBuf.String(), "file_count=1") {
		t.Fatalf("expected pre_scan file_count=1 (sibling src/B.kt only) in logs, got:\n%s", logBuf.String())
	}
	if _, exists := delKtSnap.ImportsMap["AlphaKt"]; exists {
		t.Fatalf("ImportsMap still contains deleted AlphaKt: %#v", delKtSnap.ImportsMap)
	}
	if _, exists := delKtSnap.ImportsMap["BetaKt"]; !exists {
		t.Fatalf("ImportsMap missing surviving BetaKt: %#v", delKtSnap.ImportsMap)
	}

	// 4. Delete-only delta deleting .github/CODEOWNERS (control file -> falls back to full discovery, promotes root CODEOWNERS, FileCount == 0!).
	if err := os.Remove(filepath.Join(repoRoot, ".github", "CODEOWNERS")); err != nil {
		t.Fatal(err)
	}
	delCoSnap, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:               repoRoot,
		Delta:                  true,
		DeletedRelativePaths:   []string{".github/CODEOWNERS"},
		DeltaBaselineCommitSHA: "commit-3",
		SourceCommitSHA:        "commit-4",
		PrescanCacheDir:        cacheDir,
	})
	if err != nil {
		t.Fatalf("codeowners delete-only delta error = %v", err)
	}
	if walkCount.Load() != 2 {
		t.Fatalf("CODEOWNERS delete-only delta should fall back to full discovery; walkCount = %d, want 2", walkCount.Load())
	}
	if delCoSnap.FileCount != 0 || len(delCoSnap.FileData) != 0 {
		t.Fatalf("CODEOWNERS delete-only delta FileCount=%d len(FileData)=%d, want 0, 0", delCoSnap.FileCount, len(delCoSnap.FileData))
	}
	foundRootCodeowners := false
	for _, meta := range delCoSnap.ContentFileMetas {
		if meta.RelativePath == "CODEOWNERS" {
			foundRootCodeowners = true
		}
	}
	if !foundRootCodeowners {
		t.Fatalf("deleting .github/CODEOWNERS did not promote root CODEOWNERS; metas = %#v", delCoSnap.ContentFileMetas)
	}

	// Compare ImportsMap parity against cold full snapshot.
	coldFull, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:        repoRoot,
		SourceCommitSHA: "commit-4",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(delCoSnap.ImportsMap, coldFull.ImportsMap) {
		t.Fatalf("delete-only delta ImportsMap != cold full:\ngot:  %#v\nwant: %#v", delCoSnap.ImportsMap, coldFull.ImportsMap)
	}

	// 5. Cold cache delete-only delta MUST NOT poison disk with an incomplete cache!
	coldCacheDir := filepath.Join(t.TempDir(), prescancache.CacheDirName)
	coldDelSnap, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:               repoRoot,
		Delta:                  true,
		DeletedRelativePaths:   []string{"nonexistent.go"},
		DeltaBaselineCommitSHA: "commit-4",
		SourceCommitSHA:        "commit-5",
		PrescanCacheDir:        coldCacheDir,
	})
	if err != nil {
		t.Fatalf("cold delete-only delta error = %v", err)
	}
	if coldDelSnap.FileCount != 0 || len(coldDelSnap.FileData) != 0 {
		t.Fatalf("cold delete-only delta FileCount=%d len(FileData)=%d, want 0, 0", coldDelSnap.FileCount, len(coldDelSnap.FileData))
	}
	scopeID := scopeIDForTestRepo(t, repoRoot, "", "")
	if _, err := os.Stat(prescancache.CachePath(coldCacheDir, scopeID, repoRoot)); !os.IsNotExist(err) {
		t.Fatalf("cold delete-only delta wrote incomplete cache to disk (stat err = %v, want IsNotExist)", err)
	}
}

func TestNativeRepositorySnapshotterWarmFencedDeltaTargetAdmissionEvictionAndReadCap(t *testing.T) {
	walkCount := withDiscoveryWalkCounter(t)
	repoRoot := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), prescancache.CacheDirName)

	writeCollectorTestFile(t, filepath.Join(repoRoot, "go.mod"), "module example.com/admit\n\ngo 1.24\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, ".eshuignore"), "ignored_dir/**\n")
	writeCollectorTestFile(t, filepath.Join(repoRoot, "main.go"), "package main\nfunc Main() {}\n")
	jsPath := filepath.Join(repoRoot, "src", "app.js")
	writeCollectorTestFile(t, jsPath, "export function smallApp() { return 1; }\n")
	pyPath := filepath.Join(repoRoot, "src", "grow.py")
	writeCollectorTestFile(t, pyPath, "class SmallPy:\n    pass\n")

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatal(err)
	}
	snapshotter := NativeRepositorySnapshotter{Engine: engine}
	scopeID := scopeIDForTestRepo(t, repoRoot, "", "")

	// 1. Warm cache at commit-1.
	if _, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:        repoRoot,
		SourceCommitSHA: "commit-1",
		PrescanCacheDir: cacheDir,
	}); err != nil {
		t.Fatal(err)
	}
	if walkCount.Load() != 1 {
		t.Fatalf("full walkCount = %d, want 1", walkCount.Load())
	}

	// 2. Warm fenced delta touching vendor/lib.go and ignored_dir/skip.go must NOT parse them or pollute DiscoveredPreScanRelPaths.
	vendorFile := filepath.Join(repoRoot, "vendor", "lib.go")
	ignoredFile := filepath.Join(repoRoot, "ignored_dir", "skip.go")
	writeCollectorTestFile(t, vendorFile, "package vendor\nfunc Vendored() {}\n")
	writeCollectorTestFile(t, ignoredFile, "package ignored\nfunc Ignored() {}\n")

	ignoredSnap, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:               repoRoot,
		FileTargets:            []string{vendorFile, ignoredFile},
		Delta:                  true,
		DeltaBaselineCommitSHA: "commit-1",
		SourceCommitSHA:        "commit-2",
		PrescanCacheDir:        cacheDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if walkCount.Load() != 1 {
		t.Fatalf("ignored target delta walked repo! walkCount = %d, want 1", walkCount.Load())
	}
	if ignoredSnap.FileCount != 0 || len(ignoredSnap.FileData) != 0 {
		t.Fatalf("ignored targets FileCount=%d len(FileData)=%d, want 0, 0", ignoredSnap.FileCount, len(ignoredSnap.FileData))
	}
	effectiveOpts, err := discoveryOptionsWithRepoDiscoveryConfig(repoRoot, snapshotter.discoveryOptions())
	if err != nil {
		t.Fatal(err)
	}
	cfgDigest := discoveryConfigDigest(effectiveOpts, shared.SourceReadCap())
	loadedCache, ok := prescancache.LoadForFencedFastPath(cacheDir, scopeID, repoRoot, GenerationContentVersion(), cfgDigest, "commit-2")
	if !ok {
		t.Fatal("LoadForFencedFastPath(commit-2) = false, want hit")
	}
	for _, rel := range loadedCache.DiscoveredPreScanRelPaths {
		if strings.HasPrefix(rel, "vendor/") || strings.HasPrefix(rel, "ignored_dir/") {
			t.Fatalf("DiscoveredPreScanRelPaths polluted with excluded path %q: %#v", rel, loadedCache.DiscoveredPreScanRelPaths)
		}
	}

	// 3. Edit src/app.js so it becomes a generated webpack bundle -> evicted from cache AND tombstoned!
	writeCollectorTestFile(t, jsPath, largeWebpackSplitRuntimeFixture())
	bundleSnap, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:               repoRoot,
		FileTargets:            []string{jsPath},
		Delta:                  true,
		DeltaBaselineCommitSHA: "commit-2",
		SourceCommitSHA:        "commit-3",
		PrescanCacheDir:        cacheDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if walkCount.Load() != 1 {
		t.Fatalf("generated-bundle delta walked repo! walkCount = %d, want 1", walkCount.Load())
	}
	if bundleSnap.FileCount != 0 {
		t.Fatalf("generated-bundle delta FileCount = %d, want 0", bundleSnap.FileCount)
	}
	if !reflect.DeepEqual(bundleSnap.DeletedRelativePaths, []string{"src/app.js"}) {
		t.Fatalf("generated-bundle DeletedRelativePaths = %#v, want [src/app.js]", bundleSnap.DeletedRelativePaths)
	}
	if _, exists := bundleSnap.ImportsMap["smallApp"]; exists {
		t.Fatalf("ImportsMap still contains evicted generated bundle symbol smallApp: %#v", bundleSnap.ImportsMap)
	}
	loadedAfterBundle, ok := prescancache.LoadForFencedFastPath(cacheDir, scopeID, repoRoot, GenerationContentVersion(), cfgDigest, "commit-3")
	if !ok {
		t.Fatal("LoadForFencedFastPath(commit-3) = false, want hit")
	}
	for _, rel := range loadedAfterBundle.DiscoveredPreScanRelPaths {
		if rel == "src/app.js" {
			t.Fatalf("src/app.js was not evicted from DiscoveredPreScanRelPaths: %#v", loadedAfterBundle.DiscoveredPreScanRelPaths)
		}
	}

	// 4. Changing SourceReadCap invalidates the cached DiscoveryConfigDigest (forces full discovery walk).
	writeCollectorTestFile(t, filepath.Join(repoRoot, ".github", "workflows", "small.yml"), workflowImageDeltaFixture("ghcr.io/acme/s:v1"))
	writeCollectorTestFile(t, filepath.Join(repoRoot, ".github", "workflows", "huge.yml"), workflowImageDeltaFixture("ghcr.io/acme/h:v1")+strings.Repeat("# pad\n", 40))
	restoreCap := shared.SetSourceReadCapForTest(200)
	defer restoreCap()
	if _, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:               repoRoot,
		FileTargets:            []string{pyPath},
		Delta:                  true,
		DeltaBaselineCommitSHA: "commit-3",
		SourceCommitSHA:        "commit-4",
		PrescanCacheDir:        cacheDir,
	}); err != nil {
		t.Fatal(err)
	}
	if walkCount.Load() != 2 {
		t.Fatalf("SourceReadCap change did NOT invalidate cache! walkCount = %d, want 2", walkCount.Load())
	}

	// 5. On the now-warm 200-byte cap cache (commit-4), editing src/grow.py past 200 bytes evicts + tombstones it on warm fenced delta,
	// AND .github/workflows fast path keeps small.yml while skipping oversize huge.yml without read failure!
	writeCollectorTestFile(t, pyPath, "class OversizePy:\n"+strings.Repeat("    x = 1234567890\n", 20))
	oversizeSnap, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:               repoRoot,
		FileTargets:            []string{pyPath},
		Delta:                  true,
		DeltaBaselineCommitSHA: "commit-4",
		SourceCommitSHA:        "commit-5",
		PrescanCacheDir:        cacheDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if walkCount.Load() != 2 {
		t.Fatalf("oversize delta walked repo! walkCount = %d, want 2", walkCount.Load())
	}
	if len(oversizeSnap.FileData) != 0 {
		t.Fatalf("oversize delta len(FileData) = %d, want 0 (oversize target must not be parsed)", len(oversizeSnap.FileData))
	}
	if !reflect.DeepEqual(oversizeSnap.DeletedRelativePaths, []string{"src/grow.py"}) {
		t.Fatalf("oversize DeletedRelativePaths = %#v, want [src/grow.py]", oversizeSnap.DeletedRelativePaths)
	}
	if len(oversizeSnap.OversizeSkippedFiles) != 1 || oversizeSnap.OversizeSkippedFiles[0].RelativePath != "src/grow.py" {
		t.Fatalf("OversizeSkippedFiles = %#v, want [src/grow.py]", oversizeSnap.OversizeSkippedFiles)
	}
	if len(oversizeSnap.WorkflowImageFileMetas) != 1 || oversizeSnap.WorkflowImageFileMetas[0].RelativePath != ".github/workflows/small.yml" {
		t.Fatalf("warm fenced WorkflowImageFileMetas = %#v, want only small.yml (oversize huge.yml excluded)", oversizeSnap.WorkflowImageFileMetas)
	}
	if _, exists := oversizeSnap.ImportsMap["SmallPy"]; exists {
		t.Fatalf("ImportsMap still contains evicted oversize symbol SmallPy: %#v", oversizeSnap.ImportsMap)
	}
	cfgDigest200 := discoveryConfigDigest(effectiveOpts, shared.SourceReadCap())
	loadedAfterOversize, ok := prescancache.LoadForFencedFastPath(cacheDir, scopeID, repoRoot, GenerationContentVersion(), cfgDigest200, "commit-5")
	if !ok {
		t.Fatal("LoadForFencedFastPath(commit-5) = false, want hit")
	}
	for _, rel := range loadedAfterOversize.DiscoveredPreScanRelPaths {
		if rel == "src/grow.py" {
			t.Fatalf("src/grow.py was not evicted from DiscoveredPreScanRelPaths: %#v", loadedAfterOversize.DiscoveredPreScanRelPaths)
		}
	}
}

func TestNativeRepositorySnapshotterPrescanCacheScopeIsolationAndSymlinkFallback(t *testing.T) {
	walkCount := withDiscoveryWalkCounter(t)
	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatal(err)
	}
	snapshotter := NativeRepositorySnapshotter{Engine: engine}

	// Part A: ScopeID isolates pinned refs on the same local checkout path.
	repoA := t.TempDir()
	cacheDir := filepath.Join(t.TempDir(), prescancache.CacheDirName)
	mainPath := filepath.Join(repoA, "main.go")
	writeCollectorTestFile(t, mainPath, "package main\nfunc Main() {}\n")

	if _, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:        repoA,
		Ref:             "v1",
		SourceCommitSHA: "commit-v1",
		PrescanCacheDir: cacheDir,
	}); err != nil {
		t.Fatal(err)
	}
	if walkCount.Load() != 1 {
		t.Fatalf("v1 full walkCount = %d, want 1", walkCount.Load())
	}
	// Delta on default scope (Ref="") MUST miss v1's cache and fall back to full walk!
	if _, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:               repoA,
		Ref:                    "",
		FileTargets:            []string{mainPath},
		Delta:                  true,
		DeltaBaselineCommitSHA: "commit-v1",
		SourceCommitSHA:        "commit-default",
		PrescanCacheDir:        cacheDir,
	}); err != nil {
		t.Fatal(err)
	}
	if walkCount.Load() != 2 {
		t.Fatalf("cross-scope delta did not miss cache! walkCount = %d, want 2", walkCount.Load())
	}
	// Delta on Ref="v1" still hits its own isolated cache with 0 walks!
	if _, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:               repoA,
		Ref:                    "v1",
		FileTargets:            []string{mainPath},
		Delta:                  true,
		DeltaBaselineCommitSHA: "commit-v1",
		SourceCommitSHA:        "commit-v1-2",
		PrescanCacheDir:        cacheDir,
	}); err != nil {
		t.Fatal(err)
	}
	if walkCount.Load() != 2 {
		t.Fatalf("same-scope v1 delta walked repo! walkCount = %d, want 2", walkCount.Load())
	}

	// Part B: HasSymlinks == true forces full discovery fallback when regular symlink target is edited.
	repoSym := t.TempDir()
	realPy := filepath.Join(repoSym, "real.py")
	linkPy := filepath.Join(repoSym, "alias.py")
	writeCollectorTestFile(t, realPy, "class RealV1:\n    pass\n")
	mustSymlink(t, "real.py", linkPy)

	if _, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:        repoSym,
		SourceCommitSHA: "sym-1",
		PrescanCacheDir: cacheDir,
	}); err != nil {
		t.Fatal(err)
	}
	if walkCount.Load() != 3 {
		t.Fatalf("sym full walkCount = %d, want 3", walkCount.Load())
	}
	writeCollectorTestFile(t, realPy, "class RealV2:\n    pass\n")
	if _, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:               repoSym,
		FileTargets:            []string{realPy},
		Delta:                  true,
		DeltaBaselineCommitSHA: "sym-1",
		SourceCommitSHA:        "sym-2",
		PrescanCacheDir:        cacheDir,
	}); err != nil {
		t.Fatal(err)
	}
	if walkCount.Load() != 4 {
		t.Fatalf("HasSymlinks==true delta did not fall back to full discovery! walkCount = %d, want 4", walkCount.Load())
	}

	// Part C: Symlink in FileTargets forces full discovery fallback even when cache had HasSymlinks==false.
	repoLinkTarget := t.TempDir()
	basePy := filepath.Join(repoLinkTarget, "base.py")
	writeCollectorTestFile(t, basePy, "class Base:\n    pass\n")
	if _, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:        repoLinkTarget,
		SourceCommitSHA: "lt-1",
		PrescanCacheDir: cacheDir,
	}); err != nil {
		t.Fatal(err)
	}
	if walkCount.Load() != 5 {
		t.Fatalf("lt full walkCount = %d, want 5", walkCount.Load())
	}
	newLink := filepath.Join(repoLinkTarget, "new_alias.py")
	mustSymlink(t, "base.py", newLink)
	if _, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:               repoLinkTarget,
		FileTargets:            []string{newLink},
		Delta:                  true,
		DeltaBaselineCommitSHA: "lt-1",
		SourceCommitSHA:        "lt-2",
		PrescanCacheDir:        cacheDir,
	}); err != nil {
		t.Fatal(err)
	}
	if walkCount.Load() != 6 {
		t.Fatalf("symlink FileTarget delta did not fall back to full discovery! walkCount = %d, want 6", walkCount.Load())
	}

	// Part D: Mtime-only touch healed via SHA-256 on unfenced delta (0 pre-scans).
	repoTouch := t.TempDir()
	touchGo := filepath.Join(repoTouch, "main.go")
	writeCollectorTestFile(t, touchGo, "package main\nfunc Touch() {}\n")
	var touchLog bytes.Buffer
	touchSnapshotter := NativeRepositorySnapshotter{
		Engine: engine,
		Logger: slog.New(slog.NewTextHandler(&touchLog, &slog.HandlerOptions{Level: slog.LevelInfo})),
	}
	if _, err := touchSnapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:        repoTouch,
		PrescanCacheDir: cacheDir,
	}); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour).Truncate(time.Second)
	if err := os.Chtimes(touchGo, future, future); err != nil {
		t.Fatal(err)
	}
	touchLog.Reset()
	if _, err := touchSnapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:        repoTouch,
		FileTargets:     []string{touchGo},
		Delta:           true,
		PrescanCacheDir: cacheDir,
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(touchLog.String(), "stage=pre_scan") || !strings.Contains(touchLog.String(), "file_count=0") {
		t.Fatalf("mtime-only touch did not heal via SHA-256 without re-parsing; logs:\n%s", touchLog.String())
	}

	// Part E: Dangling symlink at full snapshot whose target is created in a later
	// fenced delta must set HasSymlinks=true and fall back to full discovery so the
	// newly live symlink is discovered identically to a cold full snapshot.
	repoDangling := t.TempDir()
	keepPy := filepath.Join(repoDangling, "keep.py")
	writeCollectorTestFile(t, keepPy, "class Keep:\n    pass\n")
	danglingLink := filepath.Join(repoDangling, "alias.py")
	mustSymlink(t, "target.py", danglingLink)
	beforeDanglingWalks := walkCount.Load()
	if _, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:        repoDangling,
		SourceCommitSHA: "dang-1",
		PrescanCacheDir: cacheDir,
	}); err != nil {
		t.Fatal(err)
	}
	if walkCount.Load() != beforeDanglingWalks+1 {
		t.Fatalf("dangling full walkCount = %d, want %d", walkCount.Load(), beforeDanglingWalks+1)
	}
	targetPy := filepath.Join(repoDangling, "target.py")
	writeCollectorTestFile(t, targetPy, "class Target:\n    pass\n")
	deltaDangling, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:               repoDangling,
		FileTargets:            []string{targetPy},
		Delta:                  true,
		DeltaBaselineCommitSHA: "dang-1",
		SourceCommitSHA:        "dang-2",
		PrescanCacheDir:        cacheDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if walkCount.Load() != beforeDanglingWalks+2 {
		t.Fatalf("dangling symlink repo did not fall back to full discovery on fenced delta! walkCount = %d, want %d", walkCount.Load(), beforeDanglingWalks+2)
	}
	coldDangling, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{
		RepoPath:        repoDangling,
		SourceCommitSHA: "dang-2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(deltaDangling.ImportsMap, coldDangling.ImportsMap) {
		t.Fatalf("dangling symlink delta ImportsMap != cold full:\ngot:  %#v\nwant: %#v", deltaDangling.ImportsMap, coldDangling.ImportsMap)
	}
}
