// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codequery

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

// Graph-scan mount seam tests (for eshu-hq/eshu-api#371, #375, #387, #389;
// Refs eshu#9669): CodeGraphScanDeps plus MountCodeBundles,
// MountCodeComplexity, MountCodeQualityInspect, and
// MountCodeImportsInvestigate must be pure routing seams over the shared
// CodeHandler, one route each.

const (
	scanBundlesBody    = `{"query":"react"}`
	scanComplexityBody = `{"repo_id":"repo-1","limit":2}`
	scanQualityBody    = `{"check":"function_length","repo_id":"repo-payments","min_lines":20,"limit":2}`
	scanImportsBody    = `{"query_type":"imports_by_file","repo_id":"repo-1","source_file":"src/module_a.py","limit":1}`
)

func mountScanBundlesOnly(t *testing.T, deps CodeGraphScanDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeBundles(mux, deps); err != nil {
		t.Fatalf("MountCodeBundles() error = %v", err)
	}
	return mux
}

func mountScanComplexityOnly(t *testing.T, deps CodeGraphScanDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeComplexity(mux, deps); err != nil {
		t.Fatalf("MountCodeComplexity() error = %v", err)
	}
	return mux
}

func mountScanQualityOnly(t *testing.T, deps CodeGraphScanDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeQualityInspect(mux, deps); err != nil {
		t.Fatalf("MountCodeQualityInspect() error = %v", err)
	}
	return mux
}

func mountScanImportsOnly(t *testing.T, deps CodeGraphScanDeps) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if err := MountCodeImportsInvestigate(mux, deps); err != nil {
		t.Fatalf("MountCodeImportsInvestigate() error = %v", err)
	}
	return mux
}

// scanBundlesAnchor is the catalog page the bundles seam tests serve: one
// package identity with a version count, so the seam proves a 200 page.
func scanBundlesAnchor() []map[string]any {
	return []map[string]any{
		{"package_id": "pkg-react", "name": "react", "ecosystem": "npm", "registry": "npmjs", "namespace": "", "purl": "pkg:npm/react"},
	}
}

// scanBundlesCounts is the version-count page for the anchor above.
func scanBundlesCounts() []map[string]any {
	return []map[string]any{
		{"package_id": "pkg-react", "version_count": int64(3)},
	}
}

// scanComplexityRows is the ranked complexity page the complexity seam
// tests serve: three rows so a limit-2 request truncates.
func scanComplexityRows() []map[string]any {
	return []map[string]any{
		{"id": "function:one", "name": "one", "labels": []any{"Function"}, "complexity": int64(13)},
		{"id": "function:two", "name": "two", "labels": []any{"Function"}, "complexity": int64(11)},
		{"id": "function:three", "name": "three", "labels": []any{"Function"}, "complexity": int64(9)},
	}
}

// scanComplexityReader serves the ranked complexity page for any graph
// read; the canonical "repo-1" selector short-circuits before the graph.
func scanComplexityReader() fakeGraphReader {
	return fakeGraphReader{
		run: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
			return scanComplexityRows(), nil
		},
	}
}

// scanQualityRows is the refactoring-candidate page the quality seam tests
// serve through the quality leaf.
func scanQualityRows() []map[string]any {
	return []map[string]any{
		{
			"entity_id": "function:checkout", "name": "checkout",
			"labels": []any{"Function"}, "file_path": "src/payments.ts",
			"repo_id": "repo-payments", "repo_name": "payments-service",
			"language": "typescript", "start_line": int64(10), "end_line": int64(42),
			"line_count": int64(33), "argument_count": int64(2), "complexity": int64(8),
		},
		{
			"entity_id": "function:refund", "name": "refund",
			"labels": []any{"Function"}, "file_path": "src/refunds.ts",
			"repo_id": "repo-payments", "repo_name": "payments-service",
			"language": "typescript", "start_line": int64(5), "end_line": int64(28),
			"line_count": int64(24), "argument_count": int64(1), "complexity": int64(4),
		},
	}
}

// scanQualityReader serves the quality page for any graph read.
func scanQualityReader() fakeGraphReader {
	return fakeGraphReader{
		run: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
			return scanQualityRows(), nil
		},
	}
}

// scanImportsRows is the bounded imports-by-file page the imports seam
// tests serve through the imports leaf dispatch.
func scanImportsRows() []map[string]any {
	return []map[string]any{
		{
			"repo_id": "repo-1", "source_file": "src/module_a.py",
			"source_name": "module_a.py", "language": "python",
			"target_module": "requests", "imported_name": "Session",
			"alias": "http", "line_number": 3,
		},
		{
			"repo_id": "repo-1", "source_file": "src/module_a.py",
			"source_name": "module_a.py", "language": "python",
			"target_module": "urllib", "line_number": 5,
		},
	}
}

// scanImportsReader serves the imports page for any graph read.
func scanImportsReader() fakeGraphReader {
	return fakeGraphReader{
		run: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
			return scanImportsRows(), nil
		},
	}
}

// scanRouteCase is one graph-scan seam under test: its mount, path, body,
// and 200-capable deps.
type scanRouteCase struct {
	name  string
	path  string
	body  string
	mount func(t *testing.T, deps CodeGraphScanDeps) *http.ServeMux
	deps  func() CodeGraphScanDeps
}

// scanRouteCases covers all four graph-scan seams with fakes that serve
// 200, so the registers-only, empty-profile, and passthrough tests below
// share one table.
func scanRouteCases() []scanRouteCase {
	return []scanRouteCase{
		{
			name: "bundles", path: "/api/v0/code/bundles", body: scanBundlesBody,
			mount: mountScanBundlesOnly,
			deps: func() CodeGraphScanDeps {
				var calls []bundlesCall
				return CodeGraphScanDeps{
					Neo4j:   bundlesFake(scanBundlesAnchor(), scanBundlesCounts(), &calls),
					Profile: ProfileLocalAuthoritative,
				}
			},
		},
		{
			name: "complexity", path: "/api/v0/code/complexity", body: scanComplexityBody,
			mount: mountScanComplexityOnly,
			deps: func() CodeGraphScanDeps {
				return CodeGraphScanDeps{Neo4j: scanComplexityReader(), Profile: ProfileLocalAuthoritative}
			},
		},
		{
			name: "quality", path: "/api/v0/code/quality/inspect", body: scanQualityBody,
			mount: mountScanQualityOnly,
			deps: func() CodeGraphScanDeps {
				return CodeGraphScanDeps{Neo4j: scanQualityReader(), Profile: ProfileLocalAuthoritative}
			},
		},
		{
			name: "imports", path: "/api/v0/code/imports/investigate", body: scanImportsBody,
			mount: mountScanImportsOnly,
			deps: func() CodeGraphScanDeps {
				return CodeGraphScanDeps{Neo4j: scanImportsReader(), Profile: ProfileLocalAuthoritative}
			},
		},
	}
}

// scanRoutePaths returns the four graph-scan route paths in table order.
func scanRoutePaths(cases []scanRouteCase) []string {
	paths := make([]string, 0, len(cases))
	for _, tc := range cases {
		paths = append(paths, tc.path)
	}
	return paths
}

// TestMountCodeScanRegistersOnlyItsRoute proves each seam mounts exactly
// one route: its own path serves 200 while the other three graph-scan
// routes stay unregistered (404) on the same mux.
func TestMountCodeScanRegistersOnlyItsRoute(t *testing.T) {
	t.Parallel()

	for _, tc := range scanRouteCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			mux := tc.mount(t, tc.deps())
			rec := serveMountedRequest(t, mux, tc.path, tc.body, querycontract.EnvelopeMIMEType)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s status = %d, want 200; body = %s", tc.path, rec.Code, rec.Body.String())
			}

			for _, other := range scanRoutePaths(scanRouteCases()) {
				if other == tc.path {
					continue
				}
				otherRec := serveMountedRequest(t, mux, other, tc.body, querycontract.EnvelopeMIMEType)
				if otherRec.Code != http.StatusNotFound {
					t.Errorf("%s status = %d, want 404 (seam must not register it); body = %s", other, otherRec.Code, otherRec.Body.String())
				}
			}
		})
	}
}

// TestMountCodeScanNilMuxRegistersNothing proves a nil mux is a mount
// error for all four seams, so callers cannot silently run with no route
// registered.
func TestMountCodeScanNilMuxRegistersNothing(t *testing.T) {
	t.Parallel()

	deps := CodeGraphScanDeps{Neo4j: scanComplexityReader(), Profile: ProfileLocalAuthoritative}
	if err := MountCodeBundles(nil, deps); err == nil {
		t.Error("MountCodeBundles(nil, _) = nil, want a non-nil error")
	}
	if err := MountCodeComplexity(nil, deps); err == nil {
		t.Error("MountCodeComplexity(nil, _) = nil, want a non-nil error")
	}
	if err := MountCodeQualityInspect(nil, deps); err == nil {
		t.Error("MountCodeQualityInspect(nil, _) = nil, want a non-nil error")
	}
	if err := MountCodeImportsInvestigate(nil, deps); err == nil {
		t.Error("MountCodeImportsInvestigate(nil, _) = nil, want a non-nil error")
	}
}

// TestMountCodeScanEmptyProfileServes200Not501 proves all four mounts
// default an empty Profile to production: each request serves 200 with a
// production truth profile instead of failing the profile gate.
func TestMountCodeScanEmptyProfileServes200Not501(t *testing.T) {
	t.Parallel()

	for _, tc := range scanRouteCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			deps := tc.deps()
			deps.Profile = ""
			mux := tc.mount(t, deps)
			rec := serveMountedRequest(t, mux, tc.path, tc.body, querycontract.EnvelopeMIMEType)
			if rec.Code != http.StatusOK {
				t.Fatalf("empty-profile %s status = %d, want 200; body = %s", tc.path, rec.Code, rec.Body.String())
			}
			env := decodeInvestigationEnvelope(t, rec)
			if env.Truth == nil || env.Truth.Profile != ProfileProduction {
				t.Errorf("empty-profile %s truth profile = %#v, want %q", tc.path, env.Truth, ProfileProduction)
			}
		})
	}
}

// TestMountCodeScanNonEmptyProfilePassesThrough proves the mounts leave a
// non-empty Profile alone: an unregistered profile name reaches the
// handler untouched (byte-identical to a direct CodeHandler.Mount with the
// same profile) and is NOT defaulted to production.
func TestMountCodeScanNonEmptyProfilePassesThrough(t *testing.T) {
	t.Parallel()

	const unknown = QueryProfile("staging-unregistered")

	for _, tc := range scanRouteCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			wantDeps := tc.deps()
			wantDeps.Profile = unknown
			wantMux := http.NewServeMux()
			(&CodeHandler{Neo4j: wantDeps.Neo4j, Content: wantDeps.Content, Profile: unknown}).Mount(wantMux)
			want := serveMountedRequest(t, wantMux, tc.path, tc.body, querycontract.EnvelopeMIMEType)

			gotDeps := tc.deps()
			gotDeps.Profile = unknown
			gotMux := tc.mount(t, gotDeps)
			got := serveMountedRequest(t, gotMux, tc.path, tc.body, querycontract.EnvelopeMIMEType)

			if got.Code != want.Code || got.Body.String() != want.Body.String() {
				t.Errorf("unknown-profile %s differs from direct: status %d vs %d; seam body = %s",
					tc.path, got.Code, want.Code, got.Body.String())
			}
		})
	}
}

// scanAliasComplexityReader serves the complexity page for the list read
// and resolves the non-canonical "payments" selector through the graph,
// recording the repo_id the list read actually bound.
func scanAliasComplexityReader(lastRepoID *string) fakeGraphReader {
	return fakeGraphReader{
		run: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "MATCH (r:Repository)") {
				return []map[string]any{{"id": "repository:r_payments", "name": "payments", "match_basis": "name"}}, nil
			}
			*lastRepoID = querycontract.StringVal(params, "repo_id")
			return scanComplexityRows(), nil
		},
	}
}

// TestMountCodeScanForwardsGraphAndContentReaders pins the reader
// forwarding the parity legs cannot see: most parity legs wire Neo4j and
// Content nil on both sides, and the canonical "repo-1" selector
// short-circuits before touching either reader, so dropping Neo4j or
// Content from a mount's CodeHandler construction would stay green. The
// graph leg sends the non-canonical "payments" alias through the graph
// reader only (Content nil) and the content leg resolves it through the
// content reader only; dropping the matching forwarded field turns its
// leg from 200 into a selector failure, and the recorded list filter
// proves the alias actually resolved.
func TestMountCodeScanForwardsGraphAndContentReaders(t *testing.T) {
	t.Parallel()

	const aliasBody = `{"repo_id":"payments","limit":2}`

	t.Run("graph", func(t *testing.T) {
		t.Parallel()

		var lastRepoID string
		mux := mountScanComplexityOnly(t, CodeGraphScanDeps{
			Neo4j:   scanAliasComplexityReader(&lastRepoID),
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/complexity", aliasBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("graph-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if lastRepoID != "repository:r_payments" {
			t.Fatalf("graph-leg list filter repo = %q, want %q (alias must resolve through the forwarded graph reader)", lastRepoID, "repository:r_payments")
		}
	})

	t.Run("content", func(t *testing.T) {
		t.Parallel()

		var lastRepoID string
		tracking := fakeGraphReader{
			run: func(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
				lastRepoID = querycontract.StringVal(params, "repo_id")
				return scanComplexityRows(), nil
			},
		}
		mux := mountScanComplexityOnly(t, CodeGraphScanDeps{
			Neo4j: tracking,
			Content: content.FakePortContentStore{
				Repositories: []querycontract.RepositoryCatalogEntry{
					{ID: "repository:r_payments", Name: "payments", RepoSlug: "acme/payments", LocalPath: "/src/payments"},
				},
			},
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/complexity", aliasBody, querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("content-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if lastRepoID != "repository:r_payments" {
			t.Fatalf("content-leg list filter repo = %q, want %q (alias must resolve through the forwarded content reader)", lastRepoID, "repository:r_payments")
		}
	})

	// The quality and imports routes run the same selector, so their
	// mounts must forward Content too: each leg resolves the
	// non-canonical "payments" alias through the content catalog alone
	// (the graph fake serves only domain rows, never a selector row),
	// so a dropped Content field turns the leg into a selector failure
	// instead of the asserted 200.
	scanCatalog := func() content.FakePortContentStore {
		return content.FakePortContentStore{
			Repositories: []querycontract.RepositoryCatalogEntry{
				{ID: "repository:r_payments", Name: "payments", RepoSlug: "acme/payments", LocalPath: "/src/payments"},
			},
		}
	}

	t.Run("quality-content", func(t *testing.T) {
		t.Parallel()

		var lastRepoID string
		tracking := fakeGraphReader{
			run: func(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
				if repoID := querycontract.StringVal(params, "repo_id"); repoID != "" {
					lastRepoID = repoID
				}
				return scanQualityRows(), nil
			},
		}
		mux := mountScanQualityOnly(t, CodeGraphScanDeps{
			Neo4j:   tracking,
			Content: scanCatalog(),
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/quality/inspect",
			`{"check":"function_length","repo_id":"payments","min_lines":20,"limit":2}`,
			querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("quality content-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if lastRepoID != "repository:r_payments" {
			t.Fatalf("quality content-leg repo_id = %q, want %q (alias must resolve through the forwarded content reader)", lastRepoID, "repository:r_payments")
		}
	})

	t.Run("imports-content", func(t *testing.T) {
		t.Parallel()

		imports := fakeGraphReader{
			run: func(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
				return []map[string]any{{
					"repo_id": "repository:r_payments", "source_file": "src/module_a.py",
					"source_name": "module_a.py", "language": "python",
					"target_module": "requests", "imported_name": "Session",
					"alias": "http", "line_number": 3,
				}}, nil
			},
		}
		mux := mountScanImportsOnly(t, CodeGraphScanDeps{
			Neo4j:   imports,
			Content: scanCatalog(),
			Profile: ProfileLocalAuthoritative,
		})

		rec := serveMountedRequest(t, mux, "/api/v0/code/imports/investigate",
			`{"query_type":"imports_by_file","repo_id":"payments","source_file":"src/module_a.py","limit":1}`,
			querycontract.EnvelopeMIMEType)
		if rec.Code != http.StatusOK {
			t.Fatalf("imports content-leg status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "requests") {
			t.Fatalf("imports content-leg body = %s, want the seeded dependency row (alias must resolve through the forwarded content reader)", rec.Body.String())
		}
	})
}
