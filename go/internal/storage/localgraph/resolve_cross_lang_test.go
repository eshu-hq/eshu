// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"path/filepath"
	"testing"
)

type testEdgeRow struct {
	SourceUID        string
	TargetUID        string
	EdgeKind         string
	SourcePath       string
	Line             int
	ResolutionMethod string
}

func testQueryEdgesFromPath(t *testing.T, ctx context.Context, s *Store, sourcePath, edgeKind string) []testEdgeRow {
	t.Helper()
	wid := testWorktreeID(s)
	query := `
		SELECT source_uid, target_uid, edge_kind, source_path, line, resolution_method
		FROM edges
		WHERE worktree_id = ? AND source_path = ?`
	args := []any{wid, sourcePath}
	if edgeKind != "" {
		query += ` AND edge_kind = ?`
		args = append(args, edgeKind)
	}
	query += ` ORDER BY edge_kind ASC, source_uid ASC, target_uid ASC, line ASC`

	rows, err := s.reader.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("query edges for %s: %v", sourcePath, err)
	}
	defer func() { _ = rows.Close() }()

	var out []testEdgeRow
	for rows.Next() {
		var r testEdgeRow
		if scanErr := rows.Scan(&r.SourceUID, &r.TargetUID, &r.EdgeKind, &r.SourcePath, &r.Line, &r.ResolutionMethod); scanErr != nil {
			t.Fatalf("scan edge row: %v", scanErr)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate edge rows: %v", err)
	}
	return out
}

func testOpenAndIndex(t *testing.T, files map[string]string) *Store {
	t.Helper()
	ctx := context.Background()
	repoDir := t.TempDir()
	for rel, content := range files {
		writeTestFile(t, repoDir, rel, content)
	}
	store, err := Open(ctx, filepath.Join(t.TempDir(), "cross-lang.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}
	return store
}

func testHasEdgeTarget(edges []testEdgeRow, targetSubstr string) bool {
	for _, e := range edges {
		if e.TargetUID == targetSubstr {
			return true
		}
	}
	return false
}

func testAssertHasCallEdge(t *testing.T, ctx context.Context, s *Store, callerName, callerLang, calleeName, calleeLang string) {
	t.Helper()
	callers, err := testFindSymbols(ctx, s, callerName, callerLang)
	if err != nil || len(callers) == 0 {
		t.Fatalf("missing caller symbol %s (%s): len=%d err=%v", callerName, callerLang, len(callers), err)
	}
	callees, err := testFindSymbols(ctx, s, calleeName, calleeLang)
	if err != nil || len(callees) == 0 {
		t.Fatalf("missing callee symbol %s (%s): len=%d err=%v", calleeName, calleeLang, len(callees), err)
	}
	hits, err := testGetCallees(ctx, s, callers[0].UID, 1)
	if err != nil {
		t.Fatalf("testGetCallees(%s): %v", callers[0].UID, err)
	}
	for _, h := range hits {
		if h.Symbol.UID == callees[0].UID {
			return
		}
	}
	t.Fatalf("expected CALLS edge %s (%s) -> %s (%s), got callees=%+v", callers[0].UID, callerLang, callees[0].UID, calleeLang, hits)
}

func testAssertNoCallEdge(t *testing.T, ctx context.Context, s *Store, callerName, callerLang, calleeName, calleeLang string) {
	t.Helper()
	callers, err := testFindSymbols(ctx, s, callerName, callerLang)
	if err != nil || len(callers) == 0 {
		t.Fatalf("missing caller symbol %s (%s): len=%d err=%v", callerName, callerLang, len(callers), err)
	}
	callees, err := testFindSymbols(ctx, s, calleeName, calleeLang)
	if err != nil || len(callees) == 0 {
		t.Fatalf("missing callee symbol %s (%s): len=%d err=%v", calleeName, calleeLang, len(callees), err)
	}
	hits, err := testGetCallees(ctx, s, callers[0].UID, 1)
	if err != nil {
		t.Fatalf("testGetCallees(%s): %v", callers[0].UID, err)
	}
	for _, h := range hits {
		if h.Symbol.UID == callees[0].UID {
			t.Fatalf("unexpected CALLS edge %s (%s) -> %s (%s) via %s", callers[0].UID, callerLang, callees[0].UID, calleeLang, h.ResolutionMethod)
		}
	}
}

func TestResolveCrossLanguageIsolationCallsAndInherits(t *testing.T) {
	ctx := context.Background()
	store := testOpenAndIndex(t, map[string]string{
		// Rust -> TS (items.into_iter().filter(...) vs TS filter)
		"web/array.ts": `export function filter(xs: number[]) {
  return xs;
}
`,
		"native/iter.rs": `pub fn run_iter(items: Vec<i32>) {
    let _ = items.into_iter().filter(|x| *x > 0);
}
`,
		// Swift -> Go
		"pkg/util.go": `package pkg

func RenderPanel() {}
`,
		"ios/View.swift": `class View {
    func draw() {
        RenderPanel()
    }
}
`,
		// C++ -> Go (std::sqrt vs Go sqrt)
		"math/calc.go": `package math

func sqrt(x float64) float64 { return x }
`,
		"cpp/vec.cpp": `double norm(double x) {
    return std::sqrt(x);
}
`,
		// PHP -> JS
		"web/fmt.js": `export function encodePayload(x) {
  return x;
}
`,
		"php/Api.php": `<?php
function handleReq($x) {
    return encodePayload($x);
}
`,
		// C#, Swift, JS -> Java (both CALLS and INHERITS)
		"jvm/BaseNode.java": `public class BaseNode {
    public void serializeNode() {}
}
`,
		"dotnet/Derived.cs": `public class Derived : BaseNode {
    public void Run() {
        serializeNode();
    }
}
`,
		"ios/SwiftNode.swift": `class SwiftNode: BaseNode {
    func runSwift() {
        serializeNode()
    }
}
`,
		"web/JsNode.js": `export class JsNode extends BaseNode {
  runJs() {
    serializeNode();
  }
}
`,
		// Same-language call must still resolve even when incompatible languages
		// define a symbol with the exact same name (no cross-lang shadowing).
		"go/other.go": `package other

func ComputeMetric() int { return 1 }
`,
		"py/other.py": `def ComputeMetric():
    return 2
`,
		"ts/metric.ts": `export function ComputeMetric(): number {
  return 3;
}
`,
		"ts/caller.ts": `export function runMetric(): number {
  return ComputeMetric();
}
`,
	})

	// Zero cross-language CALLS edges for incompatible pairs.
	for _, srcPath := range []string{
		"native/iter.rs",
		"ios/View.swift",
		"cpp/vec.cpp",
		"php/Api.php",
		"dotnet/Derived.cs",
		"ios/SwiftNode.swift",
		"web/JsNode.js",
	} {
		edges := testQueryEdgesFromPath(t, ctx, store, srcPath, EdgeKindCalls)
		if len(edges) != 0 {
			t.Errorf("%s emitted unexpected cross-language CALLS edges: %+v", srcPath, edges)
		}
	}

	// Zero cross-language INHERITS edges for incompatible pairs.
	for _, srcPath := range []string{
		"dotnet/Derived.cs",
		"ios/SwiftNode.swift",
		"web/JsNode.js",
	} {
		edges := testQueryEdgesFromPath(t, ctx, store, srcPath, EdgeKindInherits)
		if len(edges) != 0 {
			t.Errorf("%s emitted unexpected cross-language INHERITS edges: %+v", srcPath, edges)
		}
	}

	// Positive: same-language TS call resolves despite Go and Python same-named symbols.
	testAssertHasCallEdge(t, ctx, store, "runMetric", "typescript", "ComputeMetric", "typescript")
}

func TestResolveLanguageScopedImports(t *testing.T) {
	ctx := context.Background()
	store := testOpenAndIndex(t, map[string]string{
		// Single unrelated "super" directory (TS): before the fix, Rust `use super::*`
		// falsely matched `fixtures/jelly-micro/super` via global suffix lookup.
		"fixtures/jelly-micro/super/index.ts": `export function bogusSuper() {}`,
		// Real Rust parent module + child module using `use super::*` and `use super::foo`.
		"crates/app/src/lib.rs": `pub fn parent_helper() {}`,
		"crates/app/src/foo.rs": `pub fn foo_helper() {}`,
		"crates/app/src/sub/child.rs": `use super::*;
use super::foo;

pub fn run_child() {
    parent_helper();
    foo_helper();
}
`,
		// Standalone Rust file whose parent dir has NO Rust module: must NEVER
		// fall back to global suffix matching on "super".
		"standalone/alone.rs": `use super::*;

pub fn run_alone() {}
`,
		// Wrong-language directories colliding with C++ stdlib headers, C# namespace, and Go import.
		"pkg/string/str.go":     "package string\nfunc Str() {}\n",
		"pkg/memory/mem.go":     "package memory\nfunc Mem() {}\n",
		"ios/Library/Lib.swift": "class SwiftLib {}\n",
		"widget/index.ts":       "export function tsWidget() {}\n",
		"goapp/main.go":         "package goapp\nimport _ \"example.com/org/widget\"\nfunc Run() {}\n",
		"cpp/main.cpp":          "#include <string>\n#include <memory>\n#include <utils>\nint main() { return 0; }\n",
		"dotnet/Program.cs":     "using Library;\npublic class Program {\n    public void Main() {}\n}\n",
		// lexImportCache isolation: cpp misses on "utils", python hits py_lib/utils in same batch.
		"py_lib/utils/helpers.py": "def py_util():\n    return 1\n",
		"py_app/main.py":          "import utils\ndef run_py():\n    return utils.py_util()\n",
		// Deep Rust module using `use super::super::foo;` and `use self::sibling;`.
		"crates/app/src/sub/deep/sibling.rs": "pub fn sib_fn() {}\n",
		"crates/app/src/sub/deep/leaf.rs": `use super::super::foo;
use self::sibling;

pub fn run_leaf() {
    foo_helper();
    sib_fn();
}
`,
		// Same-stem files in different languages (filesNoExt must not overwrite).
		"shared/util.go":   "package shared\nfunc GoUtil() {}\n",
		"shared/util.ts":   "export function tsUtil(): number { return 1; }\n",
		"shared/caller.ts": "import { tsUtil } from './util';\nexport function runShared() { return tsUtil(); }\n",
		// >2 modules sharing suffix "helpers" across languages (modBySuffix must not cap before lang filter).
		"a/helpers/h.go":  "package helpers\nfunc H() {}\n",
		"b/helpers/h.py":  "def py_help():\n    return 1\n",
		"c/helpers/h.ts":  "export function tsHelp(): number { return 2; }\n",
		"app/consumer.ts": "import { tsHelp } from 'helpers';\nexport function runApp() { return tsHelp(); }\n",
	})

	// Rust `use super::*` / `use super::foo` resolves to parent Rust module, never unrelated "super" dirs.
	childImports := testQueryEdgesFromPath(t, ctx, store, "crates/app/src/sub/child.rs", EdgeKindImports)
	if !testHasEdgeTarget(childImports, moduleNodeUID("crates/app/src")) {
		t.Errorf("crates/app/src/sub/child.rs missing IMPORTS edge to module:crates/app/src; got %+v", childImports)
	}
	for _, e := range childImports {
		if e.TargetUID == moduleNodeUID("fixtures/jelly-micro/super") {
			t.Errorf("crates/app/src/sub/child.rs resolved `use super` to unrelated dir %s", e.TargetUID)
		}
	}

	// Standalone Rust `use super::*` emits zero IMPORTS edges.
	if aloneImports := testQueryEdgesFromPath(t, ctx, store, "standalone/alone.rs", EdgeKindImports); len(aloneImports) != 0 {
		t.Errorf("standalone/alone.rs emitted bogus IMPORTS edges: %+v", aloneImports)
	}

	// Also verify Rust `use super::*` never matches an unrelated Rust `super` dir elsewhere.
	rustSuperStore := testOpenAndIndex(t, map[string]string{
		"fixtures/other/super/mod.rs": "pub fn unrelated_super() {}\n",
		"standalone/alone.rs":         "use super::*;\npub fn run_alone() {}\n",
	})
	if aloneImports := testQueryEdgesFromPath(t, ctx, rustSuperStore, "standalone/alone.rs", EdgeKindImports); len(aloneImports) != 0 {
		t.Errorf("standalone/alone.rs resolved `use super::*` to unrelated Rust super dir: %+v", aloneImports)
	}

	// C++ #include <string>/<memory>/<utils>, C# using Library, and Go import of TS dir must never target wrong-language dirs.
	if cppImports := testQueryEdgesFromPath(t, ctx, store, "cpp/main.cpp", EdgeKindImports); len(cppImports) != 0 {
		t.Errorf("cpp/main.cpp emitted bogus cross-language IMPORTS edges: %+v", cppImports)
	}
	if csImports := testQueryEdgesFromPath(t, ctx, store, "dotnet/Program.cs", EdgeKindImports); len(csImports) != 0 {
		t.Errorf("dotnet/Program.cs emitted bogus cross-language IMPORTS edges: %+v", csImports)
	}
	if goImports := testQueryEdgesFromPath(t, ctx, store, "goapp/main.go", EdgeKindImports); len(goImports) != 0 {
		t.Errorf("goapp/main.go emitted bogus IMPORTS edges to non-Go module: %+v", goImports)
	}

	// lexImportCache must be keyed by (language, normImp): C++ miss on "utils" must not block Python hit.
	pyImports := testQueryEdgesFromPath(t, ctx, store, "py_app/main.py", EdgeKindImports)
	if !testHasEdgeTarget(pyImports, moduleNodeUID("py_lib/utils")) {
		t.Errorf("py_app/main.py missing IMPORTS edge to module:py_lib/utils; got %+v", pyImports)
	}

	// Rust `use super::super::foo` and `use self::sibling` resolve relative to module path.
	leafImports := testQueryEdgesFromPath(t, ctx, store, "crates/app/src/sub/deep/leaf.rs", EdgeKindImports)
	if !testHasEdgeTarget(leafImports, moduleNodeUID("crates/app/src")) {
		t.Errorf("crates/app/src/sub/deep/leaf.rs missing IMPORTS edge to module:crates/app/src; got %+v", leafImports)
	}
	if !testHasEdgeTarget(leafImports, moduleNodeUID("crates/app/src/sub/deep")) {
		t.Errorf("crates/app/src/sub/deep/leaf.rs missing IMPORTS edge to module:crates/app/src/sub/deep; got %+v", leafImports)
	}

	// Same-stem TS import resolves even when a Go file shares the stem.
	sharedImports := testQueryEdgesFromPath(t, ctx, store, "shared/caller.ts", EdgeKindImports)
	if !testHasEdgeTarget(sharedImports, moduleNodeUID("shared")) {
		t.Errorf("shared/caller.ts missing IMPORTS edge to module:shared; got %+v", sharedImports)
	}
	testAssertHasCallEdge(t, ctx, store, "runShared", "typescript", "tsUtil", "typescript")

	// Suffix collision across 3 languages must still resolve the single compatible TS module.
	appImports := testQueryEdgesFromPath(t, ctx, store, "app/consumer.ts", EdgeKindImports)
	if !testHasEdgeTarget(appImports, moduleNodeUID("c/helpers")) {
		t.Errorf("app/consumer.ts missing IMPORTS edge to module:c/helpers; got %+v", appImports)
	}
}

func TestResolveNonGoPrivateVisibilityAndStdlibGuards(t *testing.T) {
	ctx := context.Background()
	store := testOpenAndIndex(t, map[string]string{
		"jvm/Secret.java": `public class Secret {
    public void execute() {
        runTask();
    }
    private void runTask() {}
    private void privateOnly() {}
}
`,
		"jvm/PublicTarget.java": `public class PublicTarget {
    public void assertTrue(boolean ok) {}
    public Object get(String key) { return null; }
    public void openAction() {}
}
`,
		"jvm/Consumer.java": `public class Consumer {
    public void check(Object other) {
        Assert.assertTrue(true);
        Map.get("k");
        other.privateOnly();
        runTask();
        other.openAction();
    }
}
`,
		"py/secret.py": `def _internal_helper():
    return 1
`,
		"py/caller.py": `def call_secret():
    return _internal_helper()
`,
		"native/secret.rs": `fn private_rust_fn() {}
`,
		"native/caller.rs": `pub fn call_private_rust() {
    private_rust_fn();
}
`,
	})

	// Same-file Java call to private method MUST still resolve.
	testAssertHasCallEdge(t, ctx, store, "execute", "java", "runTask", "java")

	// Cross-file Java stdlib qualifiers Assert.assertTrue / Map.get must NOT hijack PublicTarget.
	testAssertNoCallEdge(t, ctx, store, "check", "java", "assertTrue", "java")
	testAssertNoCallEdge(t, ctx, store, "check", "java", "get", "java")

	// Cross-file Java calls must NOT resolve to private methods in another file.
	testAssertNoCallEdge(t, ctx, store, "check", "java", "privateOnly", "java")
	testAssertNoCallEdge(t, ctx, store, "check", "java", "runTask", "java")

	// Positive: cross-file call on non-stdlib receiver to public method DOES resolve.
	testAssertHasCallEdge(t, ctx, store, "check", "java", "openAction", "java")

	// Cross-file Python _private and Rust non-pub functions must NOT resolve via repo_unique_name.
	testAssertNoCallEdge(t, ctx, store, "call_secret", "python", "_internal_helper", "python")
	testAssertNoCallEdge(t, ctx, store, "call_private_rust", "rust", "private_rust_fn", "rust")
}

func TestResolvePythonPropertyExclusion(t *testing.T) {
	ctx := context.Background()
	store := testOpenAndIndex(t, map[string]string{
		"py/model.py": `import builtins
import functools
from functools import cached_property

class Bag:
    @property
    def items(self):
        return []

    @builtins.property
    def keys(self):
        return []

    @cached_property
    def entries(self):
        return []

    @functools.cached_property
    def pairs(self):
        return []

    def real_method(self):
        return 1

    def loads(self):
        return {}

    def match(self):
        return None
`,
		"py/caller.py": `def use_bag(d, obj):
    dict.items(d)
    obj.items()
    obj.keys()
    obj.entries()
    obj.pairs()
    obj.real_method()
    json.loads("{}")
    re.match("a", "b")
`,
	})

	testAssertNoCallEdge(t, ctx, store, "use_bag", "python", "items", "python")
	testAssertNoCallEdge(t, ctx, store, "use_bag", "python", "keys", "python")
	testAssertNoCallEdge(t, ctx, store, "use_bag", "python", "entries", "python")
	testAssertNoCallEdge(t, ctx, store, "use_bag", "python", "pairs", "python")
	testAssertNoCallEdge(t, ctx, store, "use_bag", "python", "loads", "python")
	testAssertNoCallEdge(t, ctx, store, "use_bag", "python", "match", "python")
	testAssertHasCallEdge(t, ctx, store, "use_bag", "python", "real_method", "python")
}

func TestResolvePHPUnqualifiedBuiltinNeverHijacksClassMethod(t *testing.T) {
	ctx := context.Background()
	store := testOpenAndIndex(t, map[string]string{
		"php/FormValidation.php": `<?php
class CI_Form_validation {
    public function is_numeric($str) {
        return is_numeric($str);
    }
    public function validate($val) {
        return is_numeric($val);
    }
}
`,
		"php/Helpers.php": `<?php
function custom_php_helper($x) {
    return $x;
}
`,
		"php/Controller.php": `<?php
class Controller {
    public function check($x) {
        return is_numeric($x);
    }
    public function checkViaValidator($v, $x) {
        return $v->is_numeric($x);
    }
    public function useHelper($x) {
        return custom_php_helper($x);
    }
}
`,
	})

	// Unqualified is_numeric() must NEVER resolve to CI_Form_validation::is_numeric
	// (neither same-file nor cross-file).
	testAssertNoCallEdge(t, ctx, store, "validate", "php", "is_numeric", "php")
	testAssertNoCallEdge(t, ctx, store, "check", "php", "is_numeric", "php")

	// Also ensure self-edge is not emitted on CI_Form_validation::is_numeric calling builtin is_numeric().
	formEdges := testQueryEdgesFromPath(t, ctx, store, "php/FormValidation.php", EdgeKindCalls)
	if len(formEdges) != 0 {
		t.Errorf("php/FormValidation.php emitted unexpected CALLS edges for unqualified is_numeric(): %+v", formEdges)
	}

	// Explicit receiver `$v->is_numeric($x)` DOES resolve to CI_Form_validation::is_numeric.
	testAssertHasCallEdge(t, ctx, store, "checkViaValidator", "php", "is_numeric", "php")

	// Unqualified call to a standalone PHP function DOES resolve.
	testAssertHasCallEdge(t, ctx, store, "useHelper", "php", "custom_php_helper", "php")
}

func TestResolveCompatibleInteropPairsStillResolve(t *testing.T) {
	ctx := context.Background()
	store := testOpenAndIndex(t, map[string]string{
		// JS <-> TS
		"interop/ts_lib.ts":    "export function tsExported(x: number): number { return x; }\n",
		"interop/js_caller.js": "import { tsExported } from './ts_lib';\nexport function callTs() { return tsExported(1); }\n",
		"interop/js_lib.js":    "export function jsExported(x) { return x; }\n",
		"interop/ts_caller.ts": "import { jsExported } from './js_lib';\nexport function callJs(): number { return jsExported(2); }\n",
		// Kotlin <-> Java
		"interop/JavaLib.java": `public class JavaLib {
    public void javaMethod() {}
}
`,
		"interop/KtCaller.kt": `class KtCaller {
    fun callJava(j: JavaLib) {
        j.javaMethod()
    }
}
`,
		"interop/KtLib.kt": `class KtLib {
    fun ktMethod() {}
}
`,
		"interop/JavaCaller.java": `public class JavaCaller {
    public void callKt(KtLib k) {
        k.ktMethod();
    }
}
`,
		// C <-> C++
		"interop/c_lib.c":        "int c_compute(int x) { return x + 1; }\n",
		"interop/cpp_caller.cpp": "int cpp_call_c(int x) { return c_compute(x); }\n",
		"interop/cpp_class.cpp": `class Buffer {
public:
    void reset() {}
};
int cpp_free_helper(int x) { return x * 2; }
`,
		"interop/c_caller.c": `int c_call_cpp(int x) {
    reset();
    return cpp_free_helper(x);
}
`,
	})

	testAssertHasCallEdge(t, ctx, store, "callTs", "javascript", "tsExported", "typescript")
	testAssertHasCallEdge(t, ctx, store, "callJs", "typescript", "jsExported", "javascript")
	testAssertHasCallEdge(t, ctx, store, "callJava", "kotlin", "javaMethod", "java")
	testAssertHasCallEdge(t, ctx, store, "callKt", "java", "ktMethod", "kotlin")
	testAssertHasCallEdge(t, ctx, store, "cpp_call_c", "cpp", "c_compute", "c")
	// Unqualified C call resolves to C++ free function, never to a C++ class method via repo_unique_name.
	testAssertHasCallEdge(t, ctx, store, "c_call_cpp", "c", "cpp_free_helper", "cpp")
	testAssertNoCallEdge(t, ctx, store, "c_call_cpp", "c", "reset", "cpp")
}
