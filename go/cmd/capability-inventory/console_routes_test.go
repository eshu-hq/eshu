// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// consoleFixturePages are the page components every router fixture imports.
var consoleFixturePages = []string{"AlphaPage", "BetaPage", "LoadingPage"}

// enumerateRouterFixture writes a console tree whose appRoutes.tsx is the
// given route table plus an import of every fixture page, and returns the
// enumerated pages joined by commas.
func enumerateRouterFixture(t *testing.T, routes string) (string, error) {
	t.Helper()
	root := t.TempDir()
	src := filepath.Join(root, "apps", "console", "src")
	if err := os.MkdirAll(filepath.Join(src, "pages"), 0o755); err != nil {
		t.Fatal(err)
	}
	var router strings.Builder
	for _, name := range consoleFixturePages {
		router.WriteString("import { " + name + ` } from "./pages/` + name + "\";\n")
		writeTestFile(t, filepath.Join(src, "pages", name+".tsx"), "export {};")
	}
	router.WriteString(routes)
	writeTestFile(t, filepath.Join(src, "appRoutes.tsx"), router.String())
	pages, err := enumerateConsolePages(root)
	return strings.Join(pages, ","), err
}

func TestEnumerateConsolePagesReadsTheWholeRouteOpeningTag(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		routes string
		want   string
	}{
		{
			name: "self-closing intrinsic element in fallback",
			routes: `<Routes>
				<Route path="/" element={<Suspense fallback={<span data-page-loading="" hidden />}><AlphaPage /></Suspense>} />
			</Routes>`,
			want: "AlphaPage",
		},
		{
			name: "multi-line self-closing component in fallback",
			routes: `<Routes>
				<Route
					path="/a"
					element={
						<Suspense
							fallback={
								<PageLoading
									title="Loading"
									message="Loading live data."
								/>
							}
						>
							<AlphaPage client={client} onFind={(q) => open(q)} />
						</Suspense>
					}
				/>
			</Routes>`,
			want: "AlphaPage",
		},
		{
			name:   "self-closing element in a prop before element",
			routes: `<Route path="/a" errorElement={<br />} element={<AlphaPage />} />`,
			want:   "AlphaPage",
		},
		{
			name:   "closing brace in a nested attribute string",
			routes: `<Route path="/a" element={<Suspense fallback={<Spinner title="}" />}><AlphaPage /></Suspense>} />`,
			want:   "AlphaPage",
		},
		{
			name:   "opening brace in a string expression",
			routes: `<Route path="/a" element={<Suspense fallback={ready ? "{" : '}'}><AlphaPage /></Suspense>} />`,
			want:   "AlphaPage",
		},
		{
			name:   "apostrophe in JSX text",
			routes: `<Route path="/a" element={<Suspense fallback={<p>Can't load yet</p>}><AlphaPage /></Suspense>} />`,
			want:   "AlphaPage",
		},
		{
			name: "braces in comments inside an element",
			routes: `<Route
				path="/a"
				element={
					// closes } early
					<Suspense>
						{/* it's } not code */}
						<hr />
						<AlphaPage />
					</Suspense>
				}
			/>`,
			want: "AlphaPage",
		},
		{
			name: "splat path is not a comment opener",
			routes: `<Route path="/files/*" element={<AlphaPage />} />
				<Route path="/b" element={<BetaPage />} /> {/* trailing */}`,
			want: "AlphaPage,BetaPage",
		},
		{
			name: "child routes under a parent route",
			routes: `<Routes>
				<Route path="/a" element={<AlphaPage />}>
					<Route path="b" element={<BetaPage />} />
				</Route>
			</Routes>`,
			want: "AlphaPage,BetaPage",
		},
		{
			name: "page rendered outside any Route element",
			routes: `<Routes><Route path="/a" element={<AlphaPage />}></Route></Routes>
				<LoadingPage />`,
			want: "AlphaPage",
		},
		{
			name: "component whose name only starts with Route",
			routes: `<RouteBoundary fallback={<LoadingPage />}>
				<Routes><Route path="/a" element={<AlphaPage />} /></Routes>
			</RouteBoundary>`,
			want: "AlphaPage",
		},
		{
			name:   "redirect route names no page",
			routes: `<Route path="*" element={<Navigate to="/" replace />} /><LoadingPage />`,
			want:   "",
		},
		{
			name: "commented-out routes are not routed pages",
			routes: `// <Route path="/line" element={<LoadingPage />} />
				{/* <Route path="/jsx" element={<LoadingPage />} /> */}
				/* <Route path="/block" element={<LoadingPage />} /> */
				<Route path="/a" element={<AlphaPage />} />`,
			want: "AlphaPage",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := enumerateRouterFixture(t, tt.routes)
			if err != nil {
				t.Fatalf("enumerateConsolePages: %v", err)
			}
			if got != tt.want {
				t.Fatalf("pages = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestEnumerateConsolePagesRejectsUnreadableRouteTag keeps a route the scanner
// cannot delimit from silently dropping out of the inventory.
func TestEnumerateConsolePagesRejectsUnreadableRouteTag(t *testing.T) {
	t.Parallel()
	for name, routes := range map[string]string{
		"unterminated tag":        `<Route path="/a" element={<AlphaPage />}`,
		"unmatched closing brace": `<Route path="/a" } element={<AlphaPage />} />`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := enumerateRouterFixture(t, routes)
			if err == nil {
				t.Fatalf("pages = %q, want an error", got)
			}
			if !strings.Contains(err.Error(), "appRoutes.tsx") {
				t.Fatalf("error %q does not name the router file", err)
			}
		})
	}
}

// TestConsoleRouteOpeningTagsReportsTheSourceLine keeps the reported line
// pointing at the real file when multi-line comments precede the broken tag.
func TestConsoleRouteOpeningTagsReportsTheSourceLine(t *testing.T) {
	t.Parallel()
	_, err := consoleRouteOpeningTags("/*\n one\n two\n*/\n{/*\n three\n*/}\n<Route path=\"/a\"\n")
	if err == nil || !strings.Contains(err.Error(), "line 8:") {
		t.Fatalf("error = %v, want one naming line 8", err)
	}
}
