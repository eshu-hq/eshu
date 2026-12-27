// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func generateSyntheticGoRepo(tb testing.TB, numPackages, filesPerPkg int) string {
	tb.Helper()
	root := tb.TempDir()

	for p := 0; p < numPackages; p++ {
		pkgName := fmt.Sprintf("pkg%02d", p)
		pkgDir := filepath.Join(root, "internal", pkgName)
		if err := os.MkdirAll(pkgDir, 0o755); err != nil {
			tb.Fatalf("mkdir %q: %v", pkgDir, err)
		}

		for f := 0; f < filesPerPkg; f++ {
			var src string
			if p > 0 && f%5 == 0 {
				prevPkg := fmt.Sprintf("pkg%02d", p-1)
				src = fmt.Sprintf(`package %s

import "example.com/synth/internal/%s"

type Service%d struct{}

func (s *Service%d) Execute%d(v int) int {
	return %s.Compute%d(v) + helper%d_%d(v)
}

func Compute%d(v int) int {
	return helper%d_%d(v)
}

func helper%d_%d(v int) int {
	return v + 1
}
`, pkgName, prevPkg, f, f, f, prevPkg, f, p, f, f, p, f, p, f)
			} else {
				src = fmt.Sprintf(`package %s

type Model%d struct {
	ID int
}

func Compute%d(v int) int {
	return helper%d_%d(v)
}

func helper%d_%d(v int) int {
	return v * 2
}
`, pkgName, f, f, p, f, p, f)
			}

			filePath := filepath.Join(pkgDir, fmt.Sprintf("file_%03d.go", f))
			if err := os.WriteFile(filePath, []byte(src), 0o644); err != nil {
				tb.Fatalf("write %q: %v", filePath, err)
			}
		}
	}
	return root
}

func TestGenerated500FileRepoIncrementalAndQueryLatency(t *testing.T) {
	ctx := context.Background()
	repoDir := generateSyntheticGoRepo(t, 10, 50)

	store, err := Open(ctx, filepath.Join(t.TempDir(), "bench500.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	coldStats, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("cold IndexWorktree(500 files): %v", err)
	}
	if coldStats.FilesIndexed != 500 {
		t.Fatalf("expected 500 files indexed, got %d", coldStats.FilesIndexed)
	}

	// Single-file edit incremental rebuild.
	origBytes, err := os.ReadFile(filepath.Join(repoDir, "internal", "pkg05", "file_000.go"))
	if err != nil {
		t.Fatalf("read target file: %v", err)
	}
	updatedBytes := append(origBytes, []byte("\nfunc AddedInIncremental() int { return Compute0(3) }\n")...)
	if err := os.WriteFile(filepath.Join(repoDir, "internal", "pkg05", "file_000.go"), updatedBytes, 0o644); err != nil {
		t.Fatalf("write edited file: %v", err)
	}

	incStats, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("incremental IndexWorktree(1 file): %v", err)
	}
	if incStats.FilesIndexed != 1 {
		t.Fatalf("expected 1 file re-indexed, got %d", incStats.FilesIndexed)
	}

	// Query latency check.
	qStart := time.Now()
	syms, total, err := store.FindSymbols(ctx, SymbolQuery{Symbol: "Compute0"})
	if err != nil || total == 0 || len(syms) == 0 {
		t.Fatalf("FindSymbols(Compute0): total=%d err=%v", total, err)
	}
	_, _, err = store.GetCallers(ctx, syms[0].UID, 3, 50, 0)
	if err != nil {
		t.Fatalf("GetCallers: %v", err)
	}
	_, err = store.TopHubs(ctx, 20)
	if err != nil {
		t.Fatalf("TopHubs: %v", err)
	}
	_, err = store.ModuleClusters(ctx, 15)
	if err != nil {
		t.Fatalf("ModuleClusters: %v", err)
	}
	queryElapsed := time.Since(qStart)

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	heapMiB := float64(mem.HeapAlloc) / (1024 * 1024)

	t.Logf(
		"500-file Go repo: cold=%dms (nodes=%d edges=%d), incremental_1file=%dms (affected=%d), 4_queries=%s, heap=%.1f MiB",
		coldStats.DurationMS, coldStats.NodesTotal, coldStats.EdgesTotal,
		incStats.DurationMS, incStats.AffectedFiles, queryElapsed, heapMiB,
	)
}

func BenchmarkColdIndex500Files(b *testing.B) {
	ctx := context.Background()
	repoDir := generateSyntheticGoRepo(b, 10, 50)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dbPath := filepath.Join(b.TempDir(), "bench.sqlite")
		store, err := Open(ctx, dbPath)
		if err != nil {
			b.Fatalf("Open: %v", err)
		}
		if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
			b.Fatalf("IndexWorktree: %v", err)
		}
		_ = store.Close()
	}
}

func BenchmarkIncrementalSingleFile500Files(b *testing.B) {
	ctx := context.Background()
	repoDir := generateSyntheticGoRepo(b, 10, 50)
	store, err := Open(ctx, filepath.Join(b.TempDir(), "bench_inc.sqlite"))
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		b.Fatalf("cold IndexWorktree: %v", err)
	}

	target := filepath.Join(repoDir, "internal", "pkg05", "file_005.go")
	baseSrc, err := os.ReadFile(target)
	if err != nil {
		b.Fatalf("read target: %v", err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		src := fmt.Sprintf("%s\n// edit %d\n", string(baseSrc), i)
		if err := os.WriteFile(target, []byte(src), 0o644); err != nil {
			b.Fatalf("write target: %v", err)
		}
		if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
			b.Fatalf("incremental IndexWorktree: %v", err)
		}
	}
}

func BenchmarkGetCallersDepth3(b *testing.B) {
	ctx := context.Background()
	repoDir := generateSyntheticGoRepo(b, 10, 50)
	store, err := Open(ctx, filepath.Join(b.TempDir(), "bench_query.sqlite"))
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		b.Fatalf("IndexWorktree: %v", err)
	}
	syms, _, err := store.FindSymbols(ctx, SymbolQuery{Symbol: "Compute0"})
	if err != nil || len(syms) == 0 {
		b.Fatalf("FindSymbols: %v", err)
	}
	targetUID := syms[0].UID

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := store.GetCallers(ctx, targetUID, 3, 50, 0); err != nil {
			b.Fatalf("GetCallers: %v", err)
		}
	}
}
