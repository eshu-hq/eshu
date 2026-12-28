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

func indexWorktreeForDogfoodTest(t *testing.T, files map[string]string) (*Store, string) {
	t.Helper()
	repoDir := t.TempDir()
	for rel, content := range files {
		writeTestFile(t, repoDir, rel, content)
	}
	store, err := Open(context.Background(), filepath.Join(t.TempDir(), "dogfood.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.IndexWorktree(context.Background(), IndexOptions{WorktreeRoot: repoDir}); err != nil {
		t.Fatalf("IndexWorktree: %v", err)
	}
	return store, repoDir
}

func queryDogfoodEdges(t *testing.T, store *Store, edgeKind string) map[[2]string]bool {
	t.Helper()
	rows, err := store.reader.Query(
		`SELECT src.uid, dst.uid FROM edges e
		 JOIN nodes src ON src.worktree_id = e.worktree_id AND src.uid = e.source_uid
		 JOIN nodes dst ON dst.worktree_id = e.worktree_id AND dst.uid = e.target_uid
		 WHERE e.edge_kind = ?`, edgeKind,
	)
	if err != nil {
		t.Fatalf("query edges %q: %v", edgeKind, err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[[2]string]bool)
	for rows.Next() {
		var s, d string
		if err := rows.Scan(&s, &d); err != nil {
			t.Fatalf("scan edge: %v", err)
		}
		out[[2]string{s, d}] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("edges rows err: %v", err)
	}
	return out
}

func TestJVMAnnotationSignaturesNoDuplicates(t *testing.T) {
	javaSrc := `package demo;

@Entity
@Table(name = "items")
public final class Item {
    @Override
    public String toString() {
        return "item";
    }

    public @Override void run() {}

    @Deprecated
    /* keep comment */
    @SuppressWarnings("unchecked")
    public void mixedOrder() {}

    public static @Nullable String helper() {
        return null;
    }

    @Test
    public void verifyItem() {
        run();
    }
}
`
	ktSrc := `package demo

@Entity
@Table(name = "items")
class KtItem {
    @Suppress("UNCHECKED_CAST")
    @JvmStatic
    fun foo(): String = "ok"

    public @JvmStatic fun bar(): String = "ok"

    @Suppress("A")
    public @JvmStatic
    fun mixed(): String = "ok"

    @Test
    fun verifyFoo() {
        foo()
    }
}
`
	ktsSrc := `class BuildHelper {
    @Suppress("UNUSED_PARAMETER")
    @JvmStatic
    fun configure(name: String) {}
}

public @Suppress("DEPRECATION") fun legacyConfigure() {}
`

	store, _ := indexWorktreeForDogfoodTest(t, map[string]string{
		"src/Item.java":    javaSrc,
		"src/KtItem.kt":    ktSrc,
		"build.gradle.kts": ktsSrc,
	})

	type sigCheck struct {
		uid      string
		wantOnce []string
		wantTest bool
	}
	checks := []sigCheck{
		{uid: "src/Item.java:class:Item", wantOnce: []string{"@Entity", "@Table"}},
		{uid: "src/Item.java:method:Item.toString", wantOnce: []string{"@Override"}},
		{uid: "src/Item.java:method:Item.run", wantOnce: []string{"@Override"}},
		{uid: "src/Item.java:method:Item.mixedOrder", wantOnce: []string{"@Deprecated", "@SuppressWarnings"}},
		{uid: "src/Item.java:method:Item.helper", wantOnce: []string{"@Nullable"}},
		{uid: "src/Item.java:method:Item.verifyItem", wantOnce: []string{"@Test"}, wantTest: true},
		{uid: "src/KtItem.kt:class:KtItem", wantOnce: []string{"@Entity", "@Table"}},
		{uid: "src/KtItem.kt:method:KtItem.foo", wantOnce: []string{"@Suppress", "@JvmStatic"}},
		{uid: "src/KtItem.kt:method:KtItem.bar", wantOnce: []string{"@JvmStatic"}},
		{uid: "src/KtItem.kt:method:KtItem.mixed", wantOnce: []string{"@Suppress", "@JvmStatic"}},
		{uid: "src/KtItem.kt:method:KtItem.verifyFoo", wantOnce: []string{"@Test"}, wantTest: true},
		{uid: "build.gradle.kts:method:BuildHelper.configure", wantOnce: []string{"@Suppress", "@JvmStatic"}},
		{uid: "build.gradle.kts:function:legacyConfigure", wantOnce: []string{"@Suppress"}},
	}

	for _, c := range checks {
		var sig string
		var isTest int
		err := store.reader.QueryRow(`SELECT signature, is_test FROM nodes WHERE uid = ?`, c.uid).Scan(&sig, &isTest)
		if err != nil {
			t.Fatalf("node %q missing: %v", c.uid, err)
		}
		for _, ann := range c.wantOnce {
			if got := strings.Count(sig, ann); got != 1 {
				t.Errorf("node %q signature %q: count(%q) = %d, want 1", c.uid, sig, ann, got)
			}
		}
		if (isTest != 0) != c.wantTest {
			t.Errorf("node %q is_test = %v, want %v", c.uid, isTest != 0, c.wantTest)
		}
	}
}

func TestKotlinSuperAndDistinctReceiverCalls(t *testing.T) {
	ktExternal := `package demo

class HelperSvc {
    fun otherMethod() {}
}

class ActivitySub : ExternalActivity() {
    override fun onCreate() {
        super.onCreate()
        super<ExternalMixin>.onCreate()
        other.onCreate()
        other.otherMethod()
        super.externalHelper()
    }

    fun recurseSelf() {
        this.recurseSelf()
    }

    fun recurseNullableThis() {
        this?.recurseNullableThis()
    }

    fun recurseBare() {
        recurseBare()
    }
}
`
	ktSameFile := `package demo

open class BaseScreen {
    open fun onCreate() {}
    open fun baseOnly() {}
}

interface MixinScreen {
    fun onCreate() {}
}

class ChildScreen : BaseScreen(), MixinScreen {
    override fun onCreate() {
        super<BaseScreen>.onCreate()
        super<MixinScreen>.onCreate()
        super.baseOnly()
        other?.onCreate()
    }
}

class QualifiedChildScreen : BaseScreen(), MixinScreen {
    override fun onCreate() {
        super<demo.BaseScreen>.onCreate()
    }
}
`
	store, _ := indexWorktreeForDogfoodTest(t, map[string]string{
		"External.kt": ktExternal,
		"SameFile.kt": ktSameFile,
	})
	edges := queryDogfoodEdges(t, store, EdgeKindCalls)

	actOnCreate := "External.kt:method:ActivitySub.onCreate"
	if edges[[2]string{actOnCreate, actOnCreate}] {
		t.Errorf("unexpected self-edge %s -> %s from super/distinct receiver", actOnCreate, actOnCreate)
	}
	if !edges[[2]string{actOnCreate, "External.kt:method:HelperSvc.otherMethod"}] {
		t.Errorf("missing expected call %s -> HelperSvc.otherMethod; edges=%v", actOnCreate, edges)
	}
	if !edges[[2]string{"External.kt:method:ActivitySub.recurseSelf", "External.kt:method:ActivitySub.recurseSelf"}] {
		t.Errorf("expected legitimate this.recurseSelf() self-edge")
	}
	if !edges[[2]string{"External.kt:method:ActivitySub.recurseNullableThis", "External.kt:method:ActivitySub.recurseNullableThis"}] {
		t.Errorf("expected legitimate this?.recurseNullableThis() self-edge")
	}
	if !edges[[2]string{"External.kt:method:ActivitySub.recurseBare", "External.kt:method:ActivitySub.recurseBare"}] {
		t.Errorf("expected legitimate bare recurseBare() self-edge")
	}

	childOnCreate := "SameFile.kt:method:ChildScreen.onCreate"
	if edges[[2]string{childOnCreate, childOnCreate}] {
		t.Errorf("unexpected self-edge %s -> %s", childOnCreate, childOnCreate)
	}
	if !edges[[2]string{childOnCreate, "SameFile.kt:method:BaseScreen.onCreate"}] {
		t.Errorf("expected super<BaseScreen>.onCreate() to resolve to BaseScreen.onCreate; edges=%v", edges)
	}
	if !edges[[2]string{childOnCreate, "SameFile.kt:method:MixinScreen.onCreate"}] {
		t.Errorf("expected super<MixinScreen>.onCreate() to resolve to MixinScreen.onCreate; edges=%v", edges)
	}
	if !edges[[2]string{childOnCreate, "SameFile.kt:method:BaseScreen.baseOnly"}] {
		t.Errorf("expected super.baseOnly() to resolve to BaseScreen.baseOnly; edges=%v", edges)
	}

	qualChildOnCreate := "SameFile.kt:method:QualifiedChildScreen.onCreate"
	if edges[[2]string{qualChildOnCreate, qualChildOnCreate}] {
		t.Errorf("unexpected self-edge %s -> %s", qualChildOnCreate, qualChildOnCreate)
	}
	if !edges[[2]string{qualChildOnCreate, "SameFile.kt:method:BaseScreen.onCreate"}] {
		t.Errorf("expected super<demo.BaseScreen>.onCreate() to resolve to BaseScreen.onCreate; edges=%v", edges)
	}
}

func TestSwiftSuperAndInitCalls(t *testing.T) {
	swiftExternal := `class HelperObj {
    func otherMethod() {}
}

class CustomController: ExternalController {
    override init() {
        super.init()
    }

    override func customize() {
        super.customize()
        other.customize()
        other?.customize()
        other.otherMethod()
        other?.otherMethod()
    }

    override func setUp() {
        super.setUp()
        self.helper()
    }

    override func tearDown() {
        super.tearDown()
    }

    func helper() {}

    func recurseSelf() {
        self.recurseSelf()
    }

    func recurseOptional() {
        self?.recurseOptional()
    }

    func recurseForced() {
        self!.recurseForced()
    }
}
`
	swiftSameFile := `class BaseView {
    init() {}
    func customize() {}
    func baseOnly() {}
}

class SubView: BaseView {
    override init() {
        super.init()
    }

    override func customize() {
        super.customize()
        super.baseOnly()
    }
}
`
	store, _ := indexWorktreeForDogfoodTest(t, map[string]string{
		"External.swift": swiftExternal,
		"SameFile.swift": swiftSameFile,
	})
	edges := queryDogfoodEdges(t, store, EdgeKindCalls)

	for _, uid := range []string{
		"External.swift:method:CustomController.init",
		"External.swift:method:CustomController.customize",
		"External.swift:method:CustomController.setUp",
		"External.swift:method:CustomController.tearDown",
	} {
		if edges[[2]string{uid, uid}] {
			t.Errorf("unexpected self-edge %s -> %s", uid, uid)
		}
	}
	if !edges[[2]string{"External.swift:method:CustomController.customize", "External.swift:method:HelperObj.otherMethod"}] {
		t.Errorf("missing expected call customize -> HelperObj.otherMethod; edges=%v", edges)
	}
	if !edges[[2]string{"External.swift:method:CustomController.setUp", "External.swift:method:CustomController.helper"}] {
		t.Errorf("missing expected call setUp -> helper; edges=%v", edges)
	}
	if !edges[[2]string{"External.swift:method:CustomController.recurseSelf", "External.swift:method:CustomController.recurseSelf"}] {
		t.Errorf("expected legitimate self.recurseSelf() self-edge")
	}
	if !edges[[2]string{"External.swift:method:CustomController.recurseOptional", "External.swift:method:CustomController.recurseOptional"}] {
		t.Errorf("expected legitimate self?.recurseOptional() self-edge")
	}
	if !edges[[2]string{"External.swift:method:CustomController.recurseForced", "External.swift:method:CustomController.recurseForced"}] {
		t.Errorf("expected legitimate self!.recurseForced() self-edge")
	}

	if edges[[2]string{"SameFile.swift:method:SubView.init", "SameFile.swift:method:SubView.init"}] {
		t.Errorf("unexpected self-edge SubView.init -> SubView.init")
	}
	if !edges[[2]string{"SameFile.swift:method:SubView.init", "SameFile.swift:method:BaseView.init"}] {
		t.Errorf("expected super.init() to resolve to BaseView.init; edges=%v", edges)
	}
	if !edges[[2]string{"SameFile.swift:method:SubView.customize", "SameFile.swift:method:BaseView.customize"}] {
		t.Errorf("expected super.customize() to resolve to BaseView.customize; edges=%v", edges)
	}
	if !edges[[2]string{"SameFile.swift:method:SubView.customize", "SameFile.swift:method:BaseView.baseOnly"}] {
		t.Errorf("expected super.baseOnly() to resolve to BaseView.baseOnly; edges=%v", edges)
	}
}

func TestCSharpBaseAndDistinctReceiverCalls(t *testing.T) {
	csExternal := `namespace Demo;

public class HelperSink
{
    public void OtherMethod() {}
    public void ConditionalMethod() {}
    public void GenericMethod<T>() {}
}

public class Service1 : ExternalServiceBase
{
    protected override void Dispose(bool disposing)
    {
        components.Dispose();
        this.components.Dispose();
        components?.Dispose();
        this.components?.Dispose();
        components?.Dispose().ToString();
        components?.Dispose()!;
        a?.b?.Dispose();
        base.Dispose(disposing);
        components.OtherMethod();
        components?.ConditionalMethod();
        components?.GenericMethod<int>();
        base.OtherHelper();
    }

    public void InvokePostfixConditional()
    {
        components?.ConditionalMethod()!;
    }

    public void DirectRecursiveThis()
    {
        this.DirectRecursiveThis();
    }

    public Service1 RecursiveThis()
    {
        this?.RecursiveThis()?.OtherMethod();
        return this;
    }

    public static void StaticHelper()
    {
        Service1.StaticHelper();
    }

    public void BareRecursive()
    {
        BareRecursive();
    }
}
`
	csSameFile := `namespace Demo;

public class BaseService
{
    protected virtual void Dispose(bool disposing) {}
    protected void OtherHelper() {}
}

public class SubService : BaseService
{
    protected override void Dispose(bool disposing)
    {
        base.Dispose(disposing);
        base.OtherHelper();
    }
}
`
	store, _ := indexWorktreeForDogfoodTest(t, map[string]string{
		"External.cs": csExternal,
		"SameFile.cs": csSameFile,
	})
	edges := queryDogfoodEdges(t, store, EdgeKindCalls)

	svcDispose := "External.cs:method:Service1.Dispose"
	if edges[[2]string{svcDispose, svcDispose}] {
		t.Errorf("unexpected self-edge %s -> %s from base/components.Dispose", svcDispose, svcDispose)
	}
	if !edges[[2]string{svcDispose, "External.cs:method:HelperSink.OtherMethod"}] {
		t.Errorf("missing expected call %s -> HelperSink.OtherMethod; edges=%v", svcDispose, edges)
	}
	if !edges[[2]string{svcDispose, "External.cs:method:HelperSink.ConditionalMethod"}] {
		t.Errorf("missing expected conditional call %s -> HelperSink.ConditionalMethod; edges=%v", svcDispose, edges)
	}
	if !edges[[2]string{svcDispose, "External.cs:method:HelperSink.GenericMethod"}] {
		t.Errorf("missing expected generic conditional call %s -> HelperSink.GenericMethod; edges=%v", svcDispose, edges)
	}
	if !edges[[2]string{svcDispose, "SameFile.cs:method:BaseService.OtherHelper"}] {
		t.Errorf("missing expected call %s -> BaseService.OtherHelper; edges=%v", svcDispose, edges)
	}
	if !edges[[2]string{"External.cs:method:Service1.InvokePostfixConditional", "External.cs:method:HelperSink.ConditionalMethod"}] {
		t.Errorf("missing expected postfix conditional call InvokePostfixConditional -> HelperSink.ConditionalMethod; edges=%v", edges)
	}
	if !edges[[2]string{"External.cs:method:Service1.DirectRecursiveThis", "External.cs:method:Service1.DirectRecursiveThis"}] {
		t.Errorf("expected legitimate this.DirectRecursiveThis() self-edge")
	}
	if !edges[[2]string{"External.cs:method:Service1.RecursiveThis", "External.cs:method:Service1.RecursiveThis"}] {
		t.Errorf("expected legitimate this?.RecursiveThis()?.OtherMethod() self-edge; edges=%v", edges)
	}
	if !edges[[2]string{"External.cs:method:Service1.RecursiveThis", "External.cs:method:HelperSink.OtherMethod"}] {
		t.Errorf("expected chained this?.RecursiveThis()?.OtherMethod() -> HelperSink.OtherMethod; edges=%v", edges)
	}
	if !edges[[2]string{"External.cs:method:Service1.StaticHelper", "External.cs:method:Service1.StaticHelper"}] {
		t.Errorf("expected legitimate Service1.StaticHelper() self-edge")
	}
	if !edges[[2]string{"External.cs:method:Service1.BareRecursive", "External.cs:method:Service1.BareRecursive"}] {
		t.Errorf("expected legitimate bare BareRecursive() self-edge")
	}

	subDispose := "SameFile.cs:method:SubService.Dispose"
	if edges[[2]string{subDispose, subDispose}] {
		t.Errorf("unexpected self-edge %s -> %s", subDispose, subDispose)
	}
	if !edges[[2]string{subDispose, "SameFile.cs:method:BaseService.Dispose"}] {
		t.Errorf("expected base.Dispose() to resolve to BaseService.Dispose; edges=%v", edges)
	}
	if !edges[[2]string{subDispose, "SameFile.cs:method:BaseService.OtherHelper"}] {
		t.Errorf("expected base.OtherHelper() to resolve to BaseService.OtherHelper; edges=%v", edges)
	}
}

func TestSwiftExtensionNoDuplicateTypeOrHijackedInherits(t *testing.T) {
	swiftSrc := `protocol CustomProtocol {
    func describe() -> String
}

extension String: CustomProtocol {
    func describe() -> String { return self }
    func trimmed() -> String { return self }
}

enum Status: String {
    case ok
    case failed
}

class AppleMLEmbedder {
    func load() {}
}

public extension AppleMLEmbedder: CustomProtocol {
    func embed() {}
    func describe() -> String { return "embedder" }
}

struct Outer {
    struct Inner {}
}

extension Outer.Inner {
    func ping() {}
}

protocol Renderable {
    func render()
}

extension ForwardWidget: Renderable {
    func render() {}
}

class ForwardWidget {
    func draw() {}
}

struct ScopeA {
    struct Ambiguous {}
}

extension Ambiguous: Renderable {
    func render() {}
}

struct ScopeB {
    struct Ambiguous {}
}

// extension comment must not turn a real class into an extension
class ExtensionManager {
    func extensionPoint() {}
}
`
	store, _ := indexWorktreeForDogfoodTest(t, map[string]string{
		"Embedder.swift": swiftSrc,
	})

	// Zero type nodes for external stdlib String.
	var stringCount int
	if err := store.reader.QueryRow(`SELECT COUNT(*) FROM nodes WHERE name = 'String'`).Scan(&stringCount); err != nil {
		t.Fatalf("query String count: %v", err)
	}
	if stringCount != 0 {
		t.Errorf("extension String emitted %d nodes named String, want 0", stringCount)
	}

	// Exactly one AppleMLEmbedder type node (no duplicate class from extension).
	var embedderCount int
	if err := store.reader.QueryRow(`SELECT COUNT(*) FROM nodes WHERE name = 'AppleMLEmbedder'`).Scan(&embedderCount); err != nil {
		t.Fatalf("query AppleMLEmbedder count: %v", err)
	}
	if embedderCount != 1 {
		t.Errorf("AppleMLEmbedder node count = %d, want 1", embedderCount)
	}

	// Zero type node for Outer.Inner from extension Outer.Inner.
	var outerInnerCount int
	if err := store.reader.QueryRow(`SELECT COUNT(*) FROM nodes WHERE name = 'Outer.Inner'`).Scan(&outerInnerCount); err != nil {
		t.Fatalf("query Outer.Inner count: %v", err)
	}
	if outerInnerCount != 0 {
		t.Errorf("extension Outer.Inner emitted %d type nodes, want 0", outerInnerCount)
	}

	// Exactly one ForwardWidget type node (forward-order extension must not create duplicate).
	var forwardCount int
	if err := store.reader.QueryRow(`SELECT COUNT(*) FROM nodes WHERE name = 'ForwardWidget'`).Scan(&forwardCount); err != nil {
		t.Fatalf("query ForwardWidget count: %v", err)
	}
	if forwardCount != 1 {
		t.Errorf("ForwardWidget node count = %d, want 1", forwardCount)
	}

	// Extension methods must still be extracted with the extended type as receiver.
	wantMethods := map[string]string{
		"Embedder.swift:method:AppleMLEmbedder.embed": "AppleMLEmbedder",
		"Embedder.swift:method:ForwardWidget.render":  "ForwardWidget",
		"Embedder.swift:method:String.trimmed":        "String",
		"Embedder.swift:method:Outer.Inner.ping":      "Outer.Inner",
	}
	for uid, wantRecv := range wantMethods {
		var kind, recv string
		if err := store.reader.QueryRow(`SELECT kind, receiver FROM nodes WHERE uid = ?`, uid).Scan(&kind, &recv); err != nil {
			t.Fatalf("expected extension method %q missing: %v", uid, err)
		}
		if kind != "method" || recv != wantRecv {
			t.Errorf("node %q = (kind=%q, receiver=%q), want (method, %q)", uid, kind, recv, wantRecv)
		}
	}

	// Real class named ExtensionManager with leading "// extension" comment must still be a class.
	var extMgrKind string
	if err := store.reader.QueryRow(`SELECT kind FROM nodes WHERE uid = ?`, "Embedder.swift:class:ExtensionManager").Scan(&extMgrKind); err != nil {
		t.Fatalf("expected class ExtensionManager missing: %v", err)
	}
	if extMgrKind != "class" {
		t.Errorf("ExtensionManager kind = %q, want class", extMgrKind)
	}

	// enum Status: String must NOT inherit from a fake extension String node.
	inherits := queryDogfoodEdges(t, store, EdgeKindInherits)
	for edge := range inherits {
		if edge[0] == "Embedder.swift:type:Status" {
			t.Errorf("enum Status: String unexpectedly inherited from %q", edge[1])
		}
	}
	// Same-file extension conformance attaches INHERITS to existing AppleMLEmbedder type.
	if !inherits[[2]string{"Embedder.swift:class:AppleMLEmbedder", "Embedder.swift:interface:CustomProtocol"}] {
		t.Errorf("expected AppleMLEmbedder INHERITS CustomProtocol from extension; inherits=%v", inherits)
	}
	// Forward-order extension declared before class ForwardWidget still attaches INHERITS.
	if !inherits[[2]string{"Embedder.swift:class:ForwardWidget", "Embedder.swift:interface:Renderable"}] {
		t.Errorf("expected ForwardWidget INHERITS Renderable from forward-order extension; inherits=%v", inherits)
	}
	// Ambiguous same-named types must NOT receive extension conformance edges.
	for edge := range inherits {
		if strings.Contains(edge[0], ":Ambiguous") {
			t.Errorf("ambiguous type %q unexpectedly inherited %q from extension", edge[0], edge[1])
		}
	}
}

func TestHeaderLanguageSniffingCppVsC(t *testing.T) {
	cppHeaders := map[string]string{
		"inc/widget.h": `class Widget {
public:
    int value();
};
`,
		"inc/box.h": `template <typename T>
struct Box {
    T item;
};
`,
		"inc/ns.h": `namespace acme {
int compute();
}
`,
		"inc/vec.h": `#include <vector>
int count(std::vector<int> v);
`,
		"inc/access.h": `struct Holder {
private:
    int x;
};
`,
		"inc/kw.h": `constexpr int kMax = 42;
void reset(int* p = nullptr) noexcept;
`,
		"inc/enum_class.h": `enum class Mode { Fast, Safe };
`,
		"inc/attr_class.h": `class __attribute__((visibility("default"))) Exported {
    int id;
};
`,
		"inc/dtor.h": `struct Foo;
void close_foo();
inline void Foo::~Foo() {}
`,
		"inc/stdinc.h": `#include <unordered_map>
int lookup_id();
`,
	}

	cHeaders := map[string]string{
		"inc/pure_c_guard.h": `#ifndef MY_C_API_H
#define MY_C_API_H
#ifdef __cplusplus
extern "C" {
#endif
/* class FakeCppClass { public: std::vector<int> v; }; */
// namespace fake_ns { template<typename T> void f(); }
// #include <vector>
#include <stdint.h>
#include <stdlib.h>
struct Packet {
    int class;
    const char *namespace;
};
static const char *kNote = "class Foo { std::string s; }; #include <vector>";
int packet_send(struct Packet *p) { return p->class; }
#ifdef __cplusplus
}
#endif
#endif
`,
		"inc/if_defined_guard.h": `#if defined(__cplusplus)
extern "C" {
#endif
struct Node {
    int id;
};
int node_id(struct Node *n) { return n->id; }
#if defined(__cplusplus)
}
#endif
`,
		"src/plain.c": `int plain_c_fn(void) { return 1; }
`,
	}

	allFiles := make(map[string]string, len(cppHeaders)+len(cHeaders))
	for k, v := range cppHeaders {
		allFiles[k] = v
	}
	for k, v := range cHeaders {
		allFiles[k] = v
	}

	// Verify both tree-sitter (IndexWorktree) and pure-Go lexical extraction.
	for rel, content := range cppHeaders {
		ef := extractFileContent(rel, "h1", "c", ExtractorLexical, []byte(content))
		if ef.Language != "cpp" {
			t.Errorf("lexical extractFileContent(%q) language = %q, want cpp", rel, ef.Language)
		}
	}
	for rel, content := range cHeaders {
		ef := extractFileContent(rel, "h1", "c", ExtractorLexical, []byte(content))
		if ef.Language != "c" {
			t.Errorf("lexical extractFileContent(%q) language = %q, want c", rel, ef.Language)
		}
	}

	store, _ := indexWorktreeForDogfoodTest(t, allFiles)

	for rel := range cppHeaders {
		var fileLang string
		if err := store.reader.QueryRow(`SELECT language FROM files WHERE path = ?`, rel).Scan(&fileLang); err != nil {
			t.Fatalf("files row missing for %q: %v", rel, err)
		}
		if fileLang != "cpp" {
			t.Errorf("files.language for %q = %q, want cpp", rel, fileLang)
		}
		rows, err := store.reader.Query(`SELECT uid, language FROM nodes WHERE path = ?`, rel)
		if err != nil {
			t.Fatalf("nodes query for %q: %v", rel, err)
		}
		for rows.Next() {
			var uid, nodeLang string
			if err := rows.Scan(&uid, &nodeLang); err != nil {
				t.Fatalf("scan node: %v", err)
			}
			if nodeLang != "cpp" {
				t.Errorf("nodes.language for %q (%s) = %q, want cpp", rel, uid, nodeLang)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("nodes rows err for %q: %v", rel, err)
		}
		_ = rows.Close()
		if rel == "inc/widget.h" {
			var widgetKind, widgetLang string
			if err := store.reader.QueryRow(`SELECT kind, language FROM nodes WHERE uid = ?`, "inc/widget.h:class:Widget").Scan(&widgetKind, &widgetLang); err != nil {
				t.Fatalf("expected C++ class Widget node from %q: %v", rel, err)
			}
			if widgetKind != "class" || widgetLang != "cpp" {
				t.Errorf("Widget node = (kind=%q, lang=%q), want (class, cpp)", widgetKind, widgetLang)
			}
		}
	}

	for rel := range cHeaders {
		var fileLang string
		if err := store.reader.QueryRow(`SELECT language FROM files WHERE path = ?`, rel).Scan(&fileLang); err != nil {
			t.Fatalf("files row missing for %q: %v", rel, err)
		}
		if fileLang != "c" {
			t.Errorf("files.language for %q = %q, want c", rel, fileLang)
		}
		rows, err := store.reader.Query(`SELECT uid, language FROM nodes WHERE path = ?`, rel)
		if err != nil {
			t.Fatalf("nodes query for %q: %v", rel, err)
		}
		for rows.Next() {
			var uid, nodeLang string
			if err := rows.Scan(&uid, &nodeLang); err != nil {
				t.Fatalf("scan node: %v", err)
			}
			if nodeLang != "c" {
				t.Errorf("nodes.language for %q (%s) = %q, want c", rel, uid, nodeLang)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("nodes rows err for %q: %v", rel, err)
		}
		_ = rows.Close()
	}
}
