// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestFactStoreListFactsByKindFiltersFactKinds(t *testing.T) {
	t.Parallel()

	factRow := []any{
		"fact-1",
		"scope-123",
		"generation-456",
		"content_entity",
		"content_entity:repo-1:entity-1",
		"1.0.0",
		"git",
		int64(0),
		"unknown",
		"git",
		"fact-key",
		"file:///repo/path/main.go",
		"record-123",
		time.Date(2026, time.April, 28, 8, 0, 0, 0, time.UTC),
		false,
		[]byte(`{"repo_id":"repo-1","entity_id":"entity-1"}`),
	}
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{factRow}},
		},
	}
	store := NewFactStore(db)

	loaded, err := store.ListFactsByKind(
		context.Background(),
		"scope-123",
		"generation-456",
		[]string{"repository", "content_entity"},
	)
	if err != nil {
		t.Fatalf("ListFactsByKind() error = %v, want nil", err)
	}
	if got, want := len(loaded), 1; got != want {
		t.Fatalf("ListFactsByKind() len = %d, want %d", got, want)
	}
	if got, want := loaded[0].FactKind, "content_entity"; got != want {
		t.Fatalf("ListFactsByKind()[0].FactKind = %q, want %q", got, want)
	}
	if got, want := len(db.queries), 1; got != want {
		t.Fatalf("query count = %d, want %d (single fast-path query for < pageSize rows)", got, want)
	}
	firstQuery := db.queries[0].query
	if !strings.Contains(firstQuery, "fact_kind = ANY($3::text[])") {
		t.Fatalf("first query = %q, want fact_kind ANY filter", firstQuery)
	}
	if !strings.Contains(firstQuery, "ORDER BY observed_at ASC, fact_id ASC") {
		t.Fatalf("first query = %q, want stable fact ordering", firstQuery)
	}
	if !strings.Contains(firstQuery, "LIMIT $4") {
		t.Fatalf("first query = %q, want LIMIT $4", firstQuery)
	}
	kinds, ok := db.queries[0].args[2].([]string)
	if !ok {
		t.Fatalf("third first-query arg type = %T, want []string", db.queries[0].args[2])
	}
	if got, want := strings.Join(kinds, ","), "repository,content_entity"; got != want {
		t.Fatalf("fact kind arg = %q, want %q", got, want)
	}
	// Both kinds resolve to the code family, so the rendered first page
	// carries the closed-enum literal (no family parameter).
	if !strings.Contains(firstQuery, "AND domain_family IN ('code')") {
		t.Fatalf("first query = %q, want closed-enum literal IN ('code')", firstQuery)
	}
}

func TestFactStoreListFactsByKindEmptyTailSkipsHydration(t *testing.T) {
	t.Parallel()

	firstPage := makeFactRowsForListFactsByKind(factBatchSize, 0)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: firstPage},
			{rows: nil},
		},
	}
	store := NewFactStore(db)

	loaded, err := store.ListFactsByKind(
		context.Background(),
		"scope-123",
		"generation-456",
		[]string{"file"},
	)
	if err != nil {
		t.Fatalf("ListFactsByKind() error = %v, want nil", err)
	}
	if got, want := len(loaded), factBatchSize; got != want {
		t.Fatalf("ListFactsByKind() len = %d, want %d", got, want)
	}
	if got, want := len(db.queries), 2; got != want {
		t.Fatalf("query count = %d, want %d (1 first page + 1 empty tail scan, no hydration)", got, want)
	}
}

func TestFactStoreListFactsByKindUsesFactBatchSizedChunks(t *testing.T) {
	t.Parallel()

	firstPage := makeFactRowsForListFactsByKind(factBatchSize, 0)
	tailChunk1 := makeFactRowsForListFactsByKind(factBatchSize, factBatchSize)
	tailChunk2 := makeFactRowsForListFactsByKind(1, 2*factBatchSize)
	tailKeys := append(factIDRowsFromFactRows(tailChunk1), factIDRowsFromFactRows(tailChunk2)...)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: firstPage},
			{rows: tailKeys},
			{rows: tailChunk1},
			{rows: tailChunk2},
		},
	}
	store := NewFactStore(db)

	loaded, err := store.ListFactsByKind(
		context.Background(),
		"scope-123",
		"generation-456",
		[]string{"file"},
	)
	if err != nil {
		t.Fatalf("ListFactsByKind() error = %v, want nil", err)
	}
	if got, want := len(loaded), 2*factBatchSize+1; got != want {
		t.Fatalf("ListFactsByKind() len = %d, want %d", got, want)
	}
	if got, want := len(db.queries), 4; got != want {
		t.Fatalf("query count = %d, want %d (1 first page + 1 tail key scan + 2 hydration chunks)", got, want)
	}
	for i, call := range db.queries {
		if !strings.Contains(call.query, "AND domain_family IN ('code')") {
			t.Fatalf("query %d missing closed-enum domain_family literal IN ('code'):\n%s", i, call.query)
		}
	}
	if got, want := len(db.queries[0].args), 4; got != want {
		t.Fatalf("first page arg count = %d, want %d", got, want)
	}
	if got, want := len(db.queries[1].args), 5; got != want {
		t.Fatalf("tail key scan arg count = %d, want %d", got, want)
	}
	if got, want := db.queries[1].args[4], loaded[factBatchSize-1].FactID; got != want {
		t.Fatalf("tail key scan cursor fact_id = %v, want %q", got, want)
	}

	chunk1IDs := db.queries[2].args[0].([]string)
	if got, want := len(chunk1IDs), factBatchSize; got != want {
		t.Fatalf("chunk 1 id count = %d, want %d", got, want)
	}
	if got, want := chunk1IDs[0], loaded[factBatchSize].FactID; got != want {
		t.Fatalf("chunk 1 first id = %q, want %q", got, want)
	}
	if got, want := chunk1IDs[factBatchSize-1], loaded[2*factBatchSize-1].FactID; got != want {
		t.Fatalf("chunk 1 last id = %q, want %q", got, want)
	}

	chunk2IDs := db.queries[3].args[0].([]string)
	if got, want := len(chunk2IDs), 1; got != want {
		t.Fatalf("chunk 2 id count = %d, want %d", got, want)
	}
	if got, want := chunk2IDs[0], loaded[2*factBatchSize].FactID; got != want {
		t.Fatalf("chunk 2 id = %q, want %q", got, want)
	}
	for i, call := range db.queries[2:] {
		if got, want := len(call.args), 3; got != want {
			t.Fatalf("hydrate chunk %d arg count = %d, want %d", i+1, got, want)
		}
		if call.args[1] != "scope-123" || call.args[2] != "generation-456" {
			t.Fatalf("hydrate chunk %d scope/gen = (%v, %v), want (scope-123, generation-456)", i+1, call.args[1], call.args[2])
		}
	}
}

func TestFactStoreListFactsByKindProtectedStaticSnapshotPredicatesAllPhases(t *testing.T) {
	t.Parallel()

	firstPage := makeFactRowsForListFactsByKind(factBatchSize, 0)
	tailChunk := makeFactRowsForListFactsByKind(2, factBatchSize)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: firstPage},
			{rows: factIDRowsFromFactRows(tailChunk)},
			{rows: tailChunk},
		},
	}
	store := NewFactStore(db)
	store.impactStaticSnapshot = true

	loaded, err := store.ListFactsByKind(
		context.Background(),
		"scope-123",
		"generation-456",
		[]string{"file"},
	)
	if err != nil {
		t.Fatalf("ListFactsByKind(protected) error = %v, want nil", err)
	}
	if got, want := len(loaded), factBatchSize+2; got != want {
		t.Fatalf("ListFactsByKind(protected) len = %d, want %d", got, want)
	}
	if got, want := len(db.queries), 3; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	for phase, call := range db.queries {
		if !strings.Contains(call.query, protectedStaticScopeFactPredicate) {
			t.Fatalf("phase %d missing protectedStaticScopeFactPredicate:\n%s", phase+1, call.query)
		}
	}
}

func TestFactStoreListFactsByKindPropagatesPhaseErrors(t *testing.T) {
	t.Parallel()

	t.Run("first_page_error", func(t *testing.T) {
		t.Parallel()

		firstErr := errors.New("first page boom")
		db := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{err: firstErr},
			},
		}
		store := NewFactStore(db)

		_, err := store.ListFactsByKind(context.Background(), "scope-123", "generation-456", []string{"file"})
		if !errors.Is(err, firstErr) {
			t.Fatalf("ListFactsByKind() error = %v, want wrapped %v", err, firstErr)
		}
		if got, want := len(db.queries), 1; got != want {
			t.Fatalf("query count = %d, want %d", got, want)
		}
	})

	t.Run("tail_keys_error", func(t *testing.T) {
		t.Parallel()

		tailErr := errors.New("tail keys boom")
		db := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{rows: makeFactRowsForListFactsByKind(factBatchSize, 0)},
				{err: tailErr},
			},
		}
		store := NewFactStore(db)

		_, err := store.ListFactsByKind(context.Background(), "scope-123", "generation-456", []string{"file"})
		if !errors.Is(err, tailErr) {
			t.Fatalf("ListFactsByKind() error = %v, want wrapped %v", err, tailErr)
		}
		if got, want := len(db.queries), 2; got != want {
			t.Fatalf("query count = %d, want %d", got, want)
		}
	})

	t.Run("hydrate_second_chunk_error", func(t *testing.T) {
		t.Parallel()

		chunk2Err := errors.New("chunk 2 boom")
		firstPage := makeFactRowsForListFactsByKind(factBatchSize, 0)
		tailChunk1 := makeFactRowsForListFactsByKind(factBatchSize, factBatchSize)
		tailChunk2 := makeFactRowsForListFactsByKind(1, 2*factBatchSize)
		tailKeys := append(factIDRowsFromFactRows(tailChunk1), factIDRowsFromFactRows(tailChunk2)...)
		db := &fakeExecQueryer{
			queryResponses: []queueFakeRows{
				{rows: firstPage},
				{rows: tailKeys},
				{rows: tailChunk1},
				{err: chunk2Err},
			},
		}
		store := NewFactStore(db)

		_, err := store.ListFactsByKind(context.Background(), "scope-123", "generation-456", []string{"file"})
		if !errors.Is(err, chunk2Err) {
			t.Fatalf("ListFactsByKind() error = %v, want wrapped %v", err, chunk2Err)
		}
		if got, want := len(db.queries), 4; got != want {
			t.Fatalf("query count = %d, want %d", got, want)
		}
	})

	t.Run("scan_and_rows_err_wrapping", func(t *testing.T) {
		t.Parallel()

		rowCause := errors.New("cursor stream truncated")
		cases := []struct {
			name      string
			responses []queueFakeRows
			wantIs    error
		}{
			{
				name:      "first_page_scan_err",
				responses: []queueFakeRows{{rows: [][]any{{12345}}}},
			},
			{
				name:      "first_page_rows_err",
				responses: []queueFakeRows{{rowErr: rowCause}},
				wantIs:    rowCause,
			},
			{
				name: "tail_keys_scan_err",
				responses: []queueFakeRows{
					{rows: makeFactRowsForListFactsByKind(factBatchSize, 0)},
					{rows: [][]any{{12345}}},
				},
			},
			{
				name: "tail_keys_rows_err",
				responses: []queueFakeRows{
					{rows: makeFactRowsForListFactsByKind(factBatchSize, 0)},
					{rowErr: rowCause},
				},
				wantIs: rowCause,
			},
			{
				name: "hydrate_scan_err",
				responses: []queueFakeRows{
					{rows: makeFactRowsForListFactsByKind(factBatchSize, 0)},
					{rows: [][]any{{"fact-tail-1"}}},
					{rows: [][]any{{12345}}},
				},
			},
			{
				name: "hydrate_rows_err",
				responses: []queueFakeRows{
					{rows: makeFactRowsForListFactsByKind(factBatchSize, 0)},
					{rows: [][]any{{"fact-tail-1"}}},
					{rowErr: rowCause},
				},
				wantIs: rowCause,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				db := &fakeExecQueryer{queryResponses: tc.responses}
				_, err := NewFactStore(db).ListFactsByKind(context.Background(), "scope-123", "generation-456", []string{"file"})
				if err == nil || errors.Unwrap(err) == nil {
					t.Fatalf("ListFactsByKind() error = %v, want wrapped error", err)
				}
				if tc.wantIs != nil && !errors.Is(err, tc.wantIs) {
					t.Fatalf("ListFactsByKind() error = %v, want errors.Is(_, %v)", err, tc.wantIs)
				}
			})
		}
	})
}

func TestFactStoreListFactsByKindAndPayloadValueFiltersTopLevelPayloadValues(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{
				rows: [][]any{{
					"fact-1",
					"scope-123",
					"generation-456",
					"content_entity",
					"content_entity:repo-1:entity-1",
					"1.0.0",
					"git",
					int64(0),
					"unknown",
					"git",
					"fact-key",
					"file:///repo/path/main.go",
					"record-123",
					time.Date(2026, time.April, 28, 8, 0, 0, 0, time.UTC),
					false,
					[]byte(`{"repo_id":"repo-1","entity_id":"entity-1","entity_type":"Class"}`),
				}},
			},
		},
	}
	store := NewFactStore(db)

	loaded, err := store.ListFactsByKindAndPayloadValue(
		context.Background(),
		"scope-123",
		"generation-456",
		"content_entity",
		"entity_type",
		[]string{"Class", "Function"},
	)
	if err != nil {
		t.Fatalf("ListFactsByKindAndPayloadValue() error = %v, want nil", err)
	}
	if got, want := len(loaded), 1; got != want {
		t.Fatalf("ListFactsByKindAndPayloadValue() len = %d, want %d", got, want)
	}
	query := db.queries[0].query
	if !strings.Contains(query, "fact_kind = $3") {
		t.Fatalf("query = %q, want single fact kind filter", query)
	}
	if !strings.Contains(query, "payload ->> $4 = ANY($5::text[])") {
		t.Fatalf("query = %q, want payload value allowlist", query)
	}
	if !strings.Contains(query, "AND domain_family IN ('code')") {
		t.Fatalf("query = %q, want closed-enum domain_family literal IN ('code')", query)
	}
	if got, want := db.queries[0].args[3], "entity_type"; got != want {
		t.Fatalf("payload key arg = %v, want %q", got, want)
	}
	values, ok := db.queries[0].args[4].([]string)
	if !ok {
		t.Fatalf("payload values arg type = %T, want []string", db.queries[0].args[4])
	}
	if got, want := strings.Join(values, ","), "Class,Function"; got != want {
		t.Fatalf("payload values arg = %q, want %q", got, want)
	}
}

func makeFactRowsForListFactsByKind(count int, offset int) [][]any {
	rows := make([][]any, 0, count)
	base := time.Date(2026, time.April, 28, 8, 0, 0, 0, time.UTC)
	for i := 0; i < count; i++ {
		n := offset + i
		rows = append(rows, []any{
			"fact-" + time.Unix(int64(n), 0).UTC().Format("150405"),
			"scope-123",
			"generation-456",
			"file",
			"file:repo-1:path",
			"1.0.0",
			"git",
			int64(0),
			"unknown",
			"git",
			"fact-key",
			"file:///repo/path/main.go",
			"record-123",
			base.Add(time.Duration(n) * time.Second),
			false,
			[]byte(`{"repo_id":"repo-1","relative_path":"main.go"}`),
		})
	}
	return rows
}

func factIDRowsFromFactRows(factRows [][]any) [][]any {
	keys := make([][]any, 0, len(factRows))
	for _, row := range factRows {
		keys = append(keys, []any{row[0]})
	}
	return keys
}
