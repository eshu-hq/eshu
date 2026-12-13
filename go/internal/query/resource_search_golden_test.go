// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// infraSearchLegacyCase is one request shape whose graph statements the #7245
// read cutover must leave byte for byte unchanged whenever the full-text path
// is not selected.
type infraSearchLegacyCase struct {
	name    string
	backend querycontract.GraphBackend
	scoped  bool
	body    string
}

// infraSearchLegacyCases covers every dispatch of searchResources: unscoped
// and scoped (both dialects), free text, the "::" equality branch, the
// structured (empty-query) search, a category plus filter set, and the ArgoCD
// category-only read.
func infraSearchLegacyCases() []infraSearchLegacyCase {
	bodies := map[string]string{
		"free_text":      `{"query":"aws_iam_role"}`,
		"equality":       `{"query":"arn:aws:sns::123:topic"}`,
		"structured":     `{"kind":"aws_iam_role","environment":"qa"}`,
		"category_kind":  `{"query":"svc-1","category":"terraform","kind":"aws_iam_role","provider":"aws","resource_service":"iam","resource_category":"identity","limit":16}`,
		"argocd_only":    `{"category":"argocd"}`,
		"cloud_category": `{"query":"svc","category":"cloud"}`,
	}
	names := make([]string, 0, len(bodies))
	for name := range bodies {
		names = append(names, name)
	}
	sort.Strings(names)
	var cases []infraSearchLegacyCase
	for _, backend := range []querycontract.GraphBackend{querycontract.GraphBackendNeo4j, querycontract.GraphBackendNornicDB} {
		for _, scoped := range []bool{false, true} {
			scope := "unscoped"
			if scoped {
				scope = "scoped"
			}
			for _, name := range names {
				cases = append(cases, infraSearchLegacyCase{
					name:    string(backend) + "/" + scope + "/" + name,
					backend: backend,
					scoped:  scoped,
					body:    bodies[name],
				})
			}
		}
	}
	return cases
}

// infraSearchLegacyDigests pins the statements and params of every legacy
// search shape, computed from origin/main e0e7f03f9 before the #7245 read
// cutover. Re-pinned for #12742: search statements now project
// `coalesce(n.id, n.uid, ”)` as `id` and order deterministically by
// `ORDER BY name, id` so offset pages never skip or duplicate ties; ArgoCD
// category-only statements already carried a deterministic tie-breaker and are
// unchanged. A change here is a wire change to the legacy search and needs its
// own review.
var infraSearchLegacyDigests = map[string]string{
	"neo4j/unscoped/argocd_only":       "e748810b0efd23fc1f7baaa5ea219bc3298463e981bf4faa747ee6722cb0710b",
	"neo4j/unscoped/category_kind":     "8b4a122c4fc9c52b48d0c58ea464acb95788d25360df4459ad618060b6055fe2",
	"neo4j/unscoped/cloud_category":    "e51919437b741f0574992774c05ffb2b556e92248764cf4286555ec691958b62",
	"neo4j/unscoped/equality":          "10f70534f9bd4daaa2c777206e30cb40f8b5e50df64a1584af70c3fa2c0ef13e",
	"neo4j/unscoped/free_text":         "7fa044a3c7d726f8c6d21e84f43c138ec11287525c887784d70a2756cae14929",
	"neo4j/unscoped/structured":        "ee34e8e24bdbc536655547c858cb2eb165e260eef7e677518e24723dee727318",
	"neo4j/scoped/argocd_only":         "5452dc9ee860bc94f3071c9c1e3a927c8aabae7706327060f22244f6a770ea6a",
	"neo4j/scoped/category_kind":       "90cb77ea070065cd87174e6a97e7c9f8e5424ffd8f7f8c7b2a5e52b5c24932a0",
	"neo4j/scoped/cloud_category":      "589a6721a46f191cf8d3ab39a4c5b2b178b24a4b019e174d3d326d43dd817bec",
	"neo4j/scoped/equality":            "7a5c49255566f1358ed987de4d8a7ae42a6f973eda6ca8c658d435a5f19519e1",
	"neo4j/scoped/free_text":           "e3d7aa045cc634d9ee3644a5a930a873193cc2bcccaa6355782145259eada4fe",
	"neo4j/scoped/structured":          "694094b2137eec73f4ec2f448f1a858570fdbd3e6f6babe3e0e1f2e61da0c83f",
	"nornicdb/unscoped/argocd_only":    "e748810b0efd23fc1f7baaa5ea219bc3298463e981bf4faa747ee6722cb0710b",
	"nornicdb/unscoped/category_kind":  "8b4a122c4fc9c52b48d0c58ea464acb95788d25360df4459ad618060b6055fe2",
	"nornicdb/unscoped/cloud_category": "e51919437b741f0574992774c05ffb2b556e92248764cf4286555ec691958b62",
	"nornicdb/unscoped/equality":       "10f70534f9bd4daaa2c777206e30cb40f8b5e50df64a1584af70c3fa2c0ef13e",
	"nornicdb/unscoped/free_text":      "7fa044a3c7d726f8c6d21e84f43c138ec11287525c887784d70a2756cae14929",
	"nornicdb/unscoped/structured":     "ee34e8e24bdbc536655547c858cb2eb165e260eef7e677518e24723dee727318",
	"nornicdb/scoped/argocd_only":      "18203f66ff98a41457a971668f56cff6a8e350dedb77fa6a85b479584f5c5202",
	"nornicdb/scoped/category_kind":    "702d93b7ef7494961adf3f959249b149be354ecd6ab04829efcf5b210c13d211",
	"nornicdb/scoped/cloud_category":   "fdac0f9956b7f06b8bdc47f026863721d0ff6227cac1da240debb0df069a2f64",
	"nornicdb/scoped/equality":         "32dcff7bb494706a52c62a03c1805eb39faa0dcf134757573a18fb8b4dcef8d6",
	"nornicdb/scoped/free_text":        "e5059979957e97dd0eb3eb43bbaa35adb51541b71b58b2e756fc3f1c2a58783b",
	"nornicdb/scoped/structured":       "3d465b8e28c6e15820db5b128eb5d2efe948f164538f51961e078ac9adf9f54f",
}

// serveInfraSearchLegacy drives one legacy case through the real mounted
// handler, letting the caller configure the handler before the request, and
// returns every graph statement the request issued.
func serveInfraSearchLegacy(t *testing.T, c infraSearchLegacyCase, configure func(*InfraHandler)) []recordedInfraCall {
	t.Helper()
	graph := &dialectRecordingGraph{}
	handler := &InfraHandler{GraphBackend: c.backend, Neo4j: graph}
	if configure != nil {
		configure(handler)
	}
	var auth *AuthContext
	if c.scoped {
		a := dialectGrants()[0].auth()
		auth = &a
	}
	serveInfraSearchRequest(t, handler, auth, c.body)
	return graph.calls
}

// serveInfraSearchRequest sends one search body through handler's mounted
// route, under auth when it is not nil, and fails the test on a non-200.
func serveInfraSearchRequest(t *testing.T, handler *InfraHandler, auth *AuthContext, body string) {
	t.Helper()
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodPost, infraSearchPath, strings.NewReader(body))
	if auth != nil {
		req = req.WithContext(ContextWithAuthContext(req.Context(), *auth))
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("%.80s: status %d body %.300s", body, rec.Code, rec.Body.String())
	}
}

func TestInfraSearchLegacyStatementsByteIdentical(t *testing.T) {
	t.Parallel()
	for _, c := range infraSearchLegacyCases() {
		got := statementDigest(t, serveInfraSearchLegacy(t, c, nil))
		want, ok := infraSearchLegacyDigests[c.name]
		if !ok {
			t.Errorf("no golden for %s: %q", c.name, got)
			continue
		}
		if got != want {
			t.Errorf("%s digest = %s, want %s", c.name, got, want)
		}
	}
}
