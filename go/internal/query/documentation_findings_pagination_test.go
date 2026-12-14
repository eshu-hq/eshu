// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestDocumentationFindingsResponseCursorPagination pins the #12746 cursor
// contract on documentation/findings: a page with next_cursor is truncated
// and resumes through next_args.cursor; a final page advertises nothing.
func TestDocumentationFindingsResponseCursorPagination(t *testing.T) {
	t.Parallel()
	more := documentationFindingsResponse(documentationFindingListReadModel{
		Findings: []map[string]any{{"finding_id": "f1"}}, NextCursor: "c2",
	}, documentationFindingFilter{Limit: 1})
	page := more["pagination"].(pagination.Metadata)
	if more["truncated"] != true || page.Mode != pagination.ModeCursor || page.NextArgs["cursor"] != "c2" {
		t.Fatalf("truncated = %#v pagination = %+v, want cursor continuation c2", more["truncated"], page)
	}
	last := documentationFindingsResponse(documentationFindingListReadModel{
		Findings: []map[string]any{{"finding_id": "f2"}},
	}, documentationFindingFilter{Limit: 1, Cursor: "c2"})
	page = last["pagination"].(pagination.Metadata)
	if last["truncated"] != false || page.HasMore || page.NextArgs != nil {
		t.Fatalf("truncated = %#v pagination = %+v, want terminal page", last["truncated"], page)
	}
}

type recordingDocumentationSearchStore struct {
	ContentStore
	documentationReadModelStore
	lastFacts    documentationFactFilter
	lastFindings documentationFindingFilter
	factsResult  documentationFactListReadModel
	factsCalled  bool
}

func (s *recordingDocumentationSearchStore) DocumentationFacts(_ context.Context, f documentationFactFilter) (documentationFactListReadModel, error) {
	s.factsCalled = true
	s.lastFacts = f
	return s.factsResult, nil
}

func (s *recordingDocumentationSearchStore) DocumentationFindings(_ context.Context, f documentationFindingFilter) (documentationFindingListReadModel, error) {
	s.lastFindings = f
	return documentationFindingListReadModel{}, nil
}

func TestSearchDocumentationAndMetadataFilters(t *testing.T) {
	t.Parallel()

	store := &recordingDocumentationSearchStore{
		factsResult: documentationFactListReadModel{
			Facts: []map[string]any{
				{
					"fact_id": "f-doc-1", "fact_kind": "documentation_document",
					"scope_id": "scope-conf-1", "generation_id": "gen-1",
					"source_system": "confluence", "source_uri": "https://wiki.example.com/runbook",
					"payload": map[string]any{
						"document_id": "doc-1", "title": "Checkout Outage Runbook",
						"space_key": "PLAT", "document_class": "runbook",
						"content": "Restart checkout deployment when vault leases fail.",
					},
				},
			},
			NextCursor: "1",
			Binding:    querycontract.DocumentationFactGenerationBinding{GenerationID: "gen-1", IsActive: true},
		},
	}
	handler := &DocumentationHandler{Content: store, Profile: ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)

	// Missing q and filters -> 400.
	badW := httptest.NewRecorder()
	mux.ServeHTTP(badW, httptest.NewRequest(http.MethodGet, "/api/v0/documentation/search", nil))
	if badW.Code != http.StatusBadRequest {
		t.Fatalf("unbounded search status = %d, want 400", badW.Code)
	}

	// Search with q + source_system + space_key + document_class.
	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/documentation/search?q=checkout&source_system=confluence&space_key=PLAT&document_class=runbook&limit=1",
		nil,
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("search status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	if store.lastFacts.Query != "checkout" || store.lastFacts.SourceSystem != "confluence" ||
		store.lastFacts.SpaceKey != "PLAT" || store.lastFacts.DocumentClass != "runbook" {
		t.Fatalf("search filters not threaded: %+v", store.lastFacts)
	}
	var env struct {
		Data struct {
			Results    []map[string]any `json:"results"`
			Count      int              `json:"count"`
			Truncated  bool             `json:"truncated"`
			NextCursor string           `json:"next_cursor"`
		} `json:"data"`
		Truth *TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if env.Truth == nil || env.Truth.Capability != documentationSearchCapability {
		t.Fatalf("unexpected truth: %+v", env.Truth)
	}
	if len(env.Data.Results) != 1 || env.Data.Results[0]["space_key"] != "PLAT" || env.Data.Results[0]["document_class"] != "runbook" || !env.Data.Truncated {
		t.Fatalf("unexpected search results: %+v", env.Data)
	}

	// Empty scoped grant returns empty page without calling store (Fork 2a).
	emptyStore := &recordingDocumentationSearchStore{}
	emptyMux := http.NewServeMux()
	(&DocumentationHandler{Content: emptyStore, Profile: ProfileProduction}).Mount(emptyMux)
	emptyCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{Mode: auth.AuthModeScoped})
	emptyW := httptest.NewRecorder()
	emptyMux.ServeHTTP(emptyW, httptest.NewRequest(http.MethodGet, "/api/v0/documentation/search?q=checkout", nil).WithContext(emptyCtx))
	if emptyW.Code != http.StatusOK || emptyStore.factsCalled {
		t.Fatalf("empty grant code=%d called=%v, want 200/false", emptyW.Code, emptyStore.factsCalled)
	}

	// Enhanced filters on /facts and /findings.
	mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v0/documentation/facts?source_system=confluence&space_key=PLAT&document_class=runbook", nil))
	if store.lastFacts.SourceSystem != "confluence" || store.lastFacts.SpaceKey != "PLAT" || store.lastFacts.DocumentClass != "runbook" {
		t.Fatalf("facts filters not threaded: %+v", store.lastFacts)
	}
	mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v0/documentation/findings?source_system=git&space_key=CORE&document_class=adr", nil))
	if store.lastFindings.SourceSystem != "git" || store.lastFindings.SpaceKey != "CORE" || store.lastFindings.DocumentClass != "adr" {
		t.Fatalf("findings filters not threaded: %+v", store.lastFindings)
	}
}

func TestDocumentationMetadataFilterSQL(t *testing.T) {
	t.Parallel()

	factsSQL, factsArgs := buildDocumentationFactsSQL(documentationFactFilter{
		SourceSystem:  "confluence",
		SpaceKey:      "PLAT",
		DocumentClass: "runbook",
		Limit:         10,
	})
	for _, want := range []string{
		"CROSS JOIN LATERAL",
		"ingestion_scopes.scope_kind IN ('documentation_source', 'documentation', 'repository')",
		"fact_records.source_system = $1 OR fact_records.payload->>'source_system' = $1",
		"fact_records.payload->>'space_key' = $2",
		"fact_records.payload->>'document_class' = $3",
	} {
		if !strings.Contains(factsSQL, want) {
			t.Fatalf("facts SQL missing %q:\n%s", want, factsSQL)
		}
	}
	if len(factsArgs) != 6 {
		t.Fatalf("len(factsArgs) = %d, want 6", len(factsArgs))
	}

	findingsSQL, findingsArgs := buildDocumentationFindingsSQL(documentationFindingFilter{
		SourceSystem:  "confluence",
		SpaceKey:      "PLAT",
		DocumentClass: "runbook",
		Limit:         10,
	})
	for _, want := range []string{
		"fact_records.source_system = $1 OR fact_records.payload->>'source_system' = $1",
		"fact_records.payload->>'space_key' = $2",
		"fact_records.payload->>'document_class' = $3",
	} {
		if !strings.Contains(findingsSQL, want) {
			t.Fatalf("findings SQL missing %q:\n%s", want, findingsSQL)
		}
	}
	if len(findingsArgs) != 5 {
		t.Fatalf("len(findingsArgs) = %d, want 5", len(findingsArgs))
	}
}
