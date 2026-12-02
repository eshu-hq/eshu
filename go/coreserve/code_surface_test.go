// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

// codeV08Mounts is every v0.8.0 code mount seam with the route it must own:
// the cypher pair, the dead-code trio, the divergence trio, the graph
// quartet, the graph-scan quartet, the secrets single, the investigation
// pair, the relationships pair, the search pair, and the language-query
// single. Each mount closes over its zero Deps: a pure routing seam needs
// no store to register.
var codeV08Mounts = []struct {
	name  string
	path  string
	mount func(*http.ServeMux) error
}{
	{"MountCodeCypher", "/api/v0/code/cypher", func(mux *http.ServeMux) error {
		return coreserve.MountCodeCypher(mux, coreserve.CodeCypherDeps{})
	}},
	{"MountCodeVisualize", "/api/v0/code/visualize", func(mux *http.ServeMux) error {
		return coreserve.MountCodeVisualize(mux, coreserve.CodeCypherDeps{})
	}},
	{"MountCodeDeadCode", "/api/v0/code/dead-code", func(mux *http.ServeMux) error {
		return coreserve.MountCodeDeadCode(mux, coreserve.CodeDeadCodeDeps{})
	}},
	{"MountCodeDeadCodeCrossRepo", "/api/v0/code/dead-code/cross-repo", func(mux *http.ServeMux) error {
		return coreserve.MountCodeDeadCodeCrossRepo(mux, coreserve.CodeDeadCodeDeps{})
	}},
	{"MountCodeDeadCodeInvestigate", "/api/v0/code/dead-code/investigate", func(mux *http.ServeMux) error {
		return coreserve.MountCodeDeadCodeInvestigate(mux, coreserve.CodeDeadCodeDeps{})
	}},
	{"MountCodeDivergenceFindings", "/api/v0/code/divergence/findings", func(mux *http.ServeMux) error {
		return coreserve.MountCodeDivergenceFindings(mux, coreserve.CodeDivergenceDeps{})
	}},
	{"MountCodeDivergenceInvestigate", "/api/v0/code/divergence/investigate", func(mux *http.ServeMux) error {
		return coreserve.MountCodeDivergenceInvestigate(mux, coreserve.CodeDivergenceDeps{})
	}},
	{"MountCodeDivergenceReport", "/api/v0/code/divergence/report", func(mux *http.ServeMux) error {
		return coreserve.MountCodeDivergenceReport(mux, coreserve.CodeDivergenceDeps{})
	}},
	{"MountCodeCallChain", "/api/v0/code/call-chain", func(mux *http.ServeMux) error {
		return coreserve.MountCodeCallChain(mux, coreserve.CodeGraphDeps{})
	}},
	{"MountCodeCallChainCompare", "/api/v0/code/call-chain/compare", func(mux *http.ServeMux) error {
		return coreserve.MountCodeCallChainCompare(mux, coreserve.CodeGraphDeps{})
	}},
	{"MountCodeCallGraphMetrics", "/api/v0/code/call-graph/metrics", func(mux *http.ServeMux) error {
		return coreserve.MountCodeCallGraphMetrics(mux, coreserve.CodeGraphDeps{})
	}},
	{"MountCodeRouteCallers", "/api/v0/code/routes/callers", func(mux *http.ServeMux) error {
		return coreserve.MountCodeRouteCallers(mux, coreserve.CodeGraphDeps{})
	}},
	{"MountCodeBundles", "/api/v0/code/bundles", func(mux *http.ServeMux) error {
		return coreserve.MountCodeBundles(mux, coreserve.CodeGraphScanDeps{})
	}},
	{"MountCodeComplexity", "/api/v0/code/complexity", func(mux *http.ServeMux) error {
		return coreserve.MountCodeComplexity(mux, coreserve.CodeGraphScanDeps{})
	}},
	{"MountCodeQualityInspect", "/api/v0/code/quality/inspect", func(mux *http.ServeMux) error {
		return coreserve.MountCodeQualityInspect(mux, coreserve.CodeGraphScanDeps{})
	}},
	{"MountCodeImportsInvestigate", "/api/v0/code/imports/investigate", func(mux *http.ServeMux) error {
		return coreserve.MountCodeImportsInvestigate(mux, coreserve.CodeGraphScanDeps{})
	}},
	{"MountCodeHardcodedSecrets", "/api/v0/code/security/secrets/investigate", func(mux *http.ServeMux) error {
		return coreserve.MountCodeHardcodedSecrets(mux, coreserve.CodeHardcodedSecretsDeps{})
	}},
	{"MountCodeStructureInventory", "/api/v0/code/structure/inventory", func(mux *http.ServeMux) error {
		return coreserve.MountCodeStructureInventory(mux, coreserve.CodeInvestigationDeps{})
	}},
	{"MountCodeTopicInvestigation", "/api/v0/code/topics/investigate", func(mux *http.ServeMux) error {
		return coreserve.MountCodeTopicInvestigation(mux, coreserve.CodeInvestigationDeps{})
	}},
	{"MountCodeRelationships", "/api/v0/code/relationships", func(mux *http.ServeMux) error {
		return coreserve.MountCodeRelationships(mux, coreserve.CodeRelationshipsDeps{})
	}},
	{"MountCodeRelationshipStory", "/api/v0/code/relationships/story", func(mux *http.ServeMux) error {
		return coreserve.MountCodeRelationshipStory(mux, coreserve.CodeRelationshipsDeps{})
	}},
	{"MountCodeSearch", "/api/v0/code/search", func(mux *http.ServeMux) error {
		return coreserve.MountCodeSearch(mux, coreserve.CodeSearchDeps{})
	}},
	{"MountCodeSymbolSearch", "/api/v0/code/symbols/search", func(mux *http.ServeMux) error {
		return coreserve.MountCodeSymbolSearch(mux, coreserve.CodeSearchDeps{})
	}},
	{"MountLanguageQuery", "/api/v0/code/language-query", func(mux *http.ServeMux) error {
		return coreserve.MountLanguageQuery(mux, coreserve.LanguageQueryDeps{})
	}},
}

// codeV08ForeignPaths holds routes from other families: no single mount may
// serve them, so a POST to each must stay 404 on a one-mount mux.
var codeV08ForeignPaths = []string{
	"/api/v0/code/cypher",
	"/api/v0/code/search",
	"/api/v0/code/relationships",
	"/api/v0/code/flow/cfg-summary",
	"/api/v0/code/language-query",
}

// TestCodeV08MountsNilMux proves a nil mux is a mount error for each v0.8.0
// mount, mirroring the code-flow nil-mux contract through the exported
// surface only.
func TestCodeV08MountsNilMux(t *testing.T) {
	for _, tc := range codeV08Mounts {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.mount(nil); err == nil {
				t.Fatalf("%s(nil) = nil; want a non-nil error", tc.name)
			}
		})
	}
}

// TestCodeV08MountsRegisterOnlyTheirRoute proves each v0.8.0 mount
// registers exactly its own route through the exported surface only: a
// wrong-method request to the owned path answers 405 (the pattern is
// registered, and no handler runs), while foreign routes stay 404.
func TestCodeV08MountsRegisterOnlyTheirRoute(t *testing.T) {
	for _, tc := range codeV08Mounts {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			if err := tc.mount(mux); err != nil {
				t.Fatalf("mount: %v", err)
			}
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("GET %s = %d; want 405 (own route registered)", tc.path, rec.Code)
			}
			for _, foreign := range codeV08ForeignPaths {
				if foreign == tc.path {
					continue
				}
				freq := httptest.NewRequest(http.MethodPost, foreign, nil)
				frec := httptest.NewRecorder()
				mux.ServeHTTP(frec, freq)
				if frec.Code != http.StatusNotFound {
					t.Errorf("POST %s = %d; want 404 (foreign route unregistered)", foreign, frec.Code)
				}
			}
		})
	}
}
