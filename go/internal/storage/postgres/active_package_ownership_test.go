// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// Compile-time check that *FactStore satisfies the reducer's optional
// scopeCodeImportFileFactLoader seam (#12994).
var _ interface {
	ListScopeCodeImportFileFacts(ctx context.Context, scopeID, generationID string) ([]facts.Envelope, error)
} = (*FactStore)(nil)

// TestFactStoreListActivePackageOwnershipFactsSplitsFirstAndCursorPages pins
// the #11082 statement shape: separate first-page and cursor statements with
// a plain row comparison, driven from fact_records through a MATERIALIZED CTE
// with no inner LIMIT. Every assertion derives from the shipped consts, never
// from a hand-copied query, so the test tracks the statements it guards.
//
// Folding both pages into one `$1 IS NULL OR ...` statement demotes the
// comparison to a filter under the generic plan database/sql prepares, and a
// pre-join LIMIT inside the CTE would silently drop active rows past the
// truncated pre-join set because the paging loop stops on a short post-join
// page (arm C measured 204 of 1200 rows before stopping).
func TestFactStoreListActivePackageOwnershipFactsSplitsFirstAndCursorPages(t *testing.T) {
	t.Parallel()

	for name, query := range map[string]string{
		"first":  listActivePackageOwnershipFactsFirstQuery,
		"cursor": listActivePackageOwnershipFactsCursorQuery,
	} {
		if strings.Contains(query, "IS NULL") {
			t.Fatalf("%s page folds a nullable cursor predicate; keep first and cursor statements split:\n%s", name, query)
		}
		if !strings.Contains(query, "AS MATERIALIZED") {
			t.Fatalf("%s page must stay MATERIALIZED: without it Postgres flattens the CTE into the generation-driven nested loop (60.7ms vs 7.5ms per page on the #11082 fixture):\n%s", name, query)
		}
		cte, _, found := strings.Cut(query, "FROM matching")
		if !found {
			t.Fatalf("%s page lost its drive-from-fact CTE shape:\n%s", name, query)
		}
		if strings.Contains(cte, "LIMIT") {
			t.Fatalf("%s page carries an inner LIMIT before the active-generation join; the paging loop stops on a short post-join page and would silently drop rows:\n%s", name, query)
		}
	}

	if strings.Contains(listActivePackageOwnershipFactsFirstQuery, "$2") {
		t.Fatalf("first page must bind only its limit:\n%s", listActivePackageOwnershipFactsFirstQuery)
	}
	if !strings.Contains(listActivePackageOwnershipFactsFirstQuery, "LIMIT $1") {
		t.Fatalf("first page missing page limit:\n%s", listActivePackageOwnershipFactsFirstQuery)
	}
	if !strings.Contains(listActivePackageOwnershipFactsCursorQuery, "(fact.observed_at, fact.fact_id) > ($1::timestamptz, $2::text)") {
		t.Fatalf("cursor page CTE missing stable pre-join cursor:\n%s", listActivePackageOwnershipFactsCursorQuery)
	}
	if !strings.Contains(listActivePackageOwnershipFactsCursorQuery, "AND (matching.observed_at, matching.fact_id) > ($1::timestamptz, $2::text)") {
		t.Fatalf("cursor page missing stable post-join cursor:\n%s", listActivePackageOwnershipFactsCursorQuery)
	}
	if !strings.Contains(listActivePackageOwnershipFactsCursorQuery, "LIMIT $3") {
		t.Fatalf("cursor page missing page limit:\n%s", listActivePackageOwnershipFactsCursorQuery)
	}
}

func TestFactStoreListActivePackageOwnershipFactsPagesToExhaustion(t *testing.T) {
	t.Parallel()

	firstPage := makeActivePackageOwnershipRows(factBatchSize, 0)
	secondPage := makeActivePackageOwnershipRows(1, factBatchSize)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: firstPage},
			{rows: secondPage},
		},
	}
	store := NewFactStore(db)

	loaded, err := store.ListActivePackageOwnershipFacts(context.Background())
	if err != nil {
		t.Fatalf("ListActivePackageOwnershipFacts() error = %v, want nil", err)
	}
	if got, want := len(loaded), factBatchSize+1; got != want {
		t.Fatalf("ListActivePackageOwnershipFacts() len = %d, want %d", got, want)
	}
	// Stable order survives pagination: rows arrive in (observed_at, fact_id)
	// order across the page boundary.
	for i := 1; i < len(loaded); i++ {
		prev, curr := loaded[i-1], loaded[i]
		if prev.ObservedAt.After(curr.ObservedAt) ||
			(prev.ObservedAt.Equal(curr.ObservedAt) && prev.FactID >= curr.FactID) {
			t.Fatalf("row %d out of order: (%v,%q) before (%v,%q)",
				i, prev.ObservedAt, prev.FactID, curr.ObservedAt, curr.FactID)
		}
	}
	if got, want := len(db.queries), 2; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}

	// The first page binds no cursor, so it runs the cursor-free statement
	// with a single limit arg. Only later pages carry a cursor.
	if !strings.Contains(db.queries[0].query, "LIMIT $1") {
		t.Fatalf("first page missing page limit:\n%s", db.queries[0].query)
	}
	if got, want := len(db.queries[0].args), 1; got != want {
		t.Fatalf("first page arg count = %d, want %d", got, want)
	}
	if got, want := db.queries[0].args[0], factBatchSize; got != want {
		t.Fatalf("first page size arg = %v, want %d", got, want)
	}
	for _, call := range db.queries[1:] {
		if !strings.Contains(call.query, "LIMIT $3") {
			t.Fatalf("cursor page missing page limit:\n%s", call.query)
		}
		if !strings.Contains(call.query, "(fact.observed_at, fact.fact_id) > ($1::timestamptz, $2::text)") {
			t.Fatalf("cursor page missing stable cursor:\n%s", call.query)
		}
		if got, want := call.args[2], factBatchSize; got != want {
			t.Fatalf("page size arg = %v, want %d", got, want)
		}
	}
	if got, want := db.queries[1].args[0], loaded[factBatchSize-1].ObservedAt; got != want {
		t.Fatalf("second page cursor timestamp = %v, want %v", got, want)
	}
	if got, want := db.queries[1].args[1], loaded[factBatchSize-1].FactID; got != want {
		t.Fatalf("second page cursor fact ID = %v, want %v", got, want)
	}
}

// makeActivePackageOwnershipRows builds count positional fact rows in stable
// (observed_at, fact_id) order starting at start, mirroring the projection
// order ScanFactEnvelope reads.
func makeActivePackageOwnershipRows(count int, start int) [][]any {
	base := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	rows := make([][]any, 0, count)
	for i := 0; i < count; i++ {
		n := start + i
		rows = append(rows, []any{
			fmt.Sprintf("fact-ownership-%06d", n),
			"scope-ownership",
			"generation-ownership",
			"package_registry.package",
			"package_registry.package:demo",
			"1.0.0",
			"package-registry",
			int64(0),
			"unknown",
			"package-registry",
			"ownership-demo",
			"",
			"",
			base.Add(time.Duration(n) * time.Second),
			false,
			[]byte(`{"ecosystem":"npm","name":"demo"}`),
		})
	}
	return rows
}

func TestFactStoreListActiveInTreeManifestOwners(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{
				rows: [][]any{
					{"repo-sdk", "package.json", `{"name":"@acme/shared-sdk"}`},
					{"repo-core", "pom.xml", `<project><groupId>com.acme</groupId><artifactId>core-lib</artifactId></project>`},
				},
			},
		},
	}
	store := NewFactStore(db)
	got, err := store.ListActiveInTreeManifestOwners(context.Background())
	if err != nil {
		t.Fatalf("ListActiveInTreeManifestOwners() error = %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d declarations (%+v), want 2", len(got), got)
	}
	if got[0].RepoID != "repo-sdk" || got[0].Ecosystem != "npm" || got[0].PackageName != "@acme/shared-sdk" {
		t.Errorf("got[0] = %+v, want npm @acme/shared-sdk -> repo-sdk", got[0])
	}
	if got[1].RepoID != "repo-core" || got[1].Ecosystem != "maven" || got[1].PackageName != "com.acme:core-lib" {
		t.Errorf("got[1] = %+v, want maven com.acme:core-lib -> repo-core", got[1])
	}
}

func TestFactStoreListScopeCodeImportFileFactsHybridAndErrors(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, time.August, 1, 12, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Second)
	t3 := t2.Add(time.Second)
	fileRow := func(id string, observed time.Time, payload string) []any {
		return []any{
			id,
			"git-repository-scope:repository:r_1",
			"gen-1",
			"file",
			"file:" + id,
			"1.0.0",
			"git",
			int64(0),
			"reported",
			"git",
			id,
			"",
			"",
			observed,
			false,
			[]byte(payload),
		}
	}

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{
				rows: [][]any{
					fileRow("file-1", t1, `{"repo_id":"r_1","relative_path":"src/app.go","language":"go","parsed_file_data":{"imports":[{"name":"github.com/acme/sdk"}]}}`),
					fileRow("file-2", t2, `{"repo_id":"r_1","relative_path":"package.json","parsed_file_data":{"variables":[{"config_kind":"dependency","name":"@acme/sdk"}]}}`),
				},
			},
			{rows: [][]any{{"file-3"}}},
			{rows: [][]any{fileRow("file-3", t3, `{"repo_id":"r_1","relative_path":"src/util.go","parsed_file_data":{}}`)}},
		},
	}

	store := NewFactStore(db)
	loaded, err := store.listScopeCodeImportFileFactsWithPageSize(context.Background(), "git-repository-scope:repository:r_1", "gen-1", 2)
	if err != nil {
		t.Fatalf("listScopeCodeImportFileFactsWithPageSize() error = %v", err)
	}
	if len(loaded) != 3 || len(db.queries) != 3 {
		t.Fatalf("got (len=%d, queries=%d), want (3, 3)", len(loaded), len(db.queries))
	}
	for _, want := range []string{
		"(domain_family = 'code' OR domain_family IS NULL)",
		"fact_kind = 'file'",
		"CROSS JOIN LATERAL (SELECT f.payload #> '{}' AS payload OFFSET 0) AS d",
		"jsonb_to_record",
		"'repo_id', top.repo_id",
		"'relative_path', top.relative_path",
		"'language', top.language",
		"(top.language IS NULL OR jsonb_typeof(top.language) = 'string')",
		"(top.graph_id IS NULL OR jsonb_typeof(top.graph_id) = 'string')",
		"(top.graph_kind IS NULL OR jsonb_typeof(top.graph_kind) = 'string')",
		"(top.is_dependency IS NULL OR jsonb_typeof(top.is_dependency) = 'boolean')",
		"'parsed_file_data'",
		"'imports'",
		"'variables'",
		`pac[k\u212a]age\.json|pom\.xml|composer\.json|pyproject\.toml`,
		"ORDER BY observed_at ASC, fact_id ASC",
		"LIMIT $3",
	} {
		if !strings.Contains(db.queries[0].query, want) {
			t.Fatalf("first-page query missing %q:\n%s", want, db.queries[0].query)
		}
	}
	if strings.Index(db.queries[0].query, "LIMIT $3") > strings.Index(db.queries[0].query, "CROSS JOIN LATERAL") {
		t.Fatalf("first-page query must apply LIMIT $3 before CROSS JOIN LATERAL:\n%s", db.queries[0].query)
	}
	for label, query := range map[string]string{
		"first-page": db.queries[0].query,
		"hydrate":    db.queries[2].query,
	} {
		if got := strings.Count(query, "f.payload"); got != 1 {
			t.Fatalf("%s query references f.payload %d times, want 1:\n%s", label, got, query)
		}
	}
	for _, want := range []string{
		"(domain_family = 'code' OR domain_family IS NULL)",
		"(observed_at, fact_id) > ($3::timestamptz, $4::text)",
	} {
		if !strings.Contains(db.queries[1].query, want) {
			t.Fatalf("tail-keys query missing %q:\n%s", want, db.queries[1].query)
		}
	}
	if got, want := db.queries[1].args[3], "file-2"; got != want {
		t.Fatalf("tail-keys cursor fact_id = %v, want %q", got, want)
	}
	for _, want := range []string{
		"(f.domain_family = 'code' OR f.domain_family IS NULL)",
		"f.fact_id = ANY($1::text[])",
		"(f.scope_id || '') = $2",
		"(f.generation_id || '') = $3",
		"CROSS JOIN LATERAL (SELECT f.payload #> '{}' AS payload OFFSET 0) AS d",
	} {
		if !strings.Contains(db.queries[2].query, want) {
			t.Fatalf("hydrate query missing %q:\n%s", want, db.queries[2].query)
		}
	}

	// Short first page finishes in one query without tail-keys.
	shortDB := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{rows: [][]any{fileRow("file-1", t1, `{}`)}}},
	}
	shortLoaded, err := NewFactStore(shortDB).listScopeCodeImportFileFactsWithPageSize(context.Background(), "s", "g", 0)
	if err != nil || len(shortLoaded) != 1 || len(shortDB.queries) != 1 {
		t.Fatalf("short page = (len=%d, queries=%d, err=%v), want (1, 1, nil)", len(shortLoaded), len(shortDB.queries), err)
	}

	// Exact page boundary with empty tail-keys skips hydration.
	exactDB := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{fileRow("file-1", t1, `{}`)}},
			{rows: nil},
		},
	}
	exactLoaded, err := NewFactStore(exactDB).listScopeCodeImportFileFactsWithPageSize(context.Background(), "s", "g", 1)
	if err != nil || len(exactLoaded) != 1 || len(exactDB.queries) != 2 {
		t.Fatalf("exact page = (len=%d, queries=%d, err=%v), want (1, 2, nil)", len(exactLoaded), len(exactDB.queries), err)
	}

	// Empty scope or generation short-circuits without hitting Postgres.
	empty, err := store.ListScopeCodeImportFileFacts(context.Background(), " ", "gen-1")
	if err != nil || len(empty) != 0 || len(db.queries) != 3 {
		t.Fatalf("empty scope = (%v, %v, queries=%d), want (nil, nil, 3)", empty, err, len(db.queries))
	}
	emptyGen, err := store.ListScopeCodeImportFileFacts(context.Background(), "s", " ")
	if err != nil || len(emptyGen) != 0 || len(db.queries) != 3 {
		t.Fatalf("empty gen = (%v, %v, queries=%d), want (nil, nil, 3)", emptyGen, err, len(db.queries))
	}

	// Nil database and wrapped query / rows.Err() / scan errors across all 3 phases.
	if _, err := (FactStore{}).ListScopeCodeImportFileFacts(context.Background(), "s", "g"); err == nil {
		t.Fatal("nil database error = nil, want error")
	}
	boom := errors.New("boom")
	rowBoom := errors.New("row-boom")
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{err: boom}}}).ListScopeCodeImportFileFacts(context.Background(), "s", "g"); !errors.Is(err, boom) {
		t.Fatalf("first-page query err = %v, want %v", err, boom)
	}
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{rowErr: rowBoom}}}).ListScopeCodeImportFileFacts(context.Background(), "s", "g"); !errors.Is(err, rowBoom) {
		t.Fatalf("first-page row err = %v, want %v", err, rowBoom)
	}
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{"short-row"}}}}}).ListScopeCodeImportFileFacts(context.Background(), "s", "g"); err == nil || errors.Unwrap(err) == nil {
		t.Fatalf("first-page scan err = %v, want wrapped error", err)
	}
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{fileRow("file-1", t1, `{}`)}}, {err: boom}}}).listScopeCodeImportFileFactsWithPageSize(context.Background(), "s", "g", 1); !errors.Is(err, boom) {
		t.Fatalf("tail-keys query err = %v, want %v", err, boom)
	}
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{fileRow("file-1", t1, `{}`)}}, {rowErr: rowBoom}}}).listScopeCodeImportFileFactsWithPageSize(context.Background(), "s", "g", 1); !errors.Is(err, rowBoom) {
		t.Fatalf("tail-keys row err = %v, want %v", err, rowBoom)
	}
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{fileRow("file-1", t1, `{}`)}}, {rows: [][]any{{"a", "extra"}}}}}).listScopeCodeImportFileFactsWithPageSize(context.Background(), "s", "g", 1); err == nil || errors.Unwrap(err) == nil {
		t.Fatalf("tail-keys scan err = %v, want wrapped error", err)
	}
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{fileRow("file-1", t1, `{}`)}}, {rows: [][]any{{"file-2"}}}, {err: boom}}}).listScopeCodeImportFileFactsWithPageSize(context.Background(), "s", "g", 1); !errors.Is(err, boom) {
		t.Fatalf("hydrate query err = %v, want %v", err, boom)
	}
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{fileRow("file-1", t1, `{}`)}}, {rows: [][]any{{"file-2"}}}, {rowErr: rowBoom}}}).listScopeCodeImportFileFactsWithPageSize(context.Background(), "s", "g", 1); !errors.Is(err, rowBoom) {
		t.Fatalf("hydrate row err = %v, want %v", err, rowBoom)
	}
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{fileRow("file-1", t1, `{}`)}}, {rows: [][]any{{"file-2"}}}, {rows: [][]any{{"short-row"}}}}}).listScopeCodeImportFileFactsWithPageSize(context.Background(), "s", "g", 1); err == nil || errors.Unwrap(err) == nil {
		t.Fatalf("hydrate scan err = %v, want wrapped error", err)
	}
}
