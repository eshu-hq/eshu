// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	openapi "github.com/eshu-hq/eshu/go/internal/apicontract/openapispec"
	"github.com/eshu-hq/eshu/go/internal/capabilitycatalog"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// fullSurfaceStubToken is the admin/all-scope bearer token the full-surface
// stub satellite expects on GET /api/v0/openapi.json, mirroring the
// satellite RequireAuth gate.
const fullSurfaceStubToken = "admin-all-scope-token"

// newFullSurfaceSatellite serves the in-tree OpenAPI assembly as the offline
// double for the satellite document. The route sets are equal by the D13
// row-7 full-surface proof (every CUTOVER row resolves in both documents),
// so the drift gate keeps comparing the committed artifact against the full
// live set without a network dependency. The spec path requires the
// admin/all-scope bearer token, mirroring the satellite; anything else 401s.
func newFullSurfaceSatellite(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/v0/openapi.json" {
			t.Errorf("stub satellite got unexpected %s %s", request.Method, request.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if request.Header.Get("Authorization") != "Bearer "+fullSurfaceStubToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(openapi.Spec()))
	}))
	t.Cleanup(server.Close)
	return server
}

// repoRootDir resolves the repository root from this test file.
func repoRootDir(t *testing.T) string {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(filename), "..", "..", ".."))
}

// repoSpecsDir resolves the repository specs directory from this test file.
func repoSpecsDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(repoRootDir(t), "specs")
}

// TestVerifyAgainstRealSpecs is the drift gate: the committed, embedded catalog
// artifact must reconcile with zero findings and match a fresh regeneration from
// the real specs and live MCP registry.
func TestVerifyAgainstRealSpecs(t *testing.T) {
	// Not parallel: the run reads the satellite bearer from the process
	// environment, so it pins the env for the duration of the test.
	server := newFullSurfaceSatellite(t)
	t.Setenv("ESHU_API_BASE_URL", server.URL)
	t.Setenv("ESHU_API_KEY", fullSurfaceStubToken)
	var stdout, stderr bytes.Buffer
	err := run([]string{"-mode", "verify", "-specs", repoSpecsDir(t), "-root", repoRootDir(t)}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("verify failed: %v\nstdout:\n%s", err, stdout.String())
	}
	if !strings.Contains(stdout.String(), "capability catalog and surface inventory verified") {
		t.Fatalf("verify output missing confirmation:\n%s", stdout.String())
	}
}

// TestVerifyFailsClosedWithoutSatelliteInputs pins the fail-closed gate:
// verify with no satellite base URL (and then with no bearer) must refuse
// instead of running blind. Not parallel: see TestVerifyAgainstRealSpecs
// for the env pin.
func TestVerifyFailsClosedWithoutSatelliteInputs(t *testing.T) {
	t.Setenv("ESHU_API_BASE_URL", "")
	t.Setenv("ESHU_API_KEY", "")
	var stdout, stderr bytes.Buffer
	err := run([]string{"-mode", "verify", "-specs", repoSpecsDir(t), "-root", repoRootDir(t)}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "satellite API base URL") {
		t.Fatalf("verify without ESHU_API_BASE_URL = %v, want missing-base-URL error", err)
	}
	server := newFullSurfaceSatellite(t)
	t.Setenv("ESHU_API_BASE_URL", server.URL)
	err = run([]string{"-mode", "verify", "-specs", repoSpecsDir(t), "-root", repoRootDir(t)}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "bearer token") {
		t.Fatalf("verify without bearer = %v, want missing-token error", err)
	}
}

// TestReportListsEntries exercises report mode.
func TestReportListsEntries(t *testing.T) {
	// Not parallel: see TestVerifyAgainstRealSpecs for the env pin.
	server := newFullSurfaceSatellite(t)
	t.Setenv("ESHU_API_BASE_URL", server.URL)
	t.Setenv("ESHU_API_KEY", fullSurfaceStubToken)
	var stdout, stderr bytes.Buffer
	if err := run([]string{"-mode", "report", "-specs", repoSpecsDir(t), "-root", repoRootDir(t)}, &stdout, &stderr); err != nil {
		t.Fatalf("report failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "no reconciliation findings") {
		t.Fatalf("report findings not clean:\n%s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "no surface reconciliation findings") {
		t.Fatalf("report surface findings not clean:\n%s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "catalog entries:") {
		t.Fatalf("report missing entry count:\n%s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "surface records:") {
		t.Fatalf("report missing surface count:\n%s", stdout.String())
	}
}

// TestUnsupportedMode rejects unknown modes.
func TestUnsupportedMode(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	if err := run([]string{"-mode", "bogus", "-specs", repoSpecsDir(t), "-root", repoRootDir(t)}, &stdout, &stderr); err == nil {
		t.Fatal("run() error = nil, want unsupported mode error")
	}
}

func TestBudgetProofModeVerifiesArtifact(t *testing.T) {
	t.Parallel()

	specsDir := t.TempDir()
	writeTestFile(t, filepath.Join(specsDir, "capability-matrix.v1.yaml"), `
capabilities:
  - capability: code_search.exact_symbol
    tools: [find_code]
    profiles:
      production: {status: supported, max_truth_level: exact, required_runtime: deployed_services, p95_latency_ms: 800, max_scope_size: multi_repo_platform}
`)
	artifact := filepath.Join(t.TempDir(), "budget-proof.json")
	writeTestFile(t, artifact, `{
  "schema_version": "capability-budget-proof/v1",
  "status": "pass",
  "run": {
    "issue": 4062,
    "commit": "0123456789abcdef0123456789abcdef01234567",
    "backend": {"kind": "nornicdb", "version": "fixture-v1"}
  },
  "measurements": [{
    "capability": "code_search.exact_symbol",
    "profile": "production",
    "mcp_tools": ["find_code"],
    "corpus_slot": "medium/representative_20_50",
    "backend": {"kind": "nornicdb", "version": "fixture-v1"},
    "latency": {"p50_ms": 120, "p95_ms": 700, "p99_ms": 760},
    "scope": {
      "declared_max_scope_size": "multi_repo_platform",
      "result_scope": "multi_repo_platform",
      "limit_enforced": true,
      "truncation_proof": "limit-plus-one",
      "truncation_invariant": "pass"
    },
    "artifact_handle": "capability-budget-code-search",
    "commit": "0123456789abcdef0123456789abcdef01234567",
    "freshness": {"measured_at": "2026-06-28T00:00:00Z", "expires_at": "2026-07-28T00:00:00Z"},
    "surface_parity": {"status": "pass"},
    "retry_count": 0,
    "dead_letter_count": 0,
    "status": "pass"
  }]
}`)

	var stdout, stderr bytes.Buffer
	if err := run([]string{"-mode", "budget-proof", "-specs", specsDir, "-budget-artifact", artifact}, &stdout, &stderr); err != nil {
		t.Fatalf("budget-proof failed: %v\nstdout:\n%s", err, stdout.String())
	}
	if !strings.Contains(stdout.String(), "capability budget proof verified") {
		t.Fatalf("budget-proof output missing confirmation:\n%s", stdout.String())
	}
}

func TestBudgetProofModeFailsOnMissingMeasurement(t *testing.T) {
	t.Parallel()

	specsDir := t.TempDir()
	writeTestFile(t, filepath.Join(specsDir, "capability-matrix.v1.yaml"), `
capabilities:
  - capability: code_search.exact_symbol
    tools: [find_code]
    profiles:
      production: {status: supported, max_truth_level: exact, required_runtime: deployed_services, p95_latency_ms: 800, max_scope_size: multi_repo_platform}
`)
	artifact := filepath.Join(t.TempDir(), "budget-proof.json")
	writeTestFile(t, artifact, `{
  "schema_version": "capability-budget-proof/v1",
  "status": "pass",
  "run": {
    "issue": 4062,
    "commit": "0123456789abcdef0123456789abcdef01234567",
    "backend": {"kind": "nornicdb", "version": "fixture-v1"}
  },
  "measurements": []
}`)

	var stdout, stderr bytes.Buffer
	if err := run([]string{"-mode", "budget-proof", "-specs", specsDir, "-budget-artifact", artifact}, &stdout, &stderr); err == nil {
		t.Fatal("budget-proof error = nil, want missing measurement failure")
	}
	if !strings.Contains(stdout.String(), "missing_measurement") {
		t.Fatalf("budget-proof output missing finding:\n%s", stdout.String())
	}
}

// cloneLiveSurfaces returns a deep copy of a live-surface set so a test can
// mutate one category without affecting the original.
func cloneLiveSurfaces(live capabilitycatalog.LiveSurfaces) capabilitycatalog.LiveSurfaces {
	out := capabilitycatalog.LiveSurfaces{
		Surfaces:           map[capabilitycatalog.SurfaceCategory][]string{},
		CollectorFactKinds: map[string][]string{},
	}
	for cat, names := range live.Surfaces {
		out.Surfaces[cat] = append([]string(nil), names...)
	}
	for name, factKinds := range live.CollectorFactKinds {
		out.CollectorFactKinds[name] = append([]string(nil), factKinds...)
	}
	return out
}

// TestSurfaceInventoryDriftAgainstRealCode is the surface drift gate: the
// committed surface inventory artifact must match a fresh build from live code
// and the real overlay, with zero reconciliation findings.
func TestSurfaceInventoryDriftAgainstRealCode(t *testing.T) {
	t.Parallel()
	server := newFullSurfaceSatellite(t)
	inv, findings, err := buildSurfaceInventory(repoSpecsDir(t), repoRootDir(t), server.Client(), server.URL, fullSurfaceStubToken)
	if err != nil {
		t.Fatalf("buildSurfaceInventory: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("surface findings present: %+v", findings)
	}
	payload, err := capabilitycatalog.MarshalSurfaceInventory(inv)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(payload, capabilitycatalog.RawSurfaceArtifact()) {
		t.Fatal("committed surface inventory artifact is stale; run: go run ./cmd/capability-inventory -mode generate")
	}
}

// TestEnumerateAPIRoutesListsMethodPathPairs pins the surface inventory's
// route source to the served satellite OpenAPI document: one sorted,
// deduplicated "METHOD /path" entry per operation, including the pinned read
// routes. The drift gate compares this set against the committed artifact;
// this test pins the wiring shape so a sourcing regression fails here first
// with a focused message.
func TestEnumerateAPIRoutesListsMethodPathPairs(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer "+specToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(probeStubOpenAPISpec))
	}))
	defer server.Close()
	routes, err := enumerateAPIRoutes(server.Client(), server.URL, specToken)
	if err != nil {
		t.Fatalf("enumerateAPIRoutes() error = %v", err)
	}
	if len(routes) == 0 {
		t.Fatal("enumerateAPIRoutes() returned zero routes, want the live set")
	}
	seen := make(map[string]struct{}, len(routes))
	previous := ""
	for _, route := range routes {
		method, path, ok := strings.Cut(route, " ")
		if !ok || method == "" || !strings.HasPrefix(path, "/") {
			t.Fatalf("route %q is not a METHOD /path pair", route)
		}
		if _, dup := seen[route]; dup {
			t.Fatalf("duplicate route %q", route)
		}
		seen[route] = struct{}{}
		if route < previous {
			t.Fatalf("routes not sorted: %q after %q", previous, route)
		}
		previous = route
	}
	for _, want := range []string{"GET /api/v0/repositories", "POST /api/v0/code/cypher"} {
		if _, ok := seen[want]; !ok {
			t.Fatalf("routes missing pinned probe surface %q", want)
		}
	}
}

func TestGoldenCorpusMockCommandsRemainFixtureOnly(t *testing.T) {
	t.Parallel()

	server := newFullSurfaceSatellite(t)
	inv, findings, err := buildSurfaceInventory(repoSpecsDir(t), repoRootDir(t), server.Client(), server.URL, fullSurfaceStubToken)
	if err != nil {
		t.Fatalf("buildSurfaceInventory: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("surface findings present: %+v", findings)
	}

	for _, name := range []string{"mock-openai-compatible", "mock-prometheus-mimir"} {
		var got capabilitycatalog.ReadinessLane
		for _, surface := range inv.Surfaces {
			if surface.Category == capabilitycatalog.SurfaceCommand && surface.Name == name {
				got = surface.Readiness
				break
			}
		}
		if got != capabilitycatalog.ReadinessFixtureOnly {
			t.Errorf("command %q readiness = %q, want %q", name, got, capabilitycatalog.ReadinessFixtureOnly)
		}
	}
}

func TestCollectorFactKindsCoversFactEmittingCollectors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		collector scope.CollectorKind
		factKinds []string
	}{
		{collector: scope.CollectorSBOMAttestation, factKinds: chain.SBOMAttestationFactKinds()},
		{collector: scope.CollectorSecurityAlert, factKinds: facts.SecurityAlertFactKinds()},
		{collector: scope.CollectorCICDRun, factKinds: facts.CICDRunFactKinds()},
		{collector: scope.CollectorScannerWorker, factKinds: facts.ScannerWorkerFactKinds()},
	}

	got := collectorFactKinds()
	for _, tt := range tests {
		t.Run(string(tt.collector), func(t *testing.T) {
			t.Parallel()
			gotKinds := got[string(tt.collector)]
			if strings.Join(gotKinds, "\x00") != strings.Join(tt.factKinds, "\x00") {
				t.Fatalf("collectorFactKinds()[%q] = %#v, want %#v", tt.collector, gotKinds, tt.factKinds)
			}
		})
	}
}

func TestEnumerateConsolePagesIncludesOnlyRoutedPages(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	pagesDir := filepath.Join(root, "apps", "console", "src", "pages")
	if err := os.MkdirAll(pagesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, "apps", "console", "src", "App.tsx"), `
		import { lazy, Suspense } from "react";
		import { Route, Routes } from "react-router";
		import { DashboardPage } from "./pages/DashboardPage";
		import { SurfaceInventoryPage } from "./pages/SurfaceInventoryPage";

		const WorkspacePage = lazy(() =>
			import("./pages/WorkspacePage").then((module) => ({ default: module.WorkspacePage }))
		);

		export function App(): React.JSX.Element {
			return (
				<Routes>
					<Route path="/dashboard" element={<DashboardPage />} />
					<Route path="/surface-inventory" element={<SurfaceInventoryPage />} />
					<Route
						path="/workspace/:entityKind/:entityId"
						element={
							<Suspense fallback={<h1>Loading workspace</h1>}>
								<WorkspacePage />
							</Suspense>
						}
					/>
				</Routes>
			);
		}
	`)
	writeTestFile(t, filepath.Join(pagesDir, "DashboardPage.tsx"), "export function DashboardPage(): React.JSX.Element { return <div />; }")
	writeTestFile(t, filepath.Join(pagesDir, "HomePage.tsx"), "export function HomePage(): React.JSX.Element { return <div />; }")
	writeTestFile(t, filepath.Join(pagesDir, "SurfaceInventoryPage.tsx"), "export function SurfaceInventoryPage(): React.JSX.Element { return <div />; }")
	writeTestFile(t, filepath.Join(pagesDir, "WorkspacePage.tsx"), "export function WorkspacePage(): React.JSX.Element { return <div />; }")

	pages, err := enumerateConsolePages(root)
	if err != nil {
		t.Fatalf("enumerateConsolePages: %v", err)
	}
	if got, want := strings.Join(pages, ","), "DashboardPage,SurfaceInventoryPage,WorkspacePage"; got != want {
		t.Fatalf("pages = %q, want %q", got, want)
	}
}

// TestEnumerateConsolePagesAcrossSplitRouter verifies that page imports and
// <Route> elements moved out of App.tsx into the extracted appRoutes.tsx table
// (done to honor the file-size limit) are still detected. Regression guard for
// the surface-inventory drift caused by splitting the console router.
func TestEnumerateConsolePagesAcrossSplitRouter(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	pagesDir := filepath.Join(root, "apps", "console", "src", "pages")
	if err := os.MkdirAll(pagesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// App.tsx keeps the login/shell page; the routes table lives in appRoutes.tsx.
	writeTestFile(t, filepath.Join(root, "apps", "console", "src", "App.tsx"), `
		import { LoginPage } from "./pages/LoginPage";
		export function App(): React.JSX.Element {
			return <Routes><Route path="/login" element={<LoginPage />} /></Routes>;
		}
	`)
	writeTestFile(t, filepath.Join(root, "apps", "console", "src", "appRoutes.tsx"), `
		import { DashboardPage } from "./pages/DashboardPage";
		import { SurfaceInventoryPage } from "./pages/SurfaceInventoryPage";
		export function AppRoutes(): React.JSX.Element {
			return (
				<Routes>
					<Route path="/dashboard" element={<DashboardPage />} />
					<Route path="/surface-inventory" element={<SurfaceInventoryPage />} />
				</Routes>
			);
		}
	`)
	writeTestFile(t, filepath.Join(pagesDir, "LoginPage.tsx"), "export function LoginPage(): React.JSX.Element { return <div />; }")
	writeTestFile(t, filepath.Join(pagesDir, "DashboardPage.tsx"), "export function DashboardPage(): React.JSX.Element { return <div />; }")
	writeTestFile(t, filepath.Join(pagesDir, "SurfaceInventoryPage.tsx"), "export function SurfaceInventoryPage(): React.JSX.Element { return <div />; }")

	pages, err := enumerateConsolePages(root)
	if err != nil {
		t.Fatalf("enumerateConsolePages: %v", err)
	}
	if got, want := strings.Join(pages, ","), "DashboardPage,LoginPage,SurfaceInventoryPage"; got != want {
		t.Fatalf("pages = %q, want %q", got, want)
	}
}

// TestEnumerateConsolePagesFromLazyPageTable verifies that a page whose lazy()
// declaration lives in the extracted appLazyPages.ts table, and whose <Route>
// lives in appRoutes.tsx, is still detected. Regression guard for #12804, where
// moving the lazy page table out of appRoutes.tsx (file-size limit) silently
// dropped fourteen routed pages from the surface inventory.
func TestEnumerateConsolePagesFromLazyPageTable(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	pagesDir := filepath.Join(root, "apps", "console", "src", "pages")
	if err := os.MkdirAll(pagesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, "apps", "console", "src", "appLazyPages.ts"), `
		import { lazy } from "react";
		export const ExplorerPage = lazy(() => import("./pages/ExplorerPage"));
		export const RepositoriesPage = lazy(() =>
			import("./pages/RepositoriesPage").then((m) => ({ default: m.RepositoriesPage })),
		);
		export const OrphanPage = lazy(() => import("./pages/OrphanPage"));
	`)
	writeTestFile(t, filepath.Join(root, "apps", "console", "src", "appRoutes.tsx"), `
		import { DashboardPage } from "./pages/DashboardPage";
		import { ExplorerPage, RepositoriesPage } from "./appLazyPages";
		export function AppRoutes(): React.JSX.Element {
			return (
				<Routes>
					<Route path="/dashboard" element={<DashboardPage />} />
					<Route path="/explorer" element={<Suspense fallback={null}><ExplorerPage /></Suspense>} />
					<Route path="/repositories" element={<Suspense fallback={null}><RepositoriesPage /></Suspense>} />
				</Routes>
			);
		}
	`)
	for _, name := range []string{"DashboardPage", "ExplorerPage", "RepositoriesPage", "OrphanPage"} {
		writeTestFile(t, filepath.Join(pagesDir, name+".tsx"), "export function "+name+"(): React.JSX.Element { return <div />; }")
	}

	pages, err := enumerateConsolePages(root)
	if err != nil {
		t.Fatalf("enumerateConsolePages: %v", err)
	}
	// OrphanPage is declared lazily but never routed, so it is not a surface.
	if got, want := strings.Join(pages, ","), "DashboardPage,ExplorerPage,RepositoriesPage"; got != want {
		t.Fatalf("pages = %q, want %q", got, want)
	}
}

// TestEnumerateConsolePagesNestedSubdirsAndRejectsTraversal verifies that both
// static and lazy imports under nested ./pages/<subdir>/<Name>Page paths are
// enumerated while parent-directory traversal ("..") imports are rejected even
// when a matching file exists outside pages/.
func TestEnumerateConsolePagesNestedSubdirsAndRejectsTraversal(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	srcDir := filepath.Join(root, "apps", "console", "src")
	pagesDir := filepath.Join(srcDir, "pages")
	for _, dir := range []string{
		filepath.Join(pagesDir, "home"),
		filepath.Join(pagesDir, "security"),
		filepath.Join(pagesDir, "ops", "deep"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, filepath.Join(srcDir, "appLazyPages.ts"), `
		import { lazy } from "react";
		export const SecurityCommandPage = lazy(() =>
			import("./pages/security/SecurityCommandPage").then((m) => ({
				default: m.SecurityCommandPage,
			})),
		);
		export const LazyEscapePage = lazy(() => import("./pages/../LazyEscapePage"));
	`)
	writeTestFile(t, filepath.Join(srcDir, "appRoutes.tsx"), `
		import { KnowledgeHomePage } from "./pages/home/KnowledgeHomePage";
		import { DeepNestedPage } from "./pages/ops/deep/DeepNestedPage";
		import { StaticEscapePage } from "./pages/../StaticEscapePage";
		import { SubEscapePage } from "./pages/home/../../SubEscapePage";
		import { SecurityCommandPage, LazyEscapePage } from "./appLazyPages";
		export function AppRoutes(): React.JSX.Element {
			return (
				<Routes>
					<Route path="/" element={<KnowledgeHomePage />} />
					<Route path="/security" element={<Suspense fallback={null}><SecurityCommandPage /></Suspense>} />
					<Route path="/deep" element={<DeepNestedPage />} />
					<Route path="/escape-static" element={<StaticEscapePage />} />
					<Route path="/escape-sub" element={<SubEscapePage />} />
					<Route path="/escape-lazy" element={<LazyEscapePage />} />
				</Routes>
			);
		}
	`)
	writeTestFile(t, filepath.Join(pagesDir, "home", "KnowledgeHomePage.tsx"), "export function KnowledgeHomePage(): React.JSX.Element { return <div />; }")
	writeTestFile(t, filepath.Join(pagesDir, "security", "SecurityCommandPage.tsx"), "export function SecurityCommandPage(): React.JSX.Element { return <div />; }")
	writeTestFile(t, filepath.Join(pagesDir, "ops", "deep", "DeepNestedPage.tsx"), "export function DeepNestedPage(): React.JSX.Element { return <div />; }")
	// Create real files at the traversal destinations to prove rejection comes
	// from path validation rather than a missing-file stat failure.
	writeTestFile(t, filepath.Join(srcDir, "StaticEscapePage.tsx"), "export function StaticEscapePage(): React.JSX.Element { return <div />; }")
	writeTestFile(t, filepath.Join(srcDir, "SubEscapePage.tsx"), "export function SubEscapePage(): React.JSX.Element { return <div />; }")
	writeTestFile(t, filepath.Join(srcDir, "LazyEscapePage.tsx"), "export function LazyEscapePage(): React.JSX.Element { return <div />; }")

	pages, err := enumerateConsolePages(root)
	if err != nil {
		t.Fatalf("enumerateConsolePages: %v", err)
	}
	if got, want := strings.Join(pages, ","), "DeepNestedPage,KnowledgeHomePage,SecurityCommandPage"; got != want {
		t.Fatalf("pages = %q, want %q", got, want)
	}
}

// TestSurfaceInventoryGateCatchesSilentDrift is the CI fixture required by
// #3145: a command/collector/API/MCP surface added or removed in code without
// regenerating the committed artifact must fail the gate. It exercises both the
// byte-freshness arm (a silently ADDED surface changes the artifact) and the
// reconciliation arm (a silently REMOVED surface leaves a stale overlay row).
func TestSurfaceInventoryGateCatchesSilentDrift(t *testing.T) {
	t.Parallel()
	root, specs := repoRootDir(t), repoSpecsDir(t)
	server := newFullSurfaceSatellite(t)
	live, err := liveSurfaces(root, server.Client(), server.URL, fullSurfaceStubToken)
	if err != nil {
		t.Fatalf("liveSurfaces: %v", err)
	}
	overlay, err := capabilitycatalog.LoadSurfaceOverlay(filepath.Join(specs, capabilitycatalog.SurfaceOverlayFileName))
	if err != nil {
		t.Fatalf("LoadSurfaceOverlay: %v", err)
	}

	// A silently added MCP tool must change the artifact away from committed.
	added := cloneLiveSurfaces(live)
	added.Surfaces[capabilitycatalog.SurfaceMCPTool] = append(added.Surfaces[capabilitycatalog.SurfaceMCPTool], "ghost_silently_added_tool")
	addedInv, _ := capabilitycatalog.BuildSurfaceInventory(added, overlay)
	addedPayload, err := capabilitycatalog.MarshalSurfaceInventory(addedInv)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(addedPayload, capabilitycatalog.RawSurfaceArtifact()) {
		t.Fatal("a silently added surface did not change the artifact: drift gate would miss it")
	}

	// A silently removed collector must leave a stale overlay finding. Drop a
	// collector that is known to have an overlay row so the assertion targets the
	// stale-overlay arm specifically (an unclassified-collector drop would be a
	// different, also-failing finding).
	const overlaidCollector = "aws"
	removed := cloneLiveSurfaces(live)
	collectors := removed.Surfaces[capabilitycatalog.SurfaceCollector]
	kept := make([]string, 0, len(collectors))
	found := false
	for _, name := range collectors {
		if name == overlaidCollector {
			found = true
			continue
		}
		kept = append(kept, name)
	}
	if !found {
		t.Fatalf("collector %q not in live set; update this test constant", overlaidCollector)
	}
	removed.Surfaces[capabilitycatalog.SurfaceCollector] = kept
	_, removedFindings := capabilitycatalog.BuildSurfaceInventory(removed, overlay)
	if !hasSurfaceFinding(removedFindings, capabilitycatalog.FindingStaleSurfaceOverlay, overlaidCollector) {
		t.Fatalf("removing collector %q produced no stale_surface_overlay finding: %+v", overlaidCollector, removedFindings)
	}
}

func hasSurfaceFinding(findings []capabilitycatalog.Finding, kind capabilitycatalog.FindingKind, subject string) bool {
	for _, f := range findings {
		if f.Kind == kind && f.Subject == subject {
			return true
		}
	}
	return false
}

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
