// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestIngestSCIPMaxBytesAndInvalidInputsFailClosed(t *testing.T) {
	ctx := context.Background()
	repoDir, scipIdx := buildTestSCIPFixtureRepo(t)
	dbPath := filepath.Join(t.TempDir(), "scip-bounds.sqlite")

	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}

	payload := marshalSCIPIndex(t, scipIdx)
	if _, err := store.IngestSCIP(ctx, SCIPImportOptions{
		WorktreeRoot: repoDir,
		Reader:       bytes.NewReader(payload),
		MaxBytes:     int64(len(payload) - 1),
	}); !errors.Is(err, ErrSCIPTooLarge) {
		t.Fatalf("oversized SCIP err = %v, want ErrSCIPTooLarge", err)
	}

	if _, err := store.IngestSCIP(ctx, SCIPImportOptions{
		WorktreeRoot: repoDir,
		Reader:       bytes.NewReader([]byte{0xff, 0xff, 0xff, 0xff, 0xff}),
	}); !errors.Is(err, ErrSCIPInvalid) {
		t.Fatalf("corrupt SCIP err = %v, want ErrSCIPInvalid", err)
	}

	if _, err := store.IngestSCIP(ctx, SCIPImportOptions{
		WorktreeRoot: repoDir,
		IndexPath:    filepath.Join(t.TempDir(), "nonexistent.scip"),
	}); err == nil {
		t.Fatal("missing SCIP file succeeded, want error")
	}
}

func TestIngestSCIPConcurrentReadersAndBusyRetry(t *testing.T) {
	ctx := context.Background()
	repoDir, scipIdx := buildTestSCIPFixtureRepo(t)
	dbPath := filepath.Join(t.TempDir(), "scip-conc.sqlite")

	store, err := Open(ctx, dbPath, WithBusyTimeoutMS(40))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}

	payload := marshalSCIPIndex(t, scipIdx)

	var wg sync.WaitGroup
	readErrs := make(chan error, 8)
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				if _, rErr := testFindSymbols(ctx, store, "Caller", ""); rErr != nil {
					readErrs <- rErr
					return
				}
			}
		}()
	}
	for i := 0; i < 3; i++ {
		if _, err := store.IngestSCIP(ctx, SCIPImportOptions{
			WorktreeRoot: repoDir,
			Reader:       bytes.NewReader(payload),
		}); err != nil {
			t.Fatalf("concurrent IngestSCIP #%d: %v", i, err)
		}
	}
	wg.Wait()
	close(readErrs)
	for rErr := range readErrs {
		t.Fatalf("concurrent reader error during IngestSCIP: %v", rErr)
	}

	locker, err := sql.Open("sqlite3", buildSQLiteDSN(dbPath, 50, false))
	if err != nil {
		t.Fatalf("open locker: %v", err)
	}
	defer func() { _ = locker.Close() }()

	tx, err := locker.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin locker tx: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES ('scip_lock_test', '1')`); err != nil {
		_ = tx.Rollback()
		t.Fatalf("acquire write lock: %v", err)
	}

	beforeBusy := testStoreMetrics(store).BusyRetries
	_, busyErr := store.IngestSCIP(ctx, SCIPImportOptions{
		WorktreeRoot: repoDir,
		Reader:       bytes.NewReader(payload),
	})
	_ = tx.Rollback()

	if !errors.Is(busyErr, ErrStoreBusy) {
		t.Fatalf("expected ErrStoreBusy under exclusive lock, got %v", busyErr)
	}
	if testStoreMetrics(store).BusyRetries <= beforeBusy {
		t.Fatalf("expected BusyRetries to increment on lock contention: before=%d after=%d", beforeBusy, testStoreMetrics(store).BusyRetries)
	}
}

func scipLegacyRangeOcc(sym string, line0, startChar, endChar int32, role int32) scipWireOccurrence {
	return scipWireOccurrence{
		Range:       []int32{line0, startChar, endChar},
		Symbol:      sym,
		SymbolRoles: role,
	}
}

func TestIngestSCIPSkipsNonBindableSymbolsAndUnmatchedDefs(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()

	writeTestFile(t, repoDir, "pkg/worker.go", strings.Join([]string{
		"package pkg",                           // line 1
		"",                                      // line 2
		"type TaskRunner struct {",              // line 3
		"\tName string",                         // line 4
		"}",                                     // line 5
		"",                                      // line 6
		"func (t *TaskRunner) run(x int) int {", // line 7
		"\treturn x",                            // line 8
		"}",                                     // line 9
		"",                                      // line 10
		"func Generic[T any](v T) T {",          // line 11
		"\treturn v",                            // line 12
		"}",                                     // line 13
		"",                                      // line 14
		"func Caller(r *TaskRunner) int {",      // line 15
		"\t_ = Generic(1)",                      // line 16
		"\treturn r.run(42)",                    // line 17
		"}",                                     // line 18
	}, "\n")+"\n")

	const (
		symRunner     = "scip-go gomod example.com/app 0.1.0 pkg/TaskRunner#"
		symFieldName  = "scip-go gomod example.com/app 0.1.0 pkg/TaskRunner#Name."
		symRun        = "scip-go gomod example.com/app 0.1.0 pkg/TaskRunner#run(+1)."
		symRunParam   = "scip-go gomod example.com/app 0.1.0 pkg/TaskRunner#run(+1).(x)"
		symGeneric    = "scip-go gomod example.com/app 0.1.0 pkg/Generic()."
		symGenericTP  = "scip-go gomod example.com/app 0.1.0 pkg/Generic().[T]"
		symGenericPar = "scip-go gomod example.com/app 0.1.0 pkg/Generic().(v)"
		symCaller     = "scip-go gomod example.com/app 0.1.0 pkg/Caller()."
		symStaleGhost = "scip-go gomod example.com/app 0.1.0 pkg/Ghost()."
		symPkgNS      = "scip-go gomod example.com/app 0.1.0 pkg/"
	)

	scipIdx := scipWireIndex{
		Documents: []scipWireDocument{
			{
				RelativePath: "pkg/worker.go",
				Occurrences: []scipWireOccurrence{
					scipOcc(symPkgNS, 0, scipRoleDefinition),
					scipOcc(symRunner, 2, scipRoleDefinition),
					scipOcc(symFieldName, 3, scipRoleDefinition),              // unindexed struct field inside TaskRunner span
					scipLegacyRangeOcc(symRun, 6, 22, 25, scipRoleDefinition), // disambiguated method (+1) via legacy Range
					scipOcc(symRunParam, 6, scipRoleDefinition),               // parameter on run's signature line
					scipOcc(symRunParam, 7, 0),                                // reference to parameter x inside run body
					scipOcc(symStaleGhost, 7, 0),                              // reference to stale shifted def
					scipOcc(symGeneric, 10, scipRoleDefinition),
					scipOcc(symGenericTP, 10, scipRoleDefinition),  // type-parameter [T] on Generic signature line
					scipOcc(symGenericPar, 10, scipRoleDefinition), // parameter (v) on Generic signature line
					scipOcc(symGenericTP, 11, 0),                   // reference to [T] inside Generic body
					scipOcc(symGenericPar, 11, 0),                  // reference to (v) inside Generic body
					scipOcc(symCaller, 14, scipRoleDefinition),
					scipOcc(symStaleGhost, 15, scipRoleDefinition), // stale shifted def inside Caller's span
					scipOcc(symFieldName, 15, 0),                   // reference to unindexed field inside Caller
					scipOcc(symGeneric, 15, 0),                     // Caller CALLS Generic
					scipLegacyRangeOcc(symRun, 16, 10, 13, 0),      // Caller CALLS run via legacy Range
				},
			},
		},
	}

	store, err := Open(ctx, filepath.Join(t.TempDir(), "scip-parse.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}

	stats, err := store.IngestSCIP(ctx, SCIPImportOptions{
		WorktreeRoot: repoDir,
		Reader:       bytes.NewReader(marshalSCIPIndex(t, scipIdx)),
	})
	if err != nil {
		t.Fatalf("IngestSCIP: %v", err)
	}

	if stats.EdgesWritten != 2 {
		t.Errorf("EdgesWritten = %d, want 2 (Caller->Generic, Caller->run)", stats.EdgesWritten)
	}
	if stats.UnmatchedSymbols < 4 {
		t.Errorf("UnmatchedSymbols = %d, want >= 4 (field def+ref, stale def+ref)", stats.UnmatchedSymbols)
	}

	// Zero self-edges (no run CALLS run, no Generic CALLS Generic).
	var selfEdges int
	if err := store.reader.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM edges WHERE worktree_id = ? AND source_uid = target_uid`,
		testWorktreeID(store),
	).Scan(&selfEdges); err != nil {
		t.Fatalf("query self edges: %v", err)
	}
	if selfEdges != 0 {
		t.Fatalf("found %d false self-edges (e.g. Foo CALLS Foo), want 0", selfEdges)
	}

	// Disambiguated method TaskRunner#run(+1). must resolve cleanly to Caller CALLS run.
	runSyms, err := testFindSymbols(ctx, store, "run", "")
	if err != nil || len(runSyms) != 1 {
		t.Fatalf("testFindSymbols(run) = %+v, err=%v", runSyms, err)
	}
	runCallers, err := testGetCallers(ctx, store, runSyms[0].UID, 1)
	if err != nil || len(runCallers) != 1 || runCallers[0].Symbol.Name != "Caller" || runCallers[0].ResolutionMethod != ResolutionSCIP {
		t.Fatalf("testGetCallers(run) = %+v, err=%v; want 1 SCIP Caller", runCallers, err)
	}

	// Neither TaskRunner (enclosing unindexed field) nor Caller (enclosing stale Ghost) may have incoming edges.
	for _, symName := range []string{"TaskRunner", "Caller"} {
		syms, err := testFindSymbols(ctx, store, symName, "")
		if err != nil || len(syms) != 1 {
			t.Fatalf("testFindSymbols(%s) = %+v, err=%v", symName, syms, err)
		}
		var incoming int
		if err := store.reader.QueryRowContext(
			ctx,
			`SELECT COUNT(*) FROM edges WHERE worktree_id = ? AND target_uid = ?`,
			testWorktreeID(store), syms[0].UID,
		).Scan(&incoming); err != nil {
			t.Fatalf("count incoming edges for %s: %v", symName, err)
		}
		if incoming != 0 {
			t.Errorf("symbol %s received %d misbound incoming edges, want 0", symName, incoming)
		}
	}
}

func TestIndexWorktreeRetractsDanglingSCIPEdgesWhenTargetDeletedWithoutRawRef(t *testing.T) {
	for _, tc := range []struct {
		name      string
		batchSize int
	}{
		{name: "single_tx", batchSize: 500},
		{name: "multi_batch", batchSize: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origBatch := parseBatchSize
			t.Cleanup(func() { parseBatchSize = origBatch })
			parseBatchSize = tc.batchSize

			ctx := context.Background()
			repoDir := t.TempDir()

			// pkg/a.go has ZERO lexical raw_ref to pkg/b.go or ExactTarget.
			writeTestFile(t, repoDir, "pkg/a.go", strings.Join([]string{
				"package pkg",
				"",
				"func Caller() {",
				"\tHelper()",
				"}",
				"",
				"func Helper() {}",
			}, "\n")+"\n")
			writeTestFile(t, repoDir, "pkg/b.go", strings.Join([]string{
				"package pkg",
				"",
				"func ExactTarget() {}",
			}, "\n")+"\n")
			writeTestFile(t, repoDir, "pkg/c.go", "package pkg\n\nfunc ExtraOne() {}\n")
			writeTestFile(t, repoDir, "pkg/d.go", "package pkg\n\nfunc ExtraTwo() {}\n")

			const (
				symCaller      = "scip-go gomod example.com/app 0.1.0 pkg/Caller()."
				symExactTarget = "scip-go gomod example.com/app 0.1.0 pkg/ExactTarget()."
			)
			scipIdx := scipWireIndex{
				Documents: []scipWireDocument{
					{
						RelativePath: "pkg/a.go",
						Occurrences: []scipWireOccurrence{
							scipOcc(symCaller, 2, scipRoleDefinition),
							scipOcc(symExactTarget, 3, 0),
						},
					},
					{
						RelativePath: "pkg/b.go",
						Occurrences: []scipWireOccurrence{
							scipOcc(symExactTarget, 2, scipRoleDefinition),
						},
					},
				},
			}

			store, err := Open(ctx, filepath.Join(t.TempDir(), "retract-"+tc.name+".sqlite"))
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer func() { _ = store.Close() }()

			if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
				t.Fatalf("IndexWorktree initial: %v", err)
			}
			stats, err := store.IngestSCIP(ctx, SCIPImportOptions{
				WorktreeRoot: repoDir,
				Reader:       bytes.NewReader(marshalSCIPIndex(t, scipIdx)),
			})
			if err != nil || stats.EdgesWritten != 1 {
				t.Fatalf("IngestSCIP stats=%+v err=%v; want 1 edge", stats, err)
			}

			// Delete pkg/b.go (and touch pkg/c.go + pkg/d.go in multi_batch to force applyMultiBatchIndex).
			if err := os.Remove(filepath.Join(repoDir, "pkg", "b.go")); err != nil {
				t.Fatalf("remove pkg/b.go: %v", err)
			}
			if tc.batchSize == 1 {
				writeTestFile(t, repoDir, "pkg/c.go", "package pkg\n\nfunc ExtraOne() { _ = 1 }\n")
				writeTestFile(t, repoDir, "pkg/d.go", "package pkg\n\nfunc ExtraTwo() { _ = 2 }\n")
			}

			if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
				t.Fatalf("IndexWorktree after delete: %v", err)
			}

			// Assert zero dangling edges exist in edges table.
			var dangling int
			if err := store.reader.QueryRowContext(
				ctx,
				`SELECT COUNT(*)
				 FROM edges e
				 LEFT JOIN nodes n ON n.worktree_id = e.worktree_id AND n.uid = e.target_uid
				 WHERE e.worktree_id = ? AND n.uid IS NULL`,
				testWorktreeID(store),
			).Scan(&dangling); err != nil {
				t.Fatalf("count dangling edges: %v", err)
			}
			if dangling != 0 {
				t.Fatalf("found %d dangling edges after deleting SCIP target pkg/b.go, want 0", dangling)
			}

			// Assert pkg/a.go is pruned from scip_covered_files:<worktree_id>.
			var rawCovered string
			if err := store.reader.QueryRowContext(
				ctx,
				`SELECT value FROM meta WHERE key = ?`,
				scipCoveredFilesMetaKey(testWorktreeID(store)),
			).Scan(&rawCovered); err != nil {
				t.Fatalf("read scip_covered_files: %v", err)
			}
			var covered []string
			if err := json.Unmarshal([]byte(rawCovered), &covered); err != nil {
				t.Fatalf("unmarshal scip_covered_files %q: %v", rawCovered, err)
			}
			for _, p := range covered {
				if p == "pkg/a.go" || p == "pkg/b.go" {
					t.Errorf("scip_covered_files still contains invalidated path %q: %v", p, covered)
				}
			}

			// Heuristic Caller -> Helper on pkg/a.go must be restored.
			helperSyms, err := testFindSymbols(ctx, store, "Helper", "")
			if err != nil || len(helperSyms) != 1 {
				t.Fatalf("testFindSymbols(Helper) = %+v, err=%v", helperSyms, err)
			}
			callers, err := testGetCallers(ctx, store, helperSyms[0].UID, 1)
			if err != nil || len(callers) != 1 || callers[0].ResolutionMethod != ResolutionSameFile {
				t.Fatalf("expected restored heuristic Caller->Helper, got %+v err=%v", callers, err)
			}
		})
	}
}

func TestIngestSCIPUnmatchedOrZeroEdgeDocPreservesHeuristicCalls(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()

	writeTestFile(t, repoDir, "pkg/empty_scip.go", "package pkg\n\nfunc Alpha() {\n\tBeta()\n}\n\nfunc Beta() {}\n")
	writeTestFile(t, repoDir, "pkg/def_only.go", "package pkg\n\nfunc Gamma() {\n\tDelta()\n}\n\nfunc Delta() {}\n")

	scipIdx := scipWireIndex{
		Documents: []scipWireDocument{
			{
				RelativePath: "pkg/empty_scip.go",
				Occurrences: []scipWireOccurrence{
					scipOcc("scip-go gomod example.com/app 0.1.0 pkg/NonExistent().", 99, scipRoleDefinition),
				},
			},
			{
				RelativePath: "pkg/def_only.go",
				Occurrences: []scipWireOccurrence{
					scipOcc("scip-go gomod example.com/app 0.1.0 pkg/Gamma().", 2, scipRoleDefinition),
				},
			},
		},
	}

	store, err := Open(ctx, filepath.Join(t.TempDir(), "scip-preserve.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}

	stats, err := store.IngestSCIP(ctx, SCIPImportOptions{
		WorktreeRoot: repoDir,
		Reader:       bytes.NewReader(marshalSCIPIndex(t, scipIdx)),
	})
	if err != nil {
		t.Fatalf("IngestSCIP: %v", err)
	}
	if stats.CoveredFiles != 1 || stats.EdgesWritten != 0 {
		t.Errorf("IngestSCIP stats = %+v, want CoveredFiles=1 EdgesWritten=0", stats)
	}

	// Both pre-existing heuristic CALLS edges must survive intact.
	for _, want := range []struct{ callee, caller string }{
		{callee: "Beta", caller: "Alpha"},
		{callee: "Delta", caller: "Gamma"},
	} {
		syms, err := testFindSymbols(ctx, store, want.callee, "")
		if err != nil || len(syms) != 1 {
			t.Fatalf("testFindSymbols(%s) = %+v, err=%v", want.callee, syms, err)
		}
		callers, err := testGetCallers(ctx, store, syms[0].UID, 1)
		if err != nil || len(callers) != 1 || callers[0].Symbol.Name != want.caller || callers[0].ResolutionMethod != ResolutionSameFile {
			t.Errorf("testGetCallers(%s) = %+v, err=%v; want preserved heuristic %s->%s", want.callee, callers, err, want.caller, want.callee)
		}
	}

	// scip_covered_files must contain only pkg/def_only.go, NOT pkg/empty_scip.go.
	var rawCovered string
	if err := store.reader.QueryRowContext(
		ctx, `SELECT value FROM meta WHERE key = ?`, scipCoveredFilesMetaKey(testWorktreeID(store)),
	).Scan(&rawCovered); err != nil {
		t.Fatalf("read scip_covered_files: %v", err)
	}
	var covered []string
	if err := json.Unmarshal([]byte(rawCovered), &covered); err != nil {
		t.Fatalf("unmarshal scip_covered_files %q: %v", rawCovered, err)
	}
	if strings.Join(covered, ",") != "pkg/def_only.go" {
		t.Errorf("scip_covered_files = %v, want [pkg/def_only.go]", covered)
	}
}
