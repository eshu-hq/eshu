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

func indexTempWorktree(t *testing.T, files map[string]string) (*Store, string) {
	t.Helper()
	ctx := context.Background()
	repoDir := t.TempDir()
	for rel, content := range files {
		writeTestFile(t, repoDir, rel, content)
	}
	store, err := Open(ctx, filepath.Join(t.TempDir(), "dogfood.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}
	return store, repoDir
}

func assertCallerEdge(t *testing.T, ctx context.Context, store *Store, calleeUID, wantCaller, wantMethod string) {
	t.Helper()
	callers, err := testGetCallers(ctx, store, calleeUID, 1)
	if err != nil {
		t.Fatalf("testGetCallers(%s): %v", calleeUID, err)
	}
	for _, c := range callers {
		if c.Symbol.Name == wantCaller {
			if wantMethod != "" && c.ResolutionMethod != wantMethod {
				t.Errorf("caller %s -> %s resolution_method = %q, want %q",
					wantCaller, calleeUID, c.ResolutionMethod, wantMethod)
			}
			return
		}
	}
	t.Fatalf("expected caller %q for %s, got %+v", wantCaller, calleeUID, callers)
}

func seedSymbolRoot(t *testing.T, ctx context.Context, store *Store, uid, relPath string) {
	t.Helper()
	_, err := store.writer.ExecContext(
		ctx,
		`INSERT INTO symbol_roots (worktree_id, uid, path, root_category, root_kind)
		 VALUES (?, ?, ?, ?, ?)`,
		testWorktreeID(store), uid, relPath, exactdeadcode.RootCategoryLanguageEntrypoints, "test.entrypoint",
	)
	if err != nil {
		t.Fatalf("seed symbol_root %s: %v", uid, err)
	}
}

func TestPyRsRbPythonGuardSetAndNestedDef(t *testing.T) {
	ctx := context.Background()
	store, repoDir := indexTempWorktree(t, map[string]string{
		"guards/check.py": `def guard(value):
    return value is not None

def _unused_helper():
    return False
`,
		"cache/store.py": `class Cache:
    def set(self, key, value):
        return (key, value)

    def store(self, key, value):
        return (key, value)
`,
		"runner/entry.py": `from guards.check import guard

def check_input(value):
    return guard(value)
`,
		"service/svc.py": `from cache.store import Cache

class Service:
    def __init__(self):
        self.cache = Cache()

    def guard(self, value):
        return value > 0

    def _helper(self, value):
        return value + 1

    def execute(self, value):
        def inner_closure(x):
            return self._helper(x)

        def unused_nested(y):
            return y

        if self.guard(value):
            v = inner_closure(value)
            self.cache.set("k", v)
            self.cache.store("k", v)
        return value

def top_level_outer(x):
    def top_level_inner(y):
        return y * 2
    return top_level_inner(x)
`,
	})

	// 1. Verify raw refs for self.guard, self.cache.set, bare guard, and closure self._helper.
	efSvc := extractFileContent("service/svc.py", "h-py-svc", "python", ExtractorTreeSitter, []byte(`from cache.store import Cache

class Service:
    def guard(self, value):
        return value > 0

    def _helper(self, value):
        return value + 1

    def execute(self, value):
        def inner_closure(x):
            return self._helper(x)

        if self.guard(value):
            self.cache.set("k", inner_closure(value))
`))
	execUID := findNodeUID(t, efSvc.Nodes, "method", "Service", "execute")
	innerUID := findNodeUID(t, efSvc.Nodes, "function", "", "inner_closure")
	for _, want := range []struct {
		src, qual, target string
	}{
		{execUID, "Service", "guard"},
		{execUID, "cache", "set"},
		{innerUID, "Service", "_helper"},
	} {
		if !hasCallRef(efSvc.RawRefs, want.src, want.qual, want.target) {
			t.Errorf("missing python raw call ref src=%q qual=%q target=%q in %+v",
				want.src, want.qual, want.target, efSvc.RawRefs)
		}
	}

	efRun := extractFileContent("runner/entry.py", "h-py-run", "python", ExtractorTreeSitter, []byte(`from guards.check import guard

def check_input(value):
    return guard(value)
`))
	checkUID := findNodeUID(t, efRun.Nodes, "function", "", "check_input")
	if !hasCallRef(efRun.RawRefs, checkUID, "", "guard") {
		t.Errorf("missing python bare guard raw call ref in %+v", efRun.RawRefs)
	}

	// 2. Verify Arbiter Fork 2 rule for nested defs:
	//    - method-nested def: kind=function, receiver="", exported=false
	//    - top-level function-nested def: kind=function, receiver="", exported=true
	innerSyms, err := testFindSymbols(ctx, store, "inner_closure", "python")
	if err != nil || len(innerSyms) != 1 {
		t.Fatalf("find inner_closure: syms=%+v err=%v", innerSyms, err)
	}
	if innerSyms[0].Kind != "function" || innerSyms[0].Receiver != "" || innerSyms[0].Exported {
		t.Errorf("method-nested inner_closure = {kind=%q recv=%q exported=%t}, want function/\"\"/false",
			innerSyms[0].Kind, innerSyms[0].Receiver, innerSyms[0].Exported)
	}

	topInnerSyms, err := testFindSymbols(ctx, store, "top_level_inner", "python")
	if err != nil || len(topInnerSyms) != 1 {
		t.Fatalf("find top_level_inner: syms=%+v err=%v", topInnerSyms, err)
	}
	if topInnerSyms[0].Kind != "function" || topInnerSyms[0].Receiver != "" || !topInnerSyms[0].Exported {
		t.Errorf("top-level-nested top_level_inner = {kind=%q recv=%q exported=%t}, want function/\"\"/true",
			topInnerSyms[0].Kind, topInnerSyms[0].Receiver, topInnerSyms[0].Exported)
	}

	// 3. Verify resolved CALLS edges across files and through closure self._helper().
	assertCallerEdge(t, ctx, store, "service/svc.py:method:Service.guard", "execute", ResolutionSameFile)
	assertCallerEdge(t, ctx, store, "guards/check.py:function:guard", "check_input", ResolutionImportBinding)
	assertCallerEdge(t, ctx, store, "cache/store.py:method:Cache.set", "execute", "")
	assertCallerEdge(t, ctx, store, "cache/store.py:method:Cache.store", "execute", "")
	assertCallerEdge(t, ctx, store, "service/svc.py:method:Service._helper", "inner_closure", ResolutionSameFile)

	// 4. Verify EvaluateDeadCode keeps cross-file guard and Cache.set live (scoped without manual roots)
	//    and keeps same-file self.guard / closure self._helper / inner_closure live when Service.execute is a root.
	guardsReport, err := store.EvaluateDeadCode(ctx, DeadCodeOptions{
		WorktreeRoot: repoDir,
		Options:      exactdeadcode.Options{ScopePrefix: "guards/"},
	})
	if err != nil {
		t.Fatalf("EvaluateDeadCode(guards/): %v", err)
	}
	if !deadNameSet(guardsReport.Dead)["_unused_helper"] {
		t.Errorf("expected _unused_helper dead in guards/, dead=%+v", guardsReport.Dead)
	}
	if c, isDead := findCandidate(guardsReport.Dead, "guard", ""); isDead {
		t.Errorf("expected bare-called guard to stay live in guards/, flagged dead: %+v", c)
	}

	cacheReport, err := store.EvaluateDeadCode(ctx, DeadCodeOptions{
		WorktreeRoot: repoDir,
		Options:      exactdeadcode.Options{ScopePrefix: "cache/"},
	})
	if err != nil {
		t.Fatalf("EvaluateDeadCode(cache/): %v", err)
	}
	for _, live := range []string{"set", "_store"} {
		if c, isDead := findCandidate(cacheReport.Dead, live, "Cache"); isDead {
			t.Errorf("expected Cache.%s to stay live in cache/, flagged dead: %+v", live, c)
		}
	}

	seedSymbolRoot(t, ctx, store, "service/svc.py:method:Service.execute", "service/svc.py")
	seedSymbolRoot(t, ctx, store, "runner/entry.py:function:check_input", "runner/entry.py")
	report, err := store.EvaluateDeadCode(ctx, DeadCodeOptions{
		WorktreeRoot: repoDir,
		Options:      exactdeadcode.Options{},
	})
	if err != nil {
		t.Fatalf("EvaluateDeadCode: %v", err)
	}
	dead := deadNameSet(report.Dead)
	for _, wantDead := range []string{"_unused_helper", "unused_nested"} {
		if !dead[wantDead] {
			t.Errorf("expected %s to be flagged dead, dead=%+v", wantDead, report.Dead)
		}
	}
	for _, live := range []struct {
		name, recv string
	}{
		{"guard", "Service"},
		{"guard", ""},
		{"set", "Cache"},
		{"_store", "Cache"},
		{"_helper", "Service"},
		{"inner_closure", ""},
	} {
		if c, isDead := findCandidate(report.Dead, live.name, live.recv); isDead {
			t.Errorf("expected %s (recv=%q) to stay live, but EvaluateDeadCode flagged it dead: %+v",
				live.name, live.recv, c)
		}
	}
}

func TestPyRsRbRustUseModuleCallsAndImplInherits(t *testing.T) {
	ctx := context.Background()
	store, _ := indexTempWorktree(t, map[string]string{
		"crates/app/src/other.rs": `pub fn cross_target() -> usize { 1 }
pub fn alpha() -> usize { 2 }
pub fn beta() -> usize { 3 }
`,
		"crates/app/src/commands/mod.rs": `pub fn run() -> usize { 0 }
`,
		"crates/app/src/commands/build.rs": `pub fn build() -> usize { 10 }
`,
		"crates/app/src/commands/cross.rs": `pub fn cross_query() -> usize { 20 }
`,
		"crates/app/src/commands/build_sub/mod.rs": `pub fn run() -> usize { 30 }
`,
		"crates/app/src/commands/cross_sub/mod.rs": `pub fn run() -> usize { 40 }
`,
		"crates/app/src/traits.rs": `pub trait Runner {
    fn execute(&self);
}

pub trait Inspector {
    fn inspect(&self);
}

pub trait ExternalTrait {
    fn ping(&self);
}
`,
		"crates/app/src/registry.rs": `use crate::traits::{Runner, Inspector, ExternalTrait};

pub struct Registry;

impl Runner for Registry {
    fn execute(&self) {
        Self::boot();
    }
}

impl Registry {
    pub fn boot() {}
}

// Impl BEFORE struct declaration must still attach INHERITS to ForwardReg.
impl Inspector for ForwardReg {
    fn inspect(&self) {}
}

pub struct ForwardReg;

// Impl for a struct not declared in this file falls back cleanly to file module UID.
impl ExternalTrait for ExternalStruct {
    fn ping(&self) {}
}
`,
		"crates/app/src/use_caller.rs": `use other::cross_target;
use other::{alpha, beta};
use other as o;
use other::cross_target as ct;

pub fn invoke_uses() -> usize {
    cross_target() + alpha() + beta()
}

pub fn invoke_alias() -> usize {
    o::alpha()
}
`,
		"crates/app/src/submod_caller.rs": `use crate::commands::build_sub;
use crate::commands::build_sub as bs;

pub fn invoke_submod() -> usize {
    build_sub::run()
}

pub fn invoke_submod_alias() -> usize {
    bs::run()
}
`,
		"crates/app/src/self_use_caller.rs": `use other::{self, cross_target};

pub fn invoke_self_use() -> usize {
    other::alpha() + cross_target()
}
`,
		"crates/app/src/main.rs": `mod other;
mod commands;

mod inline_mod {
    pub fn inline_helper() -> usize { 99 }
}

use crate::registry::Registry;

fn local_helper() -> usize { 5 }

pub fn invoke_self_inline_mod() -> usize {
    self::inline_mod::inline_helper()
}

pub fn main() {
    let _ = other::cross_target();
    let _ = commands::build::build();
    let _ = crate::commands::cross::cross_query();
    let _ = commands::build_sub::run();
    let _ = crate::commands::cross_sub::run();
    let _ = inline_mod::inline_helper();
    let _ = self::local_helper();
    Registry::boot();
}
`,
	})

	// 1. use other::cross_target; use other::{alpha, beta}; use other as o;
	assertCallerEdge(t, ctx, store, "crates/app/src/other.rs:function:cross_target", "invoke_uses", ResolutionImportBinding)
	assertCallerEdge(t, ctx, store, "crates/app/src/other.rs:function:alpha", "invoke_uses", ResolutionImportBinding)
	assertCallerEdge(t, ctx, store, "crates/app/src/other.rs:function:beta", "invoke_uses", ResolutionImportBinding)
	assertCallerEdge(t, ctx, store, "crates/app/src/other.rs:function:alpha", "invoke_alias", ResolutionImportBinding)
	assertCallerEdge(t, ctx, store, "crates/app/src/commands/build_sub/mod.rs:function:run", "invoke_submod", ResolutionImportBinding)
	assertCallerEdge(t, ctx, store, "crates/app/src/commands/build_sub/mod.rs:function:run", "invoke_submod_alias", ResolutionImportBinding)

	// Verify `use other::cross_target as ct;` emits both full and parent module import with alias "ct".
	efUse := extractFileContent("crates/app/src/use_caller.rs", "h-rs-use", "rust", ExtractorTreeSitter,
		[]byte("use other::cross_target as ct;\n"))
	var sawFull, sawParent bool
	for _, r := range efUse.RawRefs {
		if r.EdgeKind == EdgeKindImports && r.Qualifier == "ct" {
			if r.TargetName == "other::cross_target" {
				sawFull = true
			}
			if r.TargetName == "other" {
				sawParent = true
			}
		}
	}
	if !sawFull || !sawParent {
		t.Errorf("use_as_clause expected full and parent module imports with alias ct, got %+v", efUse.RawRefs)
	}

	// 2. use other::{self, cross_target};
	assertCallerEdge(t, ctx, store, "crates/app/src/other.rs:function:alpha", "invoke_self_use", ResolutionImportBinding)
	assertCallerEdge(t, ctx, store, "crates/app/src/other.rs:function:cross_target", "invoke_self_use", ResolutionImportBinding)

	// 3. mod other; other::cross_target(); + multi-segment commands::build::build() & non-colliding submodule run()
	assertCallerEdge(t, ctx, store, "crates/app/src/other.rs:function:cross_target", "main", ResolutionImportBinding)
	assertCallerEdge(t, ctx, store, "crates/app/src/commands/build.rs:function:build", "main", ResolutionImportBinding)
	assertCallerEdge(t, ctx, store, "crates/app/src/commands/cross.rs:function:cross_query", "main", ResolutionImportBinding)
	assertCallerEdge(t, ctx, store, "crates/app/src/commands/build_sub/mod.rs:function:run", "main", ResolutionImportBinding)
	assertCallerEdge(t, ctx, store, "crates/app/src/commands/cross_sub/mod.rs:function:run", "main", ResolutionImportBinding)

	// 4. Inline mod, self::inline_mod::fn, self::fn, and UpperCamelCase Type::fn / Self::fn still resolve cleanly.
	assertCallerEdge(t, ctx, store, "crates/app/src/main.rs:function:inline_helper", "main", ResolutionSameFile)
	assertCallerEdge(t, ctx, store, "crates/app/src/main.rs:function:inline_helper", "invoke_self_inline_mod", ResolutionSameFile)
	assertCallerEdge(t, ctx, store, "crates/app/src/main.rs:function:local_helper", "main", ResolutionSameFile)
	assertCallerEdge(t, ctx, store, "crates/app/src/registry.rs:method:Registry.boot", "main", "")
	assertCallerEdge(t, ctx, store, "crates/app/src/registry.rs:method:Registry.boot", "execute", ResolutionSameFile)

	// 5. impl Trait for Struct INHERITS edges MUST originate from the struct UID (both struct-before-impl and impl-before-struct),
	//    and fall back to fileModuleUID only for external structs.
	wid := testWorktreeID(store)
	checkInherits := func(wantSrcUID, wantTargetUID string) {
		t.Helper()
		var gotSrc string
		err := store.reader.QueryRowContext(
			ctx,
			`SELECT source_uid FROM edges
			 WHERE worktree_id = ? AND edge_kind = ? AND target_uid = ? AND source_path = 'crates/app/src/registry.rs'`,
			wid, EdgeKindInherits, wantTargetUID,
		).Scan(&gotSrc)
		if err != nil {
			t.Fatalf("query INHERITS edge to %s: %v", wantTargetUID, err)
		}
		if gotSrc != wantSrcUID {
			t.Errorf("INHERITS target %s source_uid = %q, want %q", wantTargetUID, gotSrc, wantSrcUID)
		}
	}
	checkInherits("crates/app/src/registry.rs:struct:Registry", "crates/app/src/traits.rs:interface:Runner")
	checkInherits("crates/app/src/registry.rs:struct:ForwardReg", "crates/app/src/traits.rs:interface:Inspector")
	checkInherits("file:crates/app/src/registry.rs", "crates/app/src/traits.rs:interface:ExternalTrait")

	// Also verify the rich AST fixture pattern (impl Runner for Engine in native/engine.rs) binds to Engine struct UID.
	richStore, _ := indexTempWorktree(t, map[string]string{
		"native/engine.rs": `pub trait Runner {
    fn start(&self);
}

pub struct Engine;

impl Runner for Engine {
    pub fn start(&self) {}
}
`,
	})
	var engineInheritsSrc string
	if err := richStore.reader.QueryRowContext(
		ctx,
		`SELECT source_uid FROM edges WHERE worktree_id = ? AND edge_kind = ? AND target_uid = 'native/engine.rs:interface:Runner'`,
		testWorktreeID(richStore), EdgeKindInherits,
	).Scan(&engineInheritsSrc); err != nil {
		t.Fatalf("query native/engine.rs INHERITS edge: %v", err)
	}
	if engineInheritsSrc != "native/engine.rs:struct:Engine" {
		t.Errorf("native/engine.rs INHERITS source_uid = %q, want %q", engineInheritsSrc, "native/engine.rs:struct:Engine")
	}
}

func TestPyRsRbRubyBareWordCallsAndHeaderSignatures(t *testing.T) {
	ctx := context.Background()
	store, repoDir := indexTempWorktree(t, map[string]string{
		"lib/helpers.rb": `def cross_target
  42
end

def cross_block_target
  43
end

def default_seed
  10
end

def _unused_ruby_helper
  0
end
`,
		"lib/runner.rb": `require_relative 'helpers'

class Runner
  def direct_target
    1
  end

  def _private_direct
    2
  end

  def one_liner(x); direct_target + x; end

  def self.build_default
    new
  end

  def run(param, opt = default_seed, kw: default_seed, *rest, **kwrest, &blk)
    local_val = direct_target
    a, b = pair_values
    count = 0
    count += local_val
    fallback_val = nil
    fallback_val ||= cross_target
    _private_direct
    items = [param, opt, kw, a, b, count, fallback_val]
    items.each do |item|
      cross_block_target
      item
    end
    for elem in items
      elem
    end
    items.map { |bvar| bvar }
    ->(lvar) { lvar }
    begin
      direct_target
    rescue StandardError => err
      err
    end
    return local_val
  end

  def pair_values
    [1, 2]
  end
end
`,
	})

	// 1. Verify raw refs on lib/runner.rb: bare-word calls ARE emitted, local vars & params are NOT.
	ef := extractFileContent("lib/runner.rb", "h-rb", "ruby", ExtractorTreeSitter, []byte(`require_relative 'helpers'

class Runner
  def direct_target
    1
  end

  def _private_direct
    2
  end

  def run(param, opt = default_seed, kw: default_seed, *rest, **kwrest, &blk)
    local_val = direct_target
    a, b = pair_values
    count = 0
    count += local_val
    fallback_val = nil
    fallback_val ||= cross_target
    _private_direct
    items = [param, opt, kw, a, b, count, fallback_val]
    items.each do |item|
      cross_block_target
      item
    end
    for elem in items
      elem
    end
    items.map { |bvar| bvar }
    ->(lvar) { lvar }
    begin
      direct_target
    rescue StandardError => err
      err
    end
    return local_val
  end
end
`))
	runUID := findNodeUID(t, ef.Nodes, "method", "Runner", "run")
	for _, wantTarget := range []string{"direct_target", "_private_direct", "pair_values", "cross_target", "cross_block_target", "default_seed"} {
		if !hasCallRef(ef.RawRefs, runUID, "", wantTarget) {
			t.Errorf("ruby missing bare-word call ref %q from Runner.run in %+v", wantTarget, ef.RawRefs)
		}
	}
	for _, forbidden := range []string{
		"param", "opt", "kw", "rest", "kwrest", "blk",
		"local_val", "a", "b", "count", "fallback_val", "items", "item", "elem", "bvar", "lvar", "err",
	} {
		if hasCallRef(ef.RawRefs, runUID, "", forbidden) {
			t.Errorf("ruby local var / param %q must NOT be emitted as a bare-word call ref: %+v", forbidden, ef.RawRefs)
		}
	}

	// 2. Verify resolved CALLS edges (same-file and cross-file bare-word calls).
	assertCallerEdge(t, ctx, store, "lib/runner.rb:method:Runner.direct_target", "run", ResolutionSameFile)
	assertCallerEdge(t, ctx, store, "lib/runner.rb:method:Runner._private_direct", "run", ResolutionSameFile)
	assertCallerEdge(t, ctx, store, "lib/runner.rb:method:Runner.pair_values", "run", ResolutionSameFile)
	assertCallerEdge(t, ctx, store, "lib/helpers.rb:function:cross_target", "run", "")
	assertCallerEdge(t, ctx, store, "lib/helpers.rb:function:cross_block_target", "run", "")
	assertCallerEdge(t, ctx, store, "lib/helpers.rb:function:default_seed", "run", "")

	// 3. Verify EvaluateDeadCode keeps bare-word callees live (both cross-file via ScopePrefix and same-file via root)
	//    while flagging _unused_ruby_helper dead.
	helpersReport, err := store.EvaluateDeadCode(ctx, DeadCodeOptions{
		WorktreeRoot: repoDir,
		Options:      exactdeadcode.Options{ScopePrefix: "lib/helpers.rb"},
	})
	if err != nil {
		t.Fatalf("EvaluateDeadCode(lib/helpers.rb): %v", err)
	}
	if !deadNameSet(helpersReport.Dead)["_unused_ruby_helper"] {
		t.Errorf("expected _unused_ruby_helper dead in lib/helpers.rb, dead=%+v", helpersReport.Dead)
	}
	for _, live := range []string{"cross_target", "cross_block_target", "default_seed"} {
		if c, isDead := findCandidate(helpersReport.Dead, live, ""); isDead {
			t.Errorf("expected ruby cross-file bare-word callee %q to stay live, flagged dead: %+v", live, c)
		}
	}

	seedSymbolRoot(t, ctx, store, "lib/runner.rb:method:Runner.run", "lib/runner.rb")
	report, err := store.EvaluateDeadCode(ctx, DeadCodeOptions{
		WorktreeRoot: repoDir,
		Options:      exactdeadcode.Options{},
	})
	if err != nil {
		t.Fatalf("EvaluateDeadCode: %v", err)
	}
	if !deadNameSet(report.Dead)["_unused_ruby_helper"] {
		t.Errorf("expected _unused_ruby_helper to be flagged dead, dead=%+v", report.Dead)
	}
	for _, live := range []string{"direct_target", "_private_direct", "pair_values", "cross_target", "cross_block_target", "default_seed"} {
		if c, isDead := findCandidate(report.Dead, live, ""); isDead {
			t.Errorf("expected ruby bare-word callee %q to stay live, flagged dead: %+v", live, c)
		}
	}

	// 4. Verify single-line and multi-line Ruby def signatures contain ONLY the header line (zero body tokens).
	checkSig := func(name, wantSig string, forbiddenSubstrs ...string) {
		t.Helper()
		syms, err := testFindSymbols(ctx, store, name, "ruby")
		if err != nil || len(syms) != 1 {
			t.Fatalf("find ruby symbol %s: syms=%+v err=%v", name, syms, err)
		}
		if syms[0].Signature != wantSig {
			t.Errorf("ruby %s signature = %q, want %q", name, syms[0].Signature, wantSig)
		}
		for _, bad := range forbiddenSubstrs {
			if strings.Contains(syms[0].Signature, bad) {
				t.Errorf("ruby %s signature %q leaked body token %q", name, syms[0].Signature, bad)
			}
		}
	}
	checkSig("direct_target", "def direct_target", "1", "end")
	checkSig("one_liner", "def one_liner(x)", "direct_target", "end")
	checkSig("build_default", "def self.build_default", "new", "end")
	checkSig("run", "def run(param, opt = default_seed, kw: default_seed, *rest, **kwrest, &blk)", "local_val", "end")
}
