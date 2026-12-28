// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build cgo

package localgraph

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode"
)

type dogfoodFileMeta struct {
	Language  string
	Extractor string
}

func dogfoodIndexRepo(t *testing.T, files map[string]string) (*Store, string, IndexStats) {
	t.Helper()
	ctx := context.Background()
	repoDir := t.TempDir()
	for rel, content := range files {
		writeTestFile(t, repoDir, rel, content)
	}
	store, err := Open(ctx, filepath.Join(t.TempDir(), "dogfood-matrix.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := store.Close(); closeErr != nil {
			t.Errorf("Close: %v", closeErr)
		}
	})
	stats, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}
	return store, repoDir, stats
}

func dogfoodEvalDeadCode(
	t *testing.T,
	store *Store,
	repoDir string,
	opts exactdeadcode.Options,
) exactdeadcode.Report {
	t.Helper()
	if opts.Limit == 0 {
		opts.Limit = 500
	}
	report, err := store.EvaluateDeadCode(context.Background(), DeadCodeOptions{
		WorktreeRoot: repoDir,
		Options:      opts,
	})
	if err != nil {
		t.Fatalf("EvaluateDeadCode(scope=%q): %v", opts.ScopePrefix, err)
	}
	if report.Truncated {
		t.Fatalf("EvaluateDeadCode(scope=%q): report truncated (limit=%d)", opts.ScopePrefix, opts.Limit)
	}
	return report
}

func dogfoodQueryFiles(t *testing.T, store *Store) map[string]dogfoodFileMeta {
	t.Helper()
	ctx := context.Background()
	rows, err := store.reader.QueryContext(
		ctx,
		`SELECT path, language, extractor FROM files WHERE worktree_id = ?`,
		testWorktreeID(store),
	)
	if err != nil {
		t.Fatalf("query files: %v", err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]dogfoodFileMeta)
	for rows.Next() {
		var p string
		var m dogfoodFileMeta
		if scanErr := rows.Scan(&p, &m.Language, &m.Extractor); scanErr != nil {
			t.Fatalf("scan file row: %v", scanErr)
		}
		out[p] = m
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("files rows.Err: %v", err)
	}
	return out
}

func dogfoodQueryNode(t *testing.T, store *Store, uid string) testSymbol {
	t.Helper()
	ctx := context.Background()
	var rec testSymbol
	var exported, isTest int
	err := store.reader.QueryRowContext(
		ctx,
		`SELECT uid, path, name, qualified, kind, language, extractor,
		        exported, is_test, start_line, end_line, signature, receiver, module_path, content_hash
		 FROM nodes
		 WHERE worktree_id = ? AND uid = ?`,
		testWorktreeID(store), uid,
	).Scan(
		&rec.UID, &rec.Path, &rec.Name, &rec.Qualified, &rec.Kind, &rec.Language, &rec.Extractor,
		&exported, &isTest, &rec.StartLine, &rec.EndLine, &rec.Signature, &rec.Receiver, &rec.ModulePath, &rec.ContentHash,
	)
	if err != nil {
		t.Fatalf("query node %q: %v", uid, err)
	}
	rec.Exported = exported != 0
	rec.IsTest = isTest != 0
	return rec
}

func dogfoodQueryNodeCountByName(t *testing.T, store *Store, name string) int {
	t.Helper()
	var count int
	err := store.reader.QueryRowContext(
		context.Background(),
		`SELECT COUNT(*) FROM nodes WHERE worktree_id = ? AND name = ?`,
		testWorktreeID(store), name,
	).Scan(&count)
	if err != nil {
		t.Fatalf("count nodes named %q: %v", name, err)
	}
	return count
}

func dogfoodQueryNodeLanguagesByPath(t *testing.T, store *Store, relPath string) []string {
	t.Helper()
	rows, err := store.reader.QueryContext(
		context.Background(),
		`SELECT language FROM nodes WHERE worktree_id = ? AND path = ?`,
		testWorktreeID(store), relPath,
	)
	if err != nil {
		t.Fatalf("query node languages for %q: %v", relPath, err)
	}
	defer func() { _ = rows.Close() }()

	var langs []string
	for rows.Next() {
		var lang string
		if scanErr := rows.Scan(&lang); scanErr != nil {
			t.Fatalf("scan node language: %v", scanErr)
		}
		langs = append(langs, lang)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("node language rows.Err: %v", err)
	}
	return langs
}

func dogfoodQueryEdgesByKind(t *testing.T, store *Store, edgeKind string) map[[2]string]string {
	t.Helper()
	rows, err := store.reader.QueryContext(
		context.Background(),
		`SELECT source_uid, target_uid, resolution_method
		 FROM edges
		 WHERE worktree_id = ? AND edge_kind = ?`,
		testWorktreeID(store), edgeKind,
	)
	if err != nil {
		t.Fatalf("query edges kind=%q: %v", edgeKind, err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[[2]string]string)
	for rows.Next() {
		var src, dst, method string
		if scanErr := rows.Scan(&src, &dst, &method); scanErr != nil {
			t.Fatalf("scan edge row: %v", scanErr)
		}
		out[[2]string{src, dst}] = method
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("edges rows.Err: %v", err)
	}
	return out
}

func dogfoodQueryRawRefTargets(t *testing.T, store *Store, sourceUID, edgeKind string) map[string]bool {
	t.Helper()
	rows, err := store.reader.QueryContext(
		context.Background(),
		`SELECT target_name FROM raw_refs WHERE worktree_id = ? AND source_uid = ? AND edge_kind = ?`,
		testWorktreeID(store), sourceUID, edgeKind,
	)
	if err != nil {
		t.Fatalf("query raw_refs for %q: %v", sourceUID, err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]bool)
	for rows.Next() {
		var name string
		if scanErr := rows.Scan(&name); scanErr != nil {
			t.Fatalf("scan raw_ref row: %v", scanErr)
		}
		out[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("raw_refs rows.Err: %v", err)
	}
	return out
}

func dogfoodAssertFileMeta(t *testing.T, files map[string]dogfoodFileMeta, relPath, wantLang, wantExtractor string) {
	t.Helper()
	got, ok := files[relPath]
	if !ok {
		t.Fatalf("files table missing %q; present=%v", relPath, files)
	}
	if got.Language != wantLang || got.Extractor != wantExtractor {
		t.Errorf("file %q meta = %+v, want {Language:%q Extractor:%q}", relPath, got, wantLang, wantExtractor)
	}
}

func dogfoodAssertEdge(t *testing.T, edges map[[2]string]string, srcUID, dstUID, wantMethod string) {
	t.Helper()
	gotMethod, ok := edges[[2]string{srcUID, dstUID}]
	if !ok {
		t.Errorf("missing edge %s -> %s; edges=%v", srcUID, dstUID, edges)
		return
	}
	if wantMethod != "" && gotMethod != wantMethod {
		t.Errorf("edge %s -> %s resolution_method = %q, want %q", srcUID, dstUID, gotMethod, wantMethod)
	}
}

func dogfoodAssertAnyEdge(t *testing.T, srcUID, dstUID string, edgeSets ...map[[2]string]string) {
	t.Helper()
	for _, edges := range edgeSets {
		if _, ok := edges[[2]string{srcUID, dstUID}]; ok {
			return
		}
	}
	t.Errorf("missing CALLS/REFERENCES edge %s -> %s", srcUID, dstUID)
}

func dogfoodAssertNoEdge(t *testing.T, edges map[[2]string]string, srcUID, dstUID string) {
	t.Helper()
	if method, ok := edges[[2]string{srcUID, dstUID}]; ok {
		t.Errorf("unexpected edge %s -> %s (method=%q)", srcUID, dstUID, method)
	}
}

func dogfoodAssertSigOnce(t *testing.T, node testSymbol, tokens ...string) {
	t.Helper()
	for _, tok := range tokens {
		if got := strings.Count(node.Signature, tok); got != 1 {
			t.Errorf("node %q signature %q: count(%q) = %d, want 1", node.UID, node.Signature, tok, got)
		}
	}
}

func dogfoodAssertNodeLanguagesByPath(t *testing.T, store *Store, relPath, wantLang string) {
	t.Helper()
	langs := dogfoodQueryNodeLanguagesByPath(t, store, relPath)
	if len(langs) == 0 {
		t.Fatalf("%s produced zero nodes", relPath)
	}
	for _, lang := range langs {
		if lang != wantLang {
			t.Errorf("%s node language = %q, want %s", relPath, lang, wantLang)
		}
	}
}

func dogfoodQueryNodeKeys(t *testing.T, store *Store, scopePrefix string) map[string]bool {
	t.Helper()
	rows, err := store.reader.QueryContext(
		context.Background(),
		`SELECT path, name, receiver FROM nodes WHERE worktree_id = ?`,
		testWorktreeID(store),
	)
	if err != nil {
		t.Fatalf("query node keys: %v", err)
	}
	defer func() { _ = rows.Close() }()

	prefix := strings.Trim(scopePrefix, "/")
	out := make(map[string]bool)
	for rows.Next() {
		var p, name, recv string
		if scanErr := rows.Scan(&p, &name, &recv); scanErr != nil {
			t.Fatalf("scan node key: %v", scanErr)
		}
		if prefix != "" && p != prefix && !strings.HasPrefix(p, prefix+"/") {
			continue
		}
		key := name
		if recv != "" {
			key = recv + "." + name
		}
		out[key] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("node key rows.Err: %v", err)
	}
	return out
}

func dogfoodUIDFilePath(uid string) string {
	if strings.HasPrefix(uid, "file:") {
		return strings.TrimPrefix(uid, "file:")
	}
	if i := strings.IndexByte(uid, ':'); i >= 0 {
		return uid[:i]
	}
	return uid
}

func dogfoodCandidateKeySet(candidates []exactdeadcode.Candidate) map[string]bool {
	out := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		key := c.Name
		if c.Receiver != "" {
			key = c.Receiver + "." + c.Name
		}
		out[key] = true
	}
	return out
}

func dogfoodAssertDeadAndLive(
	t *testing.T,
	store *Store,
	report exactdeadcode.Report,
	wantDead []string,
	wantLive []string,
) {
	t.Helper()
	present := dogfoodQueryNodeKeys(t, store, report.ScopePrefix)
	dead := dogfoodCandidateKeySet(report.Dead)
	testOnly := dogfoodCandidateKeySet(report.TestOnlyConsumers)
	for _, name := range wantDead {
		if !present[name] {
			t.Errorf("expected dead symbol %q to exist in nodes (scope=%q); present=%v", name, report.ScopePrefix, present)
		}
		if !dead[name] {
			t.Errorf("expected %q to be dead; dead=%v", name, dead)
		}
	}
	for _, name := range wantLive {
		if !present[name] {
			t.Errorf("expected live symbol %q to exist in nodes (scope=%q); present=%v", name, report.ScopePrefix, present)
		}
		if dead[name] {
			t.Errorf("expected %q to stay live, but flagged dead; dead=%v", name, dead)
		}
		if testOnly[name] {
			t.Errorf("expected %q to stay live, but flagged test-only; testOnly=%v", name, testOnly)
		}
	}
}

// TestDogfood14LanguageAccuracyMatrix is the permanent CGO dogfood regression
// matrix verifying IndexWorktree + direct SQLite graph state (files, nodes,
// edges, signatures, languages, extractors) + EvaluateDeadCode across all 13
// supported languages / 14 parser grammars (Go + 12 tree-sitter languages
// covering TS, TSX, JS, JSX, Python, Rust, Java, Kotlin/.kts, PHP, Ruby, C,
// C++, C#, Swift) across 15 isolated subtests + 1 polyglot subtest.
func TestDogfood14LanguageAccuracyMatrix(t *testing.T) {
	t.Run("go", dogfoodMatrixGo)
	t.Run("typescript", dogfoodMatrixTypeScript)
	t.Run("tsx", dogfoodMatrixTSX)
	t.Run("javascript", dogfoodMatrixJavaScript)
	t.Run("jsx", dogfoodMatrixJSX)
	t.Run("python", dogfoodMatrixPython)
	t.Run("rust", dogfoodMatrixRust)
	t.Run("java", dogfoodMatrixJava)
	t.Run("kotlin", dogfoodMatrixKotlin)
	t.Run("php", dogfoodMatrixPHP)
	t.Run("ruby", dogfoodMatrixRuby)
	t.Run("c", dogfoodMatrixC)
	t.Run("cpp", dogfoodMatrixCPP)
	t.Run("csharp", dogfoodMatrixCSharp)
	t.Run("swift", dogfoodMatrixSwift)
	t.Run("polyglot_all_14_languages", dogfoodMatrixPolyglot)
}

func dogfoodMatrixGo(t *testing.T) {
	store, repoDir, _ := dogfoodIndexRepo(t, map[string]string{
		"go.mod": "module example.com/dogfoodgo\n\ngo 1.24\n",
		"cmd/app/main.go": `package main

import "example.com/dogfoodgo/internal/svc"

func main() {
	_ = svc.Execute(21)
}
`,
		"internal/svc/svc.go": `package svc

type Runner interface {
	Run(v int) int
}

type activeWorker struct{}

func (w *activeWorker) Run(v int) int {
	return activeHelper(v)
}

type unusedWorker struct{}

func (u *unusedWorker) Run(v int) int {
	return v
}

func activeHelper(v int) int {
	return v * 2
}

func unusedPrivate(v int) int {
	return v - 1
}

func Execute(v int) int {
	var r Runner = &activeWorker{}
	return r.Run(v)
}
`,
	})

	goStats, err := store.AnalyzeGo(context.Background(), GoAnalyzeOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("AnalyzeGo: %v", err)
	}
	if goStats.CoveredFiles != 2 || goStats.EdgesWritten == 0 {
		t.Fatalf("AnalyzeGo stats = %+v, want 2 covered files with edges", goStats)
	}

	files := dogfoodQueryFiles(t, store)
	dogfoodAssertFileMeta(t, files, "cmd/app/main.go", "go", ExtractorGoAST)
	dogfoodAssertFileMeta(t, files, "internal/svc/svc.go", "go", ExtractorGoAST)

	calls := dogfoodQueryEdgesByKind(t, store, EdgeKindCalls)
	dogfoodAssertEdge(t, calls, "cmd/app/main.go:function:main", "internal/svc/svc.go:function:Execute", ResolutionCompilerGo)
	dogfoodAssertEdge(t, calls, "internal/svc/svc.go:function:Execute", "internal/svc/svc.go:method:activeWorker.Run", ResolutionCompilerGo)
	dogfoodAssertEdge(t, calls, "internal/svc/svc.go:method:activeWorker.Run", "internal/svc/svc.go:function:activeHelper", ResolutionCompilerGo)

	impls := dogfoodQueryEdgesByKind(t, store, EdgeKindImplements)
	dogfoodAssertEdge(t, impls, "internal/svc/svc.go:struct:activeWorker", "internal/svc/svc.go:interface:Runner", ResolutionCompilerGo)

	report := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{})
	if report.Truth.Level != exactdeadcode.TruthExact || !report.Analysis.ExactnessCertified {
		t.Fatalf("Go truth=%s certified=%t blockers=%+v, want exact",
			report.Truth.Level, report.Analysis.ExactnessCertified, report.Analysis.ObservedBlockers)
	}
	dogfoodAssertDeadAndLive(t, store, report,
		[]string{"unusedPrivate", "unusedWorker.Run"},
		[]string{"main", "Execute", "activeWorker.Run", "activeHelper"},
	)
}

func dogfoodMatrixTypeScript(t *testing.T) {
	store, repoDir, _ := dogfoodIndexRepo(t, map[string]string{
		"src/math/ops.ts": `export function scale(n: number): number {
  return n * 2;
}

function unusedMathHelper(): number {
  return 0;
}
`,
		"src/app.ts": `import { scale } from './math/ops';

function redraw(): void {}
function transform(x: number): number { return scale(x); }
function shutdown(): void {}
function initService(): void {}
function unusedHelper(): void {}

class Service {
  constructor() {
    initService();
  }

  run(items: number[]): number[] {
    return items.map(transform);
  }
}

class UnusedService {
  constructor() {}
}

document.addEventListener("click", () => { redraw(); });
process.once("SIGINT", shutdown);

export default function boot(): number[] {
  const s = new Service();
  return s.run([1, 2, 3]);
}
`,
	})

	files := dogfoodQueryFiles(t, store)
	dogfoodAssertFileMeta(t, files, "src/app.ts", "typescript", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "src/math/ops.ts", "typescript", ExtractorTreeSitter)

	bootNode := dogfoodQueryNode(t, store, "src/app.ts:function:boot")
	if !bootNode.Exported {
		t.Errorf("export default boot Exported=false, want true")
	}
	svcCtor := dogfoodQueryNode(t, store, "src/app.ts:method:Service.constructor")
	if svcCtor.Exported {
		t.Errorf("Service.constructor Exported=true, want false")
	}
	unusedCtor := dogfoodQueryNode(t, store, "src/app.ts:method:UnusedService.constructor")
	if unusedCtor.Exported {
		t.Errorf("UnusedService.constructor Exported=true, want false")
	}

	calls := dogfoodQueryEdgesByKind(t, store, EdgeKindCalls)
	refs := dogfoodQueryEdgesByKind(t, store, EdgeKindReferences)
	dogfoodAssertEdge(t, calls, fileModuleUID("src/app.ts"), "src/app.ts:function:redraw", ResolutionSameFile)
	dogfoodAssertAnyEdge(t, fileModuleUID("src/app.ts"), "src/app.ts:function:shutdown", calls, refs)
	dogfoodAssertEdge(t, calls, "src/app.ts:function:boot", "src/app.ts:method:Service.constructor", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "src/app.ts:method:Service.constructor", "src/app.ts:function:initService", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "src/app.ts:function:boot", "src/app.ts:method:Service.run", ResolutionSameFile)
	dogfoodAssertAnyEdge(t, "src/app.ts:method:Service.run", "src/app.ts:function:transform", calls, refs)
	dogfoodAssertEdge(t, calls, "src/app.ts:function:transform", "src/math/ops.ts:function:scale", ResolutionImportBinding)
	dogfoodAssertNoEdge(t, calls, "src/app.ts:function:boot", "src/app.ts:method:UnusedService.constructor")

	report := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{})
	if report.Truth.Level != exactdeadcode.TruthDerived {
		t.Errorf("TypeScript truth = %s, want derived", report.Truth.Level)
	}
	dogfoodAssertDeadAndLive(t, store, report,
		[]string{"unusedHelper", "unusedMathHelper", "UnusedService.constructor"},
		[]string{"boot", "redraw", "transform", "scale", "shutdown", "initService", "Service.constructor", "Service.run"},
	)
}

func dogfoodMatrixTSX(t *testing.T) {
	store, repoDir, _ := dogfoodIndexRepo(t, map[string]string{
		"src/App.tsx": `function PriceCard() { return <span />; }
function handleAction() {}
function login() {}
function logout() {}
function UnusedBanner() { return <div />; }

class Icons {
  static Check() { return <svg />; }
}

export default function App() {
  return (
    <section onClick={handleAction} value={{ login, logout }}>
      <PriceCard />
      <Icons.Check />
    </section>
  );
}
`,
	})

	files := dogfoodQueryFiles(t, store)
	dogfoodAssertFileMeta(t, files, "src/App.tsx", "typescript", ExtractorTreeSitter)

	appNode := dogfoodQueryNode(t, store, "src/App.tsx:function:App")
	if !appNode.Exported {
		t.Errorf("TSX export default App Exported=false, want true")
	}

	calls := dogfoodQueryEdgesByKind(t, store, EdgeKindCalls)
	refs := dogfoodQueryEdgesByKind(t, store, EdgeKindReferences)
	dogfoodAssertAnyEdge(t, "src/App.tsx:function:App", "src/App.tsx:function:PriceCard", calls, refs)
	dogfoodAssertAnyEdge(t, "src/App.tsx:function:App", "src/App.tsx:method:Icons.Check", calls, refs)
	dogfoodAssertAnyEdge(t, "src/App.tsx:function:App", "src/App.tsx:function:handleAction", calls, refs)
	dogfoodAssertAnyEdge(t, "src/App.tsx:function:App", "src/App.tsx:function:login", calls, refs)
	dogfoodAssertAnyEdge(t, "src/App.tsx:function:App", "src/App.tsx:function:logout", calls, refs)

	report := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{})
	dogfoodAssertDeadAndLive(t, store, report,
		[]string{"UnusedBanner"},
		[]string{"App", "PriceCard", "Icons.Check", "handleAction", "login", "logout"},
	)
}

func dogfoodMatrixJavaScript(t *testing.T) {
	store, repoDir, _ := dogfoodIndexRepo(t, map[string]string{
		"src/server.js": `function bootIIFE() {}
function onResize() {}
function boundHandler() {}
function handleReq() {}
function runTask() {}
function deadHelper() {}

(() => { bootIIFE(); })();
window.addEventListener("resize", () => { onResize(); });
const bound = boundHandler.bind(null);

module.exports = {
  handler: function() { return handleReq(); },
  run() { return runTask(); },
};
`,
		"src/plugin.js": `function initPlugin(server) { return server; }
function deadPluginHelper() {}

exports.plugin = {
  name: "dogfood-plugin",
  register: async function(server) {
    return initPlugin(server);
  },
};
`,
	})

	files := dogfoodQueryFiles(t, store)
	dogfoodAssertFileMeta(t, files, "src/server.js", "javascript", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "src/plugin.js", "javascript", ExtractorTreeSitter)

	for _, uid := range []string{
		"src/server.js:function:handler",
		"src/server.js:function:run",
		"src/plugin.js:function:register",
	} {
		n := dogfoodQueryNode(t, store, uid)
		if !n.Exported {
			t.Errorf("CommonJS symbol %q Exported=false, want true", uid)
		}
	}

	calls := dogfoodQueryEdgesByKind(t, store, EdgeKindCalls)
	refs := dogfoodQueryEdgesByKind(t, store, EdgeKindReferences)
	dogfoodAssertEdge(t, calls, fileModuleUID("src/server.js"), "src/server.js:function:bootIIFE", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, fileModuleUID("src/server.js"), "src/server.js:function:onResize", ResolutionSameFile)
	dogfoodAssertAnyEdge(t, fileModuleUID("src/server.js"), "src/server.js:function:boundHandler", calls, refs)
	dogfoodAssertEdge(t, calls, "src/server.js:function:handler", "src/server.js:function:handleReq", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "src/server.js:function:run", "src/server.js:function:runTask", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "src/plugin.js:function:register", "src/plugin.js:function:initPlugin", ResolutionSameFile)

	report := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{})
	dogfoodAssertDeadAndLive(t, store, report,
		[]string{"deadHelper", "deadPluginHelper"},
		[]string{"handler", "run", "handleReq", "runTask", "bootIIFE", "onResize", "boundHandler", "register", "initPlugin"},
	)
}

func dogfoodMatrixJSX(t *testing.T) {
	store, repoDir, _ := dogfoodIndexRepo(t, map[string]string{
		"src/App.jsx": `function AlertBanner() { return <section />; }
function UnusedModal() { return <aside />; }

function App() {
  return <AlertBanner />;
}

export default App;
`,
	})

	files := dogfoodQueryFiles(t, store)
	dogfoodAssertFileMeta(t, files, "src/App.jsx", "javascript", ExtractorTreeSitter)

	appNode := dogfoodQueryNode(t, store, "src/App.jsx:function:App")
	if !appNode.Exported {
		t.Errorf("JSX export default App Exported=false, want true")
	}

	calls := dogfoodQueryEdgesByKind(t, store, EdgeKindCalls)
	refs := dogfoodQueryEdgesByKind(t, store, EdgeKindReferences)
	dogfoodAssertAnyEdge(t, "src/App.jsx:function:App", "src/App.jsx:function:AlertBanner", calls, refs)

	report := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{})
	dogfoodAssertDeadAndLive(t, store, report,
		[]string{"UnusedModal"},
		[]string{"App", "AlertBanner"},
	)
}

func dogfoodMatrixPython(t *testing.T) {
	store, repoDir, _ := dogfoodIndexRepo(t, map[string]string{
		"entry/main.py": `from core.service import Service

def run_entry(val):
    svc = Service()
    return svc.execute(val)
`,
		"core/cache/store.py": `class Cache:
    def set(self, key, value):
        return (key, value)

    def _dead_cache(self):
        return None
`,
		"core/service.py": `from core.cache.store import Cache

class Service:
    def __init__(self):
        self.cache = Cache()

    def guard(self, val):
        return val > 0

    def helper(self, val):
        return val + 1

    def execute(self, val):
        def inner_closure(x):
            return self.helper(x)

        def unused_nested(y):
            return y

        if self.guard(val):
            self.cache.set("k", inner_closure(val))
        return val

def dead_python_fn():
    return 0
`,
	})

	files := dogfoodQueryFiles(t, store)
	dogfoodAssertFileMeta(t, files, "entry/main.py", "python", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "core/cache/store.py", "python", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "core/service.py", "python", ExtractorTreeSitter)

	innerNode := dogfoodQueryNode(t, store, "core/service.py:function:inner_closure")
	if innerNode.Exported || innerNode.Receiver != "" || innerNode.Kind != "function" {
		t.Errorf("method-nested def inner_closure = {kind:%q recv:%q exported:%t}, want function/\"\"/false",
			innerNode.Kind, innerNode.Receiver, innerNode.Exported)
	}

	calls := dogfoodQueryEdgesByKind(t, store, EdgeKindCalls)
	dogfoodAssertEdge(t, calls, "core/service.py:method:Service.execute", "core/service.py:method:Service.guard", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "core/service.py:method:Service.execute", "core/cache/store.py:method:Cache.set", "")
	dogfoodAssertEdge(t, calls, "core/service.py:function:inner_closure", "core/service.py:method:Service.helper", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "entry/main.py:function:run_entry", "core/service.py:method:Service.execute", "")

	report := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{ScopePrefix: "core/"})
	dogfoodAssertDeadAndLive(t, store, report,
		[]string{"dead_python_fn", "unused_nested", "Cache._dead_cache"},
		[]string{"Service.execute", "Service.guard", "Service.helper", "inner_closure", "Cache.set"},
	)
}

func dogfoodMatrixRust(t *testing.T) {
	store, repoDir, _ := dogfoodIndexRepo(t, map[string]string{
		"crates/app/src/other/mod.rs": `pub fn cross_target() -> usize {
    1
}

fn dead_other() -> usize {
    0
}
`,
		"crates/app/src/commands/build.rs": `pub fn build() -> usize {
    2
}

fn dead_build() -> usize {
    0
}
`,
		"crates/app/src/engine/mod.rs": `pub trait Runner {
    fn start(&self);
}

pub struct Engine;

impl Runner for Engine {
    fn start(&self) {
        Self::boot();
    }
}

impl Engine {
    pub fn boot() {}
    fn dead_engine() {}
}
`,
		"crates/app/src/main.rs": `use other::cross_target;
use engine::Engine;

pub fn main() {
    let _ = cross_target();
    let _ = commands::build::build();
    Engine::boot();
}
`,
	})

	files := dogfoodQueryFiles(t, store)
	dogfoodAssertFileMeta(t, files, "crates/app/src/other/mod.rs", "rust", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "crates/app/src/commands/build.rs", "rust", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "crates/app/src/engine/mod.rs", "rust", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "crates/app/src/main.rs", "rust", ExtractorTreeSitter)

	calls := dogfoodQueryEdgesByKind(t, store, EdgeKindCalls)
	dogfoodAssertEdge(t, calls, "crates/app/src/main.rs:function:main", "crates/app/src/other/mod.rs:function:cross_target", ResolutionImportBinding)
	dogfoodAssertEdge(t, calls, "crates/app/src/main.rs:function:main", "crates/app/src/commands/build.rs:function:build", ResolutionImportBinding)
	dogfoodAssertEdge(t, calls, "crates/app/src/main.rs:function:main", "crates/app/src/engine/mod.rs:method:Engine.boot", "")

	inherits := dogfoodQueryEdgesByKind(t, store, EdgeKindInherits)
	dogfoodAssertEdge(t, inherits, "crates/app/src/engine/mod.rs:struct:Engine", "crates/app/src/engine/mod.rs:interface:Runner", "")
	dogfoodAssertNoEdge(t, inherits, fileModuleUID("crates/app/src/engine/mod.rs"), "crates/app/src/engine/mod.rs:interface:Runner")

	otherReport := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{ScopePrefix: "crates/app/src/other/"})
	dogfoodAssertDeadAndLive(t, store, otherReport, []string{"dead_other"}, []string{"cross_target"})

	buildReport := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{ScopePrefix: "crates/app/src/commands/"})
	dogfoodAssertDeadAndLive(t, store, buildReport, []string{"dead_build"}, []string{"build"})

	engineReport := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{ScopePrefix: "crates/app/src/engine/"})
	dogfoodAssertDeadAndLive(t, store, engineReport, []string{"Engine.dead_engine"}, []string{"Engine.boot"})
}

func dogfoodMatrixJava(t *testing.T) {
	store, repoDir, _ := dogfoodIndexRepo(t, map[string]string{
		"entry/Main.java": `package entry;

import domain.ItemService;

public class Main {
    public static void main(String[] args) {
        ItemService svc = new ItemService();
        svc.run();
    }
}
`,
		"domain/ItemService.java": `package domain;

@Entity
@Table(name = "items")
public class ItemService extends ExternalBase {
    @Override
    public void run() {
        super.run();
        this.activeHelper();
    }

    private void activeHelper() {}

    private void deadPrivateMethod() {}
}
`,
	})

	files := dogfoodQueryFiles(t, store)
	dogfoodAssertFileMeta(t, files, "entry/Main.java", "java", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "domain/ItemService.java", "java", ExtractorTreeSitter)

	clsNode := dogfoodQueryNode(t, store, "domain/ItemService.java:class:ItemService")
	dogfoodAssertSigOnce(t, clsNode, "@Entity", "@Table")

	runNode := dogfoodQueryNode(t, store, "domain/ItemService.java:method:ItemService.run")
	dogfoodAssertSigOnce(t, runNode, "@Override")

	deadNode := dogfoodQueryNode(t, store, "domain/ItemService.java:method:ItemService.deadPrivateMethod")
	if deadNode.Exported {
		t.Errorf("Java private method Exported=true, want false")
	}

	calls := dogfoodQueryEdgesByKind(t, store, EdgeKindCalls)
	dogfoodAssertNoEdge(t, calls, "domain/ItemService.java:method:ItemService.run", "domain/ItemService.java:method:ItemService.run")
	dogfoodAssertEdge(t, calls, "domain/ItemService.java:method:ItemService.run", "domain/ItemService.java:method:ItemService.activeHelper", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "entry/Main.java:method:Main.main", "domain/ItemService.java:method:ItemService.run", "")

	report := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{ScopePrefix: "domain/"})
	dogfoodAssertDeadAndLive(t, store, report,
		[]string{"ItemService.deadPrivateMethod"},
		[]string{"ItemService.run", "ItemService.activeHelper"},
	)
}

func dogfoodMatrixKotlin(t *testing.T) {
	store, repoDir, _ := dogfoodIndexRepo(t, map[string]string{
		"entry/Launcher.kt": `package entry

import feature.ext.ScreenController
import feature.local.ChildScreen

fun launch() {
    ScreenController.onCreate()
    ChildScreen.mount()
}
`,
		"feature/ext/ScreenController.kt": `package feature.ext

@Service
@Route("/items")
class ScreenController : ExternalActivity() {
    override fun onCreate() {
        super.onCreate()
        activeHelper()
    }

    private fun activeHelper() {}

    private fun deadExtMethod() {}
}
`,
		"feature/local/ChildScreen.kt": `package feature.local

open class Base {
    open fun onCreate() {}
}

class ChildScreen : Base() {
    fun mount() {
        this.onCreate()
    }

    override fun onCreate() {
        super<Base>.onCreate()
    }

    private fun deadLocalMethod() {}
}
`,
		"scripts/build.gradle.kts": `@Service
class BuildTask {
    @Route("/build")
    fun configure() {
        applyDefaults()
    }

    private fun applyDefaults() {}
}
`,
	})

	files := dogfoodQueryFiles(t, store)
	dogfoodAssertFileMeta(t, files, "entry/Launcher.kt", "kotlin", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "feature/ext/ScreenController.kt", "kotlin", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "feature/local/ChildScreen.kt", "kotlin", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "scripts/build.gradle.kts", "kotlin", ExtractorTreeSitter)

	ctrlNode := dogfoodQueryNode(t, store, "feature/ext/ScreenController.kt:class:ScreenController")
	dogfoodAssertSigOnce(t, ctrlNode, "@Service", "@Route")

	ktsClsNode := dogfoodQueryNode(t, store, "scripts/build.gradle.kts:class:BuildTask")
	dogfoodAssertSigOnce(t, ktsClsNode, "@Service")
	ktsFnNode := dogfoodQueryNode(t, store, "scripts/build.gradle.kts:method:BuildTask.configure")
	dogfoodAssertSigOnce(t, ktsFnNode, "@Route")

	calls := dogfoodQueryEdgesByKind(t, store, EdgeKindCalls)
	extOnCreate := "feature/ext/ScreenController.kt:method:ScreenController.onCreate"
	dogfoodAssertNoEdge(t, calls, extOnCreate, extOnCreate)
	dogfoodAssertEdge(t, calls, extOnCreate, "feature/ext/ScreenController.kt:method:ScreenController.activeHelper", ResolutionSameFile)

	childOnCreate := "feature/local/ChildScreen.kt:method:ChildScreen.onCreate"
	dogfoodAssertNoEdge(t, calls, childOnCreate, childOnCreate)
	dogfoodAssertEdge(t, calls, childOnCreate, "feature/local/ChildScreen.kt:method:Base.onCreate", ResolutionSameFile)

	dogfoodAssertEdge(t, calls, "scripts/build.gradle.kts:method:BuildTask.configure", "scripts/build.gradle.kts:method:BuildTask.applyDefaults", ResolutionSameFile)

	report := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{ScopePrefix: "feature/"})
	dogfoodAssertDeadAndLive(t, store, report,
		[]string{"ScreenController.deadExtMethod", "ChildScreen.deadLocalMethod"},
		[]string{"ScreenController.onCreate", "ScreenController.activeHelper", "ChildScreen.mount", "ChildScreen.onCreate", "Base.onCreate"},
	)
}

func dogfoodMatrixPHP(t *testing.T) {
	store, repoDir, _ := dogfoodIndexRepo(t, map[string]string{
		"entry/boot.php": `<?php
use app\ItemController;

function bootEntry(ItemController $ctrl): void {
    $ctrl->handle();
}
`,
		"app/util/Formatter.php": `<?php
namespace app\util;

class Formatter {
    public static function formatItem(string $v): string {
        return $v;
    }

    private function deadFormatter(): string {
        return "";
    }
}
`,
		"app/ItemController.php": `<?php
namespace app;

use app\util\Formatter;

class BaseController {
    public function audit(): void {}
}

#[Route("/items")]
class ItemController extends BaseController {
    #[Route("/items/list")]
    public function handle(): void {
        $this->helper();
        Formatter::formatItem("item");
    }

    private function helper(): void {
        $this->audit();
    }

    private function deadAction(): void {}
}
`,
	})

	files := dogfoodQueryFiles(t, store)
	dogfoodAssertFileMeta(t, files, "entry/boot.php", "php", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "app/util/Formatter.php", "php", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "app/ItemController.php", "php", ExtractorTreeSitter)

	ctrlNode := dogfoodQueryNode(t, store, "app/ItemController.php:class:ItemController")
	dogfoodAssertSigOnce(t, ctrlNode, `#[Route("/items")]`)
	handleNode := dogfoodQueryNode(t, store, "app/ItemController.php:method:ItemController.handle")
	dogfoodAssertSigOnce(t, handleNode, `#[Route("/items/list")]`)

	inherits := dogfoodQueryEdgesByKind(t, store, EdgeKindInherits)
	dogfoodAssertEdge(t, inherits, "app/ItemController.php:class:ItemController", "app/ItemController.php:class:BaseController", "")

	calls := dogfoodQueryEdgesByKind(t, store, EdgeKindCalls)
	dogfoodAssertEdge(t, calls, "app/ItemController.php:method:ItemController.handle", "app/ItemController.php:method:ItemController.helper", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "app/ItemController.php:method:ItemController.handle", "app/util/Formatter.php:method:Formatter.formatItem", ResolutionImportBinding)
	dogfoodAssertEdge(t, calls, "entry/boot.php:function:bootEntry", "app/ItemController.php:method:ItemController.handle", "")

	report := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{ScopePrefix: "app/"})
	dogfoodAssertDeadAndLive(t, store, report,
		[]string{"ItemController.deadAction", "Formatter.deadFormatter"},
		[]string{"ItemController.handle", "ItemController.helper", "Formatter.formatItem"},
	)
}

func dogfoodMatrixRuby(t *testing.T) {
	store, repoDir, _ := dogfoodIndexRepo(t, map[string]string{
		"bin/cli.rb": `require_relative '../lib/runner'

def main_cli
  Runner.execute("arg")
end
`,
		"lib/helpers/ext.rb": `def cross_target
  42
end

def unused_ruby_helper
  0
end
`,
		"lib/runner.rb": `require_relative 'helpers/ext'

class Runner
  def direct_target
    1
  end

  def execute(param)
    local_var = direct_target
    cross_target
    local_var
  end

  def unused_method
    99
  end
end
`,
	})

	files := dogfoodQueryFiles(t, store)
	dogfoodAssertFileMeta(t, files, "bin/cli.rb", "ruby", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "lib/helpers/ext.rb", "ruby", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "lib/runner.rb", "ruby", ExtractorTreeSitter)

	directNode := dogfoodQueryNode(t, store, "lib/runner.rb:method:Runner.direct_target")
	if directNode.Signature != "def direct_target" || strings.Contains(directNode.Signature, "end") {
		t.Errorf("Ruby direct_target signature = %q, want %q", directNode.Signature, "def direct_target")
	}
	execNode := dogfoodQueryNode(t, store, "lib/runner.rb:method:Runner.execute")
	if execNode.Signature != "def execute(param)" || strings.Contains(execNode.Signature, "local_var") || strings.Contains(execNode.Signature, "end") {
		t.Errorf("Ruby execute signature = %q, want %q with zero body tokens", execNode.Signature, "def execute(param)")
	}

	rawCalls := dogfoodQueryRawRefTargets(t, store, "lib/runner.rb:method:Runner.execute", EdgeKindCalls)
	if !rawCalls["direct_target"] || !rawCalls["cross_target"] {
		t.Errorf("Ruby Runner.execute raw calls = %v, want direct_target & cross_target", rawCalls)
	}
	for _, forbidden := range []string{"local_var", "param"} {
		if rawCalls[forbidden] {
			t.Errorf("Ruby local/param %q must NOT be emitted as CALLS raw_ref; rawCalls=%v", forbidden, rawCalls)
		}
	}

	calls := dogfoodQueryEdgesByKind(t, store, EdgeKindCalls)
	dogfoodAssertEdge(t, calls, "lib/runner.rb:method:Runner.execute", "lib/runner.rb:method:Runner.direct_target", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "lib/runner.rb:method:Runner.execute", "lib/helpers/ext.rb:function:cross_target", "")
	dogfoodAssertEdge(t, calls, "bin/cli.rb:function:main_cli", "lib/runner.rb:method:Runner.execute", "")

	report := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{ScopePrefix: "lib/"})
	dogfoodAssertDeadAndLive(t, store, report,
		[]string{"Runner.unused_method", "unused_ruby_helper"},
		[]string{"Runner.execute", "Runner.direct_target", "cross_target"},
	)
}

func dogfoodMatrixC(t *testing.T) {
	store, repoDir, _ := dogfoodIndexRepo(t, map[string]string{
		"app/main.c": `#include "../lib/packet.h"

int main(void) {
    return packet_process(7);
}
`,
		"lib/packet.h": `#ifndef PACKET_H
#define PACKET_H
#ifdef __cplusplus
extern "C" {
#endif

struct Packet {
    int id;
};

typedef struct Packet PacketHandle;

inline int packet_header_id(struct Packet *p) {
    return p->id;
}

int packet_process(int v);

#ifdef __cplusplus
}
#endif
#endif
`,
		"lib/packet.c": `#include "packet.h"

static int active_checksum(int v) {
    return v + 1;
}

static int dead_static_helper(int v) {
    return v - 1;
}

int packet_process(int v) {
    struct Packet p = { v };
    return active_checksum(packet_header_id(&p));
}
`,
	})

	files := dogfoodQueryFiles(t, store)
	dogfoodAssertFileMeta(t, files, "app/main.c", "c", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "lib/packet.h", "c", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "lib/packet.c", "c", ExtractorTreeSitter)

	dogfoodAssertNodeLanguagesByPath(t, store, "lib/packet.h", "c")
	pktStruct := dogfoodQueryNode(t, store, "lib/packet.h:struct:Packet")
	if pktStruct.Language != "c" {
		t.Errorf("Packet struct language = %q, want c", pktStruct.Language)
	}
	pktTypedef := dogfoodQueryNode(t, store, "lib/packet.h:type:PacketHandle")
	if pktTypedef.Language != "c" {
		t.Errorf("PacketHandle typedef language = %q, want c", pktTypedef.Language)
	}
	deadStatic := dogfoodQueryNode(t, store, "lib/packet.c:function:dead_static_helper")
	if deadStatic.Exported {
		t.Errorf("C static function dead_static_helper Exported=true, want false")
	}

	calls := dogfoodQueryEdgesByKind(t, store, EdgeKindCalls)
	dogfoodAssertEdge(t, calls, "app/main.c:function:main", "lib/packet.c:function:packet_process", "")
	dogfoodAssertEdge(t, calls, "lib/packet.c:function:packet_process", "lib/packet.c:function:active_checksum", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "lib/packet.c:function:packet_process", "lib/packet.h:function:packet_header_id", "")

	report := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{ScopePrefix: "lib/"})
	dogfoodAssertDeadAndLive(t, store, report,
		[]string{"dead_static_helper"},
		[]string{"packet_process", "active_checksum", "packet_header_id"},
	)
}

func dogfoodMatrixCPP(t *testing.T) {
	store, repoDir, _ := dogfoodIndexRepo(t, map[string]string{
		"app/main.cpp": `#include "../core/widget.h"

int main() {
    Widget w;
    return w.render();
}
`,
		"core/widget.h": `#pragma once
#include <vector>

template <typename T>
struct Box {
    std::vector<T> items;
};

class BaseWidget {
public:
    int measure() {
        return 1;
    }
};

class Widget : public BaseWidget {
public:
    int render();
    int helper();
};
`,
		"core/widget.cpp": `#include "widget.h"

int Widget::helper() {
    return BaseWidget::measure();
}

int Widget::render() {
    return helper();
}

static int dead_cpp_fn() {
    return 0;
}
`,
	})

	files := dogfoodQueryFiles(t, store)
	dogfoodAssertFileMeta(t, files, "app/main.cpp", "cpp", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "core/widget.h", "cpp", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "core/widget.cpp", "cpp", ExtractorTreeSitter)

	dogfoodAssertNodeLanguagesByPath(t, store, "core/widget.h", "cpp")
	widgetNode := dogfoodQueryNode(t, store, "core/widget.h:class:Widget")
	if widgetNode.Language != "cpp" {
		t.Errorf("Widget class language = %q, want cpp", widgetNode.Language)
	}

	inherits := dogfoodQueryEdgesByKind(t, store, EdgeKindInherits)
	dogfoodAssertEdge(t, inherits, "core/widget.h:class:Widget", "core/widget.h:class:BaseWidget", "")

	calls := dogfoodQueryEdgesByKind(t, store, EdgeKindCalls)
	dogfoodAssertEdge(t, calls, "app/main.cpp:function:main", "core/widget.cpp:method:Widget.render", "")
	dogfoodAssertEdge(t, calls, "core/widget.cpp:method:Widget.render", "core/widget.cpp:method:Widget.helper", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "core/widget.cpp:method:Widget.helper", "core/widget.h:method:BaseWidget.measure", "")

	report := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{ScopePrefix: "core/"})
	dogfoodAssertDeadAndLive(t, store, report,
		[]string{"dead_cpp_fn"},
		[]string{"Widget.render", "Widget.helper", "BaseWidget.measure"},
	)
}

func dogfoodMatrixCSharp(t *testing.T) {
	store, repoDir, _ := dogfoodIndexRepo(t, map[string]string{
		"Entry/Program.cs": `using Core;

public class Program
{
    public static void Main()
    {
        WorkerService.Start();
    }
}
`,
		"Core/WorkerService.cs": `namespace Core;

public class ComponentSink
{
    public void Flush() {}
}

public class WorkerService : ExternalDisposable
{
    public static void Start()
    {
        var svc = new WorkerService();
        svc.RunCleanup();
    }

    public void RunCleanup()
    {
        this.Dispose(true);
    }

    protected override void Dispose(bool disposing)
    {
        base.Dispose(disposing);
        components.Dispose();
        components?.Dispose();
        components.Flush();
    }

    private void DeadPrivateHelper() {}

    [Fact]
    public void VerifyCleanup()
    {
        RunCleanup();
    }
}
`,
	})

	files := dogfoodQueryFiles(t, store)
	dogfoodAssertFileMeta(t, files, "Entry/Program.cs", "csharp", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "Core/WorkerService.cs", "csharp", ExtractorTreeSitter)

	factNode := dogfoodQueryNode(t, store, "Core/WorkerService.cs:method:WorkerService.VerifyCleanup")
	dogfoodAssertSigOnce(t, factNode, "[Fact]")
	if !factNode.IsTest {
		t.Errorf("C# [Fact] method VerifyCleanup IsTest=false, want true")
	}

	calls := dogfoodQueryEdgesByKind(t, store, EdgeKindCalls)
	disposeUID := "Core/WorkerService.cs:method:WorkerService.Dispose"
	dogfoodAssertNoEdge(t, calls, disposeUID, disposeUID)
	dogfoodAssertEdge(t, calls, disposeUID, "Core/WorkerService.cs:method:ComponentSink.Flush", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "Core/WorkerService.cs:method:WorkerService.RunCleanup", disposeUID, ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "Entry/Program.cs:method:Program.Main", "Core/WorkerService.cs:method:WorkerService.Start", "")

	report := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{ScopePrefix: "Core/"})
	dogfoodAssertDeadAndLive(t, store, report,
		[]string{"WorkerService.DeadPrivateHelper"},
		[]string{"WorkerService.Start", "WorkerService.RunCleanup", "WorkerService.Dispose", "ComponentSink.Flush"},
	)
}

func dogfoodMatrixSwift(t *testing.T) {
	store, repoDir, _ := dogfoodIndexRepo(t, map[string]string{
		"Entry/AppMain.swift": `func launchApp() {
    let svc = Service()
    svc.customize()
}
`,
		"Core/Service.swift": `protocol Configurable {
    func configure()
}

extension String {
    func normalized() -> String {
        return self
    }
}

enum Mode: String {
    case fast
    case safe
}

@MainActor
class Service: ExternalController {
    override init() {
        super.init()
    }

    override func customize() {
        super.customize()
        self.configure()
    }

    private func deadPrivateMethod() {}
}

extension Service: Configurable {
    func configure() {}
}
`,
	})

	files := dogfoodQueryFiles(t, store)
	dogfoodAssertFileMeta(t, files, "Entry/AppMain.swift", "swift", ExtractorTreeSitter)
	dogfoodAssertFileMeta(t, files, "Core/Service.swift", "swift", ExtractorTreeSitter)

	if got := dogfoodQueryNodeCountByName(t, store, "String"); got != 0 {
		t.Errorf("extension String emitted %d nodes named String, want 0", got)
	}
	if got := dogfoodQueryNodeCountByName(t, store, "Service"); got != 1 {
		t.Errorf("Service node count = %d, want 1 (extension Service must not duplicate class)", got)
	}
	svcNode := dogfoodQueryNode(t, store, "Core/Service.swift:class:Service")
	dogfoodAssertSigOnce(t, svcNode, "@MainActor")

	cfgNode := dogfoodQueryNode(t, store, "Core/Service.swift:method:Service.configure")
	if cfgNode.Receiver != "Service" {
		t.Errorf("extension method configure receiver = %q, want Service", cfgNode.Receiver)
	}
	_ = dogfoodQueryNode(t, store, "Core/Service.swift:method:Service.init")
	_ = dogfoodQueryNode(t, store, "Core/Service.swift:type:Mode")

	calls := dogfoodQueryEdgesByKind(t, store, EdgeKindCalls)
	dogfoodAssertNoEdge(t, calls, "Core/Service.swift:method:Service.init", "Core/Service.swift:method:Service.init")
	dogfoodAssertNoEdge(t, calls, "Core/Service.swift:method:Service.customize", "Core/Service.swift:method:Service.customize")
	dogfoodAssertEdge(t, calls, "Core/Service.swift:method:Service.customize", "Core/Service.swift:method:Service.configure", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "Entry/AppMain.swift:function:launchApp", "Core/Service.swift:method:Service.customize", "")

	inherits := dogfoodQueryEdgesByKind(t, store, EdgeKindInherits)
	for edge := range inherits {
		if edge[0] == "Core/Service.swift:type:Mode" {
			t.Errorf("enum Mode: String unexpectedly inherited from %q", edge[1])
		}
	}
	dogfoodAssertEdge(t, inherits, "Core/Service.swift:class:Service", "Core/Service.swift:interface:Configurable", "")

	report := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{ScopePrefix: "Core/"})
	dogfoodAssertDeadAndLive(t, store, report,
		[]string{"Service.deadPrivateMethod"},
		[]string{"Service.customize", "Service.configure"},
	)
}

func dogfoodMatrixPolyglot(t *testing.T) {
	polyFiles := map[string]string{
		"go.mod":                "module example.com/polyglot\n\ngo 1.24\n",
		"langs/go/main.go":      "package main\n\nfunc main() { goHelper() }\nfunc goHelper() {}\n",
		"langs/ts/app.ts":       "function tsHelper() {}\nexport default function tsMain() { return tsHelper(); }\n",
		"langs/tsx/App.tsx":     "function Badge() { return <span />; }\nexport default function App() { return <Badge />; }\n",
		"langs/js/app.js":       "function jsHelper() {}\nmodule.exports = { run() { return jsHelper(); } };\n",
		"langs/jsx/App.jsx":     "function Pill() { return <span />; }\nfunction App() { return <Pill />; }\nexport default App;\n",
		"langs/py/app.py":       "def py_helper():\n    return 1\n\ndef py_main():\n    return py_helper()\n",
		"langs/rs/lib.rs":       "fn rs_helper() -> i32 { 1 }\npub fn rs_main() -> i32 { rs_helper() }\n",
		"langs/java/App.java":   "public class App { public void run() { helper(); } private void helper() {} }\n",
		"langs/kt/App.kt":       "class KtApp { fun run() { helper() }\n private fun helper() {} }\n",
		"langs/kt/build.kts":    "fun configureBuild() { applyKts() }\nfun applyKts() {}\n",
		"langs/php/App.php":     "<?php\nclass PhpApp { public function run(): void { $this->helper(); } private function helper(): void {} }\n",
		"langs/rb/app.rb":       "class RbApp\n  def run\n    helper\n  end\n  def helper\n    1\n  end\nend\n",
		"langs/c/util.h":        "#ifdef __cplusplus\nextern \"C\" {\n#endif\nstruct CItem { int id; };\n#ifdef __cplusplus\n}\n#endif\n",
		"langs/c/util.c":        "#include \"util.h\"\nstatic int c_helper(void) { return 1; }\nint c_main(void) { return c_helper(); }\n",
		"langs/cpp/widget.h":    "#include <vector>\nclass CppWidget { public: int draw(); int helper(); };\n",
		"langs/cpp/widget.cpp":  "#include \"widget.h\"\nint CppWidget::helper() { return 1; }\nint CppWidget::draw() { return helper(); }\n",
		"langs/cs/App.cs":       "public class CsApp { public void Run() { Helper(); } private void Helper() {} }\n",
		"langs/swift/App.swift": "class SwiftApp { func run() { helper() }\n private func helper() {} }\n",
	}

	store, repoDir, stats := dogfoodIndexRepo(t, polyFiles)
	const wantIndexedFiles = 18 // all source files except go.mod
	if stats.FilesIndexed != wantIndexedFiles {
		t.Fatalf("polyglot FilesIndexed = %d, want %d", stats.FilesIndexed, wantIndexedFiles)
	}

	goStats, err := store.AnalyzeGo(context.Background(), GoAnalyzeOptions{WorktreeRoot: repoDir})
	if err != nil {
		t.Fatalf("polyglot AnalyzeGo: %v", err)
	}
	if goStats.CoveredFiles != 1 || goStats.EdgesWritten == 0 {
		t.Fatalf("polyglot AnalyzeGo stats = %+v, want 1 covered file with edges", goStats)
	}

	files := dogfoodQueryFiles(t, store)
	wantFileMeta := map[string]dogfoodFileMeta{
		"langs/go/main.go":      {Language: "go", Extractor: ExtractorGoAST},
		"langs/ts/app.ts":       {Language: "typescript", Extractor: ExtractorTreeSitter},
		"langs/tsx/App.tsx":     {Language: "typescript", Extractor: ExtractorTreeSitter},
		"langs/js/app.js":       {Language: "javascript", Extractor: ExtractorTreeSitter},
		"langs/jsx/App.jsx":     {Language: "javascript", Extractor: ExtractorTreeSitter},
		"langs/py/app.py":       {Language: "python", Extractor: ExtractorTreeSitter},
		"langs/rs/lib.rs":       {Language: "rust", Extractor: ExtractorTreeSitter},
		"langs/java/App.java":   {Language: "java", Extractor: ExtractorTreeSitter},
		"langs/kt/App.kt":       {Language: "kotlin", Extractor: ExtractorTreeSitter},
		"langs/kt/build.kts":    {Language: "kotlin", Extractor: ExtractorTreeSitter},
		"langs/php/App.php":     {Language: "php", Extractor: ExtractorTreeSitter},
		"langs/rb/app.rb":       {Language: "ruby", Extractor: ExtractorTreeSitter},
		"langs/c/util.h":        {Language: "c", Extractor: ExtractorTreeSitter},
		"langs/c/util.c":        {Language: "c", Extractor: ExtractorTreeSitter},
		"langs/cpp/widget.h":    {Language: "cpp", Extractor: ExtractorTreeSitter},
		"langs/cpp/widget.cpp":  {Language: "cpp", Extractor: ExtractorTreeSitter},
		"langs/cs/App.cs":       {Language: "csharp", Extractor: ExtractorTreeSitter},
		"langs/swift/App.swift": {Language: "swift", Extractor: ExtractorTreeSitter},
	}
	for p, want := range wantFileMeta {
		dogfoodAssertFileMeta(t, files, p, want.Language, want.Extractor)
	}

	dogfoodAssertNodeLanguagesByPath(t, store, "langs/c/util.h", "c")
	dogfoodAssertNodeLanguagesByPath(t, store, "langs/cpp/widget.h", "cpp")

	rows, err := store.reader.QueryContext(
		context.Background(),
		`SELECT language, extractor, COUNT(*) FROM nodes WHERE worktree_id = ? GROUP BY language, extractor`,
		testWorktreeID(store),
	)
	if err != nil {
		t.Fatalf("query node counts by language/extractor: %v", err)
	}
	defer func() { _ = rows.Close() }()

	nodeCounts := make(map[dogfoodFileMeta]int)
	for rows.Next() {
		var meta dogfoodFileMeta
		var count int
		if scanErr := rows.Scan(&meta.Language, &meta.Extractor, &count); scanErr != nil {
			t.Fatalf("scan language/extractor count: %v", scanErr)
		}
		nodeCounts[meta] = count
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("node counts rows.Err: %v", err)
	}

	wantLangExtractors := []dogfoodFileMeta{
		{Language: "go", Extractor: ExtractorGoAST},
		{Language: "typescript", Extractor: ExtractorTreeSitter},
		{Language: "javascript", Extractor: ExtractorTreeSitter},
		{Language: "python", Extractor: ExtractorTreeSitter},
		{Language: "rust", Extractor: ExtractorTreeSitter},
		{Language: "java", Extractor: ExtractorTreeSitter},
		{Language: "kotlin", Extractor: ExtractorTreeSitter},
		{Language: "php", Extractor: ExtractorTreeSitter},
		{Language: "ruby", Extractor: ExtractorTreeSitter},
		{Language: "c", Extractor: ExtractorTreeSitter},
		{Language: "cpp", Extractor: ExtractorTreeSitter},
		{Language: "csharp", Extractor: ExtractorTreeSitter},
		{Language: "swift", Extractor: ExtractorTreeSitter},
	}
	for _, key := range wantLangExtractors {
		if nodeCounts[key] == 0 {
			t.Errorf("polyglot repo has 0 nodes for %+v; nodeCounts=%v", key, nodeCounts)
		}
	}
	if len(nodeCounts) != len(wantLangExtractors) {
		t.Errorf("polyglot distinct (language, extractor) pairs = %d (%v), want %d", len(nodeCounts), nodeCounts, len(wantLangExtractors))
	}

	calls := dogfoodQueryEdgesByKind(t, store, EdgeKindCalls)
	refs := dogfoodQueryEdgesByKind(t, store, EdgeKindReferences)
	dogfoodAssertEdge(t, calls, "langs/go/main.go:function:main", "langs/go/main.go:function:goHelper", ResolutionCompilerGo)
	dogfoodAssertEdge(t, calls, "langs/ts/app.ts:function:tsMain", "langs/ts/app.ts:function:tsHelper", ResolutionSameFile)
	dogfoodAssertAnyEdge(t, "langs/tsx/App.tsx:function:App", "langs/tsx/App.tsx:function:Badge", calls, refs)
	dogfoodAssertEdge(t, calls, "langs/js/app.js:function:run", "langs/js/app.js:function:jsHelper", ResolutionSameFile)
	dogfoodAssertAnyEdge(t, "langs/jsx/App.jsx:function:App", "langs/jsx/App.jsx:function:Pill", calls, refs)
	dogfoodAssertEdge(t, calls, "langs/py/app.py:function:py_main", "langs/py/app.py:function:py_helper", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "langs/rs/lib.rs:function:rs_main", "langs/rs/lib.rs:function:rs_helper", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "langs/java/App.java:method:App.run", "langs/java/App.java:method:App.helper", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "langs/kt/App.kt:method:KtApp.run", "langs/kt/App.kt:method:KtApp.helper", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "langs/kt/build.kts:function:configureBuild", "langs/kt/build.kts:function:applyKts", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "langs/php/App.php:method:PhpApp.run", "langs/php/App.php:method:PhpApp.helper", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "langs/rb/app.rb:method:RbApp.run", "langs/rb/app.rb:method:RbApp.helper", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "langs/c/util.c:function:c_main", "langs/c/util.c:function:c_helper", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "langs/cpp/widget.cpp:method:CppWidget.draw", "langs/cpp/widget.cpp:method:CppWidget.helper", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "langs/cs/App.cs:method:CsApp.Run", "langs/cs/App.cs:method:CsApp.Helper", ResolutionSameFile)
	dogfoodAssertEdge(t, calls, "langs/swift/App.swift:method:SwiftApp.run", "langs/swift/App.swift:method:SwiftApp.helper", ResolutionSameFile)

	for _, edgeSet := range []map[[2]string]string{calls, refs} {
		for edge, method := range edgeSet {
			srcDir := filepath.Dir(dogfoodUIDFilePath(edge[0]))
			dstDir := filepath.Dir(dogfoodUIDFilePath(edge[1]))
			if srcDir != dstDir {
				t.Errorf("unexpected cross-language edge %s -> %s (method=%q)", edge[0], edge[1], method)
			}
		}
	}

	goReport := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{ScopePrefix: "langs/go/"})
	if goReport.Truth.Level != exactdeadcode.TruthExact || !goReport.Analysis.ExactnessCertified || len(goReport.Analysis.ObservedBlockers) != 0 {
		t.Fatalf("polyglot Go scope truth=%s certified=%t blockers=%+v, want exact with zero blockers",
			goReport.Truth.Level, goReport.Analysis.ExactnessCertified, goReport.Analysis.ObservedBlockers)
	}
	dogfoodAssertDeadAndLive(t, store, goReport, nil, []string{"main", "goHelper"})

	report := dogfoodEvalDeadCode(t, store, repoDir, exactdeadcode.Options{ScopePrefix: ""})
	if report.Truth.Level != exactdeadcode.TruthDerived || report.Analysis.ExactnessCertified {
		t.Errorf("polyglot report truth=%s certified=%t, want derived (fail-closed for non-Go files)",
			report.Truth.Level, report.Analysis.ExactnessCertified)
	}
	if !blockerKindSet(report)[exactdeadcode.BlockerUnsupportedExactLanguage] {
		t.Errorf("polyglot whole-repo report missing blocker %s; observed=%+v",
			exactdeadcode.BlockerUnsupportedExactLanguage, report.Analysis.ObservedBlockers)
	}
}
