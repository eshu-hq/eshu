// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"bytes"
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

// TestGenerated500FileRepoIncrementalAndReadback measures cold and 1-file
// incremental indexing on a 500-file repo and verifies SQLite read-back
// via test helpers (production query-latency coverage lives in eshu-mcp).
func TestGenerated500FileRepoIncrementalAndReadback(t *testing.T) {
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
	const maxIncrementalMS = 1000 // <500ms local target (2x headroom for -race CI runners)
	if incStats.DurationMS > maxIncrementalMS {
		t.Fatalf("incremental 1-file IndexWorktree took %dms, exceeds %dms budget", incStats.DurationMS, maxIncrementalMS)
	}

	// Read-back verification check.
	qStart := time.Now()
	syms, err := testFindSymbols(ctx, store, "Compute0", "")
	if err != nil || len(syms) == 0 {
		t.Fatalf("testFindSymbols(Compute0): len=%d err=%v", len(syms), err)
	}
	if _, err := testGetCallers(ctx, store, syms[0].UID, 3); err != nil {
		t.Fatalf("testGetCallers: %v", err)
	}
	queryElapsed := time.Since(qStart)

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	heapMiB := float64(mem.HeapAlloc) / (1024 * 1024)

	t.Logf(
		"500-file Go repo: cold=%dms (nodes=%d edges=%d), incremental_1file=%dms (affected=%d), readback=%s, heap=%.1f MiB",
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

func TestGenerated500FileRepoSCIPIngestLatency(t *testing.T) {
	ctx := context.Background()
	repoDir := generateSyntheticGoRepo(t, 10, 50)

	store, err := Open(ctx, filepath.Join(t.TempDir(), "bench500-scip.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	coldStats, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("cold IndexWorktree(500 files): %v", err)
	}

	// Build a 500-document SCIP index covering all 500 files (Compute + helper defs + Compute->helper calls).
	docs := make([]scipWireDocument, 0, 500)
	for p := 0; p < 10; p++ {
		pkgName := fmt.Sprintf("pkg%02d", p)
		for f := 0; f < 50; f++ {
			relPath := fmt.Sprintf("internal/%s/file_%03d.go", pkgName, f)
			symCompute := fmt.Sprintf("scip-go gomod example.com/synth 0.1.0 internal/%s/Compute%d().", pkgName, f)
			symHelper := fmt.Sprintf("scip-go gomod example.com/synth 0.1.0 internal/%s/helper%d_%d().", pkgName, p, f)
			computeLine, callLine, helperLine := int32(6), int32(7), int32(10)
			if p > 0 && f%5 == 0 {
				computeLine, callLine, helperLine = int32(10), int32(11), int32(14)
			}
			docs = append(docs, scipWireDocument{
				RelativePath: relPath,
				Occurrences: []scipWireOccurrence{
					scipOcc(symCompute, computeLine, scipRoleDefinition),
					scipOcc(symHelper, callLine, 0),
					scipOcc(symHelper, helperLine, scipRoleDefinition),
				},
			})
		}
	}
	payload := marshalSCIPIndex(t, scipWireIndex{
		ToolName:  "scip-go",
		Documents: docs,
	})

	scipStart := time.Now()
	scipStats, err := store.IngestSCIP(ctx, SCIPImportOptions{
		WorktreeRoot: repoDir,
		Reader:       bytes.NewReader(payload),
	})
	if err != nil {
		t.Fatalf("IngestSCIP(500 docs): %v", err)
	}
	scipWall := time.Since(scipStart)
	if scipStats.CoveredFiles != 500 || scipStats.EdgesWritten != 500 {
		t.Fatalf("IngestSCIP(500 docs) = %+v, want CoveredFiles=500 EdgesWritten=500", scipStats)
	}
	const maxSCIPIngestBudget = 2 * time.Second // ~22-307ms under -race; bounds regression
	if scipWall > maxSCIPIngestBudget {
		t.Fatalf("IngestSCIP(500 docs) wall = %s, exceeds %s budget", scipWall, maxSCIPIngestBudget)
	}

	// Single-file incremental edit after SCIP ingest.
	target := filepath.Join(repoDir, "internal", "pkg05", "file_001.go")
	orig, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read target: %v", err)
	}
	if err := os.WriteFile(target, append(orig, []byte("\n// post-scip edit\n")...), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}
	incStats, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("post-SCIP incremental IndexWorktree: %v", err)
	}
	const maxPostSCIPIncrementalMS = 1000 // <500ms local target (2x headroom for -race CI runners)
	if incStats.DurationMS > maxPostSCIPIncrementalMS {
		t.Fatalf("post-SCIP incremental 1-file IndexWorktree took %dms, exceeds %dms budget", incStats.DurationMS, maxPostSCIPIncrementalMS)
	}

	t.Logf(
		"500-file SCIP ingest: payload=%dB docs=%d covered=%d edges_written=%d edges_total=%d unmatched=%d wall=%s (reported=%dms); cold=%dms (nodes=%d edges=%d); post_scip_inc_1file=%dms (affected=%d)",
		len(payload), scipStats.Documents, scipStats.CoveredFiles, scipStats.EdgesWritten, scipStats.EdgesTotal,
		scipStats.UnmatchedSymbols, scipWall, scipStats.DurationMS,
		coldStats.DurationMS, coldStats.NodesTotal, coldStats.EdgesTotal,
		incStats.DurationMS, incStats.AffectedFiles,
	)
}
