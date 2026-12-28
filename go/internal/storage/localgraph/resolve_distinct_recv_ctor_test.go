// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode"
)

func assertSelfEdgeCount(t *testing.T, store *Store, uid string, want int) {
	t.Helper()
	var got int
	if err := store.reader.QueryRow(
		`SELECT COUNT(*) FROM edges WHERE source_uid = ? AND target_uid = ? AND edge_kind = ?`,
		uid, uid, EdgeKindCalls,
	).Scan(&got); err != nil {
		t.Fatalf("query self-edge for %s: %v", uid, err)
	}
	if got != want {
		t.Errorf("%s self-edge count in edges table = %d, want %d", uid, got, want)
	}
}

func TestResolveDistinctReceiverCrossFileAndSelfRecursionGuard(t *testing.T) {
	ctx := context.Background()

	// 1. C#: Helper.cs + Form.cs + Solo.cs — cross-file Helper.Dispose() MUST resolve to
	// Helper.Dispose, while unindexed ExternalService.Dispose(), Components.Dispose(),
	// components.Dispose(), and null-conditional getComp()?.Dispose() in single-method Solo.cs
	// MUST hit the resolve.go self-recursion guard (0 self-edges in SQLite edges table) and
	// MUST NOT falsely jump to Helper.Dispose.
	csDir := t.TempDir()
	writeTestFile(t, csDir, "Helper.cs", `
public class Helper {
    public static void Dispose() {}
}
`)
	writeTestFile(t, csDir, "Form.cs", `
public class Form {
    public void Dispose() {
        Helper.Dispose();
    }
}
`)
	writeTestFile(t, csDir, "Solo.cs", `
public class IsolatedForm {
    public void Dispose() {
        ExternalService.Dispose();
        Components.Dispose();
        components.Dispose();
        getComp()?.Dispose();
    }
}
`)
	csStore, err := Open(ctx, filepath.Join(t.TempDir(), "cs.sqlite"))
	if err != nil {
		t.Fatalf("Open(cs): %v", err)
	}
	defer func() { _ = csStore.Close() }()
	if _, err := csStore.IndexWorktree(ctx, IndexOptions{WorktreeRoot: csDir}); err != nil {
		t.Fatalf("IndexWorktree(cs): %v", err)
	}

	csSyms, err := testFindSymbols(ctx, csStore, "Dispose", "csharp")
	if err != nil {
		t.Fatalf("testFindSymbols(Dispose): %v", err)
	}
	uidByRecv := make(map[string]string, len(csSyms))
	for _, s := range csSyms {
		uidByRecv[s.Receiver] = s.UID
	}
	for _, recv := range []string{"Helper", "Form", "IsolatedForm"} {
		if uidByRecv[recv] == "" {
			t.Fatalf("missing %s.Dispose symbol in %+v", recv, csSyms)
		}
	}

	helperCallers, err := testGetCallers(ctx, csStore, uidByRecv["Helper"], 1)
	if err != nil {
		t.Fatalf("testGetCallers(Helper.Dispose): %v", err)
	}
	if len(helperCallers) != 1 || helperCallers[0].Symbol.UID != uidByRecv["Form"] {
		t.Fatalf("Helper.Dispose callers = %+v, want exactly [Form.Dispose]", helperCallers)
	}
	for _, recv := range []string{"Form", "IsolatedForm"} {
		callers, err := testGetCallers(ctx, csStore, uidByRecv[recv], 1)
		if err != nil {
			t.Fatalf("testGetCallers(%s.Dispose): %v", recv, err)
		}
		if len(callers) != 0 {
			t.Errorf("%s.Dispose got unexpected callers: %+v", recv, callers)
		}
		// Direct SQLite edges query (testGetCallers excludes source_uid == target_uid).
		assertSelfEdgeCount(t, csStore, uidByRecv[recv], 0)
	}

	// 2. C++: base.h + derived.cpp + solo.cpp — cross-file Base::update() MUST resolve to
	// Base.update while unindexed external.update() in single-method solo.cpp hits the
	// resolve.go self-recursion guard and stores 0 self-edges in SQLite.
	cppDir := t.TempDir()
	writeTestFile(t, cppDir, "base.h", `
class Base {
public:
    virtual void update() {}
};
`)
	writeTestFile(t, cppDir, "derived.cpp", `
#include "base.h"
class Derived : public Base {
public:
    void update() {
        Base::update();
    }
};
`)
	writeTestFile(t, cppDir, "solo.cpp", `
class Unrelated {
public:
    void update() {
        external.update();
    }
};
`)
	cppStore, err := Open(ctx, filepath.Join(t.TempDir(), "cpp.sqlite"))
	if err != nil {
		t.Fatalf("Open(cpp): %v", err)
	}
	defer func() { _ = cppStore.Close() }()
	if _, err := cppStore.IndexWorktree(ctx, IndexOptions{WorktreeRoot: cppDir}); err != nil {
		t.Fatalf("IndexWorktree(cpp): %v", err)
	}

	cppSyms, err := testFindSymbols(ctx, cppStore, "update", "cpp")
	if err != nil {
		t.Fatalf("testFindSymbols(update): %v", err)
	}
	cppUID := make(map[string]string, len(cppSyms))
	for _, s := range cppSyms {
		cppUID[s.Receiver] = s.UID
	}
	for _, recv := range []string{"Base", "Derived", "Unrelated"} {
		if cppUID[recv] == "" {
			t.Fatalf("missing %s.update symbol in %+v", recv, cppSyms)
		}
	}
	baseCallers, err := testGetCallers(ctx, cppStore, cppUID["Base"], 1)
	if err != nil {
		t.Fatalf("testGetCallers(Base.update): %v", err)
	}
	if len(baseCallers) != 1 || baseCallers[0].Symbol.UID != cppUID["Derived"] {
		t.Fatalf("Base.update callers = %+v, want exactly [Derived.update]", baseCallers)
	}
	for _, recv := range []string{"Derived", "Unrelated"} {
		callers, err := testGetCallers(ctx, cppStore, cppUID[recv], 1)
		if err != nil {
			t.Fatalf("testGetCallers(%s.update): %v", recv, err)
		}
		if len(callers) != 0 {
			t.Errorf("%s.update got unexpected callers: %+v", recv, callers)
		}
		assertSelfEdgeCount(t, cppStore, cppUID[recv], 0)
	}

	// 3. Genuine self-recursion (this.Dispose() / Form.Dispose() / self.step() / cls.run())
	// MUST still be preserved.
	recDir := t.TempDir()
	writeTestFile(t, recDir, "Recur.cs", `
public class Recur {
    public void Dispose() {
        this.Dispose();
    }
}
`)
	recStore, err := Open(ctx, filepath.Join(t.TempDir(), "rec.sqlite"))
	if err != nil {
		t.Fatalf("Open(rec): %v", err)
	}
	defer func() { _ = recStore.Close() }()
	if _, err := recStore.IndexWorktree(ctx, IndexOptions{WorktreeRoot: recDir}); err != nil {
		t.Fatalf("IndexWorktree(rec): %v", err)
	}
	recSyms, err := testFindSymbols(ctx, recStore, "Dispose", "csharp")
	if err != nil || len(recSyms) != 1 {
		t.Fatalf("testFindSymbols(Recur.Dispose): len=%d err=%v", len(recSyms), err)
	}
	// Verify the genuine self-edge directly in SQLite edges (BFS caller traversal skips visited start UID).
	assertSelfEdgeCount(t, recStore, recSyms[0].UID, 1)
}

func TestResolveCrossFileJSConstructorReceiverFiltering(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	writeTestFile(t, repoDir, "models.ts", `
export class Widget {
  constructor(name: string) {
    void name;
  }
}

export class NoCtor {}

export class UnusedSibling {
  constructor() {}
}
`)
	writeTestFile(t, repoDir, "named_consumer.ts", `
import { Widget, NoCtor } from './models';

export default function makeNamed() {
  const a = new Widget('ok');
  const b = new NoCtor();
  return [a, b];
}
`)
	writeTestFile(t, repoDir, "ns_consumer.ts", `
import * as models from './models';

export default function makeNamespace() {
  const a = new models.Widget('ns');
  const b = new models.NoCtor();
  return [a, b];
}
`)
	writeTestFile(t, repoDir, "alias_consumer.ts", `
import { Widget as AliasedWidget, NoCtor as AliasedNoCtor } from './models';

export default function makeAliased() {
  const a = new AliasedWidget('alias');
  const b = new AliasedNoCtor();
  return [a, b];
}
`)
	writeTestFile(t, repoDir, "non_ident_consumer.ts", `
import { Widget } from './models';

export class NonIdentHolder {
  make(a: any) {
    const x = new a.b.Widget('nested');
    const y = new this.Widget('this-prop');
    return [x, y, Widget];
  }
}
`)
	writeTestFile(t, repoDir, "dup_alias_consumer.ts", `
import { Widget as Dup } from './models';
import { UnusedSibling as Dup } from './models';

export function makeAmbiguousAlias() {
  return new Dup();
}
`)

	store, err := Open(ctx, filepath.Join(t.TempDir(), "js_ctors.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}

	ctors, err := testFindSymbols(ctx, store, "constructor", "typescript")
	if err != nil {
		t.Fatalf("testFindSymbols(constructor): %v", err)
	}
	ctorUID := make(map[string]string, len(ctors))
	for _, c := range ctors {
		ctorUID[c.Receiver] = c.UID
	}
	if ctorUID["Widget"] == "" || ctorUID["UnusedSibling"] == "" {
		t.Fatalf("expected Widget and UnusedSibling constructors, got %+v", ctors)
	}

	// Only CGO tree-sitter emits pending constructor calls; skip edge count check when
	// running under CGO_ENABLED=0 lexical extractor, while still asserting 0 false edges.
	if ctors[0].Extractor == ExtractorTreeSitter {
		widgetCallers, err := testGetCallers(ctx, store, ctorUID["Widget"], 1)
		if err != nil {
			t.Fatalf("testGetCallers(Widget.constructor): %v", err)
		}
		if len(widgetCallers) != 3 {
			t.Fatalf("Widget.constructor callers = %+v, want 3 (makeNamed + makeNamespace + makeAliased)", widgetCallers)
		}
		gotCallerNames := make(map[string]bool, len(widgetCallers))
		for _, caller := range widgetCallers {
			gotCallerNames[caller.Symbol.Name] = true
			if caller.ResolutionMethod != ResolutionImportBinding {
				t.Errorf("Widget.constructor caller %s resolution = %q, want %q", caller.Symbol.UID, caller.ResolutionMethod, ResolutionImportBinding)
			}
		}
		for _, want := range []string{"makeNamed", "makeNamespace", "makeAliased"} {
			if !gotCallerNames[want] {
				t.Errorf("Widget.constructor missing expected caller %q in %+v", want, widgetCallers)
			}
		}

		report, err := store.EvaluateDeadCode(ctx, DeadCodeOptions{
			WorktreeRoot: repoDir,
			Options:      exactdeadcode.Options{},
		})
		if err != nil {
			t.Fatalf("EvaluateDeadCode: %v", err)
		}
		for _, d := range report.Dead {
			if d.UID == ctorUID["Widget"] {
				t.Errorf("Widget.constructor must NOT be flagged dead when instantiated cross-file: %+v", d)
			}
		}
		foundUnusedDead := false
		for _, d := range report.Dead {
			if d.UID == ctorUID["UnusedSibling"] {
				foundUnusedDead = true
			}
		}
		if !foundUnusedDead {
			t.Errorf("UnusedSibling.constructor should be flagged dead, dead=%+v", report.Dead)
		}
	}

	// Negative (both CGO=1 and CGO=0): new NoCtor() and new models.NoCtor() MUST NEVER
	// fabricate false edges to UnusedSibling.constructor.
	siblingCallers, err := testGetCallers(ctx, store, ctorUID["UnusedSibling"], 1)
	if err != nil {
		t.Fatalf("testGetCallers(UnusedSibling.constructor): %v", err)
	}
	if len(siblingCallers) != 0 {
		t.Fatalf("UnusedSibling.constructor got false cross-file callers: %+v", siblingCallers)
	}
}

func TestResolveJSNewNonIdentifierMemberSameFileNoCtorEdge(t *testing.T) {
	ctx := context.Background()
	repoDir := t.TempDir()
	writeTestFile(t, repoDir, "same_file.ts", `
class Widget {
  constructor() {}
}

export class Holder {
  build(a: any) {
    const x = new a.b.Widget();
    const y = new this.Widget();
    return [x, y];
  }
}
`)
	store, err := Open(ctx, filepath.Join(t.TempDir(), "same_file_non_ident.sqlite"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	if _, err := store.IndexWorktree(ctx, IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}
	ctors, err := testFindSymbols(ctx, store, "constructor", "typescript")
	if err != nil || len(ctors) != 1 {
		t.Fatalf("testFindSymbols(constructor): len=%d err=%v", len(ctors), err)
	}
	callers, err := testGetCallers(ctx, store, ctors[0].UID, 1)
	if err != nil {
		t.Fatalf("testGetCallers(Widget.constructor): %v", err)
	}
	if len(callers) != 0 {
		t.Fatalf("new a.b.Widget()/new this.Widget() fabricated same-file Widget.constructor callers: %+v", callers)
	}
}

func TestLexicalFallbackSuperBaseAndDistinctReceiverGuard(t *testing.T) {
	// Directly test the pure-Go lexical fallback (extractLexicalFile + resolveFileRawRefs)
	// so CGO_ENABLED=0 and CGO_ENABLED=1 builds both verify lexical parity.
	csSrc := []byte(`
class Base {
    public virtual void Dispose() {}
}
class Child : Base {
    public override void Dispose() {
        base.Dispose();
    }
}
class ExternalChild : ServiceBase {
    public override void Dispose() {
        base.Dispose();
        components.Dispose();
    }
}
`)
	ef := extractFileContent("Service.cs", "h-lex-cs", "csharp", ExtractorLexical, csSrc)
	findUID := func(recv, name string) string {
		for _, n := range ef.Nodes {
			if n.Kind == "method" && n.Receiver == recv && n.Name == name {
				return n.UID
			}
		}
		t.Fatalf("method %s.%s not found in %+v", recv, name, ef.Nodes)
		return ""
	}
	childUID := findUID("Child", "Dispose")
	extUID := findUID("ExternalChild", "Dispose")

	hasRef := func(srcUID, qual, target string) bool {
		for _, r := range ef.RawRefs {
			if r.EdgeKind == EdgeKindCalls && r.SourceUID == srcUID && r.Qualifier == qual && r.TargetName == target {
				return true
			}
		}
		return false
	}
	if !hasRef(childUID, "Base", "Dispose") {
		t.Errorf("lexical Child.Dispose base.Dispose() should resolve qualifier to Base: %+v", ef.RawRefs)
	}
	if hasRef(extUID, "base", "Dispose") || hasRef(extUID, "ServiceBase", "Dispose") {
		t.Errorf("lexical ExternalChild.Dispose base.Dispose() should be dropped to avoid self-edge: %+v", ef.RawRefs)
	}

	// Verify resolveFileRawRefs drops components.Dispose() self-edge while resolving Child->Base.
	candsByName := make(map[string][]candidateNode)
	for _, n := range ef.Nodes {
		candsByName[n.Name] = append(candsByName[n.Name], candidateNode{
			UID: n.UID, Path: n.Path, Name: n.Name, Kind: n.Kind,
			Language: n.Language, Exported: n.Exported, Receiver: n.Receiver,
		})
	}
	edges := resolveFileRawRefs(
		fileResolveMeta{Path: ef.Path, Language: ef.Language, Extractor: ExtractorLexical},
		ef.RawRefs,
		resolveContext{candidatesByName: candsByName},
	)
	baseUID := findUID("Base", "Dispose")
	foundChildToBase := false
	for _, e := range edges {
		if e.SourceUID == e.TargetUID {
			t.Errorf("lexical resolution emitted self-edge: %+v", e)
		}
		if e.SourceUID == childUID && e.TargetUID == baseUID {
			foundChildToBase = true
		}
	}
	if !foundChildToBase {
		t.Errorf("expected lexical Child.Dispose -> Base.Dispose edge, got %+v", edges)
	}

	// Single-method lexical file: components.Dispose() MUST hit resolve.go's self-recursion
	// guard directly (without same-file ambiguity short-circuiting) and emit 0 self-edges.
	soloSrc := []byte(`
class SoloExternal : ServiceBase {
    public override void Dispose() {
        components.Dispose();
    }
}
`)
	soloEF := extractFileContent("SoloExternal.cs", "h-lex-solo", "csharp", ExtractorLexical, soloSrc)
	soloCands := make(map[string][]candidateNode)
	for _, n := range soloEF.Nodes {
		soloCands[n.Name] = append(soloCands[n.Name], candidateNode{
			UID: n.UID, Path: n.Path, Name: n.Name, Kind: n.Kind,
			Language: n.Language, Exported: n.Exported, Receiver: n.Receiver,
		})
	}
	soloEdges := resolveFileRawRefs(
		fileResolveMeta{Path: soloEF.Path, Language: soloEF.Language, Extractor: ExtractorLexical},
		soloEF.RawRefs,
		resolveContext{candidatesByName: soloCands},
	)
	for _, e := range soloEdges {
		if e.SourceUID == e.TargetUID {
			t.Errorf("single-method lexical resolution emitted self-edge: %+v", e)
		}
	}
}
