// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/exactdeadcode"
)

// findCandidate locates a dead/test-only candidate by name and receiver.
func findCandidate(candidates []exactdeadcode.Candidate, name, receiverPart string) (exactdeadcode.Candidate, bool) {
	for _, c := range candidates {
		if c.Name == name && (receiverPart == "" || strings.Contains(c.Receiver, receiverPart)) {
			return c, true
		}
	}
	return exactdeadcode.Candidate{}, false
}

// TestEvaluateDeadCodeExactInterfaceGenericsAndTestOnly proves end-to-end
// exact promotion on a clean main module: interface dispatch keeps the
// called implementation live, the unused implementation and blank-var
// implementation are dead, generics resolve, and test-only helpers are
// reported separately from dead code.
func TestEvaluateDeadCodeExactInterfaceGenericsAndTestOnly(t *testing.T) {
	root := writeExactAppFixture(t)
	store := newGoFixtureStore(t)
	indexOnly(t, store, root, IndexOptions{})
	analyzeOnly(t, store, root)

	report := evaluateOnly(t, store, root, exactdeadcode.Options{})
	if report.Truth.Level != exactdeadcode.TruthExact || !report.Analysis.ExactnessCertified {
		t.Fatalf("truth = %+v certified=%t blockers=%+v, want exact",
			report.Truth, report.Analysis.ExactnessCertified, report.Analysis.ObservedBlockers)
	}
	if len(report.Analysis.ObservedBlockers) != 0 {
		t.Fatalf("exact report has blockers: %+v", report.Analysis.ObservedBlockers)
	}
	dead := deadNameSet(report.Dead)
	for _, want := range []string{"unusedHelper", "UnusedGeneric", "Extra", "Do"} {
		if !dead[want] {
			t.Errorf("expected %s dead, dead=%v", want, report.Dead)
		}
	}
	if _, ok := findCandidate(report.Dead, "Run", "UnusedImpl"); !ok {
		t.Errorf("expected UnusedImpl.Run dead (RTA precision), dead=%v", report.Dead)
	}
	for _, live := range []string{"usedHelper", "Map", "main", "GeneratedUnused", "testOnlyHelper"} {
		if dead[live] {
			t.Errorf("%s must not be dead", live)
		}
	}
	if _, ok := findCandidate(report.Dead, "Run", "UsedImpl"); ok {
		t.Error("UsedImpl.Run must stay live via interface dispatch")
	}
	testOnly, ok := findCandidate(report.TestOnlyConsumers, "testOnlyHelper", "")
	if !ok || !testOnly.TestOnlyConsumers || testOnly.Classification != exactdeadcode.ClassificationTestOnly {
		t.Errorf("testOnlyHelper classification = %+v ok=%t, want test_only_consumers", testOnly, ok)
	}
	if len(testOnly.TestConsumerPaths) != 1 || testOnly.TestConsumerPaths[0] != "main_test.go" {
		t.Errorf("TestConsumerPaths = %v, want [main_test.go]", testOnly.TestConsumerPaths)
	}
	if store.deadCode.evaluations.Load() == 0 || store.deadCode.exactReports.Load() == 0 {
		t.Errorf("deadCode counters evaluations=%d exact=%d, want >=1",
			store.deadCode.evaluations.Load(), store.deadCode.exactReports.Load())
	}

	// Generated symbols become candidates only with IncludeGenerated.
	genReport := evaluateOnly(t, store, root, exactdeadcode.Options{IncludeGenerated: true})
	if !deadNameSet(genReport.Dead)["GeneratedUnused"] {
		t.Errorf("GeneratedUnused must be dead with IncludeGenerated, dead=%v", genReport.Dead)
	}
	// Any truncation (limit/offset) withholds exact truth.
	truncReport := evaluateOnly(t, store, root, exactdeadcode.Options{Limit: 1})
	if truncReport.Truth.Level != exactdeadcode.TruthDerived || !truncReport.Truncated {
		t.Errorf("limited report truth=%s truncated=%t, want derived/truncated",
			truncReport.Truth.Level, truncReport.Truncated)
	}
	offsetReport := evaluateOnly(t, store, root, exactdeadcode.Options{Offset: 1})
	if offsetReport.Truth.Level != exactdeadcode.TruthDerived {
		t.Errorf("offset report truth=%s, want derived", offsetReport.Truth.Level)
	}
}

// TestEvaluateDeadCodePublicInternalAndClosedWorld verifies unused private
// and internal-exported symbols are dead under exact truth while exported
// public API is suppressed unless the caller opts into a closed world.
func TestEvaluateDeadCodePublicInternalAndClosedWorld(t *testing.T) {
	root := t.TempDir()
	writeGoFiles(t, root, map[string]string{
		"go.mod": "module example.com/apimod\n\ngo 1.24\n",
		"cmd/app/main.go": `package main

import (
	"example.com/apimod/internal/lib"
	"example.com/apimod/pkg/api"
)

func main() {
	lib.Used()
	api.UsedPublic()
}
`,
		"internal/lib/lib.go": `package lib

func Used() {}

func UnusedExported() {}

func unusedPrivate() {}
`,
		"pkg/api/api.go": `package api

func UsedPublic() {}

func UnusedPublic() {}
`,
	})
	store := newGoFixtureStore(t)
	indexOnly(t, store, root, IndexOptions{GoTypeCheck: true})

	report := evaluateOnly(t, store, root, exactdeadcode.Options{})
	if report.Truth.Level != exactdeadcode.TruthExact {
		t.Fatalf("truth = %+v blockers=%+v, want exact", report.Truth, report.Analysis.ObservedBlockers)
	}
	dead := deadNameSet(report.Dead)
	if !dead["UnusedExported"] || !dead["unusedPrivate"] {
		t.Errorf("internal unused symbols must be dead, dead=%v", report.Dead)
	}
	if dead["Used"] || dead["UsedPublic"] || dead["UnusedPublic"] {
		t.Errorf("used/public symbols must not be dead by default, dead=%v", report.Dead)
	}
	suppressedPublic := false
	for _, s := range report.Suppressed {
		if s.Name == "UnusedPublic" && s.RootCategory == exactdeadcode.RootCategoryLibraryPublicAPI {
			suppressedPublic = true
		}
	}
	if !suppressedPublic {
		t.Errorf("UnusedPublic must be suppressed as library_public_api, suppressed=%v", report.Suppressed)
	}

	closed := evaluateOnly(t, store, root, exactdeadcode.Options{ClosedWorld: true})
	if !deadNameSet(closed.Dead)["UnusedPublic"] {
		t.Errorf("UnusedPublic must be dead under ClosedWorld, dead=%v", closed.Dead)
	}
}

// TestEvaluateDeadCodeFrameworkHandlersLive registers handlers with
// net/http, chi, gin, echo, fiber, cobra, and controller-runtime stubs and
// proves every registered handler stays live while unregistered siblings
// are reported dead.
func TestEvaluateDeadCodeFrameworkHandlersLive(t *testing.T) {
	base := t.TempDir()
	stub := func(name, mod, file, src string) string {
		dir := filepath.Join(base, name)
		writeGoFiles(t, dir, map[string]string{"go.mod": "module " + mod + "\n\ngo 1.24\n", file: src})
		return dir
	}
	chiDir := stub("chi_stub", "github.com/go-chi/chi/v5", "chi.go",
		"package chi\n\ntype Router struct{}\n\nfunc NewRouter() *Router { return &Router{} }\n\nfunc (r *Router) Get(pattern string, fn func()) {}\n")
	ginDir := stub("gin_stub", "github.com/gin-gonic/gin", "gin.go",
		"package gin\n\ntype Engine struct{}\n\nfunc Default() *Engine { return &Engine{} }\n\nfunc (e *Engine) GET(pattern string, fn func()) {}\n")
	echoDir := stub("echo_stub", "github.com/labstack/echo/v4", "echo.go",
		"package echo\n\ntype Echo struct{}\n\nfunc New() *Echo { return &Echo{} }\n\nfunc (e *Echo) GET(pattern string, fn func()) {}\n")
	fiberDir := stub("fiber_stub", "github.com/gofiber/fiber/v2", "fiber.go",
		"package fiber\n\ntype App struct{}\n\nfunc New() *App { return &App{} }\n\nfunc (a *App) Get(pattern string, fn func()) {}\n")
	cobraDir := stub("cobra_stub", "github.com/spf13/cobra", "cobra.go",
		"package cobra\n\ntype Command struct {\n\tUse  string\n\tRunE func(cmd *Command, args []string) error\n}\n")
	ctrlDir := stub("ctrl_stub", "sigs.k8s.io/controller-runtime", "ctrl.go",
		"package ctrl\n\ntype Request struct{}\n\ntype Result struct{}\n\ntype Manager interface{}\n")

	app := filepath.Join(base, "app")
	writeGoFiles(t, app, map[string]string{
		"go.mod": "module example.com/fwapp\n\ngo 1.24\n\nrequire (\n" +
			"\tgithub.com/go-chi/chi/v5 v5.0.0\n\tgithub.com/gin-gonic/gin v1.9.1\n" +
			"\tgithub.com/labstack/echo/v4 v4.0.0\n\tgithub.com/gofiber/fiber/v2 v2.0.0\n" +
			"\tgithub.com/spf13/cobra v0.0.0\n\tsigs.k8s.io/controller-runtime v0.0.0\n)\n\nreplace (\n" +
			"\tgithub.com/go-chi/chi/v5 => " + chiDir + "\n\tgithub.com/gin-gonic/gin => " + ginDir + "\n" +
			"\tgithub.com/labstack/echo/v4 => " + echoDir + "\n\tgithub.com/gofiber/fiber/v2 => " + fiberDir + "\n" +
			"\tgithub.com/spf13/cobra => " + cobraDir + "\n\tsigs.k8s.io/controller-runtime => " + ctrlDir + "\n)\n",
		"main.go": `package main

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/gin-gonic/gin"
	"github.com/labstack/echo/v4"
	"github.com/gofiber/fiber/v2"
	"github.com/spf13/cobra"
	ctrl "sigs.k8s.io/controller-runtime"
)

func netHTTPHandler(w http.ResponseWriter, r *http.Request) {}

type apiHandler struct{}

func (apiHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {}

func chiHandler() {}

func ginHandler() {}

func echoHandler() {}

func fiberHandler() {}

func cobraRun(cmd *cobra.Command, args []string) error { return nil }

type Rec struct{}

func (Rec) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return ctrl.Result{}, nil
}

func (Rec) SetupWithManager(mgr ctrl.Manager) error { return nil }

func unusedHandlerSibling() {}

func unusedPlain() {}

func main() {
	http.HandleFunc("/net", netHTTPHandler)
	_ = &http.Server{Handler: apiHandler{}}
	r := chi.NewRouter()
	r.Get("/chi", chiHandler)
	g := gin.Default()
	g.GET("/gin", ginHandler)
	e := echo.New()
	e.GET("/echo", echoHandler)
	f := fiber.New()
	f.Get("/fiber", fiberHandler)
	_ = &cobra.Command{Use: "app", RunE: cobraRun}
	_ = Rec{}
}
`,
	})

	store := newGoFixtureStore(t)
	indexOnly(t, store, app, IndexOptions{GoTypeCheck: true})
	report := evaluateOnly(t, store, app, exactdeadcode.Options{})

	dead := deadNameSet(report.Dead)
	liveHandlers := []string{
		"netHTTPHandler", "ServeHTTP", "chiHandler", "ginHandler",
		"echoHandler", "fiberHandler", "cobraRun", "Reconcile", "SetupWithManager",
	}
	for _, name := range liveHandlers {
		if dead[name] {
			t.Errorf("registered handler %s must stay live, dead=%v blockers=%+v", name, report.Dead, report.Analysis.ObservedBlockers)
		}
	}
	if !dead["unusedHandlerSibling"] || !dead["unusedPlain"] {
		t.Errorf("unregistered siblings must be dead, dead=%v", report.Dead)
	}
	suppressed := make(map[string]bool)
	for _, s := range report.Suppressed {
		suppressed[s.Name] = true
	}
	for _, name := range []string{"chiHandler", "ginHandler", "echoHandler", "fiberHandler", "cobraRun", "Reconcile"} {
		if !suppressed[name] {
			t.Errorf("handler %s must be suppressed by a framework root, suppressed=%v", name, report.Suppressed)
		}
	}
	if report.Truth.Level != exactdeadcode.TruthExact {
		t.Errorf("framework fixture truth = %+v blockers=%+v, want exact", report.Truth, report.Analysis.ObservedBlockers)
	}
	if len(report.Analysis.FrameworksRecognized) == 0 {
		t.Error("expected recognized frameworks in analysis")
	}
}

// TestEvaluateDeadCodeEveryBlockerWithholdsExact exercises each exactness
// blocker end to end: indexing plus AnalyzeGo always degrade gracefully
// and the scope stays derived with the blocker observed.
func TestEvaluateDeadCodeEveryBlockerWithholdsExact(t *testing.T) {
	mod := "module example.com/blocked\n\ngo 1.24\n"
	mainWith := func(body string) string {
		return "package main\n\n" + body + "\n\nfunc unused() {}\n\nfunc main() {}\n"
	}
	cases := []struct {
		name  string
		files map[string]string
		want  string
		opts  IndexOptions
	}{
		{"reflect", map[string]string{"main.go": mainWith("import \"reflect\"\n\nvar _ = reflect.TypeOf(0)")}, exactdeadcode.BlockerReflectUsage, IndexOptions{}},
		{"unsafe", map[string]string{"main.go": mainWith("import \"unsafe\"\n\nvar _ = unsafe.Sizeof(0)")}, exactdeadcode.BlockerUnsafeUsage, IndexOptions{}},
		{"plugin", map[string]string{"main.go": mainWith("import \"plugin\"\n\nvar _ = plugin.Open")}, exactdeadcode.BlockerPluginUsage, IndexOptions{}},
		{"go_linkname", map[string]string{"main.go": mainWith("//go:linkname localTarget runtime.nanotime\nfunc localTarget() int64")}, exactdeadcode.BlockerGoLinkname, IndexOptions{}},
		{"go_embed", map[string]string{"main.go": mainWith("import _ \"embed\"\n\n//go:embed data.txt\nvar data string\n\nvar _ = data"), "data.txt": "x\n"}, exactdeadcode.BlockerGoEmbed, IndexOptions{}},
		{"template_dispatch", map[string]string{"main.go": mainWith("import \"text/template\"\n\nvar _ = template.New")}, exactdeadcode.BlockerTemplateDispatch, IndexOptions{}},
		{"encoding_reflection", map[string]string{"main.go": mainWith("import \"encoding/json\"\n\ntype Cfg struct { Name string `json:\"name\"` }\n\nvar _ = json.Marshal")}, exactdeadcode.BlockerEncodingReflection, IndexOptions{}},
		{"cgo", map[string]string{"main.go": "package main\n\nfunc unused() {}\n\nfunc main() {}\n", "cgo.go": "package main\n\nimport \"C\"\n\nvar _ = C.int(0)\n"}, exactdeadcode.BlockerCgoUsage, IndexOptions{}},
		{"unmodeled_router", map[string]string{"main.go": mainWith("import \"github.com/gorilla/mux\"\n\nvar _ = mux.NewRouter")}, exactdeadcode.BlockerUnmodeledRouter, IndexOptions{}},
		{"uncompiled_build_tag", map[string]string{
			"main.go":   "package main\n\nfunc unused() {}\n\nfunc main() {}\n",
			"tagged.go": "//go:build eshu_never_compiled_tag\n\npackage main\n\nfunc tagged() {}\n",
		}, exactdeadcode.BlockerUncompiledBuildTag, IndexOptions{}},
		{"typecheck_error", map[string]string{"main.go": "package main\n\nfunc broken( {\n"}, exactdeadcode.BlockerTypecheckError, IndexOptions{}},
		{"skipped_source_file", map[string]string{
			"main.go": "package main\n\nfunc main() {}\n",
			"big.go":  "package main\n\n// " + strings.Repeat("x", 512) + "\n\nfunc big() {}\n",
		}, exactdeadcode.BlockerSkippedSourceFile, IndexOptions{MaxFileBytes: 128}},
		{"non_go_file", map[string]string{
			"main.go": "package main\n\nfunc unused() {}\n\nfunc main() {}\n",
			"app.py":  "def helper():\n    return 1\n",
		}, exactdeadcode.BlockerUnsupportedExactLanguage, IndexOptions{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			files := map[string]string{"go.mod": mod}
			for k, v := range tc.files {
				files[k] = v
			}
			writeGoFiles(t, root, files)
			store := newGoFixtureStore(t)
			opts := tc.opts
			opts.GoTypeCheck = true
			indexOnly(t, store, root, opts)

			report := evaluateOnly(t, store, root, exactdeadcode.Options{})
			if report.Truth.Level != exactdeadcode.TruthDerived || report.Analysis.ExactnessCertified {
				t.Errorf("truth = %+v certified=%t, want derived", report.Truth, report.Analysis.ExactnessCertified)
			}
			if !blockerKindSet(report)[tc.want] {
				t.Errorf("missing blocker %s, observed=%+v", tc.want, report.Analysis.ObservedBlockers)
			}
		})
	}
}

// TestGoLinknameBlocksNarrowScopeModuleWide proves a go:linkname anywhere
// in the module withholds exactness from a narrower clean scope.
func TestGoLinknameBlocksNarrowScopeModuleWide(t *testing.T) {
	root := t.TempDir()
	writeGoFiles(t, root, map[string]string{
		"go.mod":        "module example.com/linkmod\n\ngo 1.24\n",
		"app/main.go":   "package main\n\nfunc unused() {}\n\nfunc main() {}\n",
		"other/link.go": "package other\n\n//go:linkname localTarget runtime.nanotime\nfunc localTarget() int64\n",
	})
	store := newGoFixtureStore(t)
	indexOnly(t, store, root, IndexOptions{GoTypeCheck: true})

	report := evaluateOnly(t, store, root, exactdeadcode.Options{ScopePrefix: "app/"})
	if report.Truth.Level != exactdeadcode.TruthDerived {
		t.Errorf("narrow-scope truth = %s, want derived (module-wide linkname)", report.Truth.Level)
	}
	if !blockerKindSet(report)[exactdeadcode.BlockerGoLinkname] {
		t.Errorf("missing module-wide go_linkname blocker, observed=%+v", report.Analysis.ObservedBlockers)
	}
}

// TestIndentedGoLinknameBlocksExactnessE2E verifies that leading whitespace
// before //go:linkname still emits go_linkname and prevents false exact
// promotion on a clean sibling scope.
func TestIndentedGoLinknameBlocksExactnessE2E(t *testing.T) {
	root := t.TempDir()
	writeGoFiles(t, root, map[string]string{
		"go.mod":        "module example.com/indentedlink\n\ngo 1.24\n",
		"app/main.go":   "package main\n\nfunc unused() {}\n\nfunc main() {}\n",
		"other/link.go": "package other\n\n //go:linkname localTarget runtime.nanotime\nfunc localTarget() int64\n",
	})
	store := newGoFixtureStore(t)
	indexOnly(t, store, root, IndexOptions{GoTypeCheck: true})

	report := evaluateOnly(t, store, root, exactdeadcode.Options{ScopePrefix: "app/"})
	if report.Truth.Level != exactdeadcode.TruthDerived {
		t.Errorf("narrow-scope truth = %s, want derived (indented module-wide linkname)", report.Truth.Level)
	}
	if !blockerKindSet(report)[exactdeadcode.BlockerGoLinkname] {
		t.Errorf("missing module-wide go_linkname blocker, observed=%+v", report.Analysis.ObservedBlockers)
	}
}

// TestCorruptSkippedFilesMetaFailsClosed proves that corrupt skipped_files JSON
// in meta fails EvaluateDeadCode closed rather than silently returning an empty
// skipped list.
func TestCorruptSkippedFilesMetaFailsClosed(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeGoFiles(t, root, map[string]string{
		"go.mod":  "module example.com/corruptmeta\n\ngo 1.24\n",
		"main.go": "package main\n\nfunc main() {}\n",
	})
	store := newGoFixtureStore(t)
	indexOnly(t, store, root, IndexOptions{GoTypeCheck: true})

	wid := testWorktreeID(store)
	if _, err := store.writer.ExecContext(
		ctx,
		`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		skippedFilesMetaKey(wid), "{not-valid-json",
	); err != nil {
		t.Fatalf("inject corrupt skipped_files meta: %v", err)
	}

	if _, err := store.EvaluateDeadCode(ctx, DeadCodeOptions{WorktreeRoot: root}); err == nil {
		t.Fatal("EvaluateDeadCode succeeded on corrupt skipped_files meta, want fail-closed error")
	}
}

// TestEvaluateDeadCodeSnapshotIsolatedFromConcurrentWrite proves that all
// snapshot reads inside Store.EvaluateDeadCode run inside a single read-only
// WAL transaction so a concurrent commit updating files + file_exactness
// between reads cannot tear the snapshot into a mismatched content_hash view.
func TestEvaluateDeadCodeSnapshotIsolatedFromConcurrentWrite(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeGoFiles(t, root, map[string]string{
		"go.mod":  "module example.com/tornread\n\ngo 1.24\n",
		"main.go": "package main\n\nfunc deadHelper() {}\nfunc main() {}\n",
	})
	store := newGoFixtureStore(t)
	indexOnly(t, store, root, IndexOptions{GoTypeCheck: true})

	wid := testWorktreeID(store)
	var hookErr error
	store.snapshotReadHook = func() {
		tx, err := store.writer.BeginTx(ctx, nil)
		if err != nil {
			hookErr = err
			return
		}
		if _, err := tx.ExecContext(ctx, `UPDATE files SET content_hash = 'new-hash-after-files-read' WHERE worktree_id = ? AND path = 'main.go'`, wid); err != nil {
			_ = tx.Rollback()
			hookErr = err
			return
		}
		if _, err := tx.ExecContext(ctx, `UPDATE file_exactness SET content_hash = 'new-hash-after-files-read' WHERE worktree_id = ? AND path = 'main.go'`, wid); err != nil {
			_ = tx.Rollback()
			hookErr = err
			return
		}
		hookErr = tx.Commit()
	}
	defer func() { store.snapshotReadHook = nil }()

	report, err := store.EvaluateDeadCode(ctx, DeadCodeOptions{WorktreeRoot: root})
	if err != nil {
		t.Fatalf("EvaluateDeadCode: %v", err)
	}
	if hookErr != nil {
		t.Fatalf("concurrent writer hook failed: %v", hookErr)
	}
	if report.Truth.Level != exactdeadcode.TruthExact || !report.Analysis.ExactnessCertified {
		t.Fatalf("torn snapshot read degraded exactness: truth=%+v blockers=%+v", report.Truth, report.Analysis.ObservedBlockers)
	}
}
