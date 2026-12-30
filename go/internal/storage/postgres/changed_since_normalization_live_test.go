// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/status/changedsince"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

// changedSinceCountsByCategory runs the shipped single statement and returns the
// counts and sample keys per category and classification.
func changedSinceCountsByCategory(
	ctx context.Context,
	t *testing.T,
	tx *sql.Tx,
	scope string,
) map[changedsince.Category]changedsince.CategoryDelta {
	t.Helper()
	categories, err := statusstore.NewStatusStore(&countingTxQueryer{tx: tx}).
		ChangedSinceCategoriesPage(ctx, scope, "prior", "current", 25, 0)
	if err != nil {
		t.Fatalf("changedSinceCategoriesPage: %v", err)
	}
	byCategory := map[changedsince.Category]changedsince.CategoryDelta{}
	for _, category := range categories {
		byCategory[category.Category] = category
	}
	return byCategory
}

func sampleKeys(delta changedsince.CategoryDelta, classification changedsince.Classification) []string {
	var keys []string
	for _, sample := range delta.Samples[classification] {
		keys = append(keys, sample.StableFactKey)
	}
	return keys
}

// TestChangedSinceIgnoresIndexedAtChurnOnContentEntitiesLive is the #7127 A1
// proof: content_entity payloads differ between generations only in the
// per-run indexed_at timestamp the collector stamps, which is not repository
// change, so those keys are unchanged. A real content change still reports
// updated even when indexed_at also moved, and only content_entity is
// normalized.
func TestChangedSinceIgnoresIndexedAtChurnOnContentEntitiesLive(t *testing.T) {
	ctx, tx := openChangedSinceFixtureTx(t)
	rows := []changedSinceFixtureRow{}
	add := func(more ...changedSinceFixtureRow) { rows = append(rows, more...) }
	add(pair("content_entity", "entity/churn-only",
		`{"entity_name":"f","indexed_at":"2026-09-23T00:00:00Z"}`,
		`{"entity_name":"f","indexed_at":"2026-09-25T00:00:00Z"}`)...)
	add(pair("content_entity", "entity/real-change",
		`{"entity_name":"f","indexed_at":"2026-09-23T00:00:00Z"}`,
		`{"entity_name":"g","indexed_at":"2026-09-25T00:00:00Z"}`)...)
	// A key with duplicate rows whose multiset differs only in indexed_at goes
	// through the multiset comparison and must normalize there too.
	add(
		changedSinceFixtureRow{"n1", "prior", "content_entity", "entity/dup-churn", `{"n":"a","indexed_at":"t1"}`, false},
		changedSinceFixtureRow{"n1", "prior", "content_entity", "entity/dup-churn", `{"n":"b","indexed_at":"t1"}`, false},
		changedSinceFixtureRow{"n1", "current", "content_entity", "entity/dup-churn", `{"n":"a","indexed_at":"t2"}`, false},
		changedSinceFixtureRow{"n1", "current", "content_entity", "entity/dup-churn", `{"n":"b","indexed_at":"t2"}`, false},
	)
	// Only content_entity is normalized: the same field on another kind is a
	// real payload difference.
	add(pair("file", "file/indexed-at", `{"indexed_at":"t1"}`, `{"indexed_at":"t2"}`)...)
	for i := range rows {
		rows[i].scope = "n1"
	}
	insertChangedSinceFixtureRows(ctx, t, tx, rows)

	got := changedSinceCountsByCategory(ctx, t, tx, "n1")
	entities := got[changedsince.CategoryContentEntities]
	if want := (changedsince.Counts{Updated: 1, Unchanged: 2}); entities.Counts != want {
		t.Fatalf("content_entities counts = %+v, want %+v (indexed_at churn must not count as change)", entities.Counts, want)
	}
	if keys := sampleKeys(entities, changedsince.Updated); !slices.Equal(keys, []string{"entity/real-change"}) {
		t.Fatalf("updated content entities = %v, want only the real change", keys)
	}
	files := got[changedsince.CategoryFiles]
	if want := (changedsince.Counts{Updated: 1}); files.Counts != want {
		t.Fatalf("files counts = %+v, want %+v (indexed_at is only normalized on content_entity)", files.Counts, want)
	}
}

// TestChangedSinceExcludesReducerDerivedFactsLive is the #7127 A2 proof:
// reducer-derived rows are written into a generation after it activates, so
// their presence tracks reducer scheduling, not repository change, and the
// diff must not report them as added, updated, or retired. A kind that merely
// starts with "reducer" (no underscore) is not reducer-derived.
func TestChangedSinceExcludesReducerDerivedFactsLive(t *testing.T) {
	ctx, tx := openChangedSinceFixtureTx(t)
	rows := []changedSinceFixtureRow{
		{"n1", "current", "reducer_eshu_search_document", "reducer/doc1", `{"d":1}`, false},
		{"n1", "current", "reducer_workload_identity", "reducer/id1", `{"d":1}`, false},
		{"n1", "prior", "reducer_platform_materialization", "reducer/plat", `{"d":1}`, false},
		{"n1", "current", "reducer_platform_materialization", "reducer/plat", `{"d":2}`, false},
		{"n1", "prior", "reducer_code_drifted_finding", "reducer/drift", `{"d":1}`, false},
		{"n1", "current", "reducer_code_drifted_finding", "reducer/drift", `{"d":1}`, true},
		{"n1", "current", "reducerX_not_derived", "reducerx/added", `{"d":1}`, false},
		{"n1", "prior", "aws_resource", "fact/stays", `{"v":1}`, false},
		{"n1", "current", "aws_resource", "fact/stays", `{"v":1}`, false},
	}
	insertChangedSinceFixtureRows(ctx, t, tx, rows)

	facts := changedSinceCountsByCategory(ctx, t, tx, "n1")[changedsince.CategoryFacts]
	if want := (changedsince.Counts{Added: 1, Unchanged: 1}); facts.Counts != want {
		t.Fatalf("facts counts = %+v, want %+v (reducer_* rows must not classify)", facts.Counts, want)
	}
	if keys := sampleKeys(facts, changedsince.Added); !slices.Equal(keys, []string{"reducerx/added"}) {
		t.Fatalf("added facts = %v, want only the non-reducer-derived kind", keys)
	}
}

// TestChangedSinceRepositorySourceRunIDReportsUpdatedLive documents the ruled
// behavior: the repository fact carries source_run_id, a per-run field that
// reducers consume, so it is not normalized and the repository key reports
// updated on every new run.
func TestChangedSinceRepositorySourceRunIDReportsUpdatedLive(t *testing.T) {
	ctx, tx := openChangedSinceFixtureTx(t)
	rows := []changedSinceFixtureRow{
		{"n1", "prior", "repository", "repository:r", `{"repo_id":"r","source_run_id":"run-1"}`, false},
		{"n1", "current", "repository", "repository:r", `{"repo_id":"r","source_run_id":"run-2"}`, false},
	}
	insertChangedSinceFixtureRows(ctx, t, tx, rows)

	facts := changedSinceCountsByCategory(ctx, t, tx, "n1")[changedsince.CategoryFacts]
	if want := (changedsince.Counts{Updated: 1}); facts.Counts != want {
		t.Fatalf("facts counts = %+v, want %+v", facts.Counts, want)
	}
	if keys := sampleKeys(facts, changedsince.Updated); !slices.Equal(keys, []string{"repository:r"}) {
		t.Fatalf("updated facts = %v, want the repository key", keys)
	}
}

// TestChangedSinceScalarContentEntityPayloadDoesNotErrorLive is the #7127 F4
// proof: jsonb "payload - 'indexed_at'" raises "cannot delete from scalar" on a
// non-object payload, which would fail the whole request instead of one key.
// The normalization applies only to object payloads, so a scalar content_entity
// payload digests as itself: equal scalars are unchanged and different scalars
// are updated.
func TestChangedSinceScalarContentEntityPayloadDoesNotErrorLive(t *testing.T) {
	ctx, tx := openChangedSinceFixtureTx(t)
	rows := []changedSinceFixtureRow{}
	rows = append(rows, pair("content_entity", "entity/scalar-same", `"v"`, `"v"`)...)
	rows = append(rows, pair("content_entity", "entity/scalar-diff", `"v"`, `"w"`)...)
	rows = append(rows, pair("content_entity", "entity/scalar-to-object", `5`, `{"indexed_at":"t"}`)...)
	for i := range rows {
		rows[i].scope = "n1"
	}
	insertChangedSinceFixtureRows(ctx, t, tx, rows)

	entities := changedSinceCountsByCategory(ctx, t, tx, "n1")[changedsince.CategoryContentEntities]
	if want := (changedsince.Counts{Updated: 2, Unchanged: 1}); entities.Counts != want {
		t.Fatalf("content_entities counts = %+v, want %+v", entities.Counts, want)
	}
	if keys := sampleKeys(entities, changedsince.Updated); !slices.Equal(keys, []string{"entity/scalar-diff", "entity/scalar-to-object"}) {
		t.Fatalf("updated content entities = %v", keys)
	}
}
