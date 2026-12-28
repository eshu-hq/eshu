// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode"
)

func openTransparencyStore(t *testing.T, name string, opts ...Option) *Store {
	t.Helper()
	store, err := Open(context.Background(), filepath.Join(t.TempDir(), name), opts...)
	if err != nil {
		t.Fatalf("Open(%s): %v", name, err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func testLoadUnsupportedFiles(ctx context.Context, store *Store, worktreeID string) (UnsupportedFileSummary, error) {
	key := UnsupportedFilesMetaKey(worktreeID)
	var raw string
	if err := store.reader.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&raw); err != nil {
		return UnsupportedFileSummary{}, err
	}
	var summary UnsupportedFileSummary
	if err := json.Unmarshal([]byte(raw), &summary); err != nil {
		return UnsupportedFileSummary{}, err
	}
	if summary.ByExtension == nil {
		summary.ByExtension = map[string]int{}
	}
	return summary, nil
}

func testLoadSkippedFileBlockers(ctx context.Context, store *Store, worktreeID string) ([]SkippedFileBlocker, error) {
	key := SkippedFileBlockersMetaKey(worktreeID)
	var raw string
	if err := store.reader.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&raw); err != nil {
		return nil, err
	}
	var blockers []SkippedFileBlocker
	if err := json.Unmarshal([]byte(raw), &blockers); err != nil {
		return nil, err
	}
	if blockers == nil {
		blockers = []SkippedFileBlocker{}
	}
	return blockers, nil
}

func mustIndex(t *testing.T, store *Store, opts IndexOptions) IndexStats {
	t.Helper()
	stats, err := store.IndexWorktree(context.Background(), opts)
	if err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}
	return stats
}

func requireMetaRaw(t *testing.T, ctx context.Context, store *Store, key string) string {
	t.Helper()
	raw, ok, err := testMetaValue(ctx, store, key)
	if err != nil || !ok {
		t.Fatalf("testMetaValue(%q): ok=%t err=%v", key, ok, err)
	}
	return raw
}

func writeTestFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, body := range files {
		writeTestFile(t, root, p, body)
	}
}

func TestUnsupportedFilesTrackingAndReset(t *testing.T) {
	ctx := context.Background()

	t.Run("synthetic 10-unsupported-file repo and reset on 0-change pass", func(t *testing.T) {
		repoDir := t.TempDir()
		writeTestFiles(t, repoDir, map[string]string{
			".gitignore": "ignored.astro\nignored_dir/\n", "NOTES.md": "# Docs\n",
			"package.json": "{}\n", "src/real.ts": "export function realFn() { return 1; }\n",
			"ignored.astro": "---\n---\n<div>ignored</div>\n", "ignored_dir/skip.sql": "SELECT 1;\n",
			"node_modules/pkg/schema.yaml": "name: dep\n", "build/pruned.groovy": "println 'pruned'\n",
		})

		unsupportedFiles := []string{
			"web/page.astro", "web/App.vue", "web/Widget.svelte",
			"infra/main.tf", "infra/policy.hcl", "deploy/values.yaml",
			"db/schema.sql", "jvm/Service.scala", "ci/pipeline.groovy", "scripts/tool.pl",
		}
		for _, p := range unsupportedFiles {
			writeTestFile(t, repoDir, p, "// unsupported fixture\n")
		}

		store := openTransparencyStore(t, "unsupported.sqlite")
		stats := mustIndex(t, store, IndexOptions{WorktreeRoot: repoDir})
		wantByExt := map[string]int{
			".astro": 1, ".vue": 1, ".svelte": 1, ".tf": 1, ".hcl": 1,
			".yaml": 1, ".sql": 1, ".scala": 1, ".groovy": 1, ".pl": 1,
		}
		if stats.FilesIndexed != 1 || stats.FilesSkipped != 0 || stats.UnsupportedFiles != 10 {
			t.Fatalf("stats indexed=%d skipped=%d unsupported=%d, want 1/0/10",
				stats.FilesIndexed, stats.FilesSkipped, stats.UnsupportedFiles)
		}
		if !reflect.DeepEqual(stats.UnsupportedByExtension, wantByExt) {
			t.Fatalf("UnsupportedByExtension = %v, want %v", stats.UnsupportedByExtension, wantByExt)
		}

		loaded, err := testLoadUnsupportedFiles(ctx, store, stats.WorktreeID)
		if err != nil || loaded.Total != 10 || !reflect.DeepEqual(loaded.ByExtension, wantByExt) {
			t.Fatalf("LoadUnsupportedFiles = %+v err=%v, want total=10 %v", loaded, err, wantByExt)
		}
		rawMeta := requireMetaRaw(t, ctx, store, UnsupportedFilesMetaKey(stats.WorktreeID))
		var metaSummary UnsupportedFileSummary
		if err := json.Unmarshal([]byte(rawMeta), &metaSummary); err != nil {
			t.Fatalf("unmarshal unsupported_files %q: %v", rawMeta, err)
		}
		sum := 0
		for _, c := range metaSummary.ByExtension {
			sum += c
		}
		if metaSummary.Total != sum || metaSummary.Total != 10 {
			t.Fatalf("meta total=%d sum=%d raw=%s, want 10", metaSummary.Total, sum, rawMeta)
		}

		// Delete all unsupported files while keeping src/real.ts unchanged (0-change path).
		for _, p := range unsupportedFiles {
			if err := os.Remove(filepath.Join(repoDir, filepath.FromSlash(p))); err != nil {
				t.Fatalf("remove %s: %v", p, err)
			}
		}
		statsAfter := mustIndex(t, store, IndexOptions{WorktreeRoot: repoDir})
		if statsAfter.FilesIndexed != 0 || statsAfter.FilesUnchanged != 1 || statsAfter.UnsupportedFiles != 0 || len(statsAfter.UnsupportedByExtension) != 0 {
			t.Fatalf("after delete stats: %+v", statsAfter)
		}
		if rawAfter := requireMetaRaw(t, ctx, store, UnsupportedFilesMetaKey(statsAfter.WorktreeID)); rawAfter != `{"total":0,"by_extension":{}}` {
			t.Fatalf("raw unsupported_files after delete = %s, want empty JSON object", rawAfter)
		}
		loadedAfter, err := testLoadUnsupportedFiles(ctx, store, statsAfter.WorktreeID)
		if err != nil || loadedAfter.Total != 0 || loadedAfter.ByExtension == nil || len(loadedAfter.ByExtension) != 0 {
			t.Fatalf("loadedAfter = %+v err=%v, want non-nil empty map", loadedAfter, err)
		}
	})

	t.Run("100 percent unsupported repo", func(t *testing.T) {
		repoDir := t.TempDir()
		writeTestFile(t, repoDir, "app/Main.scala", "object Main\n")
		writeTestFile(t, repoDir, "db/init.sql", "CREATE TABLE t (id INT);\n")
		writeTestFile(t, repoDir, "db/seed.SQL", "INSERT INTO t VALUES (1);\n")

		store := openTransparencyStore(t, "all-unsupported.sqlite")
		stats := mustIndex(t, store, IndexOptions{WorktreeRoot: repoDir})
		wantByExt := map[string]int{".scala": 1, ".sql": 2}
		if stats.FilesScanned != 0 || stats.FilesIndexed != 0 || stats.FilesSkipped != 0 || stats.UnsupportedFiles != 3 {
			t.Fatalf("stats scanned=%d indexed=%d skipped=%d unsupported=%d",
				stats.FilesScanned, stats.FilesIndexed, stats.FilesSkipped, stats.UnsupportedFiles)
		}
		if !reflect.DeepEqual(stats.UnsupportedByExtension, wantByExt) {
			t.Fatalf("UnsupportedByExtension = %v, want %v", stats.UnsupportedByExtension, wantByExt)
		}
		if got := requireMetaRaw(t, ctx, store, skippedFilesMetaKey(stats.WorktreeID)); got != "[]" {
			t.Fatalf("skipped_files = %q, want []", got)
		}
		if got := requireMetaRaw(t, ctx, store, SkippedFileBlockersMetaKey(stats.WorktreeID)); got != "[]" {
			t.Fatalf("skipped_file_blockers = %q, want []", got)
		}
	})

	t.Run("pure Go repo reports zero unsupported files", func(t *testing.T) {
		repoDir := t.TempDir()
		writeTestFiles(t, repoDir, map[string]string{
			"go.mod": "module example.com/purego\n\ngo 1.24\n", "go.sum": "",
			"NOTES.md": "# Pure Go\n", "config.json": "{}\n", "notes.txt": "hi\n",
			"deps.lock": "lock\n", "logo.png": "png\n", ".gitignore": "*.tmp\n",
			"main.go": "package main\nfunc main() {}\n",
		})
		store := openTransparencyStore(t, "pure-go.sqlite")
		stats := mustIndex(t, store, IndexOptions{WorktreeRoot: repoDir})
		if stats.FilesIndexed != 1 || stats.UnsupportedFiles != 0 || len(stats.UnsupportedByExtension) != 0 {
			t.Fatalf("pure Go stats: indexed=%d unsupported=%d by_ext=%v",
				stats.FilesIndexed, stats.UnsupportedFiles, stats.UnsupportedByExtension)
		}
		if got := requireMetaRaw(t, ctx, store, UnsupportedFilesMetaKey(stats.WorktreeID)); got != `{"total":0,"by_extension":{}}` {
			t.Fatalf("pure Go unsupported_files = %q, want empty JSON object", got)
		}
	})

	t.Run("supported and unsupported extension sets are disjoint", func(t *testing.T) {
		for ext := range unsupportedSourceExtensions {
			if lang, ok := extLanguageMap[ext]; ok {
				t.Errorf("extension %q in both extLanguageMap (%s) and unsupportedSourceExtensions", ext, lang)
			}
		}
	})

	t.Run("corrupt meta fails closed on Load helpers", func(t *testing.T) {
		repoDir := t.TempDir()
		writeTestFile(t, repoDir, "main.go", "package main\nfunc main() {}\n")
		store := openTransparencyStore(t, "corrupt.sqlite")
		stats := mustIndex(t, store, IndexOptions{WorktreeRoot: repoDir})
		for _, key := range []string{UnsupportedFilesMetaKey(stats.WorktreeID), SkippedFileBlockersMetaKey(stats.WorktreeID)} {
			if _, err := store.writer.ExecContext(ctx,
				`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
				key, "{bad-json"); err != nil {
				t.Fatalf("inject corrupt %s: %v", key, err)
			}
		}
		if _, err := testLoadUnsupportedFiles(ctx, store, stats.WorktreeID); err == nil {
			t.Fatal("testLoadUnsupportedFiles succeeded on corrupt JSON")
		}
		if _, err := testLoadSkippedFileBlockers(ctx, store, stats.WorktreeID); err == nil {
			t.Fatal("testLoadSkippedFileBlockers succeeded on corrupt JSON")
		}
	})
}

func TestSrcBuildDirectoryDiscoveryAndFreshness(t *testing.T) {
	ctx := context.Background()

	t.Run("indexes nested src/build while pruning top-level and non-src build", func(t *testing.T) {
		repoDir := t.TempDir()
		writeTestFiles(t, repoDir, map[string]string{
			"src/build/mod.rs": "pub fn build_mod() {}\n", "crates/foo/src/build/gen.rs": "pub fn generate_code() {}\n",
			"src/internal/build/helper.rs": "pub fn internal_helper() {}\n", "build/out.rs": "pub fn top_level_build_out() {}\n",
			"app/build/out.js": "export function appBuildOut() {}\n", "src/node_modules/dep.js": "export function depNodeMod() {}\n",
		})

		store := openTransparencyStore(t, "src-build.sqlite")
		stats := mustIndex(t, store, IndexOptions{WorktreeRoot: repoDir})
		if stats.FilesIndexed != 3 {
			t.Fatalf("FilesIndexed = %d, want 3", stats.FilesIndexed)
		}
		syms, err := testFindSymbols(ctx, store, "", "")
		if err != nil {
			t.Fatalf("testFindSymbols: %v", err)
		}
		got := make(map[string]bool, len(syms))
		for _, s := range syms {
			got[s.Name] = true
		}
		for _, want := range []string{"build_mod", "generate_code", "internal_helper"} {
			if !got[want] {
				t.Errorf("missing expected symbol %q; got=%v", want, got)
			}
		}
		for _, forbidden := range []string{"top_level_build_out", "appBuildOut", "depNodeMod"} {
			if got[forbidden] {
				t.Errorf("unexpected pruned symbol %q indexed; got=%v", forbidden, got)
			}
		}
	})

	t.Run("explicit gitignore still ignores src/build", func(t *testing.T) {
		repoDir := t.TempDir()
		writeTestFile(t, repoDir, ".gitignore", "src/build/\n")
		writeTestFile(t, repoDir, "src/main.rs", "pub fn main_entry() {}\n")
		writeTestFile(t, repoDir, "src/build/mod.rs", "pub fn ignored_build_mod() {}\n")

		store := openTransparencyStore(t, "gitignore-src-build.sqlite")
		stats := mustIndex(t, store, IndexOptions{WorktreeRoot: repoDir})
		if stats.FilesIndexed != 1 || stats.FilesIgnored < 1 {
			t.Fatalf("indexed=%d ignored=%d, want 1 and >=1", stats.FilesIndexed, stats.FilesIgnored)
		}
		syms, err := testFindSymbols(ctx, store, "", "")
		if err != nil {
			t.Fatalf("testFindSymbols: %v", err)
		}
		for _, s := range syms {
			if s.Name == "ignored_build_mod" {
				t.Fatalf("expected .gitignore'd src/build/mod.rs to be skipped")
			}
		}
	})

	t.Run("hasPrunedDirSegment matches src/build rule", func(t *testing.T) {
		for _, tc := range []struct {
			path string
			want bool
		}{
			{"src/build/mod.rs", false},
			{"crates/foo/src/build/gen.rs", false},
			{"src/internal/build/helper.rs", false},
			{"build/out.rs", true},
			{"app/build/out.js", true},
			{"frontend/build/index.ts", true},
			{"src/build/target/out.rs", true},
			{"src/node_modules/pkg/index.js", true},
			{"vendor/lib/a.go", true},
			{"main.go", false},
		} {
			if got := hasPrunedDirSegment(tc.path); got != tc.want {
				t.Errorf("hasPrunedDirSegment(%q) = %t, want %t", tc.path, got, tc.want)
			}
		}
	})

	t.Run("git freshness tracks src/build as dirty and top-level build as clean", func(t *testing.T) {
		repoDir := t.TempDir()
		runGit := func(args ...string) {
			t.Helper()
			if out, err := exec.CommandContext(ctx, "git", append([]string{"-C", repoDir}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, string(out))
			}
		}
		for _, tc := range [][]string{
			{"init"},
			{"config", "user.email", "test@example.com"},
			{"config", "user.name", "Test User"},
		} {
			runGit(tc...)
		}
		writeTestFile(t, repoDir, "src/lib.rs", "pub fn lib_fn() {}\n")
		runGit("add", ".")
		runGit("commit", "-m", "initial")

		writeTestFile(t, repoDir, "build/out.rs", "pub fn generated_out() {}\n")
		if !isGitWorkingTreeClean(ctx, repoDir) {
			t.Fatal("expected untracked file in pruned top-level build/ to keep tree clean")
		}
		writeTestFile(t, repoDir, "src/build/mod.rs", "pub fn dirty_src_build() {}\n")
		if isGitWorkingTreeClean(ctx, repoDir) {
			t.Fatal("expected untracked file in src/build/ to mark tree dirty")
		}
	})
}

func TestFilesSkippedReconciliationAndSkippedFileBlockers(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	writeTestFiles(t, repoDir, map[string]string{
		"go.mod": "module example.com/skiptest\n\ngo 1.24\n", ".gitignore": "ignored_dir/\n*.gen.go\n",
		"main.go": "package main\n\nfunc main() {}\n", "skip.gen.go": "package main\nfunc SkipGen() {}\n",
		"ignored_dir/a.go": "package ign\nfunc Ign() {}\n",
		"big.go":           "package main\n// " + strings.Repeat("x", 512) + "\nfunc Big() {}\n",
		"huge.sql":         "-- " + strings.Repeat("y", 512) + "\nSELECT 1;\n",
	})

	store := openTransparencyStore(t, "reconcile-blockers.sqlite")
	const maxBytes int64 = 256

	assertSkipped := func(wid string, wantPaths []string, wantBlockers []SkippedFileBlocker) {
		t.Helper()
		rawSkipped := requireMetaRaw(t, ctx, store, skippedFilesMetaKey(wid))
		var gotPaths []string
		if err := json.Unmarshal([]byte(rawSkipped), &gotPaths); err != nil {
			t.Fatalf("unmarshal skipped_files %q: %v", rawSkipped, err)
		}
		if len(wantPaths) == 0 && rawSkipped != "[]" {
			t.Fatalf("empty skipped_files = %q, want []", rawSkipped)
		}
		if !reflect.DeepEqual(gotPaths, wantPaths) {
			t.Fatalf("skipped_files = %v, want %v", gotPaths, wantPaths)
		}
		rawBlockers := requireMetaRaw(t, ctx, store, SkippedFileBlockersMetaKey(wid))
		if len(wantBlockers) == 0 && rawBlockers != "[]" {
			t.Fatalf("empty skipped_file_blockers = %q, want []", rawBlockers)
		}
		gotBlockers, err := testLoadSkippedFileBlockers(ctx, store, wid)
		if err != nil || !reflect.DeepEqual(gotBlockers, wantBlockers) {
			t.Fatalf("LoadSkippedFileBlockers = %+v err=%v, want %+v", gotBlockers, err, wantBlockers)
		}
	}

	wantBig := []SkippedFileBlocker{{
		Path:        "big.go",
		BlockerKind: exactdeadcode.BlockerSkippedSourceFile,
		Detail:      fmt.Sprintf("exceeds max_file_bytes (%d)", maxBytes),
	}}

	// Run 1: cold index with GoTypeCheck.
	stats1 := mustIndex(t, store, IndexOptions{WorktreeRoot: repoDir, MaxFileBytes: maxBytes, GoTypeCheck: true})
	if stats1.FilesIndexed != 1 || stats1.FilesSkipped != 1 || stats1.FilesIgnored < 2 || stats1.FilesUnchanged != 0 || stats1.UnsupportedFiles != 1 || stats1.UnsupportedByExtension[".sql"] != 1 {
		t.Fatalf("run 1 unexpected stats: %+v", stats1)
	}
	assertSkipped(stats1.WorktreeID, []string{"big.go"}, wantBig)

	report, err := store.EvaluateDeadCode(ctx, DeadCodeOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("EvaluateDeadCode: %v", err)
	}
	skippedCount := 0
	for _, b := range report.Analysis.ObservedBlockers {
		if b.Kind == exactdeadcode.BlockerSkippedSourceFile {
			skippedCount++
		}
	}
	if skippedCount != 1 {
		t.Fatalf("EvaluateDeadCode skipped_source_file blockers = %d, want 1; observed=%+v", skippedCount, report.Analysis.ObservedBlockers)
	}

	// Run 2: incremental no-op pass.
	stats2 := mustIndex(t, store, IndexOptions{WorktreeRoot: repoDir, MaxFileBytes: maxBytes})
	if stats2.FilesIndexed != 0 || stats2.FilesUnchanged != 1 || stats2.FilesSkipped != 1 || stats2.FilesIgnored < 2 || stats2.UnsupportedFiles != 1 {
		t.Fatalf("run 2 unexpected stats: %+v", stats2)
	}
	assertSkipped(stats2.WorktreeID, []string{"big.go"}, wantBig)

	// Run 3: delete big.go (0-change pass) resets both meta keys to [].
	if err := os.Remove(filepath.Join(repoDir, "big.go")); err != nil {
		t.Fatalf("remove big.go: %v", err)
	}
	stats3 := mustIndex(t, store, IndexOptions{WorktreeRoot: repoDir, MaxFileBytes: maxBytes})
	if stats3.FilesSkipped != 0 || stats3.FilesUnchanged != 1 {
		t.Fatalf("run 3 unexpected stats: %+v", stats3)
	}
	assertSkipped(stats3.WorktreeID, []string{}, []SkippedFileBlocker{})

	// Run 4 & 5: re-add oversized big.go, then shrink below cap.
	writeTestFile(t, repoDir, "big.go", "package main\n// "+strings.Repeat("z", 512)+"\nfunc Big() {}\n")
	stats4, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir, MaxFileBytes: maxBytes})
	if err != nil || stats4.FilesSkipped != 1 {
		t.Fatalf("run 4: stats=%+v err=%v", stats4, err)
	}
	assertSkipped(stats4.WorktreeID, []string{"big.go"}, wantBig)

	writeTestFile(t, repoDir, "big.go", "package main\nfunc Big() {}\n")
	stats5, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir, MaxFileBytes: maxBytes})
	if err != nil || stats5.FilesIndexed != 1 || stats5.FilesSkipped != 0 {
		t.Fatalf("run 5: stats=%+v err=%v", stats5, err)
	}
	assertSkipped(stats5.WorktreeID, []string{}, []SkippedFileBlocker{})
}

func TestMultiBatchIndexPersistsTransparencyMeta(t *testing.T) {
	prevBatchSize := parseBatchSize
	parseBatchSize = 2
	t.Cleanup(func() { parseBatchSize = prevBatchSize })

	ctx := context.Background()
	repoDir := t.TempDir()
	for i := 1; i <= 5; i++ {
		writeTestFile(t, repoDir, fmt.Sprintf("f%d.go", i), fmt.Sprintf("package multi\nfunc Fn%d() {}\n", i))
	}
	writeTestFile(t, repoDir, "big.go", "package multi\n// "+strings.Repeat("x", 512)+"\nfunc Big() {}\n")
	writeTestFile(t, repoDir, "db/schema.sql", "SELECT 1;\n")
	writeTestFile(t, repoDir, "infra/main.tf", "resource \"null_resource\" \"x\" {}\n")

	store := openTransparencyStore(t, "multibatch.sqlite")
	stats := mustIndex(t, store, IndexOptions{WorktreeRoot: repoDir, MaxFileBytes: 256})
	if stats.FilesIndexed != 5 || stats.FilesSkipped != 1 || stats.UnsupportedFiles != 2 {
		t.Fatalf("multi-batch stats: indexed=%d skipped=%d unsupported=%d, want 5/1/2",
			stats.FilesIndexed, stats.FilesSkipped, stats.UnsupportedFiles)
	}
	loadedUnsupported, err := testLoadUnsupportedFiles(ctx, store, stats.WorktreeID)
	if err != nil || loadedUnsupported.Total != 2 || !reflect.DeepEqual(loadedUnsupported.ByExtension, map[string]int{".sql": 1, ".tf": 1}) {
		t.Fatalf("multi-batch unsupported = %+v err=%v", loadedUnsupported, err)
	}
	loadedBlockers, err := testLoadSkippedFileBlockers(ctx, store, stats.WorktreeID)
	wantBlockers := []SkippedFileBlocker{{
		Path: "big.go", BlockerKind: exactdeadcode.BlockerSkippedSourceFile, Detail: "exceeds max_file_bytes (256)",
	}}
	if err != nil || !reflect.DeepEqual(loadedBlockers, wantBlockers) {
		t.Fatalf("multi-batch blockers = %+v err=%v, want %+v", loadedBlockers, err, wantBlockers)
	}
	if got := requireMetaRaw(t, ctx, store, skippedFilesMetaKey(stats.WorktreeID)); got != `["big.go"]` {
		t.Fatalf("multi-batch skipped_files = %q, want [\"big.go\"]", got)
	}
}

type captureLogHandler struct {
	mu      sync.Mutex
	records []map[string]any
}

func (h *captureLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *captureLogHandler) Handle(_ context.Context, r slog.Record) error {
	entry := map[string]any{"msg": r.Message}
	r.Attrs(func(a slog.Attr) bool { entry[a.Key] = a.Value.Any(); return true })
	h.mu.Lock()
	h.records = append(h.records, entry)
	h.mu.Unlock()
	return nil
}
func (h *captureLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureLogHandler) WithGroup(string) slog.Handler      { return h }

func TestIndexCompleteStructuredLogIncludesTransparencyFields(t *testing.T) {
	repoDir := t.TempDir()
	writeTestFiles(t, repoDir, map[string]string{
		".gitignore": "ignored.go\n", "ignored.go": "package main\nfunc Ign() {}\n",
		"keep.go":   "package main\nfunc Keep() {}\n",
		"big.go":    "package main\n// " + strings.Repeat("x", 512) + "\nfunc Big() {}\n",
		"query.sql": "SELECT 1;\n",
	})

	handler := &captureLogHandler{}
	store := openTransparencyStore(t, "slog.sqlite", WithLogger(slog.New(handler)))
	_ = mustIndex(t, store, IndexOptions{WorktreeRoot: repoDir, MaxFileBytes: 256})

	handler.mu.Lock()
	defer handler.mu.Unlock()
	var found map[string]any
	for _, rec := range handler.records {
		if rec["msg"] == "localgraph index complete" {
			found = rec
			break
		}
	}
	if found == nil {
		t.Fatal("missing 'localgraph index complete' log record")
	}
	for k, want := range map[string]int64{
		"unsupported_files": 1, "files_unchanged": 0, "files_ignored": 1, "files_skipped": 1,
	} {
		if got, ok := found[k]; !ok || got != want {
			t.Errorf("log %q = %v (present=%t), want %d", k, got, ok, want)
		}
	}
}
