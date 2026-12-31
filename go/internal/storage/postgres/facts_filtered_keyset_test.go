// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/serviceevidence"
)

// makeConstantObservedAtFactRows builds rows that all carry one observed_at,
// which is what a real generation looks like: every fact is stamped with the
// same collection timestamp, so fact_id is the only column that can order or
// bound a page.
func makeConstantObservedAtFactRows(count int, offset int) [][]any {
	observedAt := time.Date(2026, time.April, 28, 8, 0, 0, 0, time.UTC)
	rows := make([][]any, 0, count)
	for i := 0; i < count; i++ {
		rows = append(rows, []any{
			fmt.Sprintf("fact-%06d", offset+i),
			"scope-123",
			"generation-456",
			"content_entity",
			"content_entity:repo-1:entity",
			"1.0.0",
			"git",
			int64(0),
			"unknown",
			"git",
			"fact-key",
			"file:///repo/path/main.go",
			"record-123",
			observedAt,
			false,
			[]byte(`{"repo_id":"repo-1","entity_id":"entity-1"}`),
		})
	}
	return rows
}

// Every fact in a generation is stamped with the same observed_at, so the
// keyset cursor's leading column never advances and the page can only be
// bounded by fact_id. Postgres will only use the (scope_id, generation_id,
// observed_at, fact_id) index for that bound when the row comparison is a
// plain predicate: wrapping it in `$4 IS NULL OR ...` demotes it to a filter
// under a generic plan, which is where database/sql prepared statements land.
// Then every page scans the whole generation again. See issue #6154.
const keysetGuardFragment = "IS NULL"

// cursorPredicatePattern matches the ONLY acceptable form of the cursor
// predicate: a bare row comparison, nothing else on the line.
//
// Asserting the absence of "IS NULL" alone would ban one spelling of the
// pathology rather than the pathology. Any disjunction in this predicate
// demotes it from an index qual to a filter under a generic plan, so
// `$6::text = ” OR (observed_at, fact_id) > (...)` would restore the
// quadratic scan while containing no "IS NULL" at all.
var cursorPredicatePattern = regexp.MustCompile(
	`(?m)^\s*AND \(observed_at, fact_id\) > \(\$\d+::timestamptz, \$\d+::text\)\s*$`,
)

// assertCursorPredicateIsIndexable fails when a cursor statement's row
// comparison is anything other than a bare predicate.
//
// Only the WHERE clause is scanned. The SELECT list legitimately contains
// COALESCE, and banning it across the whole statement would fail on a
// projection that has nothing to do with the index qual.
func assertCursorPredicateIsIndexable(t *testing.T, name string, query string) {
	t.Helper()

	if !cursorPredicatePattern.MatchString(query) {
		t.Fatalf("%s: cursor predicate is not a bare row comparison:\n%s", name, query)
	}

	whereStart := strings.Index(query, "WHERE ")
	if whereStart < 0 {
		t.Fatalf("%s: no WHERE clause found:\n%s", name, query)
	}
	whereClause := query[whereStart:]
	if orderStart := strings.Index(whereClause, "ORDER BY"); orderStart >= 0 {
		whereClause = whereClause[:orderStart]
	}

	for _, banned := range []string{keysetGuardFragment, " OR ", "COALESCE", "CASE "} {
		if strings.Contains(whereClause, banned) {
			t.Fatalf("%s: cursor predicate must not contain %q, which defeats the index qual:\n%s",
				name, banned, whereClause)
		}
	}
}

func TestListFactsByKindFirstPageAndTailKeysQueryShape(t *testing.T) {
	t.Parallel()

	if strings.Contains(listFactsByKindQuery, keysetGuardFragment) || strings.Contains(listFactsByKindQuery, "observed_at, fact_id) >") {
		t.Fatalf("first-page query must not carry a cursor predicate:\n%s", listFactsByKindQuery)
	}
	if !strings.Contains(listFactsByKindQuery, "ORDER BY observed_at ASC, fact_id ASC") {
		t.Fatalf("first-page query missing stable ordering:\n%s", listFactsByKindQuery)
	}
	if !strings.Contains(protectedStaticFactsByKindQuery, protectedStaticScopeFactPredicate) {
		t.Fatalf("protected first-page query missing static snapshot predicate:\n%s", protectedStaticFactsByKindQuery)
	}

	assertCursorPredicateIsIndexable(t, "listFactsByKindTailKeysQuery", listFactsByKindTailKeysQuery)
	if !strings.Contains(listFactsByKindTailKeysQuery, "SELECT fact_id") {
		t.Fatalf("tail keys query must select only fact_id:\n%s", listFactsByKindTailKeysQuery)
	}
	if strings.Contains(listFactsByKindTailKeysQuery, "payload") {
		t.Fatalf("tail keys query must not touch TOAST payload column:\n%s", listFactsByKindTailKeysQuery)
	}
	if strings.Contains(listFactsByKindTailKeysQuery, "LIMIT") {
		t.Fatalf("tail keys query must run as a single pass without LIMIT:\n%s", listFactsByKindTailKeysQuery)
	}
	if !strings.Contains(listFactsByKindTailKeysQuery, "(observed_at, fact_id) > ($4::timestamptz, $5::text)") {
		t.Fatalf("tail keys query missing bare row comparison:\n%s", listFactsByKindTailKeysQuery)
	}
	if !strings.Contains(listFactsByKindTailKeysQuery, "ORDER BY observed_at ASC, fact_id ASC") {
		t.Fatalf("tail keys query missing stable ordering:\n%s", listFactsByKindTailKeysQuery)
	}
	if !strings.Contains(protectedStaticFactsByKindTailKeysQuery, protectedStaticScopeFactPredicate) {
		t.Fatalf("protected tail keys query missing static snapshot predicate:\n%s", protectedStaticFactsByKindTailKeysQuery)
	}
}

func TestHydrateFactsByIDsQueryTargetsPrimaryKeyWithoutFactKindFilter(t *testing.T) {
	t.Parallel()

	if !strings.Contains(hydrateFactsByIDsQuery, "WHERE fact_id = ANY($1::text[])") {
		t.Fatalf("hydrate query missing primary-key ANY predicate:\n%s", hydrateFactsByIDsQuery)
	}
	if !strings.Contains(hydrateFactsByIDsQuery, "AND (scope_id || '') = $2") ||
		!strings.Contains(hydrateFactsByIDsQuery, "AND (generation_id || '') = $3") {
		t.Fatalf("hydrate query missing non-indexable scope/generation guard:\n%s", hydrateFactsByIDsQuery)
	}
	if !strings.Contains(hydrateFactsByIDsQuery, "ORDER BY observed_at ASC, fact_id ASC") {
		t.Fatalf("hydrate query missing stable ordering:\n%s", hydrateFactsByIDsQuery)
	}
	_, whereClause, found := strings.Cut(hydrateFactsByIDsQuery, "WHERE ")
	if !found {
		t.Fatalf("hydrate query missing WHERE clause:\n%s", hydrateFactsByIDsQuery)
	}
	if strings.Contains(whereClause, "fact_kind") {
		t.Fatalf("hydrate WHERE clause must omit fact_kind so PostgreSQL probes fact_records_pkey:\n%s", whereClause)
	}
	if !strings.Contains(protectedStaticHydrateFactsByIDsQuery, protectedStaticScopeFactPredicate) {
		t.Fatalf("protected hydrate query missing static snapshot predicate:\n%s", protectedStaticHydrateFactsByIDsQuery)
	}
}

func TestListFactsByKindAndPayloadValueCursorQueryKeepsRowCompareIndexable(t *testing.T) {
	t.Parallel()

	assertCursorPredicateIsIndexable(t,
		"listFactsByKindAndPayloadValueCursorQuery", listFactsByKindAndPayloadValueCursorQuery)
	if !strings.Contains(
		listFactsByKindAndPayloadValueCursorQuery,
		"(observed_at, fact_id) > ($6::timestamptz, $7::text)",
	) {
		t.Fatalf(
			"payload-value cursor query missing bare row comparison:\n%s",
			listFactsByKindAndPayloadValueCursorQuery,
		)
	}
}

func TestListFactsByKindAndPayloadValueFirstPageQueryOmitsCursorPredicate(t *testing.T) {
	t.Parallel()

	if strings.Contains(listFactsByKindAndPayloadValueQuery, keysetGuardFragment) {
		t.Fatalf(
			"payload-value first-page query must not carry a cursor guard:\n%s",
			listFactsByKindAndPayloadValueQuery,
		)
	}
	if strings.Contains(listFactsByKindAndPayloadValueQuery, "observed_at, fact_id) >") {
		t.Fatalf(
			"payload-value first-page query must not carry a cursor predicate:\n%s",
			listFactsByKindAndPayloadValueQuery,
		)
	}
}

// First page loads directly; a full first page switches to one tail-key scan
// followed by exact factBatchSize-bounded PK hydration chunks.
func TestFactStoreListFactsByKindSplitsFirstPageTailKeysAndHydrationChunks(t *testing.T) {
	t.Parallel()

	firstPage := makeFactRowsForListFactsByKind(factBatchSize, 0)
	tailChunk := makeFactRowsForListFactsByKind(1, factBatchSize)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: firstPage},
			{rows: factIDRowsFromFactRows(tailChunk)},
			{rows: tailChunk},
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
	if got, want := len(loaded), factBatchSize+1; got != want {
		t.Fatalf("ListFactsByKind() len = %d, want %d", got, want)
	}
	if got, want := len(db.queries), 3; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}

	first := db.queries[0]
	if !strings.Contains(first.query, "LIMIT $4") {
		t.Fatalf("first page did not run bounded first-page query:\n%s", first.query)
	}
	if got, want := len(first.args), 4; got != want {
		t.Fatalf("first page arg count = %d, want %d", got, want)
	}

	tailScan := db.queries[1]
	if !strings.Contains(tailScan.query, "SELECT fact_id") {
		t.Fatalf("tail scan did not run key-only query:\n%s", tailScan.query)
	}
	if got, want := len(tailScan.args), 5; got != want {
		t.Fatalf("tail scan arg count = %d, want %d", got, want)
	}
	if got, want := tailScan.args[4], loaded[factBatchSize-1].FactID; got != want {
		t.Fatalf("tail scan cursor fact_id = %v, want %q", got, want)
	}

	chunk1 := db.queries[2]
	if !strings.Contains(chunk1.query, "WHERE fact_id = ANY($1::text[])") {
		t.Fatalf("chunk 1 did not run PK hydration:\n%s", chunk1.query)
	}
	if got, want := chunk1.args[0].([]string), []string{loaded[factBatchSize].FactID}; !slices.Equal(got, want) {
		t.Fatalf("chunk 1 ids = %v, want %v", got, want)
	}
}

// The payload-value loader carries its own cursor parameters at different
// positions ($6/$7 cursor, $8 limit) than ListFactsByKind ($4/$5, $6). Its
// query text is asserted above, but text alone would not catch the arg slice
// being built in the wrong order at the call site: the statement would be
// valid, the types would line up, and the cursor would silently be wrong.
func TestFactStoreListFactsByKindAndPayloadValueSplitsFirstAndCursorPages(t *testing.T) {
	t.Parallel()

	firstPage := makeConstantObservedAtFactRows(factBatchSize, 0)
	secondPage := makeConstantObservedAtFactRows(3, factBatchSize)
	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: firstPage},
			{rows: secondPage},
		},
	}
	store := NewFactStore(db)

	loaded, err := store.ListFactsByKindAndPayloadValue(
		context.Background(),
		"scope-123",
		"generation-456",
		"content_entity",
		"repo_id",
		[]string{"repo-1"},
	)
	if err != nil {
		t.Fatalf("ListFactsByKindAndPayloadValue() error = %v, want nil", err)
	}
	if got, want := len(loaded), factBatchSize+3; got != want {
		t.Fatalf("ListFactsByKindAndPayloadValue() len = %d, want %d", got, want)
	}
	if got, want := len(db.queries), 2; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}

	first := db.queries[0]
	if strings.Contains(first.query, "observed_at, fact_id) >") {
		t.Fatalf("first page used the cursor query:\n%s", first.query)
	}
	if got, want := len(first.args), 6; got != want {
		t.Fatalf("first page arg count = %d, want %d", got, want)
	}
	if got, want := first.args[5], factBatchSize; got != want {
		t.Fatalf("first page limit arg = %v, want %d", got, want)
	}

	second := db.queries[1]
	if !strings.Contains(second.query, "(observed_at, fact_id) > ($6::timestamptz, $7::text)") {
		t.Fatalf("cursor page missing row comparison:\n%s", second.query)
	}
	if got, want := len(second.args), 8; got != want {
		t.Fatalf("cursor page arg count = %d, want %d", got, want)
	}
	// Positions matter as much as presence.
	if got, want := second.args[2], "content_entity"; got != want {
		t.Fatalf("cursor page fact kind arg = %v, want %v", got, want)
	}
	if got, want := second.args[3], "repo_id"; got != want {
		t.Fatalf("cursor page payload key arg = %v, want %v", got, want)
	}
	if got, want := second.args[5], loaded[factBatchSize-1].ObservedAt; got != want {
		t.Fatalf("cursor page timestamp arg = %v, want %v", got, want)
	}
	if got, want := second.args[6], loaded[factBatchSize-1].FactID; got != want {
		t.Fatalf("cursor page fact ID arg = %v, want %v", got, want)
	}
	if got, want := second.args[7], factBatchSize; got != want {
		t.Fatalf("cursor page limit arg = %v, want %d", got, want)
	}
}

// A generation whose facts all share one observed_at is the shape that made
// pagination quadratic; first-page + single tail-key scan + chunked PK
// hydration must walk it without dropping, reordering, or repeating a row.
func TestFactStoreListFactsByKindPagesConstantObservedAtGeneration(t *testing.T) {
	t.Parallel()

	firstPage := makeConstantObservedAtFactRows(factBatchSize, 0)
	tailChunk1 := makeConstantObservedAtFactRows(factBatchSize, factBatchSize)
	tailChunk2 := makeConstantObservedAtFactRows(7, 2*factBatchSize)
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
		[]string{"content_entity"},
	)
	if err != nil {
		t.Fatalf("ListFactsByKind() error = %v, want nil", err)
	}
	if got, want := len(loaded), 2*factBatchSize+7; got != want {
		t.Fatalf("ListFactsByKind() len = %d, want %d", got, want)
	}
	if got, want := len(db.queries), 4; got != want {
		t.Fatalf("query count = %d, want %d (1 first page + 1 tail key scan + 2 hydration chunks)", got, want)
	}

	seen := make(map[string]struct{}, len(loaded))
	for _, envelope := range loaded {
		if _, duplicate := seen[envelope.FactID]; duplicate {
			t.Fatalf("fact %q returned twice", envelope.FactID)
		}
		seen[envelope.FactID] = struct{}{}
	}

	// Each hydration chunk receives the exact slice of ordered tail keys for that chunk.
	wantChunkLens := []int{factBatchSize, 7}
	offset := factBatchSize
	for i, wantLen := range wantChunkLens {
		chunkIDs := db.queries[i+2].args[0].([]string)
		if got := len(chunkIDs); got != wantLen {
			t.Fatalf("chunk %d id count = %d, want %d", i+1, got, wantLen)
		}
		if got, want := chunkIDs[0], loaded[offset].FactID; got != want {
			t.Fatalf("chunk %d first id = %q, want %q", i+1, got, want)
		}
		if got, want := chunkIDs[wantLen-1], loaded[offset+wantLen-1].FactID; got != want {
			t.Fatalf("chunk %d last id = %q, want %q", i+1, got, want)
		}
		offset += wantLen
	}
}

// verifySkewedScopeHydrateGenericPlansLive proves (#13013) that under skewed
// scope statistics (one large scope + many tiny scopes), all five hydration
// queries stay on the PK under force_generic_plan and reject foreign scope/gen.
func verifySkewedScopeHydrateGenericPlansLive(ctx context.Context, t *testing.T, db *sql.DB, scopeID, genID string, sampleIDs []string, partitioned bool) {
	t.Helper()
	if !partitioned {
		for _, stmt := range []string{
			`ALTER TABLE fact_records ADD COLUMN IF NOT EXISTS domain_family TEXT`,
			`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
SELECT 'skew-noise-' || i || '-' || k, 'scope-noise-' || i, 'gen-noise-' || i, 'file',
       'file:noise:' || i || ':' || k, 'git', 'noise-' || i || '-' || k,
       TIMESTAMPTZ '2026-08-12 14:17:59.452906+00', TIMESTAMPTZ '2026-08-12 14:17:59.452906+00',
       '{}'::jsonb, CASE WHEN i % 2 = 0 THEN 'code' ELSE NULL END
FROM generate_series(1, 1000) AS i, generate_series(1, 2) AS k`,
			`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system, source_fact_key, observed_at, ingested_at, payload, domain_family)
VALUES ('skew-other-gen-1', '` + scopeID + `', 'gen-other-13013', 'file', 'file:other-gen', 'git', 'other-gen',
        TIMESTAMPTZ '2026-08-12 14:17:59.452906+00', TIMESTAMPTZ '2026-08-12 14:17:59.452906+00', '{}'::jsonb, 'code')`,
		} {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("seed pre-524 skewed fixture: %v", err)
			}
		}
	} else {
		for _, stmt := range []string{
			`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
SELECT 'scope-noise-' || i, 'git', 'git', 'k-' || i, 'git', 'pk-noise-' || i, now(), now(), 'active', 'gen-noise-' || i
FROM generate_series(1, 1000) AS i ON CONFLICT DO NOTHING`,
			`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'gen-noise-' || i, 'scope-noise-' || i, 'poll', now(), now(), 'active'
FROM generate_series(1, 1000) AS i ON CONFLICT DO NOTHING`,
			`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
VALUES ('gen-other-13013', '` + scopeID + `', 'poll', now(), now(), 'superseded') ON CONFLICT DO NOTHING`,
			`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
SELECT 'skew-noise-' || i || '-' || k, 'scope-noise-' || i, 'gen-noise-' || i, 'file',
       'file:noise:' || i || ':' || k, '1.0.0', 'git', 1, 'high', 'git', 'noise-' || i || '-' || k,
       now(), now(), FALSE, '{}'::jsonb, 'code'
FROM generate_series(1, 1000) AS i, generate_series(1, 2) AS k`,
			`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version, collector_kind, fencing_token, source_confidence, source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
VALUES ('skew-other-gen-1', '` + scopeID + `', 'gen-other-13013', 'file', 'file:other-gen', '1.0.0', 'git', 1, 'high', 'git', 'other-gen', now(), now(), FALSE, '{}'::jsonb, 'code')`,
		} {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("seed post-524 skewed fixture: %v", err)
			}
		}
	}
	if _, err := db.ExecContext(ctx, `ANALYZE fact_records`); err != nil {
		t.Fatalf("ANALYZE fact_records: %v", err)
	}

	probeIDs := append(append([]string(nil), sampleIDs...), "skew-noise-1-1", "skew-other-gen-1")
	execArgs := fmt.Sprintf("ARRAY['%s']::text[], '%s', '%s'", strings.Join(probeIDs, "','"), scopeID, genID)
	queries := []struct{ name, query string }{
		{"facts_by_kind", hydrateFactsByIDsQuery},
		{"container_image", hydrateScopeContainerImageContentEntityFactsByIDsQuery},
		{"workload_candidate", serviceevidence.HydrateScopeWorkloadCandidateFactsByIDsQuery},
		{"overlay_env", serviceevidence.HydrateScopeOverlayEnvironmentFileFactsByIDsQuery},
		{"code_import", hydrateScopeCodeImportFileFactsByIDsQuery},
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("acquire conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, `SET plan_cache_mode = force_generic_plan`); err != nil {
		t.Fatalf("SET force_generic_plan: %v", err)
	}
	wantPK := "fact_records_pkey"
	if partitioned {
		wantPK = "fact_records_code_pkey"
	}
	for _, tc := range queries {
		plan, bufs := explainPreparedJSONBuffers(ctx, t, conn, "skew_"+tc.name, "(text[], text, text)", tc.query, execArgs)
		if !strings.Contains(plan, "$1") {
			t.Fatalf("%s did not produce a generic plan:\n%s", tc.name, plan)
		}
		if strings.Contains(plan, "scope_generation_idx") || strings.Contains(plan, "scope_id_generation_id") {
			t.Fatalf("%s regressed to scope_generation scan:\n%s", tc.name, plan)
		}
		if (!partitioned || tc.name != "facts_by_kind") && strings.Contains(plan, "Seq Scan") {
			t.Fatalf("%s used Seq Scan:\n%s", tc.name, plan)
		}
		if !strings.Contains(plan, wantPK) {
			t.Fatalf("%s missing %q:\n%s", tc.name, wantPK, plan)
		}
		rows, err := conn.QueryContext(ctx, tc.query, probeIDs, scopeID, genID)
		if err != nil {
			t.Fatalf("%s query error: %v", tc.name, err)
		}
		gotCount := 0
		for rows.Next() {
			env, scanErr := scanFactEnvelopeForLiveParity(rows)
			if scanErr != nil {
				_ = rows.Close()
				t.Fatalf("%s scan error: %v", tc.name, scanErr)
			}
			if env.ScopeID != scopeID || env.GenerationID != genID {
				_ = rows.Close()
				t.Fatalf("%s leaked foreign row %s (%s/%s)", tc.name, env.FactID, env.ScopeID, env.GenerationID)
			}
			gotCount++
		}
		_ = rows.Close()
		if gotCount != len(sampleIDs) {
			t.Fatalf("%s returned %d rows, want %d", tc.name, gotCount, len(sampleIDs))
		}
		t.Logf("#13013 skewed generic-plan PK (%s, partitioned=%v): buffers=%d rows=%d", tc.name, partitioned, bufs, gotCount)
	}
}
