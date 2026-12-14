// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDocumentationHandlerPassesPersistedScopeFilters(t *testing.T) {
	t.Parallel()

	var captured documentationFindingFilter
	handler := &DocumentationHandler{
		Content: fakePortContentStore{documentationFindingsFilter: &captured},
		Profile: ProfileProduction,
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/documentation/findings?scope_id=docs-scope&generation_id=gen-1&repo=acme/api",
		nil,
	)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	if got, want := captured.ScopeID, "docs-scope"; got != want {
		t.Fatalf("ScopeID = %q, want %q", got, want)
	}
	if got, want := captured.GenerationID, "gen-1"; got != want {
		t.Fatalf("GenerationID = %q, want %q", got, want)
	}
	if got, want := captured.Repository, "acme/api"; got != want {
		t.Fatalf("Repository = %q, want %q", got, want)
	}
}

func TestBuildDocumentationFindingsSQLFiltersPersistedScopeIdentity(t *testing.T) {
	t.Parallel()

	query, args := buildDocumentationFindingsSQL(documentationFindingFilter{
		ScopeID:      "docs-scope",
		GenerationID: "gen-1",
		Repository:   "acme/api",
		FindingType:  "command_truth",
		Limit:        50,
	})

	for _, fragment := range []string{
		"jsonb_build_object('scope_id', fact_records.scope_id, 'generation_id', fact_records.generation_id)",
		"LEFT JOIN ingestion_scopes",
		"fact_records.fact_kind = 'documentation_finding'",
		"fact_records.is_tombstone = FALSE",
		// The per-caller visibility predicate is no longer a silent SQL drop
		// (#2164 disclosure policy); disclosure is enforced in Go. Scope-identity
		// filters below are unaffected.
		"fact_records.scope_id = $1",
		"fact_records.generation_id = $2",
		"ingestion_scopes.payload->>'repo' = $3",
		"fact_records.payload->>'finding_type' = $",
		"ORDER BY fact_records.observed_at DESC, fact_records.fact_id DESC",
	} {
		if !strings.Contains(query, fragment) {
			t.Fatalf("documentation findings SQL missing fragment %q: %s", fragment, query)
		}
	}
	if strings.Contains(query, "SELECT payload") {
		t.Fatalf("documentation findings SQL must qualify fact_records.payload after joining ingestion_scopes: %s", query)
	}
	for _, fragment := range []string{
		"WHERE fact_kind",
		"AND is_tombstone",
		"(payload->",
		"ORDER BY observed_at",
		", fact_id DESC",
	} {
		if strings.Contains(query, fragment) {
			t.Fatalf("documentation findings SQL contains unqualified joined-column fragment %q: %s", fragment, query)
		}
	}
	if got, want := args[:3], []any{"docs-scope", "gen-1", "acme/api"}; !equalDocumentationAnySlice(got, want) {
		t.Fatalf("leading filter args = %#v, want %#v", got, want)
	}
	if !documentationArgsContain(args, "command_truth") {
		t.Fatalf("filter args = %#v, want finding_type argument %q", args, "command_truth")
	}
}

func TestDocumentationHandlerListsScopeMetadataInFindings(t *testing.T) {
	t.Parallel()

	handler := &DocumentationHandler{
		Content: fakePortContentStore{
			documentationFindingsModel: documentationFindingListReadModel{
				Findings: []map[string]any{{
					"finding_id":    "finding:docs:1",
					"scope_id":      "docs-scope",
					"generation_id": "gen-1",
					"repo":          "acme/api",
				}},
			},
		},
		Profile: ProfileProduction,
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/documentation/findings?scope_id=docs-scope", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json.Unmarshal() error = %v, want nil", err)
	}
	findings := resp["findings"].([]any)
	finding := findings[0].(map[string]any)
	if got, want := finding["scope_id"], "docs-scope"; got != want {
		t.Fatalf("scope_id = %#v, want %#v", got, want)
	}
	if got, want := finding["generation_id"], "gen-1"; got != want {
		t.Fatalf("generation_id = %#v, want %#v", got, want)
	}
	if got, want := finding["repo"], "acme/api"; got != want {
		t.Fatalf("repo = %#v, want %#v", got, want)
	}
}

func equalDocumentationAnySlice(got []any, want []any) bool {
	return slices.Equal(got, want)
}

func documentationArgsContain(args []any, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

func TestDocumentationFactsSpaceKeyMatchesParentDocumentAndEscapesLikeQuery(t *testing.T) {
	t.Parallel()

	// F6: space_key on documentation facts/search must include the parent
	// documentation_document EXISTS subquery so section body rows (which omit
	// space_key on their own payload) are never dropped.
	sqlText, args := buildDocumentationFactsSQL(documentationFactFilter{
		SpaceKey: "OPS",
		Query:    `%_foo\bar`,
		Limit:    25,
	})
	for _, want := range []string{
		"EXISTS (SELECT 1 FROM fact_records AS doc WHERE doc.scope_id = fact_records.scope_id AND doc.generation_id = fact_records.generation_id AND doc.fact_kind = 'documentation_document'",
		"doc.payload->>'space_key' = $",
		"ESCAPE '\\'",
	} {
		if !strings.Contains(sqlText, want) {
			t.Fatalf("documentation facts SQL missing %q:\n%s", want, sqlText)
		}
	}
	if !documentationArgsContain(args, `%\%\_foo\\bar%`) {
		t.Fatalf("escaped LIKE arg missing in %#v", args)
	}

	// F6: missing-anchor error on GET /api/v0/documentation/facts lists the new metadata anchors.
	handler := &DocumentationHandler{Profile: ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v0/documentation/facts", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing-anchor status = %d, want 400", w.Code)
	}
	for _, want := range []string{"source_system", "space_key", "document_class"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatalf("missing-anchor error missing %q: %s", want, w.Body.String())
		}
	}
}

func TestDocumentationSearchHitTruncatesSnippetOnUTF8RuneBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		content string
		wantLen int
	}{
		{
			name:    "3-byte rune straddling byte 400",
			content: strings.Repeat("a", 399) + "€tail",
			wantLen: 399,
		},
		{
			name:    "4-byte emoji straddling byte 400",
			content: strings.Repeat("a", 398) + "🚀tail",
			wantLen: 398,
		},
		{
			name:    "exact 400-byte multi-byte ending",
			content: strings.Repeat("a", 397) + "€tail",
			wantLen: 400,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			hit := documentationSearchHit(map[string]any{
				"fact_id": "f-1",
				"payload": map[string]any{"content": tc.content},
			})
			snippet, _ := hit["snippet"].(string)
			if !utf8.ValidString(snippet) {
				t.Fatalf("snippet is invalid UTF-8: %q", snippet)
			}
			if len(snippet) != tc.wantLen {
				t.Fatalf("len(snippet) = %d, want %d", len(snippet), tc.wantLen)
			}
		})
	}
}
