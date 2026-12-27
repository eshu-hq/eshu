// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func nonNegInt32ToUint64(t *testing.T, v int32) uint64 {
	t.Helper()
	if v < 0 {
		t.Fatalf("unexpected negative int32 %d in SCIP test fixture", v)
	}
	return uint64(v)
}

func marshalSCIPIndex(t *testing.T, idx scipWireIndex) []byte {
	t.Helper()
	var out []byte
	if idx.ToolName != "" {
		var toolInfo []byte
		toolInfo = protowire.AppendTag(toolInfo, 1, protowire.BytesType)
		toolInfo = protowire.AppendString(toolInfo, idx.ToolName)
		var meta []byte
		meta = protowire.AppendTag(meta, 2, protowire.BytesType)
		meta = protowire.AppendBytes(meta, toolInfo)
		out = protowire.AppendTag(out, 1, protowire.BytesType)
		out = protowire.AppendBytes(out, meta)
	}
	for _, d := range idx.Documents {
		var docBytes []byte
		docBytes = protowire.AppendTag(docBytes, 1, protowire.BytesType)
		docBytes = protowire.AppendString(docBytes, d.RelativePath)
		for _, o := range d.Occurrences {
			var occBytes []byte
			if o.HasTypedLine {
				var slr []byte
				slr = protowire.AppendTag(slr, 1, protowire.VarintType)
				slr = protowire.AppendVarint(slr, nonNegInt32ToUint64(t, o.TypedStartLine))
				slr = protowire.AppendTag(slr, 2, protowire.VarintType)
				slr = protowire.AppendVarint(slr, 0)
				slr = protowire.AppendTag(slr, 3, protowire.VarintType)
				slr = protowire.AppendVarint(slr, 10)
				occBytes = protowire.AppendTag(occBytes, 8, protowire.BytesType)
				occBytes = protowire.AppendBytes(occBytes, slr)
			} else if len(o.Range) > 0 {
				var packed []byte
				for _, v := range o.Range {
					packed = protowire.AppendVarint(packed, nonNegInt32ToUint64(t, v))
				}
				occBytes = protowire.AppendTag(occBytes, 1, protowire.BytesType)
				occBytes = protowire.AppendBytes(occBytes, packed)
			}
			occBytes = protowire.AppendTag(occBytes, 2, protowire.BytesType)
			occBytes = protowire.AppendString(occBytes, o.Symbol)
			if o.SymbolRoles != 0 {
				occBytes = protowire.AppendTag(occBytes, 3, protowire.VarintType)
				occBytes = protowire.AppendVarint(occBytes, nonNegInt32ToUint64(t, o.SymbolRoles))
			}
			docBytes = protowire.AppendTag(docBytes, 2, protowire.BytesType)
			docBytes = protowire.AppendBytes(docBytes, occBytes)
		}
		out = protowire.AppendTag(out, 2, protowire.BytesType)
		out = protowire.AppendBytes(out, docBytes)
	}
	return out
}

func writeSCIPIndexFile(t *testing.T, dir, name string, idx scipWireIndex) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, marshalSCIPIndex(t, idx), 0o600); err != nil {
		t.Fatalf("write SCIP index %q: %v", p, err)
	}
	return p
}

func scipOcc(sym string, line0 int32, role int32) scipWireOccurrence {
	return scipWireOccurrence{
		HasTypedLine:   true,
		TypedStartLine: line0,
		Symbol:         sym,
		SymbolRoles:    role,
	}
}

func buildTestSCIPFixtureRepo(t *testing.T) (repoDir string, scipIdx scipWireIndex) {
	t.Helper()
	repoDir = t.TempDir()

	// a.go: Covered by SCIP. Calls Target() in b.go and references Config struct in b.go.
	// Note: two overloaded/duplicate names exist (Target in b.go and c.go) so heuristic
	// resolution CANNOT disambiguate an unqualified/ambiguous call, while SCIP CAN, AND
	// covered.go also has a same-file heuristic call that SCIP supersedes.
	writeTestFile(t, repoDir, "pkg/a.go", strings.Join([]string{
		"package pkg",
		"",
		"func Caller() {",
		"	_ = Config{}",
		"	Helper()",
		"}",
		"",
		"func Helper() {",
		"}",
	}, "\n")+"\n")

	// pkg/b.go: Covered by SCIP. Defines Config struct and ExactTarget function.
	writeTestFile(t, repoDir, "pkg/b.go", strings.Join([]string{
		"package pkg",
		"",
		"type Config struct {",
		"	Name string",
		"}",
		"",
		"func ExactTarget() {",
		"}",
	}, "\n")+"\n")

	// pkg/uncovered.go: NOT in SCIP index; heuristic edges here must remain intact.
	writeTestFile(t, repoDir, "pkg/uncovered.go", strings.Join([]string{
		"package pkg",
		"",
		"func UncoveredCaller() {",
		"	UncoveredCallee()",
		"}",
		"",
		"func UncoveredCallee() {",
		"}",
	}, "\n")+"\n")

	const (
		symCaller      = "scip-go gomod example.com/app 0.1.0 pkg/Caller()."
		symHelper      = "scip-go gomod example.com/app 0.1.0 pkg/Helper()."
		symConfig      = "scip-go gomod example.com/app 0.1.0 pkg/Config#"
		symExactTarget = "scip-go gomod example.com/app 0.1.0 pkg/ExactTarget()."
		symExternal    = "scip-go gomod std 1.0.0 fmt/Println()."
		symStaleLine   = "scip-go gomod example.com/app 0.1.0 pkg/Ghost()."
	)

	scipIdx = scipWireIndex{
		ToolName: "scip-go",
		Documents: []scipWireDocument{
			{
				RelativePath: "pkg/a.go",
				Occurrences: []scipWireOccurrence{
					scipOcc(symCaller, 2, scipRoleDefinition),     // line 3: func Caller()
					scipOcc(symConfig, 3, 0),                      // line 4: _ = Config{} -> REFERENCES
					scipOcc(symExactTarget, 4, 0),                 // line 5: SCIP exact CALLS to ExactTarget
					scipOcc(symExternal, 4, 0),                    // line 5: external unmatched symbol
					scipOcc(symHelper, 7, scipRoleDefinition),     // line 8: func Helper()
					scipOcc(symStaleLine, 99, scipRoleDefinition), // line 100: stale out-of-range def
					scipOcc("local 0", 3, scipRoleDefinition),     // local var ignored
				},
			},
			{
				RelativePath: "pkg/b.go",
				Occurrences: []scipWireOccurrence{
					scipOcc(symConfig, 2, scipRoleDefinition),      // line 3: type Config struct
					scipOcc(symExactTarget, 6, scipRoleDefinition), // line 7: func ExactTarget()
				},
			},
			{
				// Path traversal document must be ignored safely.
				RelativePath: "../escape.go",
				Occurrences: []scipWireOccurrence{
					scipOcc("scip-go gomod bad 0.0.0 bad/Escape().", 0, scipRoleDefinition),
				},
			},
		},
	}
	return repoDir, scipIdx
}

func TestIngestSCIPExactEdgesSupersedeHeuristicsAndPreserveUncovered(t *testing.T) {
	ctx := context.Background()
	repoDir, scipIdx := buildTestSCIPFixtureRepo(t)
	dbPath := filepath.Join(t.TempDir(), "scip.sqlite")

	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}

	// Verify baseline heuristic edge on pkg/a.go (Caller -> Helper via same_file)
	// and confirm heuristic resolution never emits ResolutionSCIP.
	var heuristicSCIPCount int
	if err := store.reader.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM edges WHERE worktree_id = ? AND resolution_method = ?`,
		testWorktreeID(store), ResolutionSCIP,
	).Scan(&heuristicSCIPCount); err != nil {
		t.Fatalf("count heuristic scip edges: %v", err)
	}
	if heuristicSCIPCount != 0 {
		t.Fatalf("heuristic indexing emitted %d %q edges, want 0", heuristicSCIPCount, ResolutionSCIP)
	}

	helperSyms, err := testFindSymbols(ctx, store, "Helper", "")
	if err != nil || len(helperSyms) != 1 {
		t.Fatalf("testFindSymbols(Helper) = %v, %v", helperSyms, err)
	}
	beforeCallers, err := testGetCallers(ctx, store, helperSyms[0].UID, 1)
	if err != nil || len(beforeCallers) != 1 || beforeCallers[0].ResolutionMethod != ResolutionSameFile {
		t.Fatalf("baseline Caller->Helper = %+v, err=%v; want 1 same_file edge", beforeCallers, err)
	}

	nodesBefore, _, err := store.countGraphTotals(ctx, testWorktreeID(store))
	if err != nil {
		t.Fatalf("countGraphTotals before: %v", err)
	}

	scipPath := writeSCIPIndexFile(t, t.TempDir(), "index.scip", scipIdx)
	stats, err := store.IngestSCIP(ctx, SCIPImportOptions{
		WorktreeRoot: repoDir,
		IndexPath:    scipPath,
	})
	if err != nil {
		t.Fatalf("IngestSCIP: %v", err)
	}

	if stats.Documents != 3 {
		t.Errorf("Documents = %d, want 3", stats.Documents)
	}
	if stats.CoveredFiles != 2 {
		t.Errorf("CoveredFiles = %d, want 2 (pkg/a.go, pkg/b.go)", stats.CoveredFiles)
	}
	if stats.EdgesWritten != 2 {
		t.Errorf("EdgesWritten = %d, want 2 (Caller CALLS ExactTarget, Caller REFERENCES Config)", stats.EdgesWritten)
	}
	if stats.UnmatchedSymbols < 2 {
		t.Errorf("UnmatchedSymbols = %d, want >= 2 (external ref + stale-line def)", stats.UnmatchedSymbols)
	}
	if stats.ToolName != "scip-go" {
		t.Errorf("ToolName = %q, want scip-go", stats.ToolName)
	}
	if len(stats.IndexSHA256) != 64 {
		t.Errorf("IndexSHA256 = %q, want 64-char sha256", stats.IndexSHA256)
	}

	// Never fabricate orphan nodes.
	nodesAfter, _, err := store.countGraphTotals(ctx, testWorktreeID(store))
	if err != nil {
		t.Fatalf("countGraphTotals after: %v", err)
	}
	if nodesAfter != nodesBefore {
		t.Fatalf("SCIP fabricated nodes: before=%d after=%d", nodesBefore, nodesAfter)
	}

	// Covered file pkg/a.go: heuristic edge Caller -> Helper was superseded; SCIP CALLS ExactTarget exists.
	afterHelperCallers, err := testGetCallers(ctx, store, helperSyms[0].UID, 1)
	if err != nil {
		t.Fatalf("testGetCallers(Helper) after SCIP: %v", err)
	}
	if len(afterHelperCallers) != 0 {
		t.Errorf("expected heuristic Caller->Helper edge superseded on SCIP-covered file, got %+v", afterHelperCallers)
	}

	exactTargetSyms, err := testFindSymbols(ctx, store, "ExactTarget", "")
	if err != nil || len(exactTargetSyms) != 1 {
		t.Fatalf("testFindSymbols(ExactTarget) = %v, %v", exactTargetSyms, err)
	}
	exactCallers, err := testGetCallers(ctx, store, exactTargetSyms[0].UID, 1)
	if err != nil || len(exactCallers) != 1 {
		t.Fatalf("testGetCallers(ExactTarget) = %+v, err=%v; want 1 SCIP caller", exactCallers, err)
	}
	if exactCallers[0].Symbol.Name != "Caller" || exactCallers[0].ResolutionMethod != ResolutionSCIP {
		t.Errorf("unexpected ExactTarget caller = %+v, want Caller via %q", exactCallers[0], ResolutionSCIP)
	}

	// Config reference must be REFERENCES (not CALLS) with resolution_method='scip'.
	var refKind, refMethod string
	err = store.reader.QueryRowContext(
		ctx,
		`SELECT e.edge_kind, e.resolution_method
		 FROM edges e
		 JOIN nodes dst ON dst.worktree_id = e.worktree_id AND dst.uid = e.target_uid
		 WHERE e.worktree_id = ? AND dst.name = 'Config'`,
		testWorktreeID(store),
	).Scan(&refKind, &refMethod)
	if err != nil {
		t.Fatalf("query Config reference edge: %v", err)
	}
	if refKind != EdgeKindReferences || refMethod != ResolutionSCIP {
		t.Errorf("Config edge = (%q, %q), want (%q, %q)", refKind, refMethod, EdgeKindReferences, ResolutionSCIP)
	}

	// Uncovered file pkg/uncovered.go must retain its heuristic edge intact.
	uncovSyms, err := testFindSymbols(ctx, store, "UncoveredCallee", "")
	if err != nil || len(uncovSyms) != 1 {
		t.Fatalf("testFindSymbols(UncoveredCallee) = %v, %v", uncovSyms, err)
	}
	uncovCallers, err := testGetCallers(ctx, store, uncovSyms[0].UID, 1)
	if err != nil || len(uncovCallers) != 1 || uncovCallers[0].ResolutionMethod != ResolutionSameFile {
		t.Fatalf("uncovered file heuristic edge corrupted: %+v, err=%v", uncovCallers, err)
	}

	// Verify SCIP metadata keys in meta table.
	wtID := testWorktreeID(store)
	for _, key := range []string{
		"scip_index_sha256:" + wtID,
		"scip_indexed_at:" + wtID,
		"scip_tool_name:" + wtID,
		"scip_covered_files:" + wtID,
	} {
		var val string
		if err := store.reader.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&val); err != nil {
			t.Errorf("missing meta key %q: %v", key, err)
		} else if val == "" {
			t.Errorf("empty meta key %q", key)
		}
	}

	var rawCovered string
	if err := store.reader.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, "scip_covered_files:"+wtID).Scan(&rawCovered); err != nil {
		t.Fatalf("read scip_covered_files: %v", err)
	}
	var covered []string
	if err := json.Unmarshal([]byte(rawCovered), &covered); err != nil {
		t.Fatalf("unmarshal scip_covered_files %q: %v", rawCovered, err)
	}
	if strings.Join(covered, ",") != "pkg/a.go,pkg/b.go" {
		t.Errorf("scip_covered_files = %v, want [pkg/a.go pkg/b.go]", covered)
	}

	// Verify Store SCIP counters updated.
	m := testStoreMetrics(store)
	if m.SCIPImports != 1 || m.SCIPFilesCovered != 2 || m.SCIPEdgesWritten != 2 || m.SCIPUnmatchedSymbols < 2 {
		t.Errorf("unexpected StoreMetrics SCIP counters: %+v", m)
	}

	// Idempotency: repeated IngestSCIP produces identical edge count and zero duplicates.
	_, edgesBeforeRepeat, err := store.countGraphTotals(ctx, wtID)
	if err != nil {
		t.Fatalf("countGraphTotals before repeat: %v", err)
	}
	stats2, err := store.IngestSCIP(ctx, SCIPImportOptions{
		WorktreeRoot: repoDir,
		Reader:       bytes.NewReader(marshalSCIPIndex(t, scipIdx)),
	})
	if err != nil {
		t.Fatalf("second IngestSCIP: %v", err)
	}
	_, edgesAfterRepeat, err := store.countGraphTotals(ctx, wtID)
	if err != nil {
		t.Fatalf("countGraphTotals after repeat: %v", err)
	}
	if stats2.EdgesWritten != stats.EdgesWritten || edgesAfterRepeat != edgesBeforeRepeat {
		t.Fatalf("IngestSCIP not idempotent: stats2=%+v edgesBefore=%d edgesAfter=%d", stats2, edgesBeforeRepeat, edgesAfterRepeat)
	}
}

func TestIngestSCIPIncrementalEditRetractsStaleSCIPEdges(t *testing.T) {
	ctx := context.Background()
	repoDir, scipIdx := buildTestSCIPFixtureRepo(t)
	dbPath := filepath.Join(t.TempDir(), "scip-incr.sqlite")

	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree initial: %v", err)
	}
	if _, err := store.IngestSCIP(ctx, SCIPImportOptions{
		WorktreeRoot: repoDir,
		Reader:       bytes.NewReader(marshalSCIPIndex(t, scipIdx)),
	}); err != nil {
		t.Fatalf("IngestSCIP: %v", err)
	}

	// Edit pkg/a.go and re-run incremental IndexWorktree.
	writeTestFile(t, repoDir, "pkg/a.go", strings.Join([]string{
		"package pkg",
		"",
		"func Caller() {",
		"	Helper()",
		"}",
		"",
		"func Helper() {",
		"	_ = 1",
		"}",
	}, "\n")+"\n")

	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree incremental: %v", err)
	}

	// Stale SCIP edge on pkg/a.go must be retracted; heuristic Caller -> Helper must be back.
	var scipEdgesOnA int
	if err := store.reader.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM edges WHERE worktree_id = ? AND source_path = 'pkg/a.go' AND resolution_method = ?`,
		testWorktreeID(store), ResolutionSCIP,
	).Scan(&scipEdgesOnA); err != nil {
		t.Fatalf("count scip edges on pkg/a.go: %v", err)
	}
	if scipEdgesOnA != 0 {
		t.Fatalf("expected 0 stale SCIP edges on edited pkg/a.go, got %d", scipEdgesOnA)
	}

	helperSyms, err := testFindSymbols(ctx, store, "Helper", "")
	if err != nil || len(helperSyms) != 1 {
		t.Fatalf("testFindSymbols(Helper) = %v, %v", helperSyms, err)
	}
	callers, err := testGetCallers(ctx, store, helperSyms[0].UID, 1)
	if err != nil || len(callers) != 1 || callers[0].ResolutionMethod != ResolutionSameFile {
		t.Fatalf("expected fallback to heuristic same_file Caller->Helper, got %+v err=%v", callers, err)
	}

	// scip_covered_files meta must no longer list pkg/a.go.
	var rawCovered string
	if err := store.reader.QueryRowContext(
		ctx,
		`SELECT value FROM meta WHERE key = ?`,
		"scip_covered_files:"+testWorktreeID(store),
	).Scan(&rawCovered); err != nil {
		t.Fatalf("read scip_covered_files after edit: %v", err)
	}
	var covered []string
	if err := json.Unmarshal([]byte(rawCovered), &covered); err != nil {
		t.Fatalf("unmarshal scip_covered_files: %v", err)
	}
	for _, p := range covered {
		if p == "pkg/a.go" {
			t.Errorf("scip_covered_files still contains edited file pkg/a.go: %v", covered)
		}
	}
}

func TestParseSCIPSymbolAndMatchDefinitionNode(t *testing.T) {
	cases := []struct {
		sym      string
		wantName string
		bindable bool
		valid    bool
	}{
		{sym: "scip-go gomod example.com/app 0.1.0 pkg/TaskRunner#run(+1).", wantName: "run", bindable: true, valid: true},
		{sym: "scip-go gomod example.com/app 0.1.0 pkg/Config#", wantName: "Config", bindable: true, valid: true},
		{sym: "scip-go gomod example.com/app 0.1.0 pkg/Version.", wantName: "Version", bindable: true, valid: true},
		{sym: "scip-rust cargo app 0.1.0 crate/my_macro!", wantName: "my_macro", bindable: true, valid: true},
		{sym: "scip-go gomod example.com/app 0.1.0 pkg/Foo().(x)", bindable: false, valid: true},
		{sym: "scip-go gomod example.com/app 0.1.0 pkg/Foo().[T]", bindable: false, valid: true},
		{sym: "scip-go gomod example.com/app 0.1.0 pkg/", bindable: false, valid: true},
		{sym: "scip-go gomod example.com/app 0.1.0 pkg/Meta:", bindable: false, valid: true},
		{sym: "not-a-valid-scip-symbol", bindable: false, valid: false},
	}
	for _, tc := range cases {
		got := parseSCIPSymbol(tc.sym)
		if got.valid != tc.valid || got.bindable != tc.bindable || got.descName != tc.wantName {
			t.Errorf("parseSCIPSymbol(%q) = %+v, want valid=%v bindable=%v name=%q", tc.sym, got, tc.valid, tc.bindable, tc.wantName)
		}
	}

	// Constructor <init> binds to Java constructor method TaskRunner, never to enclosing class or unrelated method.
	nodes := []scipNodeSpan{
		{UID: "cls", Path: "TaskRunner.java", Name: "TaskRunner", Kind: "class", StartLine: 10, EndLine: 30},
		{UID: "ctor", Path: "TaskRunner.java", Name: "TaskRunner", Kind: "method", StartLine: 14, EndLine: 16},
		{UID: "other", Path: "TaskRunner.java", Name: "compute", Kind: "method", StartLine: 20, EndLine: 25},
	}
	initSym := parseSCIPSymbol("scip-java maven com.example/app 1.0 com/example/TaskRunner#`<init>`().")
	if !initSym.valid || !initSym.bindable || initSym.descName != "<init>" || initSym.parentTypeName != "TaskRunner" {
		t.Fatalf("unexpected parsed <init> symbol: %+v", initSym)
	}
	if n, ok := matchSCIPDefinitionNode(nodes, 14, initSym); !ok || n.UID != "ctor" {
		t.Errorf("matchSCIPDefinitionNode(<init>@14) = (%+v, %v), want ctor", n, ok)
	}
	if n, ok := matchSCIPDefinitionNode(nodes, 11, initSym); ok {
		t.Errorf("matchSCIPDefinitionNode(<init>@11 inside class only) = %+v, want unmatched", n)
	}
	if n, ok := matchSCIPDefinitionNode(nodes, 21, initSym); ok {
		t.Errorf("matchSCIPDefinitionNode(<init>@21 inside unrelated method) = %+v, want unmatched", n)
	}
}
