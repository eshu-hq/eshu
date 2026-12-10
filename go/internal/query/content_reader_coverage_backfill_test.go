// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql/driver"
	"reflect"
	"strings"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// TestContentReaderRepositoryCoverageDecodesBackfillShapes proves that every
// row shape produced by migration 475 (files + entities, files-only with NULL
// entity_indexed_at, and entities-only with NULL file_indexed_at) decodes
// accurately through ContentReader.RepositoryCoverage in one O(1) lookup.
func TestContentReaderRepositoryCoverageDecodesBackfillShapes(t *testing.T) {
	t.Parallel()

	sqlText := storagepostgres.MigrationSQL("backfill_repository_content_coverage_summaries")
	if sqlText == "" {
		t.Fatal("MigrationSQL(backfill_repository_content_coverage_summaries) is empty")
	}
	for _, want := range []string{
		"jsonb_build_object('language', language, 'file_count', file_count)",
		"jsonb_build_object('entity_type', entity_type, 'count', entity_count)",
		"FULL OUTER JOIN",
		"ON CONFLICT (repo_id) DO NOTHING",
	} {
		if !strings.Contains(sqlText, want) {
			t.Fatalf("migration 475 SQL missing %q:\n%s", want, sqlText)
		}
	}

	tFiles := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	tEntities := time.Date(2026, 6, 1, 11, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		row  []driver.Value
		want RepositoryContentCoverage
	}{
		{
			name: "files_and_entities",
			row: []driver.Value{
				int64(3), int64(5), tFiles, tEntities,
				[]byte(`[{"language":"go","file_count":2},{"language":"unknown","file_count":1}]`),
				[]byte(`[{"entity_type":"Function","count":4},{"entity_type":"Type","count":1}]`),
			},
			want: RepositoryContentCoverage{
				Available:       true,
				FileCount:       3,
				EntityCount:     5,
				FileIndexedAt:   tFiles,
				EntityIndexedAt: tEntities,
				Languages: []RepositoryLanguageCount{
					{Language: "go", FileCount: 2},
					{Language: "unknown", FileCount: 1},
				},
				EntityTypes: []RepositoryEntityTypeCount{
					{EntityType: "Function", Count: 4},
					{EntityType: "Type", Count: 1},
				},
			},
		},
		{
			name: "files_only",
			row: []driver.Value{
				int64(2), int64(0), tFiles, nil,
				[]byte(`[{"language":"yaml","file_count":2}]`),
				[]byte(`[]`),
			},
			want: RepositoryContentCoverage{
				Available:     true,
				FileCount:     2,
				EntityCount:   0,
				FileIndexedAt: tFiles,
				Languages:     []RepositoryLanguageCount{{Language: "yaml", FileCount: 2}},
				EntityTypes:   []RepositoryEntityTypeCount{},
			},
		},
		{
			name: "entities_only",
			row: []driver.Value{
				int64(0), int64(2), nil, tEntities,
				[]byte(`[]`),
				[]byte(`[{"entity_type":"Function","count":2}]`),
			},
			want: RepositoryContentCoverage{
				Available:       true,
				FileCount:       0,
				EntityCount:     2,
				EntityIndexedAt: tEntities,
				Languages:       []RepositoryLanguageCount{},
				EntityTypes:     []RepositoryEntityTypeCount{{EntityType: "Function", Count: 2}},
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := openContentReaderTestDB(t, []contentReaderQueryResult{
				{
					columns:       []string{"file_count", "entity_count", "file_indexed_at", "entity_indexed_at", "languages", "entity_types"},
					rows:          [][]driver.Value{tc.row},
					queryContains: []string{"FROM repository_content_coverage_summaries", "WHERE repo_id = $1"},
				},
			})
			got, err := NewContentReader(db).RepositoryCoverage(context.Background(), "repository:r_"+tc.name)
			if err != nil {
				t.Fatalf("RepositoryCoverage(): %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("RepositoryCoverage() = %+v, want %+v", got, tc.want)
			}
		})
	}
}
