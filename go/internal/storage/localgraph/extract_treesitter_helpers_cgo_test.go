// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build cgo

package localgraph

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestTreeSitterHelpersCallKeywordFiltering(t *testing.T) {
	cases := []struct {
		lang   string
		target string
		want   bool
	}{
		// Python: guard/set/match/defer/when/builtins are not call keywords; control flow is.
		{lang: "python", target: "guard", want: false},
		{lang: "python", target: "set", want: false},
		{lang: "python", target: "match", want: false},
		{lang: "python", target: "defer", want: false},
		{lang: "python", target: "when", want: false},
		{lang: "python", target: "str", want: false},
		{lang: "python", target: "type", want: false},
		{lang: "python", target: "if", want: true},
		{lang: "python", target: "for", want: true},
		{lang: "python", target: "while", want: true},
		{lang: "python", target: "return", want: true},
		{lang: "python", target: "except", want: true},
		{lang: "python", target: "assert", want: true},
		{lang: "python", target: "raise", want: true},
		{lang: "python", target: "yield", want: true},
		{lang: "python", target: "await", want: true},
		{lang: "python", target: "super", want: true},

		// JavaScript / TypeScript.
		{lang: "javascript", target: "set", want: false},
		{lang: "javascript", target: "guard", want: false},
		{lang: "javascript", target: "match", want: false},
		{lang: "javascript", target: "defer", want: false},
		{lang: "javascript", target: "when", want: false},
		{lang: "javascript", target: "of", want: false},
		{lang: "typescript", target: "set", want: false},
		{lang: "typescript", target: "guard", want: false},
		{lang: "typescript", target: "match", want: false},
		{lang: "typescript", target: "defer", want: false},
		{lang: "typescript", target: "when", want: false},
		{lang: "typescript", target: "of", want: false},
		{lang: "typescript", target: "if", want: true},
		{lang: "typescript", target: "switch", want: true},
		{lang: "typescript", target: "catch", want: true},
		{lang: "typescript", target: "throw", want: true},
		{lang: "typescript", target: "typeof", want: true},
		{lang: "typescript", target: "delete", want: true},
		{lang: "typescript", target: "new", want: true},
		{lang: "typescript", target: "super", want: true},
		{lang: "typescript", target: "this", want: true},

		// Rust, Swift, Kotlin, C, C++, C#, Java, Ruby, PHP.
		{lang: "rust", target: "match", want: true},
		{lang: "rust", target: "loop", want: true},
		{lang: "rust", target: "guard", want: false},
		{lang: "rust", target: "set", want: false},
		{lang: "swift", target: "guard", want: true},
		{lang: "swift", target: "defer", want: true},
		{lang: "swift", target: "set", want: false},
		{lang: "kotlin", target: "when", want: true},
		{lang: "kotlin", target: "guard", want: false},
		{lang: "kotlin", target: "set", want: false},
		{lang: "c", target: "sizeof", want: true},
		{lang: "c", target: "guard", want: false},
		{lang: "c", target: "set", want: false},
		{lang: "cpp", target: "delete", want: true},
		{lang: "cpp", target: "guard", want: false},
		{lang: "csharp", target: "typeof", want: true},
		{lang: "csharp", target: "base", want: true},
		{lang: "csharp", target: "guard", want: false},
		{lang: "csharp", target: "set", want: false},
		{lang: "java", target: "assert", want: true},
		{lang: "java", target: "guard", want: false},
		{lang: "java", target: "set", want: false},
		{lang: "ruby", target: "unless", want: true},
		{lang: "ruby", target: "guard", want: false},
		{lang: "ruby", target: "set", want: false},
		{lang: "php", target: "match", want: true},
		{lang: "php", target: "guard", want: false},
		{lang: "php", target: "set", want: false},
	}

	for _, tc := range cases {
		if got := isCallKeyword(tc.lang, tc.target); got != tc.want {
			t.Errorf("isCallKeyword(%q, %q) = %v, want %v", tc.lang, tc.target, got, tc.want)
		}
	}

	pySrc := []byte(`
def guard(x):
    return x

class Service:
    def guard(self, x):
        return x

    def run(self, obj):
        if (obj):
            guard(obj)
            set(obj)
            self.guard(obj)
            self.cache.set("k", obj)
            obj.type()
            obj.str()
            obj.match("p")
`)

	for _, extractor := range []string{ExtractorTreeSitter, ExtractorLexical} {
		ef := extractFileContent("svc.py", "h1", "python", extractor, pySrc)
		wantTargets := map[string]string{
			"guard@bare": "",
			"set@bare":   "",
			"guard@self": "Service",
			"set@cache":  "cache",
			"type@obj":   "obj",
			"str@obj":    "obj",
			"match@obj":  "obj",
		}
		found := make(map[string]bool)
		for _, r := range ef.RawRefs {
			if r.EdgeKind != EdgeKindCalls {
				continue
			}
			if r.TargetName == "if" {
				t.Errorf("[%s] control-flow keyword 'if' must not be emitted as a call ref: %+v", extractor, r)
			}
			for key, wantQual := range wantTargets {
				parts := strings.SplitN(key, "@", 2)
				if r.TargetName == parts[0] && r.Qualifier == wantQual {
					found[key] = true
				}
			}
		}
		for key := range wantTargets {
			if !found[key] {
				t.Errorf("[%s] missing expected call ref %s in %+v", extractor, key, ef.RawRefs)
			}
		}
	}

	tsSrc := []byte(`
function guard() {}
function set() {}
function match() {}
function defer() {}
function when() {}
function of(...xs: any[]) {}

export function run(cache: any, obj: any) {
  if (cache) {
    guard();
    set();
    match();
    defer();
    when();
    of(1, 2);
    cache.set("a", 1);
    obj.delete("a");
    obj.match("x");
  }
}
`)
	for _, extractor := range []string{ExtractorTreeSitter, ExtractorLexical} {
		efTS := extractFileContent("app.ts", "h2", "typescript", extractor, tsSrc)
		if hasCallRef(efTS.RawRefs, "", "", "if") {
			t.Errorf("[%s] TS control-flow keyword 'if' must not be emitted as a call ref: %+v", extractor, efTS.RawRefs)
		}
		for _, want := range []struct {
			qual   string
			target string
		}{
			{"", "guard"},
			{"", "set"},
			{"", "match"},
			{"", "defer"},
			{"", "when"},
			{"", "of"},
			{"cache", "set"},
			{"obj", "delete"},
			{"obj", "match"},
		} {
			if !hasCallRef(efTS.RawRefs, "", want.qual, want.target) {
				t.Errorf("[%s] TS missing call ref qual=%q target=%q in %+v", extractor, want.qual, want.target, efTS.RawRefs)
			}
		}
	}
}

func TestTreeSitterHelpersDistinctReceiverSelfRecursionFilter(t *testing.T) {
	csSrc := []byte(`
class Helper {
    public static void Dispose() {}
}

class Form {
    public void OtherMethod() {}

    public void Dispose() {
        components.Dispose();
        this.components.Dispose();
        this.Dispose();
        Form.Dispose();
        Dispose();
        Helper.Dispose();
        components.OtherMethod();
    }
}
`)
	ef := extractFileContent("Form.cs", "h-cs", "csharp", ExtractorTreeSitter, csSrc)
	formDisposeUID := findNodeUID(t, ef.Nodes, "method", "Form", "Dispose")

	// Raw extraction preserves distinct-receiver qualifiers so resolve.go can
	// resolve cross-file types while guarding against self-recursion edges.
	for _, want := range []struct {
		qual   string
		target string
	}{
		{"components", "Dispose"},
		{"Form", "Dispose"},
		{"", "Dispose"},
		{"Helper", "Dispose"},
		{"components", "OtherMethod"},
	} {
		if !hasCallRef(ef.RawRefs, formDisposeUID, want.qual, want.target) {
			t.Errorf("C# expected preserved call qual=%q target=%q in %+v", want.qual, want.target, ef.RawRefs)
		}
	}

	// Imported namespace call with same name as enclosing function must be preserved.
	tsSrc := []byte(`
import * as utils from './utils';

export function format(x: string): string {
  other.format(x);
  return utils.format(x);
}
`)
	efTS := extractFileContent("fmt.ts", "h-ts", "typescript", ExtractorTreeSitter, tsSrc)
	fmtUID := findNodeUID(t, efTS.Nodes, "function", "", "format")
	if !hasCallRef(efTS.RawRefs, fmtUID, "utils", "format") {
		t.Errorf("imported namespace call utils.format() must be preserved: %+v", efTS.RawRefs)
	}

	// Python cls.run() and self.step() must be preserved.
	pySrc := []byte(`
class Worker:
    @classmethod
    def run(cls, other):
        cls.run(other)
        other.run(other)

    def step(self, other):
        self.step(other)
        other.step(other)
`)
	efPy := extractFileContent("worker.py", "h-py", "python", ExtractorTreeSitter, pySrc)
	pyRunUID := findNodeUID(t, efPy.Nodes, "method", "Worker", "run")
	pyStepUID := findNodeUID(t, efPy.Nodes, "method", "Worker", "step")
	if !hasCallRef(efPy.RawRefs, pyRunUID, "cls", "run") {
		t.Errorf("Python cls.run() must be preserved: %+v", efPy.RawRefs)
	}
	if !hasCallRef(efPy.RawRefs, pyStepUID, "Worker", "step") {
		t.Errorf("Python self.step() must be preserved: %+v", efPy.RawRefs)
	}

	// End-to-end indexing check: distinct-receiver calls produce no self-edges
	// in C#, TypeScript, and Python, while self/cls calls still resolve.
	ctx := context.Background()
	repoDir := t.TempDir()
	writeTestFile(t, repoDir, "Form.cs", `
class Form {
    public void Dispose() {
        components.Dispose();
    }
}
`)
	writeTestFile(t, repoDir, "fmt.ts", `
export function format(x: string): string {
  other.format(x);
  return x;
}
`)
	writeTestFile(t, repoDir, "worker.py", `
class Worker:
    @classmethod
    def run(cls, other):
        other.run(other)
`)
	store, err := Open(ctx, filepath.Join(t.TempDir(), "self.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}
	for _, tc := range []struct {
		name, lang string
	}{
		{"Dispose", "csharp"},
		{"format", "typescript"},
		{"run", "python"},
	} {
		syms, err := testFindSymbols(ctx, store, tc.name, tc.lang)
		if err != nil || len(syms) != 1 {
			t.Fatalf("testFindSymbols(%s, %s): len=%d err=%v", tc.name, tc.lang, len(syms), err)
		}
		callers, err := testGetCallers(ctx, store, syms[0].UID, 1)
		if err != nil {
			t.Fatalf("testGetCallers(%s): %v", tc.name, err)
		}
		if len(callers) != 0 {
			t.Fatalf("expected 0 callers for %s (%s), got %+v", tc.name, tc.lang, callers)
		}
		assertSelfEdgeCount(t, store, syms[0].UID, 0)
	}
}

func TestTreeSitterHelpersSuperAndBaseCallResolution(t *testing.T) {
	// Java single-level and multi-level same-file super resolution + external base drop.
	javaSrc := []byte(`
class GrandBase {
    void multi() {}
    void overrideChain() {}
}

class MidBase extends GrandBase {
    void overrideChain() {}
}

class Sub extends MidBase {
    void multi() {
        super.multi();
    }
    void overrideChain() {
        super.overrideChain();
    }
}

class ExternalSub extends ExternalBase {
    void run() {
        super.run();
    }
    void work() {
        super.remoteHelper();
    }
}
`)
	efJava := extractFileContent("Hier.java", "h-java", "java", ExtractorTreeSitter, javaSrc)
	subMultiUID := findNodeUID(t, efJava.Nodes, "method", "Sub", "multi")
	subOverrideUID := findNodeUID(t, efJava.Nodes, "method", "Sub", "overrideChain")
	extRunUID := findNodeUID(t, efJava.Nodes, "method", "ExternalSub", "run")
	extWorkUID := findNodeUID(t, efJava.Nodes, "method", "ExternalSub", "work")

	if !hasCallRef(efJava.RawRefs, subMultiUID, "GrandBase", "multi") {
		t.Errorf("Sub.multi super.multi() should resolve to GrandBase: %+v", efJava.RawRefs)
	}
	if hasCallRef(efJava.RawRefs, subMultiUID, "Sub", "multi") {
		t.Errorf("Sub.multi super.multi() must not target Sub: %+v", efJava.RawRefs)
	}
	if !hasCallRef(efJava.RawRefs, subOverrideUID, "MidBase", "overrideChain") {
		t.Errorf("Sub.overrideChain super.overrideChain() should resolve to nearest ancestor MidBase: %+v", efJava.RawRefs)
	}
	if hasCallRef(efJava.RawRefs, extRunUID, "ExternalSub", "run") ||
		hasCallRef(efJava.RawRefs, extRunUID, "ExternalBase", "run") ||
		hasCallRef(efJava.RawRefs, extRunUID, "super", "run") {
		t.Errorf("ExternalSub.run super.run() must be dropped to avoid self-edge: %+v", efJava.RawRefs)
	}
	if !hasCallRef(efJava.RawRefs, extWorkUID, "ExternalBase", "remoteHelper") {
		t.Errorf("ExternalSub.work super.remoteHelper() should qualify with single direct base ExternalBase: %+v", efJava.RawRefs)
	}

	// C# base.Dispose() resolves to Base.Dispose, not Sub.Dispose.
	csSrc := []byte(`
class Base {
    public virtual void Dispose() {}
}
class Sub : Base {
    public override void Dispose() {
        base.Dispose();
    }
}
`)
	efCS := extractFileContent("Sub.cs", "h-cs-base", "csharp", ExtractorTreeSitter, csSrc)
	csSubDispose := findNodeUID(t, efCS.Nodes, "method", "Sub", "Dispose")
	if !hasCallRef(efCS.RawRefs, csSubDispose, "Base", "Dispose") {
		t.Errorf("C# Sub.Dispose base.Dispose() should qualify with Base: %+v", efCS.RawRefs)
	}
	if hasCallRef(efCS.RawRefs, csSubDispose, "Sub", "Dispose") {
		t.Errorf("C# Sub.Dispose base.Dispose() must not target Sub: %+v", efCS.RawRefs)
	}

	// C# class Sub : Base, IDisposable prefers concrete class Base over interface IDisposable.
	csIfaceSrc := []byte(`
interface IDisposable {
    void Dispose();
}
class Base : IDisposable {
    public virtual void Dispose() {}
}
class Sub : Base, IDisposable {
    public override void Dispose() {
        base.Dispose();
    }
}
`)
	efCSIface := extractFileContent("SubIface.cs", "h-cs-iface", "csharp", ExtractorTreeSitter, csIfaceSrc)
	csIfaceSubDispose := findNodeUID(t, efCSIface.Nodes, "method", "Sub", "Dispose")
	if !hasCallRef(efCSIface.RawRefs, csIfaceSubDispose, "Base", "Dispose") {
		t.Errorf("C# Sub : Base, IDisposable base.Dispose() should resolve to concrete class Base: %+v", efCSIface.RawRefs)
	}
	if hasCallRef(efCSIface.RawRefs, csIfaceSubDispose, "IDisposable", "Dispose") ||
		hasCallRef(efCSIface.RawRefs, csIfaceSubDispose, "Sub", "Dispose") {
		t.Errorf("C# Sub : Base, IDisposable base.Dispose() must not target IDisposable or Sub: %+v", efCSIface.RawRefs)
	}

	// Rust super:: is a parent module path, not OOP inheritance; super::helper() and
	// super::run() keep qualifier "super" (never rewritten to BaseTrait/SubTrait), and
	// resolve.go prevents super::run() from fabricating a self-edge on SubTrait.run.
	rsSrc := []byte(`
trait BaseTrait {
    fn helper(&self) {}
}
trait SubTrait: BaseTrait {
    fn run(&self) {
        super::helper();
        super::run();
    }
}
`)
	efRS := extractFileContent("lib.rs", "h-rs-super", "rust", ExtractorTreeSitter, rsSrc)
	rsRunUID := findNodeUID(t, efRS.Nodes, "method", "SubTrait", "run")
	if !hasCallRef(efRS.RawRefs, rsRunUID, "super", "helper") {
		t.Errorf("Rust super::helper() must keep Qualifier=\"super\": %+v", efRS.RawRefs)
	}
	if hasCallRef(efRS.RawRefs, rsRunUID, "BaseTrait", "helper") {
		t.Errorf("Rust super::helper() must not rewrite qualifier to BaseTrait: %+v", efRS.RawRefs)
	}
	if hasCallRef(efRS.RawRefs, rsRunUID, "BaseTrait", "run") ||
		hasCallRef(efRS.RawRefs, rsRunUID, "SubTrait", "run") {
		t.Errorf("Rust super::run() must not rewrite to BaseTrait or SubTrait: %+v", efRS.RawRefs)
	}

	// Ambiguous multiple inheritance without baseHint drops; with baseHint resolves.
	ext := &tsExtractor{
		out:  &extractedFile{Path: "Multi.kt", Language: "kotlin", Extractor: ExtractorTreeSitter},
		uids: newUIDAllocator(),
	}
	ext.out.Nodes = []extractedNode{
		{UID: "Multi.kt:class:BaseA", Path: "Multi.kt", Name: "BaseA", Kind: "class"},
		{UID: "Multi.kt:method:BaseA.ping", Path: "Multi.kt", Name: "ping", Kind: "method", Receiver: "BaseA"},
		{UID: "Multi.kt:class:BaseB", Path: "Multi.kt", Name: "BaseB", Kind: "class"},
		{UID: "Multi.kt:method:BaseB.ping", Path: "Multi.kt", Name: "ping", Kind: "method", Receiver: "BaseB"},
		{UID: "Multi.kt:class:Sub", Path: "Multi.kt", Name: "Sub", Kind: "class"},
		{UID: "Multi.kt:method:Sub.ping", Path: "Multi.kt", Name: "ping", Kind: "method", Receiver: "Sub"},
		{UID: "Multi.kt:function:localFn", Path: "Multi.kt", Name: "localFn", Kind: "function"},
		{UID: "Multi.kt:class:ExtSub", Path: "Multi.kt", Name: "ExtSub", Kind: "class"},
		{UID: "Multi.kt:method:ExtSub.outer", Path: "Multi.kt", Name: "outer", Kind: "method", Receiver: "ExtSub"},
		{UID: "Multi.kt:function:nested", Path: "Multi.kt", Name: "nested", Kind: "function"},
	}
	ext.out.RawRefs = []extractedRawRef{
		{SourceUID: "Multi.kt:class:Sub", SourcePath: "Multi.kt", EdgeKind: EdgeKindInherits, TargetName: "BaseA", Line: 5},
		{SourceUID: "Multi.kt:class:Sub", SourcePath: "Multi.kt", EdgeKind: EdgeKindInherits, TargetName: "BaseB", Line: 5},
		{SourceUID: "Multi.kt:class:ExtSub", SourcePath: "Multi.kt", EdgeKind: EdgeKindInherits, TargetName: "RemoteBase", Line: 20},
	}
	// Ambiguous super.ping() without hint -> dropped.
	ext.addSuperCall("Multi.kt:method:Sub.ping", "Sub", "super", "", "ping", 7)
	// Qualified super<BaseA>.ping() with hint -> resolves to BaseA.
	ext.addSuperCall("Multi.kt:method:Sub.ping", "Sub", "super", "BaseA", "ping", 8)
	// Nested local function inside ExtSub calling super.outer() where ExtSub defines outer -> dropped.
	ext.addSuperCall("Multi.kt:function:nested", "ExtSub", "super", "", "outer", 22)
	// No unique type node for receiver -> non-self target preserves baseHint/origQual.
	ext.addSuperCall("Multi.kt:function:localFn", "", "super", "HintType", "remote", 30)
	ext.addSuperCall("Multi.kt:function:localFn", "", "super", "", "localFn", 31)

	ext.finalizeRefs()

	if hasCallRefAtLine(ext.out.RawRefs, "Multi.kt:method:Sub.ping", 7) {
		t.Errorf("ambiguous super.ping() without baseHint should be dropped: %+v", ext.out.RawRefs)
	}
	if !hasCallRef(ext.out.RawRefs, "Multi.kt:method:Sub.ping", "BaseA", "ping") {
		t.Errorf("super<BaseA>.ping() with baseHint should resolve to BaseA: %+v", ext.out.RawRefs)
	}
	if hasCallRefAtLine(ext.out.RawRefs, "Multi.kt:function:nested", 22) {
		t.Errorf("nested function super.outer() matching ExtSub.outer should be dropped: %+v", ext.out.RawRefs)
	}
	if !hasCallRef(ext.out.RawRefs, "Multi.kt:function:localFn", "HintType", "remote") {
		t.Errorf("missing receiver with baseHint should emit HintType qualifier: %+v", ext.out.RawRefs)
	}
	if hasCallRefAtLine(ext.out.RawRefs, "Multi.kt:function:localFn", 31) {
		t.Errorf("missing receiver super.localFn() matching srcNode.Name should be dropped: %+v", ext.out.RawRefs)
	}

	// baseHint with indirect grandparent in an ambiguous diamond, unlisted external baseHint
	// when a direct base defines target, and multiple-interface ambiguity preservation.
	extHint := &tsExtractor{
		out:  &extractedFile{Path: "Diamond.kt", Language: "kotlin", Extractor: ExtractorTreeSitter},
		uids: newUIDAllocator(),
	}
	extHint.out.Nodes = []extractedNode{
		{UID: "Diamond.kt:class:Grand", Path: "Diamond.kt", Name: "Grand", Kind: "class"},
		{UID: "Diamond.kt:method:Grand.target", Path: "Diamond.kt", Name: "target", Kind: "method", Receiver: "Grand"},
		{UID: "Diamond.kt:class:Mid", Path: "Diamond.kt", Name: "Mid", Kind: "class"},
		{UID: "Diamond.kt:class:Other", Path: "Diamond.kt", Name: "Other", Kind: "class"},
		{UID: "Diamond.kt:method:Other.target", Path: "Diamond.kt", Name: "target", Kind: "method", Receiver: "Other"},
		{UID: "Diamond.kt:class:Sub", Path: "Diamond.kt", Name: "Sub", Kind: "class"},
		{UID: "Diamond.kt:method:Sub.target", Path: "Diamond.kt", Name: "target", Kind: "method", Receiver: "Sub"},
		{UID: "Diamond.kt:class:DirectBase", Path: "Diamond.kt", Name: "DirectBase", Kind: "class"},
		{UID: "Diamond.kt:method:DirectBase.target", Path: "Diamond.kt", Name: "target", Kind: "method", Receiver: "DirectBase"},
		{UID: "Diamond.kt:class:HintSub", Path: "Diamond.kt", Name: "HintSub", Kind: "class"},
		{UID: "Diamond.kt:method:HintSub.target", Path: "Diamond.kt", Name: "target", Kind: "method", Receiver: "HintSub"},
		{UID: "Diamond.kt:method:HintSub.caller", Path: "Diamond.kt", Name: "caller", Kind: "method", Receiver: "HintSub"},
		{UID: "Diamond.kt:class:HintSubNoTarget", Path: "Diamond.kt", Name: "HintSubNoTarget", Kind: "class"},
		{UID: "Diamond.kt:method:HintSubNoTarget.caller", Path: "Diamond.kt", Name: "caller", Kind: "method", Receiver: "HintSubNoTarget"},
		{UID: "Diamond.kt:interface:IfaceA", Path: "Diamond.kt", Name: "IfaceA", Kind: "interface"},
		{UID: "Diamond.kt:method:IfaceA.ping", Path: "Diamond.kt", Name: "ping", Kind: "method", Receiver: "IfaceA"},
		{UID: "Diamond.kt:interface:IfaceB", Path: "Diamond.kt", Name: "IfaceB", Kind: "interface"},
		{UID: "Diamond.kt:method:IfaceB.ping", Path: "Diamond.kt", Name: "ping", Kind: "method", Receiver: "IfaceB"},
		{UID: "Diamond.kt:class:IfaceImpl", Path: "Diamond.kt", Name: "IfaceImpl", Kind: "class"},
		{UID: "Diamond.kt:method:IfaceImpl.ping", Path: "Diamond.kt", Name: "ping", Kind: "method", Receiver: "IfaceImpl"},
	}
	extHint.out.RawRefs = []extractedRawRef{
		{SourceUID: "Diamond.kt:class:Mid", SourcePath: "Diamond.kt", EdgeKind: EdgeKindInherits, TargetName: "Grand", Line: 2},
		{SourceUID: "Diamond.kt:class:Sub", SourcePath: "Diamond.kt", EdgeKind: EdgeKindInherits, TargetName: "Mid", Line: 5},
		{SourceUID: "Diamond.kt:class:Sub", SourcePath: "Diamond.kt", EdgeKind: EdgeKindInherits, TargetName: "Other", Line: 5},
		{SourceUID: "Diamond.kt:class:HintSub", SourcePath: "Diamond.kt", EdgeKind: EdgeKindInherits, TargetName: "DirectBase", Line: 15},
		{SourceUID: "Diamond.kt:class:HintSubNoTarget", SourcePath: "Diamond.kt", EdgeKind: EdgeKindInherits, TargetName: "DirectBase", Line: 21},
		{SourceUID: "Diamond.kt:class:IfaceImpl", SourcePath: "Diamond.kt", EdgeKind: EdgeKindInherits, TargetName: "IfaceA", Line: 25},
		{SourceUID: "Diamond.kt:class:IfaceImpl", SourcePath: "Diamond.kt", EdgeKind: EdgeKindInherits, TargetName: "IfaceB", Line: 25},
	}
	// (a) Indirect grandparent baseHint in ambiguous diamond -> resolves to Grand.
	extHint.addSuperCall("Diamond.kt:method:Sub.target", "Sub", "super", "Grand", "target", 10)
	// Ambiguous diamond without hint -> dropped.
	extHint.addSuperCall("Diamond.kt:method:Sub.target", "Sub", "super", "", "target", 11)
	// (b) Unlisted external baseHint when direct base defines target -> must NOT resolve to DirectBase.
	extHint.addSuperCall("Diamond.kt:method:HintSub.target", "HintSub", "super", "ExternalBase", "target", 18)
	extHint.addSuperCall("Diamond.kt:method:HintSub.caller", "HintSub", "super", "ExternalBase", "target", 19)
	extHint.addSuperCall("Diamond.kt:method:HintSubNoTarget.caller", "HintSubNoTarget", "super", "ExternalBase", "target", 22)
	// Multiple interfaces without concrete class -> still ambiguous and dropped.
	extHint.addSuperCall("Diamond.kt:method:IfaceImpl.ping", "IfaceImpl", "super", "", "ping", 28)

	extHint.finalizeRefs()

	if !hasCallRef(extHint.out.RawRefs, "Diamond.kt:method:Sub.target", "Grand", "target") {
		t.Errorf("indirect grandparent baseHint super<Grand>.target() should resolve to Grand: %+v", extHint.out.RawRefs)
	}
	if hasCallRefAtLine(extHint.out.RawRefs, "Diamond.kt:method:Sub.target", 11) {
		t.Errorf("ambiguous diamond super.target() without baseHint should be dropped: %+v", extHint.out.RawRefs)
	}
	if hasCallRef(extHint.out.RawRefs, "Diamond.kt:method:HintSub.target", "DirectBase", "target") ||
		hasCallRefAtLine(extHint.out.RawRefs, "Diamond.kt:method:HintSub.target", 18) {
		t.Errorf("unlisted external baseHint super<ExternalBase>.target() from HintSub.target must not resolve to DirectBase: %+v", extHint.out.RawRefs)
	}
	if hasCallRef(extHint.out.RawRefs, "Diamond.kt:method:HintSub.caller", "DirectBase", "target") {
		t.Errorf("unlisted external baseHint super<ExternalBase>.target() from HintSub.caller must not resolve to DirectBase: %+v", extHint.out.RawRefs)
	}
	if hasCallRefAtLine(extHint.out.RawRefs, "Diamond.kt:method:HintSub.caller", 19) {
		t.Errorf("unlisted external baseHint super<ExternalBase>.target() matching HintSub.target should be dropped to avoid self-recursion: %+v", extHint.out.RawRefs)
	}
	if !hasCallRef(extHint.out.RawRefs, "Diamond.kt:method:HintSubNoTarget.caller", "ExternalBase", "target") ||
		hasCallRef(extHint.out.RawRefs, "Diamond.kt:method:HintSubNoTarget.caller", "DirectBase", "target") {
		t.Errorf("unlisted external baseHint super<ExternalBase>.target() without receiver method should keep ExternalBase, not DirectBase: %+v", extHint.out.RawRefs)
	}
	if hasCallRefAtLine(extHint.out.RawRefs, "Diamond.kt:method:IfaceImpl.ping", 28) {
		t.Errorf("multiple-interface super.ping() without baseHint must stay dropped: %+v", extHint.out.RawRefs)
	}
}

func TestTreeSitterHelpersPendingCtorCalls(t *testing.T) {
	ext := &tsExtractor{
		out:  &extractedFile{Path: "ctors.ts", Language: "typescript", Extractor: ExtractorTreeSitter},
		uids: newUIDAllocator(),
	}
	ext.out.Nodes = []extractedNode{
		{UID: "ctors.ts:function:main", Path: "ctors.ts", Name: "main", Kind: "function"},
		{UID: "ctors.ts:class:Direct", Path: "ctors.ts", Name: "Direct", Kind: "class"},
		{UID: "ctors.ts:method:Direct.constructor", Path: "ctors.ts", Name: "constructor", Kind: "method", Receiver: "Direct"},
		{UID: "ctors.ts:class:Grand", Path: "ctors.ts", Name: "Grand", Kind: "class"},
		{UID: "ctors.ts:method:Grand.constructor", Path: "ctors.ts", Name: "constructor", Kind: "method", Receiver: "Grand"},
		{UID: "ctors.ts:class:Mid", Path: "ctors.ts", Name: "Mid", Kind: "class"},
		{UID: "ctors.ts:class:Leaf", Path: "ctors.ts", Name: "Leaf", Kind: "class"},
		{UID: "ctors.ts:class:OverrideMid", Path: "ctors.ts", Name: "OverrideMid", Kind: "class"},
		{UID: "ctors.ts:method:OverrideMid.constructor", Path: "ctors.ts", Name: "constructor", Kind: "method", Receiver: "OverrideMid"},
		{UID: "ctors.ts:class:OverrideLeaf", Path: "ctors.ts", Name: "OverrideLeaf", Kind: "class"},
		{UID: "ctors.ts:class:AmbigA", Path: "ctors.ts", Name: "AmbigA", Kind: "class"},
		{UID: "ctors.ts:method:AmbigA.constructor", Path: "ctors.ts", Name: "constructor", Kind: "method", Receiver: "AmbigA"},
		{UID: "ctors.ts:class:AmbigB", Path: "ctors.ts", Name: "AmbigB", Kind: "class"},
		{UID: "ctors.ts:method:AmbigB.constructor", Path: "ctors.ts", Name: "constructor", Kind: "method", Receiver: "AmbigB"},
		{UID: "ctors.ts:class:AmbigChild", Path: "ctors.ts", Name: "AmbigChild", Kind: "class"},
		{UID: "ctors.ts:class:Dup", Path: "ctors.ts", Name: "Dup", Kind: "class"},
		{UID: "ctors.ts:class:Dup#2", Path: "ctors.ts", Name: "Dup", Kind: "class"},
		{UID: "ctors.ts:method:Dup.constructor", Path: "ctors.ts", Name: "constructor", Kind: "method", Receiver: "Dup"},
		{UID: "ctors.ts:class:NoCtor", Path: "ctors.ts", Name: "NoCtor", Kind: "class"},
	}
	ext.out.RawRefs = []extractedRawRef{
		{SourceUID: "ctors.ts:class:Mid", SourcePath: "ctors.ts", EdgeKind: EdgeKindInherits, TargetName: "Grand", Line: 10},
		{SourceUID: "ctors.ts:class:Leaf", SourcePath: "ctors.ts", EdgeKind: EdgeKindInherits, TargetName: "Mid", Line: 12},
		{SourceUID: "ctors.ts:class:OverrideMid", SourcePath: "ctors.ts", EdgeKind: EdgeKindInherits, TargetName: "Grand", Line: 14},
		{SourceUID: "ctors.ts:class:OverrideLeaf", SourcePath: "ctors.ts", EdgeKind: EdgeKindInherits, TargetName: "OverrideMid", Line: 16},
		{SourceUID: "ctors.ts:class:AmbigChild", SourcePath: "ctors.ts", EdgeKind: EdgeKindInherits, TargetName: "AmbigA", Line: 20},
		{SourceUID: "ctors.ts:class:AmbigChild", SourcePath: "ctors.ts", EdgeKind: EdgeKindInherits, TargetName: "AmbigB", Line: 20},
	}

	ext.pendingCtorCalls = append(ext.pendingCtorCalls,
		pendingCtorCall{sourceUID: "ctors.ts:function:main", ctorName: "Direct", line: 1},
		pendingCtorCall{sourceUID: "ctors.ts:function:main", ctorName: "Leaf", line: 2},
		pendingCtorCall{sourceUID: "ctors.ts:function:main", ctorName: "OverrideLeaf", line: 3},
		pendingCtorCall{sourceUID: "ctors.ts:function:main", ctorName: "AmbigChild", line: 4},
		pendingCtorCall{sourceUID: "ctors.ts:function:main", ctorName: "Dup", line: 5},
		pendingCtorCall{sourceUID: "ctors.ts:function:main", ctorName: "NoCtor", line: 6},
		pendingCtorCall{sourceUID: "ctors.ts:function:main", ctorName: "External", line: 7},
	)

	ext.finalizeRefs()

	if !hasCallRef(ext.out.RawRefs, "ctors.ts:function:main", "Direct", "constructor") {
		t.Errorf("Direct ctor should emit Qualifier=Direct: %+v", ext.out.RawRefs)
	}
	if !hasCallRef(ext.out.RawRefs, "ctors.ts:function:main", "Grand", "constructor") {
		t.Errorf("Leaf inherited ctor should emit Qualifier=Grand: %+v", ext.out.RawRefs)
	}
	if !hasCallRef(ext.out.RawRefs, "ctors.ts:function:main", "OverrideMid", "constructor") {
		t.Errorf("OverrideLeaf ctor should emit nearest ancestor OverrideMid: %+v", ext.out.RawRefs)
	}
	for _, dropLine := range []int{4, 5, 6, 7} {
		if hasCallRefAtLine(ext.out.RawRefs, "ctors.ts:function:main", dropLine) {
			t.Errorf("expected no ctor ref emitted at line %d, got %+v", dropLine, ext.out.RawRefs)
		}
	}
}

func TestTreeSitterHelpersSignaturesRubyAndDecorators(t *testing.T) {
	rbSrc := []byte(`
module Helpers
  def format_val(x)
    x.to_s
  end
end

class Worker < BaseWorker
  def perform(
    item,
    opts
  )
    step_one(item)
  end

  def self.build(name)
    new(name)
  end

  def one_liner; 1; end

  def hash_default(opts = {})
    opts
  end

  def empty_method
  end

  def with_comment(x)
    # leading comment
    step_one(x)
  end
end
`)
	efRb := extractFileContent("worker.rb", "h-rb", "ruby", ExtractorTreeSitter, rbSrc)
	rbChecks := []struct {
		kind     string
		receiver string
		name     string
		want     string
		forbid   string
	}{
		{"module", "", "Helpers", "module Helpers", "format_val"},
		{"class", "", "Worker", "class Worker < BaseWorker", "step_one"},
		{"method", "Worker", "perform", "def perform( item, opts )", "step_one"},
		{"method", "Worker", "build", "def self.build(name)", "new(name)"},
		{"method", "Worker", "one_liner", "def one_liner", ";"},
		{"method", "Worker", "hash_default", "def hash_default(opts = {})", "end"},
		{"method", "Worker", "empty_method", "def empty_method", "end"},
		{"method", "Worker", "with_comment", "def with_comment(x)", "leading comment"},
	}
	for _, tc := range rbChecks {
		sig := findNodeSig(t, efRb.Nodes, tc.kind, tc.receiver, tc.name)
		if sig != tc.want {
			t.Errorf("Ruby %s.%s signature = %q, want %q", tc.receiver, tc.name, sig, tc.want)
		}
		if tc.forbid != "" && strings.Contains(sig, tc.forbid) {
			t.Errorf("Ruby %s.%s signature %q must not contain %q", tc.receiver, tc.name, sig, tc.forbid)
		}
	}

	javaSrc := []byte(`
@Entity
@Table(name="items")
public class Item {
    @Override
    public String toString() {
        return "item";
    }
}
`)
	efJava := extractFileContent("Item.java", "h-j", "java", ExtractorTreeSitter, javaSrc)
	itemSig := findNodeSig(t, efJava.Nodes, "class", "", "Item")
	if strings.Count(itemSig, "@Entity") != 1 || strings.Count(itemSig, `@Table(name="items")`) != 1 {
		t.Errorf("Java Item signature duplicated or missing annotations: %q", itemSig)
	}
	toStringSig := findNodeSig(t, efJava.Nodes, "method", "Item", "toString")
	if strings.Count(toStringSig, "@Override") != 1 {
		t.Errorf("Java toString signature duplicated or missing @Override: %q", toStringSig)
	}

	ktSrc := []byte(`
@Route("/items")
class ItemController {
    @Override
    fun handle(): String {
        return "ok"
    }
}
`)
	efKt := extractFileContent("ItemController.kt", "h-kt", "kotlin", ExtractorTreeSitter, ktSrc)
	ktClassSig := findNodeSig(t, efKt.Nodes, "class", "", "ItemController")
	if strings.Count(ktClassSig, `@Route("/items")`) != 1 {
		t.Errorf("Kotlin ItemController signature duplicated or missing @Route: %q", ktClassSig)
	}
	ktFnSig := findNodeSig(t, efKt.Nodes, "method", "ItemController", "handle")
	if strings.Count(ktFnSig, "@Override") != 1 {
		t.Errorf("Kotlin handle signature duplicated or missing @Override: %q", ktFnSig)
	}

	// Verify decorators remain intact (and single) in Python, Rust, TS, PHP, C#, Swift.
	langDecChecks := []struct {
		path string
		lang string
		src  string
		kind string
		recv string
		name string
		dec  string
	}{
		{
			path: "api.py", lang: "python",
			src:  "@app.route('/items')\ndef list_items():\n    return []\n",
			kind: "function", name: "list_items", dec: "@app.route('/items')",
		},
		{
			path: "lib.rs", lang: "rust",
			src:  "#[test]\nfn check_it() {}\n",
			kind: "function", name: "check_it", dec: "#[test]",
		},
		{
			path: "widget.ts", lang: "typescript",
			src:  "@Component\nexport class Widget {}\n",
			kind: "class", name: "Widget", dec: "@Component",
		},
		{
			path: "handler.php", lang: "php",
			src:  "<?php\n#[Route(\"/items\")]\nclass Handler {}\n",
			kind: "class", name: "Handler", dec: `#[Route("/items")]`,
		},
		{
			path: "svc.cs", lang: "csharp",
			src:  "class Svc {\n  [Fact]\n  public void Run() {}\n}\n",
			kind: "method", recv: "Svc", name: "Run", dec: "[Fact]",
		},
		{
			path: "app.swift", lang: "swift",
			src:  "@MainActor\nclass SwiftApp {}\n",
			kind: "class", name: "SwiftApp", dec: "@MainActor",
		},
	}
	for _, tc := range langDecChecks {
		ef := extractFileContent(tc.path, "h-dec", tc.lang, ExtractorTreeSitter, []byte(tc.src))
		sig := findNodeSig(t, ef.Nodes, tc.kind, tc.recv, tc.name)
		if strings.Count(sig, tc.dec) != 1 {
			t.Errorf("%s %s signature = %q, want %q exactly once", tc.lang, tc.name, sig, tc.dec)
		}
	}
}

func findNodeUID(t *testing.T, nodes []extractedNode, kind, receiver, name string) string {
	t.Helper()
	for _, n := range nodes {
		if n.Kind == kind && n.Receiver == receiver && n.Name == name {
			return n.UID
		}
	}
	t.Fatalf("node kind=%q receiver=%q name=%q not found in %+v", kind, receiver, name, nodes)
	return ""
}

func findNodeSig(t *testing.T, nodes []extractedNode, kind, receiver, name string) string {
	t.Helper()
	for _, n := range nodes {
		if n.Kind == kind && n.Receiver == receiver && n.Name == name {
			return n.Signature
		}
	}
	t.Fatalf("node kind=%q receiver=%q name=%q not found in %+v", kind, receiver, name, nodes)
	return ""
}

func hasCallRef(refs []extractedRawRef, sourceUID, qualifier, target string) bool {
	for _, r := range refs {
		if r.EdgeKind != EdgeKindCalls {
			continue
		}
		if sourceUID != "" && r.SourceUID != sourceUID {
			continue
		}
		if r.Qualifier == qualifier && r.TargetName == target {
			return true
		}
	}
	return false
}

func hasCallRefAtLine(refs []extractedRawRef, sourceUID string, line int) bool {
	for _, r := range refs {
		if r.EdgeKind == EdgeKindCalls && r.SourceUID == sourceUID && r.Line == line {
			return true
		}
	}
	return false
}
