// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql/driver"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/repository"
)

func TestQueryContentStoreCoverageIncludesCompletenessAndGapFields(t *testing.T) {
	t.Parallel()

	contentIndexedAt := time.Date(2026, 4, 18, 15, 4, 5, 0, time.UTC)
	entityIndexedAt := time.Date(2026, 4, 18, 15, 9, 5, 0, time.UTC)
	db := openContentReaderTestDB(t, []contentReaderQueryResult{
		{
			columns: []string{"file_count", "entity_count", "file_indexed_at", "entity_indexed_at", "languages", "entity_types"},
			rows:    nil, // rollup miss falls back to collapsed live aggregates
		},
		{
			columns: []string{"language", "file_count", "indexed_at"},
			rows: [][]driver.Value{
				{"go", int64(8), contentIndexedAt},
				{"yaml", int64(2), contentIndexedAt.Add(-time.Minute)},
			},
		},
		{
			columns: []string{"entity_type", "entity_count", "indexed_at"},
			rows: [][]driver.Value{
				{"Function", int64(5), entityIndexedAt.Add(-time.Minute)},
				{"Module", int64(2), entityIndexedAt},
			},
		},
	})

	handler := &RepositoryHandler{
		Neo4j: fakeRepoGraphReader{
			runSingle: func(context.Context, string, map[string]any) (map[string]any, error) {
				t.Fatal("graph coverage stats should not run when content coverage is available")
				return nil, nil
			},
		},
		Content: NewContentReader(db),
	}

	got, err := handler.QueryContentStoreCoverage(t.Context(), "repo-coverage")
	if err != nil {
		t.Fatalf("queryContentStoreCoverage() error = %v, want nil", err)
	}

	if got, want := got["repo_id"], "repo-coverage"; got != want {
		t.Fatalf("repo_id = %#v, want %#v", got, want)
	}
	if got, want := got["file_count"], 10; got != want {
		t.Fatalf("file_count = %#v, want %#v", got, want)
	}
	if got, want := got["entity_count"], 7; got != want {
		t.Fatalf("entity_count = %#v, want %#v", got, want)
	}
	if got, want := got["graph_available"], false; got != want {
		t.Fatalf("graph_available = %#v, want %#v", got, want)
	}
	if got, want := got["server_content_available"], true; got != want {
		t.Fatalf("server_content_available = %#v, want %#v", got, want)
	}
	if got, want := got["content_gap_count"], 0; got != want {
		t.Fatalf("content_gap_count = %#v, want %#v", got, want)
	}
	if got, want := got["graph_gap_count"], 0; got != want {
		t.Fatalf("graph_gap_count = %#v, want %#v", got, want)
	}
	if got, want := got["completeness_state"], "graph_unavailable"; got != want {
		t.Fatalf("completeness_state = %#v, want %#v", got, want)
	}
	if got, want := got["content_last_indexed_at"], entityIndexedAt.Format(time.RFC3339Nano); got != want {
		t.Fatalf("content_last_indexed_at = %#v, want %#v", got, want)
	}
	if got["last_error"] == "" {
		t.Fatal("last_error is empty, want skipped graph coverage detail")
	}

	summary, ok := got["summary"].(map[string]any)
	if !ok {
		t.Fatalf("summary type = %T, want map[string]any", got["summary"])
	}
	if got, want := summary["graph_file_count"], 0; got != want {
		t.Fatalf("summary.graph_file_count = %#v, want %#v", got, want)
	}
	if got, want := summary["graph_entity_count"], 0; got != want {
		t.Fatalf("summary.graph_entity_count = %#v, want %#v", got, want)
	}
	if got, want := summary["content_file_count"], 10; got != want {
		t.Fatalf("summary.content_file_count = %#v, want %#v", got, want)
	}
	if got, want := summary["content_entity_count"], 7; got != want {
		t.Fatalf("summary.content_entity_count = %#v, want %#v", got, want)
	}
}

func TestQueryMaxIndexedAtRejectsUnknownTableBeforeQuery(t *testing.T) {
	t.Parallel()

	_, err := repository.QueryMaxIndexedAt(
		t.Context(),
		nil,
		"content_files; DROP TABLE content_entities",
		"repo-coverage",
	)
	if err == nil {
		t.Fatal("repository.QueryMaxIndexedAt() error = nil, want unsupported table error")
	}
	if !strings.Contains(err.Error(), "unsupported repository coverage indexed_at table") {
		t.Fatalf("repository.QueryMaxIndexedAt() error = %v, want unsupported table validation error", err)
	}
}

func TestRepositoryCoverageIndexedAtTableAllowsCoverageTables(t *testing.T) {
	t.Parallel()

	for _, table := range []string{repository.CoverageContentFilesTable, repository.CoverageContentEntitiesTable} {
		table := table
		t.Run(table, func(t *testing.T) {
			t.Parallel()

			got, err := repository.CoverageIndexedAtTable(table)
			if err != nil {
				t.Fatalf("repository.CoverageIndexedAtTable(%q) error = %v, want nil", table, err)
			}
			if got != table {
				t.Fatalf("repository.CoverageIndexedAtTable(%q) = %q, want same table", table, got)
			}
		})
	}
}

func TestQueryContentStoreCoverageSkipsGraphWhenContentCoverageAvailable(t *testing.T) {
	t.Parallel()

	contentIndexedAt := time.Date(2026, 5, 11, 20, 55, 0, 0, time.UTC)
	entityIndexedAt := time.Date(2026, 5, 11, 20, 56, 0, 0, time.UTC)
	graphCalled := false
	handler := &RepositoryHandler{
		Neo4j: fakeRepoGraphReader{
			runSingle: func(context.Context, string, map[string]any) (map[string]any, error) {
				graphCalled = true
				t.Fatal("graph coverage stats should not run when content coverage is available")
				return nil, nil
			},
		},
		Content: fakePortContentStore{
			coverage: RepositoryContentCoverage{
				Available:       true,
				FileCount:       2117,
				EntityCount:     50748,
				FileIndexedAt:   contentIndexedAt,
				EntityIndexedAt: entityIndexedAt,
				Languages: []RepositoryLanguageCount{
					{Language: "java", FileCount: 1672},
					{Language: "groovy", FileCount: 54},
				},
			},
		},
	}

	got, err := handler.QueryContentStoreCoverage(t.Context(), "repo-large")
	if err != nil {
		t.Fatalf("queryContentStoreCoverage() error = %v, want nil", err)
	}
	if graphCalled {
		t.Fatal("graph coverage stats were called")
	}
	if got, want := got["file_count"], 2117; got != want {
		t.Fatalf("file_count = %#v, want %#v", got, want)
	}
	if got, want := got["entity_count"], 50748; got != want {
		t.Fatalf("entity_count = %#v, want %#v", got, want)
	}
	if got, want := got["graph_available"], false; got != want {
		t.Fatalf("graph_available = %#v, want %#v", got, want)
	}
	if got, want := got["completeness_state"], "graph_unavailable"; got != want {
		t.Fatalf("completeness_state = %#v, want %#v", got, want)
	}
	if got["last_error"] == "" {
		t.Fatal("last_error is empty, want skipped graph coverage detail")
	}
}

func TestQueryContentStoreCoverageUsesGraphWhenContentCoverageUnavailable(t *testing.T) {
	t.Parallel()

	handler := &RepositoryHandler{
		Neo4j: fakeRepoGraphReader{
			runSingleByMatch: map[string]map[string]any{
				"count(DISTINCT e) as entity_count": {
					"file_count":   int64(12),
					"entity_count": int64(9),
				},
			},
		},
	}

	got, err := handler.QueryContentStoreCoverage(t.Context(), "repo-coverage")
	if err != nil {
		t.Fatalf("queryContentStoreCoverage() error = %v, want nil", err)
	}
	if got, want := got["graph_available"], true; got != want {
		t.Fatalf("graph_available = %#v, want %#v", got, want)
	}
	if got, want := got["server_content_available"], false; got != want {
		t.Fatalf("server_content_available = %#v, want %#v", got, want)
	}
	if got, want := got["completeness_state"], "content_unavailable"; got != want {
		t.Fatalf("completeness_state = %#v, want %#v", got, want)
	}
	summary, ok := got["summary"].(map[string]any)
	if !ok {
		t.Fatalf("summary type = %T, want map[string]any", got["summary"])
	}
	if got, want := summary["graph_file_count"], 12; got != want {
		t.Fatalf("summary.graph_file_count = %#v, want %#v", got, want)
	}
	if got, want := summary["graph_entity_count"], 9; got != want {
		t.Fatalf("summary.graph_entity_count = %#v, want %#v", got, want)
	}
}
