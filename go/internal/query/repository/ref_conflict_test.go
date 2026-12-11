// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/repository"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/content"
)

// refConflictHandler serves the tree fixture, indexed at abc123, with refs as
// the captured source refs.
func refConflictHandler(refs ...repository.RepositoryRef) *Handler {
	return &Handler{
		Content: content.FakePortContentStore{
			Repositories:   []querycontract.RepositoryCatalogEntry{testutil.RepositoryStatsCatalogEntry()},
			RepoFiles:      repositoryTreeFixtureFiles(),
			RepositoryRefs: refs,
		},
	}
}

// refConflictAheadRefs is the re-index window: the default branch head moved
// to def456 while the content store still holds the abc123 snapshot.
func refConflictAheadRefs() []repository.RepositoryRef {
	return []repository.RepositoryRef{
		{Name: "main", Kind: "branch", HeadSHA: "def456", Default: true},
	}
}

func serveRefConflict(t *testing.T, handler *Handler, target string, envelope bool) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if envelope {
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func decodeRefConflictBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", w.Body.String(), err)
	}
	return body
}

// TestRepositoryRefConflictAnswersStructuredBody is the #12492 regression: a
// selected ref the content store has not indexed answered a bare
// {"error","detail"} 409 on the tree and content routes, so a caller could not
// tell it from an ambiguous selector or learn which commit is indexed. Both
// routes now answer the stable code with the requested and indexed refs,
// keeping the error and detail fields they always carried.
func TestRepositoryRefConflictAnswersStructuredBody(t *testing.T) {
	t.Parallel()

	routes := []struct {
		name       string
		path       string
		capability string
	}{
		{"tree", "/api/v0/repositories/repo-1/tree", "platform_impact.context_overview"},
		{"content", "/api/v0/repositories/repo-1/content?path=README.md", "code_search.content_search"},
	}
	cases := []struct {
		name        string
		ref         string
		refs        []repository.RepositoryRef
		wantCode    string
		wantMessage string
		wantDetails map[string]any
	}{
		{
			name:        "branch head ahead of the indexed snapshot",
			ref:         "main",
			refs:        refConflictAheadRefs(),
			wantCode:    "ref_not_indexed",
			wantMessage: "selected ref is not indexed",
			wantDetails: map[string]any{
				"requested_ref":          "main",
				"requested_ref_head_sha": "def456",
				"indexed_ref":            "abc123",
			},
		},
		{
			name:        "head sha of an unindexed ref",
			ref:         "def456",
			refs:        refConflictAheadRefs(),
			wantCode:    "ref_not_indexed",
			wantMessage: "selected ref is not indexed",
			wantDetails: map[string]any{
				"requested_ref":          "def456",
				"requested_ref_head_sha": "def456",
				"indexed_ref":            "abc123",
			},
		},
		{
			name:        "no captured ref metadata",
			ref:         "main",
			refs:        nil,
			wantCode:    "ref_metadata_unavailable",
			wantMessage: "repository branch metadata unavailable; selected ref cannot be verified",
			wantDetails: map[string]any{
				"requested_ref": "main",
				"indexed_ref":   "abc123",
			},
		},
	}

	for _, route := range routes {
		for _, tc := range cases {
			separator := "?"
			if route.name == "content" {
				separator = "&"
			}
			target := route.path + separator + "ref=" + tc.ref

			t.Run(route.name+"/"+tc.name+"/plain", func(t *testing.T) {
				t.Parallel()
				w := serveRefConflict(t, refConflictHandler(tc.refs...), target, false)
				if got, want := w.Code, http.StatusConflict; got != want {
					t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
				}
				want := map[string]any{
					"error":  "Conflict",
					"detail": tc.wantMessage,
					"code":   tc.wantCode,
				}
				for key, value := range tc.wantDetails {
					want[key] = value
				}
				if got := decodeRefConflictBody(t, w); !reflect.DeepEqual(got, want) {
					t.Fatalf("body = %#v, want %#v", got, want)
				}
			})

			t.Run(route.name+"/"+tc.name+"/envelope", func(t *testing.T) {
				t.Parallel()
				w := serveRefConflict(t, refConflictHandler(tc.refs...), target, true)
				if got, want := w.Code, http.StatusConflict; got != want {
					t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
				}
				want := map[string]any{
					"data":  nil,
					"truth": nil,
					"error": map[string]any{
						"code":       tc.wantCode,
						"message":    tc.wantMessage,
						"capability": route.capability,
						"details":    tc.wantDetails,
					},
				}
				if got := decodeRefConflictBody(t, w); !reflect.DeepEqual(got, want) {
					t.Fatalf("body = %#v, want %#v", got, want)
				}
			})
		}
	}
}

// TestRepositoryRefConflictStaysDistinctFromAmbiguousSelector pins the other
// 409 these routes answer (#10655): an ambiguous repository selector keeps the
// stable ambiguous code and its candidate packet, and never carries the ref
// fields, so a caller branches on the code alone.
func TestRepositoryRefConflictStaysDistinctFromAmbiguousSelector(t *testing.T) {
	t.Parallel()

	ambiguous := &Handler{Content: content.FakePortContentStore{Repositories: []querycontract.RepositoryCatalogEntry{
		{ID: "repository:r_a", Name: "shared"},
		{ID: "repository:r_b", Name: "shared"},
	}}}
	for _, target := range []string{
		"/api/v0/repositories/shared/tree?ref=main",
		"/api/v0/repositories/shared/content?path=README.md&ref=main",
	} {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			w := serveRefConflict(t, ambiguous, target, true)
			if got, want := w.Code, http.StatusConflict; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
			}
			errBody, ok := decodeRefConflictBody(t, w)["error"].(map[string]any)
			if !ok {
				t.Fatalf("error = %s, want an error envelope", w.Body.String())
			}
			if got, want := errBody["code"], "ambiguous"; got != want {
				t.Fatalf("code = %#v, want %#v", got, want)
			}
			details, ok := errBody["details"].(map[string]any)
			if !ok {
				t.Fatalf("details = %#v, want the candidate packet", errBody["details"])
			}
			if got, want := details["selector"], "shared"; got != want {
				t.Fatalf("details.selector = %#v, want %#v", got, want)
			}
			if candidates, ok := details["candidates"].([]any); !ok || len(candidates) != 2 {
				t.Fatalf("details.candidates = %#v, want both repositories", details["candidates"])
			}
			for _, key := range []string{"requested_ref", "requested_ref_head_sha", "indexed_ref"} {
				if _, present := details[key]; present {
					t.Fatalf("details carries %q on an ambiguous selector: %#v", key, details)
				}
			}
		})
	}
}

// TestRepositoryUnknownRefKeepsPlainNotFound pins the 404 the ref validator
// answers for a ref no captured source ref names: it is not a conflict, so it
// keeps the plain not-found body and carries no conflict code.
func TestRepositoryUnknownRefKeepsPlainNotFound(t *testing.T) {
	t.Parallel()

	for _, target := range []string{
		"/api/v0/repositories/repo-1/tree?ref=nope",
		"/api/v0/repositories/repo-1/content?path=README.md&ref=nope",
	} {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			w := serveRefConflict(t, refConflictHandler(refConflictAheadRefs()...), target, true)
			if got, want := w.Code, http.StatusNotFound; got != want {
				t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
			}
			want := map[string]any{"error": "Not Found", "detail": "ref not found"}
			if got := decodeRefConflictBody(t, w); !reflect.DeepEqual(got, want) {
				t.Fatalf("body = %#v, want %#v", got, want)
			}
		})
	}
}

// TestGetRepositoryTreeDefaultReadServesIndexedSnapshotWhileHeadIsAhead pins
// the default read during a re-index (#12492): with no ref selected the tree
// serves the snapshot the content store holds and reports its commit, whether
// the branch head has moved ahead or the ref rows are momentarily absent. Only
// an explicit ref is validated against the indexed commit.
func TestGetRepositoryTreeDefaultReadServesIndexedSnapshotWhileHeadIsAhead(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		refs []repository.RepositoryRef
	}{
		{"branch head ahead of the indexed snapshot", refConflictAheadRefs()},
		{"ref rows absent", nil},
	}
	targets := []string{
		"/api/v0/repositories/repo-1/tree",
		"/api/v0/repositories/repo-1/tree?ref=",
		"/api/v0/repositories/repo-1/tree?ref=%20",
		"/api/v0/repositories/repo-1/tree?ref=abc123",
	}
	for _, tc := range cases {
		for _, target := range targets {
			t.Run(tc.name+"/"+target, func(t *testing.T) {
				t.Parallel()
				w := serveRefConflict(t, refConflictHandler(tc.refs...), target, false)
				resp := decodeRepositoryTree(t, w)
				if got, want := resp["ref"], "abc123"; got != want {
					t.Fatalf("ref = %#v, want the indexed snapshot %#v", got, want)
				}
				entries := repositoryTreeEntries(t, resp)
				if entries["README.md"] == nil || entries["cmd"] == nil {
					t.Fatalf("entries = %#v, want the indexed snapshot's root listing", entries)
				}
			})
		}
	}
}

// TestRepositoryRefConflictRecordsSpanEvent pins the operator signal: a 409
// ref conflict adds one eshu.repository.ref_conflict event to the request
// span carrying only the conflict code, and leaves the span status unset
// because the conflict is the caller's selector, not a server fault. A served
// read and an unknown ref add no event.
func TestRepositoryRefConflictRecordsSpanEvent(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		target   string
		refs     []repository.RepositoryRef
		wantCode string
	}{
		{"ref not indexed", "/api/v0/repositories/repo-1/tree?ref=main", refConflictAheadRefs(), "ref_not_indexed"},
		{"ref metadata unavailable", "/api/v0/repositories/repo-1/content?path=README.md&ref=main", nil, "ref_metadata_unavailable"},
		{"served default read", "/api/v0/repositories/repo-1/tree", refConflictAheadRefs(), ""},
		{"unknown ref", "/api/v0/repositories/repo-1/tree?ref=nope", refConflictAheadRefs(), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			recorder := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
			ctx, span := provider.Tracer("repository-ref-conflict-test").Start(context.Background(), "http")

			mux := http.NewServeMux()
			refConflictHandler(tc.refs...).Mount(mux)
			req := httptest.NewRequest(http.MethodGet, tc.target, nil).WithContext(ctx)
			mux.ServeHTTP(httptest.NewRecorder(), req)
			span.End()

			ended := recorder.Ended()
			if len(ended) != 1 {
				t.Fatalf("ended spans = %d, want 1", len(ended))
			}
			var gotCodes []string
			for _, event := range ended[0].Events() {
				if event.Name != "eshu.repository.ref_conflict" {
					continue
				}
				if len(event.Attributes) != 1 || string(event.Attributes[0].Key) != "eshu.repository.ref_conflict.code" {
					t.Fatalf("event attributes = %#v, want only the conflict code", event.Attributes)
				}
				gotCodes = append(gotCodes, event.Attributes[0].Value.AsString())
			}
			if tc.wantCode == "" {
				if len(gotCodes) != 0 {
					t.Fatalf("ref conflict events = %v, want none", gotCodes)
				}
				return
			}
			if len(gotCodes) != 1 || gotCodes[0] != tc.wantCode {
				t.Fatalf("ref conflict events = %v, want one %q", gotCodes, tc.wantCode)
			}
			if got := ended[0].Status().Code; got != codes.Unset {
				t.Fatalf("span status = %v, want unset", got)
			}
		})
	}
}
