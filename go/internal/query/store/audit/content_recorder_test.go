// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/package/registry"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// newContentRecorder returns the production content store wired to a SQL
// recorder. ContentReader is the only production querycontract.ContentStore
// (wired into every handler's Content field by query.BuildCoreRouter), and it
// reads Postgres through a db.ReadStore, so the recorder captures the exact
// statements each port method issues and Classify attributes them: a
// content_files or content_entities read reports content_search, and a catalog
// read that touches only ingestion_scopes reports nothing.
//
// The adapter lives in test code because the port's method set names
// querycontract types, and this package's non-test code imports only facts,
// storage/postgres/array and storage/postgres/db. It returns *query.ContentReader,
// not the port, so a handler that type-asserts a narrower content interface
// takes the same path it takes in production.
func newContentRecorder() (*query.ContentReader, *audit.Recorder) {
	recorder := &audit.Recorder{}
	return query.NewContentReaderWithReadStore(recorder), recorder
}

var _ querycontract.ContentStore = (*query.ContentReader)(nil)

// TestContentRecorderAuditsAProductionContentStore drives the production
// content store's file search through the recorder. The statement the
// recorder captures is the store's own, so the audit reports content_search
// when a declaration omits it (RED) and nothing when it names it (GREEN), here
// and against the matrix's declaration of the capability the read serves.
func TestContentRecorderAuditsAProductionContentStore(t *testing.T) {
	const capability = "code_search.content_search"
	store, recorder := newContentRecorder()
	if _, err := store.SearchFileContent(context.Background(), "repository:r", "needle", 10); err != nil {
		t.Fatalf("SearchFileContent: %v", err)
	}
	statements := recorder.Statements()
	if len(statements) != 1 {
		t.Fatalf("recorded %d statements, want the one file-search read", len(statements))
	}
	if got := statements[0].Args; len(got) != 3 || got[0] != "repository:r" || got[1] != "needle" {
		t.Fatalf("recorded args %v are not the store's binds", got)
	}
	used := audit.Classify(statements...)
	got := audit.Undeclared([]string{audit.StoreGraph}, used)
	if len(got) != 1 || got[0].Store != audit.StoreContentSearch {
		t.Fatalf("RED: a declaration without content_search passed the audit; got %v", got)
	}
	if got := audit.Undeclared([]string{audit.StoreContentSearch}, used); len(got) != 0 {
		t.Fatalf("GREEN: a declaration naming content_search failed the audit: %v", got)
	}
	if got := audit.UndeclaredFor(capability, declaredStores(t)[capability], used); len(got) != 0 {
		t.Fatalf("GREEN: the matrix declaration of %s fails the audit: %v", capability, got)
	}
}

// TestContentRecorderAttributesPerStatementNotPerPort is why the content
// recorder classifies the statements rather than tagging every port call
// content_search: ListRepositories is a ContentStore method, but it reads only
// ingestion_scopes, a structural lifecycle table, so it answers from no content
// store. A port-level tag would charge content_search to a capability that
// never read it.
func TestContentRecorderAttributesPerStatementNotPerPort(t *testing.T) {
	store, recorder := newContentRecorder()
	if _, err := store.ListRepositories(context.Background()); err != nil {
		t.Fatalf("ListRepositories: %v", err)
	}
	if len(recorder.Statements()) != 1 {
		t.Fatalf("recorded %d statements, want the one catalog read", len(recorder.Statements()))
	}
	used := audit.Classify(recorder.Statements()...)
	if len(used.Stores) != 0 || len(used.Unresolved) != 0 {
		t.Fatalf("the catalog read reports %v (unresolved %v), want no answering store", used.Stores, used.Unresolved)
	}
}

// TestContentAndGraphReadsAuditTogether drives a production content read and a
// production graph read for one probe and compares their union to one
// declaration, the shape a symbol_graph capability (graph and content_search)
// needs: dropping either token from the declaration fails.
func TestContentAndGraphReadsAuditTogether(t *testing.T) {
	store, sqlRecorder := newContentRecorder()
	if _, err := store.SearchEntitiesByName(context.Background(), "repository:r", "Function", "handle", 10); err != nil {
		t.Fatalf("SearchEntitiesByName: %v", err)
	}
	graphRecorder := &audit.GraphRecorder{}
	if _, err := registry.NewGraphAggregateStore(graphRecorder).
		CountPackageRegistryPackages(context.Background(), registry.AggregateFilter{}); err != nil {
		t.Fatal(err)
	}
	used := audit.Union(audit.Classify(sqlRecorder.Statements()...), audit.ClassifyGraph(graphRecorder.Reads()...))
	if got := audit.Undeclared([]string{audit.StoreGraph, audit.StoreContentSearch}, used); len(got) != 0 {
		t.Fatalf("GREEN: graph plus content_search failed the audit: %v", got)
	}
	for _, partial := range [][]string{{audit.StoreGraph}, {audit.StoreContentSearch}} {
		if got := audit.UndeclaredFor("", partial, used); len(got) != 1 {
			t.Fatalf("RED: declaration %v should miss exactly one store, got %v", partial, got)
		}
	}
}
