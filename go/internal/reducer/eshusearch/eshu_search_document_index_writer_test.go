// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package eshusearch

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/searchdocs"
	"github.com/eshu-hq/eshu/go/internal/searchhybrid"
)

func TestWriteEshuSearchDocumentsMaintainsPersistedSearchIndex(t *testing.T) {
	t.Parallel()

	db := &fakeSearchDocExecer{}
	writer := PostgresEshuSearchDocumentWriter{DB: db}

	_, err := writer.WriteEshuSearchDocuments(context.Background(), EshuSearchDocumentWrite{
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		SourceSystem: "content_entities",
		Documents: []searchdocs.Document{
			sampleSearchDoc("searchdoc:content_entity:e-1"),
		},
	})
	if err != nil {
		t.Fatalf("WriteEshuSearchDocuments error = %v", err)
	}

	var sawDocumentUpsert, sawTermRefresh, sawStatsUpsert bool
	var documentUpsert fakeSearchDocExecCall
	for _, exec := range db.execs {
		if strings.Contains(exec.query, "INSERT INTO eshu_search_index_documents") {
			sawDocumentUpsert = true
			documentUpsert = exec
		}
		sawTermRefresh = sawTermRefresh || strings.Contains(exec.query, "INSERT INTO eshu_search_index_terms")
		sawStatsUpsert = sawStatsUpsert || strings.Contains(exec.query, "INSERT INTO eshu_search_index_stats")
	}
	if !sawDocumentUpsert {
		t.Fatal("missing persisted search-index document upsert")
	}
	if !sawTermRefresh {
		t.Fatal("missing persisted search-index term refresh")
	}
	if !sawStatsUpsert {
		t.Fatal("missing persisted search-index stats upsert")
	}
	if !strings.Contains(documentUpsert.query, "content_hash") {
		t.Fatalf("search-index document upsert does not persist content_hash:\n%s", documentUpsert.query)
	}
	contentHashes, ok := documentUpsert.args[6].([]string)
	if !ok || len(contentHashes) != 1 {
		t.Fatalf("content_hash arg = %T, want one-element []string", documentUpsert.args[6])
	}
	if got, want := contentHashes[0], searchhybrid.DocumentContentHash(sampleSearchDoc("searchdoc:content_entity:e-1")); got != want {
		t.Fatalf("content_hash arg = %q, want %q", got, want)
	}
}

func TestNewEshuSearchIndexDocumentWriteLengthMatchesFilteredTerms(t *testing.T) {
	t.Parallel()

	var bodyParts []string
	bodyParts = append(bodyParts, "const return import export from the and with nil err fmt")
	for i := 0; i < searchhybrid.MaxBodyTerms+50; i++ {
		bodyParts = append(bodyParts, fmt.Sprintf("bodyterm%03d", i))
	}

	doc := sampleSearchDoc("searchdoc:content_entity:cap-1")
	doc.Title = "Function CheckoutLedgerVerifier"
	doc.Path = "apps/billing/checkout_ledger_verifier.ts"
	doc.Labels = []string{"language:ts", "entity_type:function", "domain:ledger_audit"}
	doc.ContextText = strings.Join(bodyParts, " ")

	write := newEshuSearchIndexDocumentWrite("scope-1", "gen-1", "fact-1", doc)
	wantTerms := searchhybrid.DocumentTerms(doc)
	wantLength := 0
	for _, freq := range wantTerms {
		wantLength += freq
	}

	if write.Length != wantLength {
		t.Fatalf("write.Length = %d, want exact sum of DocumentTerms frequencies %d", write.Length, wantLength)
	}
	if len(write.Terms) != len(wantTerms) {
		t.Fatalf("len(write.Terms) = %d, want %d", len(write.Terms), len(wantTerms))
	}
	for _, blocked := range []string{"const", "return", "language", "entity", "ts"} {
		if _, exists := write.Terms[blocked]; exists {
			t.Errorf("stopword %q leaked into persisted term map", blocked)
		}
	}
	for _, protected := range []string{"checkoutledgerverifier", "billing", "verifier", "ledger", "audit"} {
		if write.Terms[protected] == 0 {
			t.Errorf("protected symbol/path/label term %q missing from persisted term map", protected)
		}
	}
}
