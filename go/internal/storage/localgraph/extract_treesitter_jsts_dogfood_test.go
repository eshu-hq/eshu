// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build cgo

package localgraph

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode"
)

type jstsTestEdgeRow struct {
	SourceUID string
	TargetUID string
	EdgeKind  string
	Line      int
}

func queryIncomingEdges(t *testing.T, ctx context.Context, store *Store, targetUID, edgeKind string) []jstsTestEdgeRow {
	t.Helper()
	wid := testWorktreeID(store)
	rows, err := store.reader.QueryContext(
		ctx,
		`SELECT source_uid, target_uid, edge_kind, line
		 FROM edges
		 WHERE worktree_id = ? AND target_uid = ? AND edge_kind = ?
		 ORDER BY line ASC, source_uid ASC`,
		wid, targetUID, edgeKind,
	)
	if err != nil {
		t.Fatalf("queryIncomingEdges(%s, %s): %v", targetUID, edgeKind, err)
	}
	defer func() { _ = rows.Close() }()
	var out []jstsTestEdgeRow
	for rows.Next() {
		var r jstsTestEdgeRow
		if err := rows.Scan(&r.SourceUID, &r.TargetUID, &r.EdgeKind, &r.Line); err != nil {
			t.Fatalf("scan edge row: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err: %v", err)
	}
	return out
}

func indexAndEvalJSTS(t *testing.T, files map[string]string) (*Store, exactdeadcode.Report) {
	t.Helper()
	ctx := context.Background()
	repoDir := t.TempDir()
	for rel, content := range files {
		writeTestFile(t, repoDir, rel, content)
	}
	store, err := Open(ctx, filepath.Join(t.TempDir(), "jsts.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}
	report, err := store.EvaluateDeadCode(ctx, DeadCodeOptions{
		WorktreeRoot: repoDir,
		Options:      exactdeadcode.Options{Limit: 500},
	})
	if err != nil {
		t.Fatalf("EvaluateDeadCode: %v", err)
	}
	return store, report
}

func deadNamesByPath(report exactdeadcode.Report) map[string]map[string]bool {
	out := make(map[string]map[string]bool)
	for _, c := range report.Dead {
		if out[c.Path] == nil {
			out[c.Path] = make(map[string]bool)
		}
		key := c.Name
		if c.Receiver != "" {
			key = c.Receiver + "." + c.Name
		}
		out[c.Path][key] = true
	}
	return out
}

func TestJSTSModuleScopeCallbacksIssue13439(t *testing.T) {
	ctx := context.Background()
	src := `function redraw() {}
function refresh() { redraw(); }
document.addEventListener("click", () => { redraw(); });
document.addEventListener("resize", () => { redraw(); });
window.addEventListener("scroll", function() { redraw(); });
`
	for _, relPath := range []string{"app.js", "app.ts", "app.tsx"} {
		t.Run(relPath, func(t *testing.T) {
			store, report := indexAndEvalJSTS(t, map[string]string{relPath: src})

			syms, err := testFindSymbols(ctx, store, "redraw", "")
			if err != nil || len(syms) != 1 {
				t.Fatalf("find redraw in %s: len=%d err=%v", relPath, len(syms), err)
			}
			edges := queryIncomingEdges(t, ctx, store, syms[0].UID, EdgeKindCalls)
			if len(edges) != 4 {
				t.Fatalf("%s: redraw incoming CALLS = %d (%+v), want 4 (refresh + lines 3, 4, 5)", relPath, len(edges), edges)
			}
			var lines []int
			fileUID := fileModuleUID(relPath)
			fileCallLines := []int{}
			sawRefresh := false
			for _, e := range edges {
				lines = append(lines, e.Line)
				switch e.SourceUID {
				case fileUID:
					fileCallLines = append(fileCallLines, e.Line)
				case relPath + ":function:refresh":
					sawRefresh = true
				}
			}
			if !sawRefresh {
				t.Errorf("%s: missing caller edge from refresh in %+v", relPath, edges)
			}
			if !slices.Equal(fileCallLines, []int{3, 4, 5}) {
				t.Errorf("%s: file-scope call lines = %v, want [3 4 5] (all lines=%v)", relPath, fileCallLines, lines)
			}
			dead := deadNamesByPath(report)[relPath]
			if dead["redraw"] {
				t.Errorf("%s: redraw should NOT be dead, dead=%v", relPath, dead)
			}
		})
	}
}

func TestJSTSModuleScopeIIFEMapMainAndFnRefArgs(t *testing.T) {
	src := `function t_iife() {}
function t_top_map(x) { return x + 1; }
function runMain() {}
function fn_ref(x) { return x * 2; }
function shutdown() {}
function boundHandler() {}
function trulyDeadHelper() {}

class Formatter {
  formatItem(x) { return String(x); }
  onBind() {}
  run(items, svc) {
    items.map(this.formatItem);
    onEvent(svc.handleEvent);
    register(this.onBind.bind(this));
  }
}

class Svc {
  handleEvent() {}
}

(() => { t_iife(); })();
[1, 2, 3].map(x => t_top_map(x));
if (require.main === module) {
  runMain();
}
[1, 2].map(fn_ref);
process.once("SIGINT", shutdown);
const b = boundHandler.bind(null);
const f = new Formatter();
f.run([], new Svc());
`
	_, report := indexAndEvalJSTS(t, map[string]string{"main.js": src})
	dead := deadNamesByPath(report)["main.js"]

	for _, live := range []string{
		"t_iife",
		"t_top_map",
		"runMain",
		"fn_ref",
		"shutdown",
		"boundHandler",
		"Formatter.formatItem",
		"Formatter.onBind",
		"Svc.handleEvent",
	} {
		if dead[live] {
			t.Errorf("%s must NOT be dead; dead=%v", live, dead)
		}
	}
	if !dead["trulyDeadHelper"] {
		t.Errorf("trulyDeadHelper should be dead; dead=%v", dead)
	}
}

func TestJSTSJSXComponentsAndExpressionRefs(t *testing.T) {
	tsxSrc := `import * as RemoteIcons from './icons';

function PriceBadge() { return <span />; }
function Dialog(props: any) { return <div>{props.children}</div>; }
function handleOpen() {}
function handleLogin() {}
function login() {}
function logout() {}
function renderRow() {}
function UnusedComponent() { return <div />; }
function span() {}

class Icons {
  static Check() { return <svg />; }
}

class Handlers {
  save() {}
}

class Panel {
  handleClassClick() {}
  render(handlers: Handlers) {
    return (
      <Dialog
        onClick={handleOpen}
        onSave={handlers.save}
        value={{ login, logout, onLogin: handleLogin }}
        renderItem={() => renderRow()}
      >
        <PriceBadge />
        <Icons.Check />
        <RemoteIcons.Star />
        <button onClick={this.handleClassClick}><span>ok</span></button>
      </Dialog>
    );
  }
}

export default function App() {
  return new Panel().render(new Handlers());
}
`
	iconsSrc := `export function Star() { return <svg />; }
export function UnusedIcon() { return <svg />; }
`
	jsxSrc := `function PriceBadge() { return <span />; }
function Dialog(props) { return <div>{props.children}</div>; }
function handleOpen() {}
function login() {}
function logout() {}
function renderRow() {}
function UnusedComponent() { return <div />; }
function span() {}

class Icons {
  static Check() { return <svg />; }
}

export default function App() {
  return (
    <Dialog onClick={handleOpen} value={{ login, logout }} renderItem={() => renderRow()}>
      <PriceBadge />
      <Icons.Check />
      <span>text</span>
    </Dialog>
  );
}
`
	for _, tc := range []struct {
		path  string
		files map[string]string
		live  []string
	}{
		{
			path:  "App.tsx",
			files: map[string]string{"App.tsx": tsxSrc, "icons.tsx": iconsSrc},
			live:  []string{"App", "PriceBadge", "Dialog", "handleOpen", "handleLogin", "login", "logout", "renderRow", "Icons.Check", "Handlers.save", "Panel.handleClassClick"},
		},
		{
			path:  "App.jsx",
			files: map[string]string{"App.jsx": jsxSrc},
			live:  []string{"App", "PriceBadge", "Dialog", "handleOpen", "login", "logout", "renderRow", "Icons.Check"},
		},
	} {
		t.Run(tc.path, func(t *testing.T) {
			_, report := indexAndEvalJSTS(t, tc.files)
			deadByPath := deadNamesByPath(report)
			dead := deadByPath[tc.path]
			for _, name := range tc.live {
				if dead[name] {
					t.Errorf("%s: %s must NOT be dead; dead=%v", tc.path, name, dead)
				}
			}
			if !dead["UnusedComponent"] {
				t.Errorf("%s: UnusedComponent should be dead; dead=%v", tc.path, dead)
			}
			if !dead["span"] {
				t.Errorf("%s: lowercase HTML <span> must not reference function span(); dead=%v", tc.path, dead)
			}
			if tc.path == "App.tsx" {
				if deadByPath["icons.tsx"]["Star"] {
					t.Errorf("icons.tsx: Star rendered via <RemoteIcons.Star /> must NOT be dead")
				}
				if !deadByPath["icons.tsx"]["UnusedIcon"] {
					t.Errorf("icons.tsx: UnusedIcon should be dead")
				}
			}
		})
	}
}

func TestJSTSExportDefaultAndNamedLocalExports(t *testing.T) {
	ctx := context.Background()
	files := map[string]string{
		"direct_fn.ts": `export default function DirectDefaultFn() { return helperDirect(); }
function helperDirect() { return 1; }
function deadInDirect() {}
`,
		"direct_fn.js": `export default function DirectDefaultJS() { return helperDirectJS(); }
function helperDirectJS() { return 1; }
`,
		"direct_class.ts": `export default class DirectDefaultClass {
  run() { return 1; }
}
`,
		"direct_class.js": `export default class DirectDefaultClassJS {
  run() { return 1; }
}
`,
		"anon_default.ts": `function helperFromAnon() { return 1; }
export default () => helperFromAnon();
`,
		"decl_before.tsx": `function DeclBeforeExport() { return <div />; }
export default DeclBeforeExport;
`,
		"export_before.ts": `export default ExportBeforeDecl;
function ExportBeforeDecl() { return 1; }
`,
		"arrow_default.tsx": `const ArrowDefault = () => <div />;
export default ArrowDefault;
`,
		"memo_default.tsx": `import { memo } from 'react';
function MemoApp() { return <div />; }
export default memo(MemoApp);
`,
		"connect_default.tsx": `import { connect } from 'react-redux';
function mapState(s: any) { return s; }
function ConnectedApp() { return <div />; }
export default connect(mapState)(ConnectedApp);
`,
		"named_local.ts": `function LocalNamed() { return 1; }
export { LocalNamed };
`,
	}

	store, report := indexAndEvalJSTS(t, files)
	deadByPath := deadNamesByPath(report)

	mustExportedAndLive := []struct {
		path string
		name string
	}{
		{"direct_fn.ts", "DirectDefaultFn"},
		{"direct_fn.js", "DirectDefaultJS"},
		{"direct_class.ts", "DirectDefaultClass"},
		{"direct_class.js", "DirectDefaultClassJS"},
		{"decl_before.tsx", "DeclBeforeExport"},
		{"export_before.ts", "ExportBeforeDecl"},
		{"arrow_default.tsx", "ArrowDefault"},
		{"memo_default.tsx", "MemoApp"},
		{"connect_default.tsx", "ConnectedApp"},
		{"connect_default.tsx", "mapState"},
		{"named_local.ts", "LocalNamed"},
	}

	for _, tc := range mustExportedAndLive {
		syms, err := testFindSymbols(ctx, store, tc.name, "")
		if err != nil {
			t.Fatalf("testFindSymbols(%s): %v", tc.name, err)
		}
		var found *testSymbol
		for i := range syms {
			if syms[i].Path == tc.path {
				found = &syms[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("%s: symbol %s not found in %+v", tc.path, tc.name, syms)
		}
		if !found.Exported {
			t.Errorf("%s: symbol %s Exported=false, want true", tc.path, tc.name)
		}
		if deadByPath[tc.path][tc.name] {
			t.Errorf("%s: exported symbol %s must NOT be dead", tc.path, tc.name)
		}
	}

	if deadByPath["direct_fn.ts"]["helperDirect"] {
		t.Errorf("direct_fn.ts: helperDirect called from export default function must NOT be dead")
	}
	if deadByPath["anon_default.ts"]["helperFromAnon"] {
		t.Errorf("anon_default.ts: helperFromAnon called from anonymous default export must NOT be dead")
	}
	if !deadByPath["direct_fn.ts"]["deadInDirect"] {
		t.Errorf("direct_fn.ts: deadInDirect should be dead")
	}
}

func TestJSTSCommonJSExports(t *testing.T) {
	ctx := context.Background()
	files := map[string]string{
		"obj_exports.js": `function helperA() {}
function helperB(x) { return x; }
function helperC() {}
function existingHelper() {}
function existingFn() {}
function deadCJS() {}

module.exports = {
  handler: function(req, res) { return helperA(); },
  run(x) { return helperB(x); },
  arrow: () => helperC(),
  existingHelper,
  alias: existingFn,
};
`,
		"hapi_exports_plugin.js": `function initPlugin(s) { return s; }

exports.plugin = {
  name: 'my-plugin',
  register: async function(server) {
    return initPlugin(server);
  },
};
`,
		"hapi_module_exports_plugin.js": `function nestedInit(s) { return s; }

module.exports = {
  plugin: {
    register(server) {
      return nestedInit(server);
    },
  },
};
`,
		"direct_cjs.js": `function helperD() {}
module.exports = function namedDirect() {
  return helperD();
};
`,
		"ident_cjs.js": `function myHandler() { return 1; }
module.exports = myHandler;
`,
		"prop_exports.js": `function helperE() {}
function helperF() {}
function existingQux() {}
function boundTarget() {}
function nonCJSAssignCallee() {}

exports.foo = function() { return helperE(); };
exports.bar = () => helperF();
module.exports.baz = function() { return 1; };
exports.qux = existingQux;
exports.bound = boundTarget.bind(null);
const cfg = {};
cfg.value = nonCJSAssignCallee();
`,
	}

	store, report := indexAndEvalJSTS(t, files)
	deadByPath := deadNamesByPath(report)

	wantExported := []struct {
		path string
		name string
	}{
		{"obj_exports.js", "handler"},
		{"obj_exports.js", "run"},
		{"obj_exports.js", "arrow"},
		{"obj_exports.js", "existingHelper"},
		{"obj_exports.js", "existingFn"},
		{"hapi_exports_plugin.js", "register"},
		{"hapi_module_exports_plugin.js", "register"},
		{"direct_cjs.js", "namedDirect"},
		{"ident_cjs.js", "myHandler"},
		{"prop_exports.js", "foo"},
		{"prop_exports.js", "bar"},
		{"prop_exports.js", "baz"},
		{"prop_exports.js", "existingQux"},
	}

	for _, tc := range wantExported {
		syms, err := testFindSymbols(ctx, store, tc.name, "javascript")
		if err != nil {
			t.Fatalf("testFindSymbols(%s): %v", tc.name, err)
		}
		var found *testSymbol
		for i := range syms {
			if syms[i].Path == tc.path {
				found = &syms[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("%s: expected CommonJS symbol %s not found in %+v", tc.path, tc.name, syms)
		}
		if !found.Exported {
			t.Errorf("%s: CommonJS symbol %s Exported=false, want true", tc.path, tc.name)
		}
		if deadByPath[tc.path][tc.name] {
			t.Errorf("%s: CommonJS symbol %s must NOT be dead", tc.path, tc.name)
		}
	}

	wantLive := []struct {
		path string
		name string
	}{
		{"obj_exports.js", "helperA"},
		{"obj_exports.js", "helperB"},
		{"obj_exports.js", "helperC"},
		{"hapi_exports_plugin.js", "initPlugin"},
		{"hapi_module_exports_plugin.js", "nestedInit"},
		{"direct_cjs.js", "helperD"},
		{"prop_exports.js", "helperE"},
		{"prop_exports.js", "helperF"},
		{"prop_exports.js", "boundTarget"},
		{"prop_exports.js", "nonCJSAssignCallee"},
	}
	for _, tc := range wantLive {
		if deadByPath[tc.path][tc.name] {
			t.Errorf("%s: %s must NOT be dead; dead=%v", tc.path, tc.name, deadByPath[tc.path])
		}
	}
	if !deadByPath["obj_exports.js"]["deadCJS"] {
		t.Errorf("obj_exports.js: deadCJS should be dead; dead=%v", deadByPath["obj_exports.js"])
	}
}

func TestJSTSConstructorVisibilityAndNewLinkage(t *testing.T) {
	ctx := context.Background()
	files := map[string]string{
		"same_file.ts": `function initFoo() {}

export default function makeAll() {
  const a = new Foo();
  const b = new Sub();
  const err = new Error("boom");
  const m = new MyClass();
  return [a, b, err, m];
}

class Foo {
  constructor() {
    initFoo();
  }
}

class Sub extends Foo {}

class MyClass {}

class Bar {
  constructor() {}
}

class TopClass {
  constructor() {}
}

new TopClass();
`,
		"foo.ts": `export class Foo {}
export class Baz {
  constructor() {}
}
`,
		"caller.ts": `import { Foo } from './foo';
import * as mod from './foo';

export default function build() {
  const f1 = new Foo();
  const f2 = new mod.Foo();
  return [f1, f2];
}
`,
	}

	store, report := indexAndEvalJSTS(t, files)
	deadByPath := deadNamesByPath(report)

	// 1. All constructors MUST have Exported=false.
	ctors, err := testFindSymbols(ctx, store, "constructor", "typescript")
	if err != nil || len(ctors) < 4 {
		t.Fatalf("find constructors: len=%d err=%v", len(ctors), err)
	}
	ctorUID := make(map[string]string)
	for _, c := range ctors {
		if c.Exported {
			t.Errorf("%s:%s.constructor Exported=true, want false", c.Path, c.Receiver)
		}
		ctorUID[c.Path+":"+c.Receiver] = c.UID
	}

	// 2. Positive: Foo.constructor receives CALLS from makeAll (both new Foo() and new Sub()),
	// TopClass.constructor receives CALLS from file:same_file.ts, and neither is dead.
	fooCtorEdges := queryIncomingEdges(t, ctx, store, ctorUID["same_file.ts:Foo"], EdgeKindCalls)
	if len(fooCtorEdges) != 2 {
		t.Errorf("Foo.constructor incoming CALLS = %+v, want 2 (new Foo() + new Sub())", fooCtorEdges)
	}
	topCtorEdges := queryIncomingEdges(t, ctx, store, ctorUID["same_file.ts:TopClass"], EdgeKindCalls)
	if len(topCtorEdges) != 1 || topCtorEdges[0].SourceUID != fileModuleUID("same_file.ts") {
		t.Errorf("TopClass.constructor incoming CALLS = %+v, want 1 from file:same_file.ts", topCtorEdges)
	}
	if deadByPath["same_file.ts"]["Foo.constructor"] {
		t.Errorf("Foo.constructor must NOT be dead")
	}
	if deadByPath["same_file.ts"]["initFoo"] {
		t.Errorf("initFoo must NOT be dead")
	}
	if deadByPath["same_file.ts"]["TopClass.constructor"] {
		t.Errorf("TopClass.constructor must NOT be dead")
	}

	// 3. Negative: Bar.constructor (same file, unused) and Baz.constructor (cross-file, unused)
	// MUST have ZERO incoming CALLS edges (no false edges from new Error(), new MyClass(),
	// new mod.Foo(), or cross-file import { Foo } + new Foo()).
	barCtorEdges := queryIncomingEdges(t, ctx, store, ctorUID["same_file.ts:Bar"], EdgeKindCalls)
	if len(barCtorEdges) != 0 {
		t.Errorf("Bar.constructor got false CALLS edges: %+v, want 0", barCtorEdges)
	}
	if !deadByPath["same_file.ts"]["Bar.constructor"] {
		t.Errorf("Bar.constructor should be dead")
	}
	bazCtorEdges := queryIncomingEdges(t, ctx, store, ctorUID["foo.ts:Baz"], EdgeKindCalls)
	if len(bazCtorEdges) != 0 {
		t.Errorf("Baz.constructor got false cross-file CALLS edges: %+v, want 0", bazCtorEdges)
	}
	if !deadByPath["foo.ts"]["Baz.constructor"] {
		t.Errorf("Baz.constructor should be dead")
	}
}

func TestJSTSExportPropagationDoesNotMarkShadowedNestedSymbol(t *testing.T) {
	ctx := context.Background()
	files := map[string]string{
		"shadow.ts": `function shared() {
  function shared() {
    return 1;
  }
  return shared();
}

export function outer() {
  const shared = () => 2;
  return shared();
}

export { shared };
`,
	}

	store, _ := indexAndEvalJSTS(t, files)
	syms, err := testFindSymbols(ctx, store, "shared", "typescript")
	if err != nil {
		t.Fatalf("findSymbols(shared): %v", err)
	}
	if len(syms) != 3 {
		t.Fatalf("expected 3 'shared' function nodes (top-level + 2 nested), got %d: %+v", len(syms), syms)
	}
	exportedCount := 0
	for _, s := range syms {
		if s.StartLine == 1 {
			if !s.Exported {
				t.Errorf("top-level shared (line %d, uid=%s) Exported=false, want true", s.StartLine, s.UID)
			}
			exportedCount++
		} else if s.Exported {
			t.Errorf("nested shadowed shared (line %d, uid=%s) Exported=true, want false", s.StartLine, s.UID)
		}
	}
	if exportedCount != 1 {
		t.Errorf("exported top-level count = %d, want 1", exportedCount)
	}
}
