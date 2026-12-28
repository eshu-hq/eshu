// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"testing"
)

func testQueryImportQualifiers(t *testing.T, ctx context.Context, s *Store, sourcePath string) []string {
	t.Helper()
	wid := testWorktreeID(s)
	rows, err := s.reader.QueryContext(ctx, `
		SELECT qualifier
		FROM raw_refs
		WHERE worktree_id = ? AND source_path = ? AND edge_kind = ?
		ORDER BY qualifier ASC`,
		wid, sourcePath, EdgeKindImports,
	)
	if err != nil {
		t.Fatalf("query raw_refs qualifiers for %s: %v", sourcePath, err)
	}
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var q string
		if scanErr := rows.Scan(&q); scanErr != nil {
			t.Fatalf("scan qualifier: %v", scanErr)
		}
		out = append(out, q)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate qualifiers: %v", err)
	}
	return out
}

func testAssertNoBadExtQualifiers(t *testing.T, ctx context.Context, s *Store, sourcePath string) {
	t.Helper()
	bad := map[string]bool{
		"js": true, "jsx": true, "mjs": true, "cjs": true,
		"ts": true, "tsx": true, "mts": true, "cts": true,
	}
	quals := testQueryImportQualifiers(t, ctx, s, sourcePath)
	for _, q := range quals {
		if bad[q] {
			t.Errorf("%s emitted bogus extension qualifier %q in raw_refs (all=%v)", sourcePath, q, quals)
		}
	}
}

func testAssertImportBindingCall(
	t *testing.T,
	ctx context.Context,
	s *Store,
	sourcePath, sourceUID, targetUID string,
) {
	t.Helper()
	calls := testQueryEdgesFromPath(t, ctx, s, sourcePath, EdgeKindCalls)
	for _, e := range calls {
		if e.SourceUID == sourceUID && e.TargetUID == targetUID {
			if e.ResolutionMethod != ResolutionImportBinding {
				t.Errorf("CALLS edge %s -> %s resolved via %q, want %q",
					sourceUID, targetUID, e.ResolutionMethod, ResolutionImportBinding)
			}
			return
		}
	}
	t.Errorf("missing CALLS edge %s -> %s (import_binding) in %s; got %+v",
		sourceUID, targetUID, sourcePath, calls)
}

func TestDefaultLexicalImportAlias(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{input: "./other.js", want: "other"},
		{input: "./Icon.tsx", want: "Icon"},
		{input: "../utils/calc.mjs", want: "calc"},
		{input: "./helper.cjs", want: "helper"},
		{input: "./types.ts", want: "types"},
		{input: "./View.jsx", want: "View"},
		{input: "./mod.mts", want: "mod"},
		{input: "./mod.cts", want: "mod"},
		{input: "./Other.JS", want: "Other"},
		{input: "./foo.bar.ts", want: "foo.bar"},
		{input: "./index.js", want: "index"},
		{input: "other.js", want: "js"},
		{input: "highlight.js", want: "js"},
		{input: "pkg.sub.mod", want: "mod"},
		{input: "analytics.ts", want: "ts"},
		{input: ".ts", want: "ts"},
		{input: "Acme.JS", want: "JS"},
		{input: "com.example.TS", want: "TS"},
		{input: "com.example.Foo", want: "Foo"},
		{input: "My.Namespace", want: "Namespace"},
		{input: "crate::foo::bar", want: "bar"},
		{input: `App\Services\User`, want: "User"},
		{input: ".", want: ""},
		{input: "..", want: ""},
		{input: "./", want: ""},
		{input: "../", want: ""},
		{input: "", want: ""},
	}
	for _, tc := range cases {
		got := defaultLexicalImportAlias(tc.input)
		if got != tc.want {
			t.Errorf("defaultLexicalImportAlias(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestNormalizeLexicalImportPathESM(t *testing.T) {
	cases := []struct {
		lang  string
		input string
		want  string
	}{
		{lang: "typescript", input: "pkg/utils/other.js", want: "pkg/utils/other"},
		{lang: "typescript", input: "other.js", want: "other/js"},
		{lang: "typescript", input: "highlight.js", want: "highlight/js"},
		{lang: "typescript", input: "@app/ui/Icon.tsx", want: "@app/ui/Icon"},
		{lang: "javascript", input: "lib/calc.mjs", want: "lib/calc"},
		{lang: "javascript", input: "lib/mod.cjs", want: "lib/mod"},
		{lang: "typescript", input: "lib/types.mts", want: "lib/types"},
		{lang: "typescript", input: "lib/types.cts", want: "lib/types"},
		{lang: "python", input: "pkg.sub.mod", want: "pkg/sub/mod"},
		{lang: "python", input: "analytics.ts", want: "analytics/ts"},
		{lang: "python", input: ".ts", want: "ts"},
		{lang: "csharp", input: "Acme.JS", want: "Acme/JS"},
		{lang: "java", input: "com.example.TS", want: "com/example/TS"},
		{lang: "rust", input: "crate::foo::bar", want: "foo/bar"},
	}
	for _, tc := range cases {
		got := normalizeLexicalImportPath(tc.lang, tc.input)
		if got != tc.want {
			t.Errorf("normalizeLexicalImportPath(%q, %q) = %q, want %q", tc.lang, tc.input, got, tc.want)
		}
	}
}

func TestResolveESMImportsTypeScriptAndTSX(t *testing.T) {
	ctx := context.Background()
	store := testOpenAndIndex(t, map[string]string{
		// Exact synthetic repro from #13443: TS importing './other.js' -> other.ts.
		"other.ts": `export function ct() {
  return 42;
}
`,
		"main.ts": `import { ct } from './other.js';

export function runMain() {
  return ct();
}
`,
		// Explicit .tsx import -> Icon.tsx.
		"ui/Icon.tsx": `export function Icon() {
  return null;
}
`,
		"ui/App.tsx": `import { Icon } from './Icon.tsx';

export function App() {
  return Icon();
}
`,
		// TS ESM .js import targeting .tsx component.
		"ui/Btn.tsx": `export function Btn() {
  return null;
}
`,
		"ui/Page.ts": `import { Btn } from './Btn.js';

export function renderPage() {
  return Btn();
}
`,
		// Explicit .ts import -> calc.ts.
		"math/calc.ts": `export function calc(x: number) {
  return x * 2;
}
`,
		"math/entry.ts": `import { calc } from './calc.ts';

export function runCalc() {
  return calc(3);
}
`,
	})

	// 1. ./other.js -> other.ts
	testAssertNoBadExtQualifiers(t, ctx, store, "main.ts")
	mainImports := testQueryEdgesFromPath(t, ctx, store, "main.ts", EdgeKindImports)
	if !testHasEdgeTarget(mainImports, moduleNodeUID(".")) {
		t.Errorf("main.ts missing IMPORTS edge to module:.; got %+v", mainImports)
	}
	testAssertImportBindingCall(t, ctx, store, "main.ts", "main.ts:function:runMain", "other.ts:function:ct")

	// 2. ./Icon.tsx -> Icon.tsx
	testAssertNoBadExtQualifiers(t, ctx, store, "ui/App.tsx")
	appImports := testQueryEdgesFromPath(t, ctx, store, "ui/App.tsx", EdgeKindImports)
	if !testHasEdgeTarget(appImports, moduleNodeUID("ui")) {
		t.Errorf("ui/App.tsx missing IMPORTS edge to module:ui; got %+v", appImports)
	}
	testAssertImportBindingCall(t, ctx, store, "ui/App.tsx", "ui/App.tsx:function:App", "ui/Icon.tsx:function:Icon")

	// 3. ./Btn.js -> Btn.tsx
	testAssertNoBadExtQualifiers(t, ctx, store, "ui/Page.ts")
	pageImports := testQueryEdgesFromPath(t, ctx, store, "ui/Page.ts", EdgeKindImports)
	if !testHasEdgeTarget(pageImports, moduleNodeUID("ui")) {
		t.Errorf("ui/Page.ts missing IMPORTS edge to module:ui; got %+v", pageImports)
	}
	testAssertImportBindingCall(t, ctx, store, "ui/Page.ts", "ui/Page.ts:function:renderPage", "ui/Btn.tsx:function:Btn")

	// 4. ./calc.ts -> calc.ts
	testAssertNoBadExtQualifiers(t, ctx, store, "math/entry.ts")
	entryImports := testQueryEdgesFromPath(t, ctx, store, "math/entry.ts", EdgeKindImports)
	if !testHasEdgeTarget(entryImports, moduleNodeUID("math")) {
		t.Errorf("math/entry.ts missing IMPORTS edge to module:math; got %+v", entryImports)
	}
	testAssertImportBindingCall(t, ctx, store, "math/entry.ts", "math/entry.ts:function:runCalc", "math/calc.ts:function:calc")
}

func TestResolveESMImportsJavaScriptMJSAndCJS(t *testing.T) {
	ctx := context.Background()
	store := testOpenAndIndex(t, map[string]string{
		"jsapp/helper.js": `export function helper() {
  return 1;
}
`,
		"jsapp/util.mjs": `export function utilFn() {
  return 2;
}
`,
		"jsapp/mod.cjs": `export function cjsFn() {
  return 3;
}
`,
		"jsapp/index.js": `import { helper } from './helper.js';
import { utilFn } from './util.mjs';
import { cjsFn } from './mod.cjs';

export function boot() {
  return helper() + utilFn() + cjsFn();
}
`,
	})

	testAssertNoBadExtQualifiers(t, ctx, store, "jsapp/index.js")
	imports := testQueryEdgesFromPath(t, ctx, store, "jsapp/index.js", EdgeKindImports)
	if !testHasEdgeTarget(imports, moduleNodeUID("jsapp")) {
		t.Errorf("jsapp/index.js missing IMPORTS edge to module:jsapp; got %+v", imports)
	}
	testAssertImportBindingCall(t, ctx, store, "jsapp/index.js", "jsapp/index.js:function:boot", "jsapp/helper.js:function:helper")
	testAssertImportBindingCall(t, ctx, store, "jsapp/index.js", "jsapp/index.js:function:boot", "jsapp/util.mjs:function:utilFn")
	testAssertImportBindingCall(t, ctx, store, "jsapp/index.js", "jsapp/index.js:function:boot", "jsapp/mod.cjs:function:cjsFn")
}

func TestResolveESMImportsNestedAndNamespace(t *testing.T) {
	ctx := context.Background()
	store := testOpenAndIndex(t, map[string]string{
		"shared/util.ts": `export function sharedUtil() {
  return "ok";
}
`,
		"features/sub/index.ts": `export function subInit() {
  return "init";
}
`,
		"features/other.ts": `export function nsTarget() {
  return "ns";
}
`,
		"features/runner.ts": `import { sharedUtil } from '../shared/util.js';
import { subInit } from './sub/index.js';
import * as other from './other.js';

export function runAll() {
  sharedUtil();
  subInit();
  other.nsTarget();
}
`,
	})

	testAssertNoBadExtQualifiers(t, ctx, store, "features/runner.ts")
	imports := testQueryEdgesFromPath(t, ctx, store, "features/runner.ts", EdgeKindImports)
	for _, wantMod := range []string{"shared", "features/sub", "features"} {
		if !testHasEdgeTarget(imports, moduleNodeUID(wantMod)) {
			t.Errorf("features/runner.ts missing IMPORTS edge to %s; got %+v", moduleNodeUID(wantMod), imports)
		}
	}
	testAssertImportBindingCall(t, ctx, store, "features/runner.ts", "features/runner.ts:function:runAll", "shared/util.ts:function:sharedUtil")
	testAssertImportBindingCall(t, ctx, store, "features/runner.ts", "features/runner.ts:function:runAll", "features/sub/index.ts:function:subInit")
	testAssertImportBindingCall(t, ctx, store, "features/runner.ts", "features/runner.ts:function:runAll", "features/other.ts:function:nsTarget")
}

func TestResolveESMImportsDisambiguationAndNegative(t *testing.T) {
	ctx := context.Background()
	store := testOpenAndIndex(t, map[string]string{
		// Both other.js and other.ts exist with the same symbol name.
		"dual/other.js": `export function dualFn() {
  return "js";
}
`,
		"dual/other.ts": `export function dualFn() {
  return "ts";
}
`,
		"dual/from_js.ts": `import { dualFn } from './other.js';

export function callJS() {
  return dualFn();
}
`,
		"dual/from_ts.ts": `import { dualFn } from './other.ts';

export function callTS() {
  return dualFn();
}
`,
		// Negative: missing relative import must not bind to another directory's file.
		"unrelated/missing.ts": `export function missingFn() {
  return "wrong";
}
`,
		"app/consumer.ts": `import { missingFn } from './missing.js';

export function useMissing() {
  return missingFn();
}
`,
		// Negative: explicit .ts specifier must not resolve to .js file.
		"strict/only.js": `export function strictFn() {
  return "js";
}
`,
		"strict/caller.ts": `import { strictFn } from './only.ts';

export function useStrict() {
  return strictFn();
}
`,
		// Negative: bare npm package specifier ending in .js must not bind to a local file.
		"vendor/highlight.ts": `export function highlightCode() {
  return "local";
}
`,
		"app/highlighter.ts": `import { highlightCode } from 'highlight.js';

export function runHighlight() {
  return highlightCode();
}
`,
	})

	// Disambiguation: ./other.js -> dual/other.js, ./other.ts -> dual/other.ts.
	testAssertImportBindingCall(t, ctx, store, "dual/from_js.ts", "dual/from_js.ts:function:callJS", "dual/other.js:function:dualFn")
	fromJSCalls := testQueryEdgesFromPath(t, ctx, store, "dual/from_js.ts", EdgeKindCalls)
	if len(fromJSCalls) != 1 {
		t.Errorf("dual/from_js.ts expected exactly 1 CALLS edge to dual/other.js, got %+v", fromJSCalls)
	}

	testAssertImportBindingCall(t, ctx, store, "dual/from_ts.ts", "dual/from_ts.ts:function:callTS", "dual/other.ts:function:dualFn")
	fromTSCalls := testQueryEdgesFromPath(t, ctx, store, "dual/from_ts.ts", EdgeKindCalls)
	if len(fromTSCalls) != 1 {
		t.Errorf("dual/from_ts.ts expected exactly 1 CALLS edge to dual/other.ts, got %+v", fromTSCalls)
	}

	// Negative: ./missing.js emits zero IMPORTS and zero CALLS edges.
	if missingImports := testQueryEdgesFromPath(t, ctx, store, "app/consumer.ts", EdgeKindImports); len(missingImports) != 0 {
		t.Errorf("app/consumer.ts emitted bogus IMPORTS edges for ./missing.js: %+v", missingImports)
	}
	if missingCalls := testQueryEdgesFromPath(t, ctx, store, "app/consumer.ts", EdgeKindCalls); len(missingCalls) != 0 {
		t.Errorf("app/consumer.ts emitted bogus CALLS edges for ./missing.js: %+v", missingCalls)
	}

	// Negative: ./only.ts must not resolve to strict/only.js.
	if strictImports := testQueryEdgesFromPath(t, ctx, store, "strict/caller.ts", EdgeKindImports); len(strictImports) != 0 {
		t.Errorf("strict/caller.ts emitted bogus IMPORTS edges for ./only.ts -> only.js: %+v", strictImports)
	}
	if strictCalls := testQueryEdgesFromPath(t, ctx, store, "strict/caller.ts", EdgeKindCalls); len(strictCalls) != 0 {
		t.Errorf("strict/caller.ts emitted bogus CALLS edges for ./only.ts -> only.js: %+v", strictCalls)
	}

	// Negative: bare package 'highlight.js' must not resolve to local vendor/highlight.ts.
	if bareImports := testQueryEdgesFromPath(t, ctx, store, "app/highlighter.ts", EdgeKindImports); len(bareImports) != 0 {
		t.Errorf("app/highlighter.ts emitted bogus IMPORTS edges for bare package highlight.js: %+v", bareImports)
	}
}
