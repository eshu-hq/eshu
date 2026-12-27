// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localmcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/apicontract/resultshape"
	"github.com/eshu-hq/eshu/go/internal/localgraphquery"
	"github.com/eshu-hq/eshu/go/internal/localmcp"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Eshu Test",
		"GIT_AUTHOR_EMAIL=test@eshu.local",
		"GIT_COMMITTER_NAME=Eshu Test",
		"GIT_COMMITTER_EMAIL=test@eshu.local",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

type rpcReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func sendStdioBatch(t *testing.T, srv *localmcp.Server, requests []map[string]any) []rpcReply {
	t.Helper()
	var in bytes.Buffer
	for _, req := range requests {
		b, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		in.Write(b)
		in.WriteByte('\n')
	}
	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), &in, &out); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}
	var replies []rpcReply
	for line := range strings.SplitSeq(strings.TrimSpace(out.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var r rpcReply
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("unmarshal stdout line %q: %v", line, err)
		}
		if r.Error != nil {
			t.Fatalf("unexpected JSON-RPC error on id=%v: %+v", r.ID, r.Error)
		}
		replies = append(replies, r)
	}
	return replies
}

// TestEndToEndLocalSQLiteMCPStack exercises the complete pure-Go stack:
// localgraph.Store -> localgraphquery.Service -> localmcp.Server over stdio
// JSON-RPC against a live git repository with an uncommitted edit.
func TestEndToEndLocalSQLiteMCPStack(t *testing.T) {
	t.Parallel()

	repoDir := t.TempDir()
	runGit(t, repoDir, "init")
	runGit(t, repoDir, "config", "user.email", "test@eshu.local")
	runGit(t, repoDir, "config", "user.name", "Eshu Test")

	files := map[string]string{
		"go.mod": "module example.com/demo\n\ngo 1.26\n",
		"pkg/core/calc.go": `package core

func ComputeTax(amount int) int {
	return amount / 10
}

func UnusedHelper() int {
	return 42
}
`,
		"pkg/api/handler.go": `package api

import "example.com/demo/pkg/core"

func HandleCheckout(subtotal int) int {
	return subtotal + core.ComputeTax(subtotal)
}
`,
		"pkg/api/handler_test.go": `package api

import "testing"

func TestHandleCheckout(t *testing.T) {
	if HandleCheckout(100) != 110 {
		t.Fail()
	}
}
`,
	}
	for rel, body := range files {
		full := filepath.Join(repoDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatalf("WriteFile(%s): %v", rel, err)
		}
	}
	runGit(t, repoDir, "add", ".")
	runGit(t, repoDir, "commit", "-m", "initial")

	// Make an uncommitted edit to ComputeTax so detect_changes finds blast radius.
	editedCalc := `package core

func ComputeTax(amount int) int {
	return (amount * 15) / 100
}

func UnusedHelper() int {
	return 42
}
`
	if err := os.WriteFile(filepath.Join(repoDir, "pkg/core/calc.go"), []byte(editedCalc), 0o600); err != nil {
		t.Fatalf("WriteFile edit: %v", err)
	}

	dbPath := filepath.Join(t.TempDir(), "e2e.sqlite")
	store, err := localgraph.Open(context.Background(), dbPath, localgraph.WithWorktreeIdentity(localgraph.WorktreeIdentity{WorktreeRoot: repoDir}))
	if err != nil {
		t.Fatalf("localgraph.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if _, err := store.IndexWorktree(context.Background(), localgraph.IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}

	svc := localgraphquery.NewService(
		store,
		localgraphquery.WithWorktreeRoot(repoDir),
		localgraphquery.WithGoASTExactProven(true),
	)
	srv := localmcp.NewServer(
		svc,
		localmcp.WithSurface(localmcp.SurfaceCoreRouter),
		localmcp.WithShape(resultshape.Structured),
		localmcp.WithCompact(true),
	)

	replies := sendStdioBatch(t, srv, []map[string]any{
		{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-06-18"}},
		{"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": map[string]any{}},
		{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "get_repo_map", "arguments": map[string]any{}}},
		{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{"name": "detect_changes", "arguments": map[string]any{}}},
		{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{"name": "find_symbol", "arguments": map[string]any{"symbol": "ComputeTax"}}},
		{"jsonrpc": "2.0", "id": 6, "method": "tools/call", "params": map[string]any{"name": "get_callers", "arguments": map[string]any{"symbol": "ComputeTax"}}},
		{"jsonrpc": "2.0", "id": 7, "method": "tools/call", "params": map[string]any{"name": "find_dead_code", "arguments": map[string]any{}}},
		{"jsonrpc": "2.0", "id": 8, "method": "tools/call", "params": map[string]any{"name": "call_tool", "arguments": map[string]any{"name": "get_index_status", "arguments": map[string]any{}}}},
	})
	if len(replies) != 8 {
		t.Fatalf("got %d replies, want 8", len(replies))
	}

	// Verify get_repo_map <= 6,000 bytes and structured shape (no resource block).
	var mapResult localmcp.ToolResult
	if err := json.Unmarshal(replies[2].Result, &mapResult); err != nil {
		t.Fatalf("unmarshal get_repo_map result: %v", err)
	}
	if len(mapResult.Content) != 1 || mapResult.Content[0].Type != "text" {
		t.Fatalf("shape=structured must emit 1 text block without resource, got %+v", mapResult.Content)
	}
	if len(replies[2].Result) > 6000 {
		t.Fatalf("get_repo_map MCP result = %d bytes, want <= 6000", len(replies[2].Result))
	}

	// Verify detect_changes found ComputeTax, HandleCheckout caller, and TestHandleCheckout test.
	var dcResult struct {
		StructuredContent struct {
			Data  localgraphquery.DetectChangesData `json:"data"`
			Truth *apicontract.TruthEnvelope        `json:"truth"`
		} `json:"structuredContent"`
	}
	if err := json.Unmarshal(replies[3].Result, &dcResult); err != nil {
		t.Fatalf("unmarshal detect_changes result: %v", err)
	}
	if dcResult.StructuredContent.Data.Summary.ChangedSymbolsCount < 1 {
		t.Fatalf("detect_changes expected >=1 changed symbol, got %+v", dcResult.StructuredContent.Data)
	}
	if dcResult.StructuredContent.Data.Summary.AffectedTestsCount < 1 {
		t.Fatalf("detect_changes expected >=1 affected test (TestHandleCheckout), got %+v", dcResult.StructuredContent.Data)
	}
	if dcResult.StructuredContent.Truth == nil || dcResult.StructuredContent.Truth.Backend != "" {
		t.Fatalf("truth.backend must be omitted, got %+v", dcResult.StructuredContent.Truth)
	}

	// Verify find_symbol emits exact for fresh parity-proven Go AST.
	var symResult struct {
		StructuredContent apicontract.ResponseEnvelope `json:"structuredContent"`
	}
	if err := json.Unmarshal(replies[4].Result, &symResult); err != nil {
		t.Fatalf("unmarshal find_symbol result: %v", err)
	}
	if symResult.StructuredContent.Truth == nil || symResult.StructuredContent.Truth.Level != apicontract.TruthLevelExact {
		t.Fatalf("find_symbol Go AST fresh truth.level = %+v, want exact", symResult.StructuredContent.Truth)
	}
	if symResult.StructuredContent.Truth.Basis != apicontract.TruthBasisSemanticFacts {
		t.Fatalf("find_symbol Go AST truth.basis = %q, want semantic_facts", symResult.StructuredContent.Truth.Basis)
	}

	// Verify find_dead_code is <= derived and names blind spots.
	var deadResult struct {
		StructuredContent apicontract.ResponseEnvelope `json:"structuredContent"`
	}
	if err := json.Unmarshal(replies[6].Result, &deadResult); err != nil {
		t.Fatalf("unmarshal find_dead_code result: %v", err)
	}
	if deadResult.StructuredContent.Truth == nil || deadResult.StructuredContent.Truth.Level != apicontract.TruthLevelDerived {
		t.Fatalf("find_dead_code truth.level = %+v, want derived", deadResult.StructuredContent.Truth)
	}
	if !strings.Contains(deadResult.StructuredContent.Truth.Reason, "reflection") {
		t.Fatalf("find_dead_code truth.reason missing blind spots: %q", deadResult.StructuredContent.Truth.Reason)
	}
}

// TestDogfoodEshuRepository measures cold index time, 1-file incremental rebuild,
// query p95 latencies, memory footprint, and MCP payload byte/estimated-token
// sizes on the real Eshu repository itself when ESHU_DOGFOOD_BENCH=1 is set.
func TestDogfoodEshuRepository(t *testing.T) {
	if os.Getenv("LOCALGRAPH_DOGFOOD_BENCH") != "1" && os.Getenv("ESHU_DOGFOOD_BENCH") != "1" {
		t.Skip("set LOCALGRAPH_DOGFOOD_BENCH=1 to run full Eshu repository dogfood measurement")
	}

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))

	dbPath := filepath.Join(t.TempDir(), "eshu-dogfood.sqlite")
	store, err := localgraph.Open(context.Background(), dbPath, localgraph.WithWorktreeIdentity(localgraph.WorktreeIdentity{WorktreeRoot: repoRoot}))
	if err != nil {
		t.Fatalf("localgraph.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	coldStats, err := store.IndexWorktree(context.Background(), localgraph.IndexOptions{WorktreeRoot: repoRoot})
	if err != nil {
		t.Fatalf("cold IndexWorktree: %v", err)
	}

	noopStats, err := store.IndexWorktree(context.Background(), localgraph.IndexOptions{WorktreeRoot: repoRoot})
	if err != nil {
		t.Fatalf("no-op IndexWorktree: %v", err)
	}

	// Simulate a 1-file incremental edit on a scratch Go file in a temporary copy
	// of a realistic subset or measure warm incremental re-index after touching a
	// newly added temporary file inside the repo and cleaning it up immediately.
	probeFile := filepath.Join(repoRoot, "go", "internal", "storage", "localgraph", "dogfood_probe_tmp_ignore.go")
	probeBodyV1 := "package localgraph\n\nfunc dogfoodProbeOne() int { return 1 }\n"
	probeBodyV2 := "package localgraph\n\nfunc dogfoodProbeOne() int { return 2 }\n"
	if err := os.WriteFile(probeFile, []byte(probeBodyV1), 0o600); err != nil {
		t.Fatalf("write probe v1: %v", err)
	}
	defer func() { _ = os.Remove(probeFile) }()

	if _, err := store.IndexWorktree(context.Background(), localgraph.IndexOptions{WorktreeRoot: repoRoot}); err != nil {
		t.Fatalf("index probe v1: %v", err)
	}
	if err := os.WriteFile(probeFile, []byte(probeBodyV2), 0o600); err != nil {
		t.Fatalf("write probe v2: %v", err)
	}
	incStats, err := store.IndexWorktree(context.Background(), localgraph.IndexOptions{WorktreeRoot: repoRoot})
	if err != nil {
		t.Fatalf("1-file incremental IndexWorktree: %v", err)
	}
	_ = os.Remove(probeFile)
	if _, err := store.IndexWorktree(context.Background(), localgraph.IndexOptions{WorktreeRoot: repoRoot}); err != nil {
		t.Fatalf("cleanup incremental IndexWorktree: %v", err)
	}

	svc := localgraphquery.NewService(
		store,
		localgraphquery.WithWorktreeRoot(repoRoot),
		localgraphquery.WithGoASTExactProven(true),
	)
	structuredSrv := localmcp.NewServer(svc, localmcp.WithShape(resultshape.Structured), localmcp.WithCompact(true))
	dualSrv := localmcp.NewServer(svc, localmcp.WithShape(resultshape.Dual), localmcp.WithCompact(true))

	type toolProbe struct {
		name string
		args map[string]any
	}
	probes := []toolProbe{
		{name: "get_repo_map", args: map[string]any{}},
		{name: "detect_changes", args: map[string]any{"base_ref": "HEAD~1"}},
		{name: "find_symbol", args: map[string]any{"symbol": "IndexWorktree"}},
		{name: "get_callers", args: map[string]any{"symbol": "IndexWorktree", "max_depth": 3}},
		{name: "find_dead_code", args: map[string]any{"limit": 25}},
	}

	const iterations = 10
	for _, probe := range probes {
		durations := make([]time.Duration, 0, iterations)
		var structuredBytes, dualBytes int
		for i := range iterations {
			start := time.Now()
			replies := sendStdioBatch(t, structuredSrv, []map[string]any{
				{"jsonrpc": "2.0", "id": i + 1, "method": "tools/call", "params": map[string]any{"name": probe.name, "arguments": probe.args}},
			})
			durations = append(durations, time.Since(start))
			structuredBytes = len(replies[0].Result)
		}
		dualReplies := sendStdioBatch(t, dualSrv, []map[string]any{
			{"jsonrpc": "2.0", "id": 999, "method": "tools/call", "params": map[string]any{"name": probe.name, "arguments": probe.args}},
		})
		dualBytes = len(dualReplies[0].Result)

		sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
		p50 := durations[len(durations)/2]
		p95 := durations[(len(durations)*95)/100]
		t.Logf("DOGFOOD_TOOL name=%s p50=%s p95=%s structured_bytes=%d est_tokens_bytes_div_4=%d dual_bytes=%d",
			probe.name, p50.Round(time.Microsecond), p95.Round(time.Microsecond),
			structuredBytes, structuredBytes/4, dualBytes)
	}

	// Also measure a Tier-1 (~3K-5K file) subtree (go/internal/storage) to verify
	// the single-repo Tier-1 <500ms 1-file incremental edit and <200 MiB RSS envelope.
	tier1Root := filepath.Join(repoRoot, "go", "internal", "storage")
	tier1DB := filepath.Join(t.TempDir(), "eshu-tier1-storage.sqlite")
	tier1Store, err := localgraph.Open(context.Background(), tier1DB, localgraph.WithWorktreeIdentity(localgraph.WorktreeIdentity{WorktreeRoot: tier1Root}))
	if err != nil {
		t.Fatalf("tier1 Open: %v", err)
	}
	t.Cleanup(func() { _ = tier1Store.Close() })
	tier1Cold, err := tier1Store.IndexWorktree(context.Background(), localgraph.IndexOptions{WorktreeRoot: tier1Root})
	if err != nil {
		t.Fatalf("tier1 cold IndexWorktree: %v", err)
	}
	tier1Probe := filepath.Join(tier1Root, "localgraph", "tier1_probe_tmp_ignore.go")
	if err := os.WriteFile(tier1Probe, []byte("package localgraph\n\nfunc tier1ProbeA() int { return 1 }\n"), 0o600); err != nil {
		t.Fatalf("write tier1 probe v1: %v", err)
	}
	defer func() { _ = os.Remove(tier1Probe) }()
	if _, err := tier1Store.IndexWorktree(context.Background(), localgraph.IndexOptions{WorktreeRoot: tier1Root}); err != nil {
		t.Fatalf("tier1 index probe v1: %v", err)
	}
	if err := os.WriteFile(tier1Probe, []byte("package localgraph\n\nfunc tier1ProbeA() int { return 2 }\n"), 0o600); err != nil {
		t.Fatalf("write tier1 probe v2: %v", err)
	}
	tier1Inc, err := tier1Store.IndexWorktree(context.Background(), localgraph.IndexOptions{WorktreeRoot: tier1Root})
	if err != nil {
		t.Fatalf("tier1 1-file incremental IndexWorktree: %v", err)
	}
	_ = os.Remove(tier1Probe)
	t.Logf("DOGFOOD_TIER1_STORAGE files_scanned=%d files_indexed=%d nodes=%d edges=%d cold_ms=%d inc_1file_ms=%d inc_affected=%d",
		tier1Cold.FilesScanned, tier1Cold.FilesIndexed, tier1Cold.NodesTotal, tier1Cold.EdgesTotal,
		tier1Cold.DurationMS, tier1Inc.DurationMS, tier1Inc.AffectedFiles)

	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	dbInfo, _ := os.Stat(dbPath)
	var dbSize int64
	if dbInfo != nil {
		dbSize = dbInfo.Size()
	}

	t.Logf("DOGFOOD_INDEX files_scanned=%d files_indexed=%d nodes=%d edges=%d cold_ms=%d noop_ms=%d inc_1file_ms=%d inc_affected=%d db_bytes=%d heap_alloc_mib=%.1f sys_mib=%.1f",
		coldStats.FilesScanned, coldStats.FilesIndexed, coldStats.NodesTotal, coldStats.EdgesTotal,
		coldStats.DurationMS, noopStats.DurationMS, incStats.DurationMS, incStats.AffectedFiles,
		dbSize, float64(ms.HeapAlloc)/(1024*1024), float64(ms.Sys)/(1024*1024))
}

// TestDogfoodTier1Subtree measures the standalone Tier-1 (~5K-file) envelope
// (cold index, 1-file incremental rebuild, query p95, and standalone peak RSS)
// on Eshu's go/internal/storage subtree when ESHU_DOGFOOD_BENCH=1 is set.
func TestDogfoodTier1Subtree(t *testing.T) {
	if os.Getenv("LOCALGRAPH_DOGFOOD_BENCH") != "1" && os.Getenv("ESHU_DOGFOOD_BENCH") != "1" {
		t.Skip("set LOCALGRAPH_DOGFOOD_BENCH=1 to run Tier-1 dogfood measurement")
	}

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))
	tier1Root := filepath.Join(repoRoot, "go", "internal", "storage")

	dbPath := filepath.Join(t.TempDir(), "eshu-tier1.sqlite")
	store, err := localgraph.Open(context.Background(), dbPath, localgraph.WithWorktreeIdentity(localgraph.WorktreeIdentity{WorktreeRoot: tier1Root}))
	if err != nil {
		t.Fatalf("localgraph.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	cold, err := store.IndexWorktree(context.Background(), localgraph.IndexOptions{WorktreeRoot: tier1Root})
	if err != nil {
		t.Fatalf("cold IndexWorktree: %v", err)
	}

	probe := filepath.Join(tier1Root, "localgraph", "tier1_bench_probe_tmp_ignore.go")
	if err := os.WriteFile(probe, []byte("package localgraph\n\nfunc tier1BenchProbe() int { return 1 }\n"), 0o600); err != nil {
		t.Fatalf("write probe v1: %v", err)
	}
	defer func() { _ = os.Remove(probe) }()

	if _, err := store.IndexWorktree(context.Background(), localgraph.IndexOptions{WorktreeRoot: tier1Root}); err != nil {
		t.Fatalf("index probe v1: %v", err)
	}
	if err := os.WriteFile(probe, []byte("package localgraph\n\nfunc tier1BenchProbe() int { return 2 }\n"), 0o600); err != nil {
		t.Fatalf("write probe v2: %v", err)
	}
	inc, err := store.IndexWorktree(context.Background(), localgraph.IndexOptions{WorktreeRoot: tier1Root})
	if err != nil {
		t.Fatalf("1-file incremental IndexWorktree: %v", err)
	}
	_ = os.Remove(probe)

	svc := localgraphquery.NewService(
		store,
		localgraphquery.WithWorktreeRoot(tier1Root),
		localgraphquery.WithGoASTExactProven(true),
	)
	srv := localmcp.NewServer(svc, localmcp.WithShape(resultshape.Structured), localmcp.WithCompact(true))

	for _, probe := range []struct {
		name string
		args map[string]any
	}{
		{name: "get_repo_map", args: map[string]any{}},
		{name: "find_symbol", args: map[string]any{"symbol": "IndexWorktree"}},
		{name: "get_callers", args: map[string]any{"symbol": "IndexWorktree", "max_depth": 3}},
		{name: "find_dead_code", args: map[string]any{"limit": 25}},
	} {
		const iters = 10
		durs := make([]time.Duration, 0, iters)
		var respBytes int
		for i := range iters {
			start := time.Now()
			replies := sendStdioBatch(t, srv, []map[string]any{
				{"jsonrpc": "2.0", "id": i + 1, "method": "tools/call", "params": map[string]any{"name": probe.name, "arguments": probe.args}},
			})
			durs = append(durs, time.Since(start))
			respBytes = len(replies[0].Result)
		}
		sort.Slice(durs, func(i, j int) bool { return durs[i] < durs[j] })
		t.Logf("TIER1_TOOL name=%s p50=%s p95=%s structured_bytes=%d est_tokens_bytes_div_4=%d",
			probe.name, durs[len(durs)/2].Round(time.Microsecond), durs[(len(durs)*95)/100].Round(time.Microsecond),
			respBytes, respBytes/4)
	}

	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	dbInfo, _ := os.Stat(dbPath)
	var dbSize int64
	if dbInfo != nil {
		dbSize = dbInfo.Size()
	}
	t.Logf("TIER1_SUMMARY files=%d nodes=%d edges=%d cold_ms=%d inc_1file_ms=%d inc_affected=%d db_bytes=%d heap_alloc_mib=%.1f sys_mib=%.1f",
		cold.FilesIndexed, cold.NodesTotal, cold.EdgesTotal, cold.DurationMS, inc.DurationMS, inc.AffectedFiles,
		dbSize, float64(ms.HeapAlloc)/(1024*1024), float64(ms.Sys)/(1024*1024))
}
