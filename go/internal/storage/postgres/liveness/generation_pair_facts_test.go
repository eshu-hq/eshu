// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package liveness

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
)

func scannerAnalysisFactRow(factID, scopeID, generationID string, tombstone bool) []any {
	return []any{
		factID,
		scopeID,
		generationID,
		"scanner_worker.analysis",
		"scanner_worker.analysis:" + factID,
		"1.0.0",
		"scanner-worker",
		int64(0),
		"unknown",
		"scanner-worker",
		"fact-key-" + factID,
		"",
		"",
		time.Date(2026, time.April, 28, 8, 0, 0, 0, time.UTC),
		tombstone,
		[]byte(`{"image_digest":"sha256:abc"}`),
	}
}

var scannerPairFixture = []factload.ScopeGenerationPair{
	{ScopeID: "scan-a", GenerationID: "gen-a"},
	{ScopeID: "scan-b", GenerationID: ""},
	{ScopeID: "scan-c", GenerationID: "gen-c"},
}

// TestFactStoreListFactsByKindForScopeGenerationsBatchesInOneQuery pins the
// #13036 storage shape: one UNNEST/WITH ORDINALITY + LATERAL statement per
// call, pair-order output, the closed-enum supply_chain partition literal,
// no LIMIT, and no tombstone filter.
func TestFactStoreListFactsByKindForScopeGenerationsBatchesInOneQuery(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{
				scannerAnalysisFactRow("fact-a1", "scan-a", "gen-a", false),
				scannerAnalysisFactRow("fact-b1", "scan-b", "", true),
				scannerAnalysisFactRow("fact-c1", "scan-c", "gen-c", false),
			}},
		},
	}
	store := NewFactStore(db)

	loaded, err := store.ListFactsByKindForScopeGenerations(
		context.Background(), scannerPairFixture, " scanner_worker.analysis ",
	)
	if err != nil {
		t.Fatalf("ListFactsByKindForScopeGenerations() error = %v, want nil", err)
	}
	if got, want := len(db.queries), 1; got != want {
		t.Fatalf("query count = %d, want %d (one batched statement for every pair)", got, want)
	}
	query := db.queries[0].query
	for _, want := range []string{
		"UNNEST($1::text[], $2::text[]) WITH ORDINALITY AS pair(scope_id, generation_id, ord)",
		"CROSS JOIN LATERAL",
		"scope_id = pair.scope_id",
		"generation_id = pair.generation_id",
		"fact_kind = $3",
		"domain_family IN ('supply_chain')",
		"ORDER BY pair.ord ASC, fact.observed_at ASC, fact.fact_id ASC",
	} {
		if !strings.Contains(query, want) {
			t.Errorf("query missing %q:\n%s", want, query)
		}
	}
	if strings.Contains(query, "LIMIT") {
		t.Errorf("query must not bound rows with LIMIT:\n%s", query)
	}
	if strings.Contains(query, "is_tombstone =") || strings.Contains(query, "NOT fact.is_tombstone") || strings.Contains(query, "is_tombstone IS") {
		t.Errorf("query must not filter tombstones:\n%s", query)
	}
	if strings.Contains(query, allDomainFamiliesPredicateLiteral) {
		t.Errorf("query kept the unnarrowed 8-family literal for a known kind:\n%s", query)
	}

	args := db.queries[0].args
	if got, want := len(args), 3; got != want {
		t.Fatalf("arg count = %d, want %d", got, want)
	}
	scopes, ok := args[0].([]string)
	if !ok {
		t.Fatalf("first arg type = %T, want []string", args[0])
	}
	if got, want := strings.Join(scopes, ","), "scan-a,scan-b,scan-c"; got != want {
		t.Errorf("scope arg = %q, want pairs in order %q", got, want)
	}
	generations, ok := args[1].([]string)
	if !ok {
		t.Fatalf("second arg type = %T, want []string", args[1])
	}
	if got, want := strings.Join(generations, ","), "gen-a,,gen-c"; got != want {
		t.Errorf("generation arg = %q, want %q (empty generation preserved as empty string)", got, want)
	}
	if got, want := args[2], "scanner_worker.analysis"; got != want {
		t.Errorf("kind arg = %v, want trimmed %q", got, want)
	}

	if got, want := len(loaded), 3; got != want {
		t.Fatalf("loaded len = %d, want %d", got, want)
	}
	for i, want := range []string{"fact-a1", "fact-b1", "fact-c1"} {
		if loaded[i].FactID != want {
			t.Errorf("loaded[%d].FactID = %q, want %q (pair order preserved)", i, loaded[i].FactID, want)
		}
	}
	if !loaded[1].IsTombstone {
		t.Error("tombstone row must be returned unfiltered, like ListFactsByKind")
	}
	if loaded[1].GenerationID != "" {
		t.Errorf("loaded[1].GenerationID = %q, want the empty generation preserved", loaded[1].GenerationID)
	}
	if got, ok := loaded[0].Payload["image_digest"].(string); !ok || got != "sha256:abc" {
		t.Errorf("payload image_digest = %v, want the scanned payload", loaded[0].Payload["image_digest"])
	}
}

// TestFactStoreListFactsByKindForScopeGenerationsGuardsEmptyInputs pins that
// no pairs or a blank kind return (nil, nil) without a query, and that a
// store with no database refuses a real read.
func TestFactStoreListFactsByKindForScopeGenerationsGuardsEmptyInputs(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		pairs    []factload.ScopeGenerationPair
		factKind string
	}{
		{name: "nil pairs", pairs: nil, factKind: "scanner_worker.analysis"},
		{name: "empty pairs", pairs: []factload.ScopeGenerationPair{}, factKind: "scanner_worker.analysis"},
		{name: "empty kind", pairs: scannerPairFixture, factKind: ""},
		{name: "blank kind", pairs: scannerPairFixture, factKind: "  "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db := &fakeExecQueryer{}
			store := NewFactStore(db)
			loaded, err := store.ListFactsByKindForScopeGenerations(context.Background(), tc.pairs, tc.factKind)
			if err != nil {
				t.Fatalf("error = %v, want nil", err)
			}
			if loaded != nil {
				t.Fatalf("loaded = %v, want nil", loaded)
			}
			if len(db.queries) != 0 {
				t.Fatalf("queries = %d, want 0 (guard must not query)", len(db.queries))
			}
		})
	}

	t.Run("nil database", func(t *testing.T) {
		t.Parallel()

		store := NewFactStore(nil)
		loaded, err := store.ListFactsByKindForScopeGenerations(
			context.Background(), scannerPairFixture, "scanner_worker.analysis",
		)
		if loaded != nil {
			t.Fatalf("loaded = %v, want nil", loaded)
		}
		if err == nil || !strings.Contains(err.Error(), "fact store database is required") {
			t.Fatalf("error = %v, want the database-required refusal", err)
		}
	})
}

// TestFactStoreListFactsByKindForScopeGenerationsUnknownKindKeepsAllFamilies
// pins the facts/store/filtered.go unknown-kind contract: an unregistered kind
// binds every partition through the full closed-enum literal instead of
// erroring or narrowing to a wrong leaf.
func TestFactStoreListFactsByKindForScopeGenerationsUnknownKindKeepsAllFamilies(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{{rows: nil}}}
	store := NewFactStore(db)
	loaded, err := store.ListFactsByKindForScopeGenerations(
		context.Background(), scannerPairFixture, "kind.not.registered",
	)
	if err != nil {
		t.Fatalf("error = %v, want nil (unknown kinds never error)", err)
	}
	if len(loaded) != 0 {
		t.Fatalf("loaded = %v, want empty", loaded)
	}
	if got, want := len(db.queries), 1; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	if !strings.Contains(db.queries[0].query, "domain_family IN ("+allDomainFamiliesPredicateLiteral+")") {
		t.Errorf("query must keep the full 8-family literal for an unknown kind:\n%s", db.queries[0].query)
	}
}

// TestFactStoreListFactsByKindForScopeGenerationsProtectedSnapshot pins that
// the impact static snapshot splices the protected static scope predicate
// inside the lateral subquery, with no payload-value refusal: the read runs
// and carries the same exclusions as protectedStaticFactsByKindQuery.
func TestFactStoreListFactsByKindForScopeGenerationsProtectedSnapshot(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{scannerAnalysisFactRow("fact-a1", "scan-a", "gen-a", false)}},
		},
	}
	store := NewFactStore(db)
	store.impactStaticSnapshot = true

	loaded, err := store.ListFactsByKindForScopeGenerations(
		context.Background(), scannerPairFixture, facts.ScannerWorkerAnalysisFactKind,
	)
	if err != nil {
		t.Fatalf("error = %v, want nil (no payload-value refusal on this read)", err)
	}
	if got, want := len(loaded), 1; got != want {
		t.Fatalf("loaded len = %d, want %d", got, want)
	}
	query := db.queries[0].query
	if !strings.Contains(query, "scope_id NOT LIKE 'image://derived/%'") {
		t.Errorf("protected query missing the static scope predicate:\n%s", query)
	}
	if !strings.Contains(query, "fact_kind NOT IN ('vulnerability.cve'") {
		t.Errorf("protected query missing the static advisory exclusions:\n%s", query)
	}
	protectedAt := strings.Index(query, "scope_id NOT LIKE")
	lateralAt := strings.Index(query, "CROSS JOIN LATERAL")
	orderAt := strings.Index(query, "ORDER BY pair.ord")
	switch {
	case protectedAt < lateralAt:
		t.Errorf("protected predicate must sit inside the lateral subquery:\n%s", query)
	case protectedAt > orderAt:
		t.Errorf("protected predicate must sit inside the lateral subquery:\n%s", query)
	}
}

// TestFactStoreListFactsByKindForScopeGenerationsWrapsErrors pins the typed
// %w wrap on both the query failure and the row-stream failure, so retry and
// dead-letter classification downstream still see the cause.
func TestFactStoreListFactsByKindForScopeGenerationsWrapsErrors(t *testing.T) {
	t.Parallel()

	boom := errors.New("connection reset")
	for _, tc := range []struct {
		name     string
		response queueFakeRows
	}{
		{name: "query error", response: queueFakeRows{err: boom}},
		{name: "scan error", response: queueFakeRows{
			rows:    [][]any{scannerAnalysisFactRow("fact-a1", "scan-a", "gen-a", false)},
			scanErr: boom,
		}},
		{name: "row stream error", response: queueFakeRows{
			rows:   [][]any{scannerAnalysisFactRow("fact-a1", "scan-a", "gen-a", false)},
			rowErr: boom,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db := &fakeExecQueryer{queryResponses: []queueFakeRows{tc.response}}
			store := NewFactStore(db)
			loaded, err := store.ListFactsByKindForScopeGenerations(
				context.Background(), scannerPairFixture, "scanner_worker.analysis",
			)
			if loaded != nil {
				t.Fatalf("loaded = %v, want nil on error", loaded)
			}
			if !errors.Is(err, boom) {
				t.Fatalf("errors.Is(%v, boom) = false, want the cause wrapped", err)
			}
			if !strings.Contains(err.Error(), "list facts by kind for scope generations") {
				t.Errorf("error = %q, want the read name in the wrap", err)
			}
		})
	}
}

// TestQueueFakeRowsScanAdvancesOnError pins that a scan error still consumes
// the current row so callers (and mutation runs that invert scan-error checks)
// cannot spin forever on rows.Next().
func TestQueueFakeRowsScanAdvancesOnError(t *testing.T) {
	t.Parallel()

	rows := &queueFakeRows{
		rows:    [][]any{scannerAnalysisFactRow("fact-a1", "scan-a", "gen-a", false)},
		scanErr: errors.New("boom"),
	}
	if !rows.Next() {
		t.Fatal("Next() before first scan = false, want true")
	}
	if err := rows.Scan(); err == nil {
		t.Fatal("Scan() error = nil, want scanErr")
	}
	if rows.Next() {
		t.Fatal("Next() after failed single-row Scan() = true, want false")
	}
}
