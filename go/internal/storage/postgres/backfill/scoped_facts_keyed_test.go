// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func contentFactRowAt(factID, scopeID, generationID, factKind string, at time.Time, payload string) []any {
	row := contentFactRow(factID, scopeID, generationID, factKind, payload)
	row[13] = at
	return row
}

type keyedCutoverFakeQueryer struct {
	queryBCalls []fakeQueryCall
	queryBPages [][][]any
	// Single-pass v3 budget path (#13037): key scans + chunked hydrate.
	keyAKeys     [][]any
	keyBKeys     [][]any
	budgetFacts  map[string][]any
	keyACalls    []fakeQueryCall
	keyBCalls    []fakeQueryCall
	hydrateCalls []fakeQueryCall
}

func (f *keyedCutoverFakeQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	switch query {
	case ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery,
		ListOnboardedRepoScopedRelationshipFactRecordsCursorPageQuery:
		f.queryBCalls = append(f.queryBCalls, fakeQueryCall{query: query, args: args})
		if len(f.queryBPages) == 0 {
			return &queueFakeRows{}, nil
		}
		page := f.queryBPages[0]
		f.queryBPages = f.queryBPages[1:]
		return &queueFakeRows{rows: page}, nil
	case ListKeyedUnconditionalMarkerCandidateKeysQuery:
		f.keyACalls = append(f.keyACalls, fakeQueryCall{query: query, args: args})
		return &queueFakeRows{rows: f.keyAKeys}, nil
	case ListKeyedCatalogAnchorCandidateKeysQuery:
		f.keyBCalls = append(f.keyBCalls, fakeQueryCall{query: query, args: args})
		return &queueFakeRows{rows: f.keyBKeys}, nil
	case HydratePartitionRelationshipFactRecordsQuery:
		f.hydrateCalls = append(f.hydrateCalls, fakeQueryCall{query: query, args: args})
		ids := args[0].(array.StringArray)
		scopes := args[1].(array.StringArray)
		gens := args[2].(array.StringArray)
		var rows [][]any
		for i := range ids {
			row, ok := f.budgetFacts[ids[i]]
			if !ok || row[1] != scopes[i] || row[2] != gens[i] || row[14] == true {
				continue
			}
			if kind := row[3].(string); kind != "content" && kind != "file" && kind != "gcp_cloud_relationship" {
				continue
			}
			rows = append(rows, row)
		}
		return &queueFakeRows{rows: rows}, nil
	default:
		return nil, errors.New("unexpected query: " + query)
	}
}

func TestKeyedCutoverQueryShapesAndTombstoneGuards(t *testing.T) {
	t.Parallel()

	for name, q := range map[string]string{
		"unpaged": ListKeyedUnconditionalMarkerRelationshipFactRecordsQuery,
		"first":   ListKeyedUnconditionalMarkerRelationshipFactRecordsFirstPageQuery,
		"cursor":  ListKeyedUnconditionalMarkerRelationshipFactRecordsCursorPageQuery,
	} {
		for _, want := range []string{
			"WITH active_marker_candidates AS MATERIALIZED",
			"FROM relationship_reference_candidate_keys AS ref",
			"ref.keys_version >= 2",
			"ref.um_kind_application",
			"OR ref.um_artifact_argocd",
			"OR ref.um_argocd_applications",
			"OR ref.um_argocd_applicationsets",
			"OR ref.um_flux_git_repositories",
			"COALESCE(scope.active_generation_id, latest_gen.generation_id) = ref.generation_id",
			"fact.is_tombstone = FALSE",
			"ORDER BY fact.observed_at ASC, fact.fact_id ASC",
		} {
			if !strings.Contains(q, want) {
				t.Fatalf("Query A (%s) missing %q", name, want)
			}
		}
		if strings.Contains(q, "LIKE ANY") {
			t.Fatalf("Query A (%s) must not carry a LIKE ANY array predicate", name)
		}
	}

	for name, q := range map[string]string{
		"unpaged": ListKeyedCatalogAnchorRelationshipFactRecordsQuery,
		"first":   ListKeyedCatalogAnchorRelationshipFactRecordsFirstPageQuery,
		"cursor":  ListKeyedCatalogAnchorRelationshipFactRecordsCursorPageQuery,
	} {
		for _, want := range []string{
			"WITH active_anchor_candidates AS MATERIALIZED",
			"FROM relationship_reference_candidate_keys AS ref",
			"ref.keys_version >= 3",
			"ref.reference_tokens && $1::text[]",
			"COALESCE(scope.active_generation_id, latest_gen.generation_id) = ref.generation_id",
			"fact.is_tombstone = FALSE",
			"ORDER BY fact.observed_at ASC, fact.fact_id ASC",
		} {
			if !strings.Contains(q, want) {
				t.Fatalf("Keyed Query B (%s) missing %q", name, want)
			}
		}
		if strings.Contains(q, "LIKE ANY") {
			t.Fatalf("Keyed Query B (%s) must not carry a LIKE ANY predicate", name)
		}
	}

	if !strings.Contains(ListOnboardedRepoScopedRelationshipFactRecordsQuery, "AND fact.is_tombstone = FALSE") {
		t.Fatal("anchorScopedRelationshipFactSelectBody missing AND fact.is_tombstone = FALSE")
	}
	if !strings.Contains(DeferredRelationshipKeyFallbackProbeSQL, "AND fact.is_tombstone = FALSE") {
		t.Fatal("DeferredRelationshipKeyFallbackProbeSQL missing AND fact.is_tombstone = FALSE")
	}
}

func TestLoadAnchorScopedRelationshipFactsEmptyAnchorsSkipsQueries(t *testing.T) {
	t.Parallel()

	q := &keyedCutoverFakeQueryer{}
	loaded, stats, err := LoadAnchorScopedRelationshipFactsBudget(
		context.Background(), q, nil, nil, RelationshipFactLoadBudget{},
	)
	if err != nil || loaded != nil || stats.Rows != 0 || stats.Bytes != 0 {
		t.Fatalf("got (%v, %+v, %v), want (nil, zero, nil)", loaded, stats, err)
	}
	if len(q.keyACalls) != 0 || len(q.keyBCalls) != 0 || len(q.queryBCalls) != 0 {
		t.Fatalf("empty anchors must issue zero queries: keyA=%d keyB=%d B_legacy=%d",
			len(q.keyACalls), len(q.keyBCalls), len(q.queryBCalls))
	}
}

func TestLoadAnchorScopedRelationshipFactsKeyedMergesDedupsSortsAndChargesBudgetOnce(t *testing.T) {
	t.Parallel()

	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "payments-api"}},
	}
	t1 := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	pOverlap := `{"content_path":"app.yaml","content_body":"kind: Application\npayments-api"}`
	pMarker := `{"content_path":"m.yaml","content_body":"kind: Application"}`
	pAnchor := `{"content_path":"a.tf","content_body":"payments-api"}`

	q := &keyedCutoverFakeQueryer{
		keyAKeys: [][]any{keyRow("s-1", "g-1", "f-overlap"), keyRow("s-1", "g-1", "f-marker")},
		// f-overlap is returned by both key scans; it must hydrate and charge once.
		keyBKeys: [][]any{keyRow("s-1", "g-1", "f-anchor"), keyRow("s-1", "g-1", "f-overlap")},
		budgetFacts: factsByID(
			contentFactRowAt("f-overlap", "s-1", "g-1", "content", t2, pOverlap),
			contentFactRowAt("f-marker", "s-1", "g-1", "content", t3, pMarker),
			contentFactRowAt("f-anchor", "s-1", "g-1", "content", t1, pAnchor),
		),
	}

	exactUniqueBytes := int64(len(pOverlap) + len(pMarker) + len(pAnchor))
	loaded, stats, err := LoadAnchorScopedRelationshipFactsBudget(
		context.Background(), q, catalog, catalog, RelationshipFactLoadBudget{MaxBytes: exactUniqueBytes},
	)
	if err != nil {
		t.Fatalf("keyed load with exact unique budget failed: %v", err)
	}
	if len(q.keyACalls) != 1 || len(q.keyBCalls) != 1 || len(q.queryBCalls) != 0 {
		t.Fatalf("keyA=%d keyB=%d B_legacy=%d, want 1/1/0",
			len(q.keyACalls), len(q.keyBCalls), len(q.queryBCalls))
	}
	if len(q.hydrateCalls) != 1 {
		t.Fatalf("hydrate calls = %d, want 1 chunk for 3 unique keys at default page size", len(q.hydrateCalls))
	}
	// Verify keyed Query B receives exact raw tokens (no % wrapping and no unconditional markers).
	tokenArgs := q.keyBCalls[0].args[0].(array.StringArray)
	for _, term := range tokenArgs {
		if strings.HasPrefix(term, "%") || strings.HasSuffix(term, "%") {
			t.Fatalf("Keyed Query B must pass exact tokens, not LIKE pattern %q", term)
		}
		for _, marker := range relationships.UnconditionalPayloadMarkers() {
			if strings.Contains(term, marker) {
				t.Fatalf("Keyed Query B must omit unconditional marker %q, got %v", marker, []string(tokenArgs))
			}
		}
	}
	// Verify deterministic sort by (ObservedAt ASC, FactID ASC) and deduplication.
	wantIDs := []string{"f-anchor", "f-overlap", "f-marker"}
	if len(loaded) != len(wantIDs) {
		t.Fatalf("loaded %d facts, want %d", len(loaded), len(wantIDs))
	}
	for i, want := range wantIDs {
		if loaded[i].FactID != want {
			t.Fatalf("loaded[%d].FactID = %q, want %q", i, loaded[i].FactID, want)
		}
	}
	if stats.Rows != 3 || stats.Bytes != exactUniqueBytes {
		t.Fatalf("stats = %+v, want rows=3 bytes=%d", stats, exactUniqueBytes)
	}

	// One byte less must fail loudly with ErrRelationshipFactLoadBudgetExceeded.
	qTight := &keyedCutoverFakeQueryer{
		keyAKeys: [][]any{keyRow("s-1", "g-1", "f-overlap")},
		keyBKeys: [][]any{keyRow("s-1", "g-1", "f-anchor")},
		budgetFacts: factsByID(
			contentFactRowAt("f-overlap", "s-1", "g-1", "content", t2, pOverlap),
			contentFactRowAt("f-anchor", "s-1", "g-1", "content", t1, pAnchor),
		),
	}
	_, tightStats, err := LoadAnchorScopedRelationshipFactsBudget(
		context.Background(), qTight, catalog, catalog, RelationshipFactLoadBudget{MaxBytes: int64(len(pOverlap))},
	)
	if !errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("tight budget err = %v, want ErrRelationshipFactLoadBudgetExceeded", err)
	}
	// Hydration order is key order (f-anchor before f-overlap); the breaching
	// row is counted in stats.Rows/Bytes.
	if tightStats.Rows != 2 || tightStats.Bytes != int64(len(pAnchor)+len(pOverlap)) {
		t.Fatalf("tight stats = %+v, want rows=2 bytes=%d", tightStats, len(pAnchor)+len(pOverlap))
	}
}

func TestLoadAnchorScopedRelationshipFactsRoutesOversizedAnchorsToLegacyArm(t *testing.T) {
	t.Parallel()

	oversizedAlias := strings.Repeat("a", relationships.MaxCatalogReferenceTokenBytes+16)
	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "payments-api", oversizedAlias}},
	}
	q := &keyedCutoverFakeQueryer{
		keyBKeys:    [][]any{keyRow("s-1", "g-1", "f-keyed")},
		budgetFacts: factsByID(contentFactRow("f-keyed", "s-1", "g-1", "content", `{"content_body":"payments-api"}`)),
		queryBPages: [][][]any{
			{contentFactRow("f-oversized", "s-2", "g-2", "content", `{"content_body":"`+oversizedAlias+`"}`)},
		},
	}

	loaded, _, err := LoadAnchorScopedRelationshipFactsBudget(
		context.Background(), q, catalog, catalog, RelationshipFactLoadBudget{},
	)
	if err != nil {
		t.Fatalf("mixed normal+oversized load failed: %v", err)
	}
	if len(q.keyACalls) != 1 || len(q.keyBCalls) != 1 || len(q.queryBCalls) != 1 {
		t.Fatalf("keyA=%d keyB=%d B_legacy=%d, want 1/1/1",
			len(q.keyACalls), len(q.keyBCalls), len(q.queryBCalls))
	}
	keyedTerms := q.keyBCalls[0].args[0].(array.StringArray)
	for _, term := range keyedTerms {
		if len(term) > relationships.MaxCatalogReferenceTokenBytes {
			t.Fatalf("oversized anchor leaked into keyed GIN arm: len=%d", len(term))
		}
	}
	legacyTerms := q.queryBCalls[0].args[0].(array.StringArray)
	if len(legacyTerms) != 1 || legacyTerms[0] != "%"+oversizedAlias+"%" {
		t.Fatalf("legacy LIKE arm terms = %v, want only oversized anchor", []string(legacyTerms))
	}
	if len(loaded) != 2 {
		t.Fatalf("loaded %d facts, want 2", len(loaded))
	}
}

func TestLoadAnchorScopedKeyedBudgetChunkedWholeLoadBreach(t *testing.T) {
	t.Parallel()

	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "payments-api"}},
	}
	pA := `{"content_body":"aaaa"}`
	pB := `{"content_body":"bbbbbbbb"}`
	pC := `{"content_body":"cc"}`
	q := &keyedCutoverFakeQueryer{
		// Unsorted key input; the consumer sorts to (s-1,f-a),(s-1,f-b),(s-2,f-c).
		keyAKeys: [][]any{keyRow("s-2", "g-2", "f-c"), keyRow("s-1", "g-1", "f-b")},
		keyBKeys: [][]any{keyRow("s-1", "g-1", "f-a")},
		budgetFacts: factsByID(
			contentFactRow("f-a", "s-1", "g-1", "content", pA),
			contentFactRow("f-b", "s-1", "g-1", "file", pB),
			contentFactRow("f-c", "s-2", "g-2", "content", pC),
		),
	}
	// Budget covers exactly the first chunk (f-a+f-b at pageSize=2); f-c in the
	// second chunk breaches the whole-load budget and is counted, not returned.
	loaded, stats, err := LoadAnchorScopedRelationshipFactsBudgetPaged(
		context.Background(), q, catalog, catalog,
		RelationshipFactLoadBudget{MaxBytes: int64(len(pA) + len(pB))}, 2,
	)
	if !errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("err = %v, want ErrRelationshipFactLoadBudgetExceeded", err)
	}
	if loaded != nil {
		t.Fatalf("loaded = %v, want nil on budget breach", loaded)
	}
	if stats.Rows != 3 || stats.Bytes != int64(len(pA)+len(pB)+len(pC)) {
		t.Fatalf("stats = %+v, want rows=3 bytes=%d", stats, len(pA)+len(pB)+len(pC))
	}
	if len(q.keyACalls) != 1 || len(q.keyBCalls) != 1 || len(q.hydrateCalls) != 2 {
		t.Fatalf("keyA=%d keyB=%d hydrate=%d, want 1/1/2",
			len(q.keyACalls), len(q.keyBCalls), len(q.hydrateCalls))
	}
	if got := classifyAnchorScopedPageError(context.Background(), ErrRelationshipFactLoadBudgetExceeded); !errors.Is(got, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("classify budget error = %v, want sentinel preserved", got)
	}
}

func TestLoadAnchorScopedKeyedBudgetMixedKindsDeterministicSort(t *testing.T) {
	t.Parallel()

	oversizedAlias := strings.Repeat("z", relationships.MaxCatalogReferenceTokenBytes+4)
	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "payments-api", oversizedAlias}},
	}
	t1 := time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 2, 2, 0, 0, 0, time.UTC)
	p := `{"content_body":"payments-api"}`
	pOver := `{"content_body":"` + oversizedAlias + `"}`
	q := &keyedCutoverFakeQueryer{
		keyAKeys: [][]any{keyRow("s-1", "g-1", "f-um")},
		keyBKeys: [][]any{keyRow("s-1", "g-1", "f-gcp"), keyRow("s-1", "g-1", "f-anc")},
		budgetFacts: factsByID(
			contentFactRowAt("f-um", "s-1", "g-1", "content", t2, p),
			contentFactRowAt("f-gcp", "s-1", "g-1", "gcp_cloud_relationship", t1, p),
			contentFactRowAt("f-anc", "s-1", "g-1", "content", t1, p),
		),
		queryBPages: [][][]any{{contentFactRowAt("f-legacy", "s-9", "g-9", "content", t1, pOver)}},
	}
	loaded, stats, err := LoadAnchorScopedRelationshipFactsBudgetPaged(
		context.Background(), q, catalog, catalog, RelationshipFactLoadBudget{}, 2,
	)
	if err != nil {
		t.Fatalf("mixed load: %v", err)
	}
	// (ObservedAt, FactID): t1 group sorted by FactID, then the t2 marker fact.
	want := []string{"f-anc", "f-gcp", "f-legacy", "f-um"}
	if len(loaded) != len(want) {
		t.Fatalf("loaded %d facts, want %d (%+v)", len(loaded), len(want), loaded)
	}
	for i, id := range want {
		if loaded[i].FactID != id {
			t.Fatalf("loaded[%d] = %q, want %q", i, loaded[i].FactID, id)
		}
	}
	if stats.Rows != 4 {
		t.Fatalf("stats.Rows = %d, want 4", stats.Rows)
	}
	if len(q.queryBCalls) != 1 {
		t.Fatalf("legacy oversized calls = %d, want 1", len(q.queryBCalls))
	}
}

func TestLoadAnchorScopedKeyedBudgetDedupsSharedFactIDAcrossLegacyArm(t *testing.T) {
	t.Parallel()

	oversizedAlias := strings.Repeat("q", relationships.MaxCatalogReferenceTokenBytes+4)
	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "payments-api", oversizedAlias}},
	}
	t1 := time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC)
	p := `{"content_body":"payments-api ` + oversizedAlias + `"}`
	// Keyed hydration returns f-shared; legacy oversized arm also returns f-shared
	// plus distinct f-legacy. Shared seen set must dedup f-shared to one row.
	q := &keyedCutoverFakeQueryer{
		keyBKeys: [][]any{keyRow("s-1", "g-1", "f-shared")},
		budgetFacts: factsByID(
			contentFactRowAt("f-shared", "s-1", "g-1", "content", t1, p),
		),
		queryBPages: [][][]any{{
			contentFactRowAt("f-shared", "s-1", "g-1", "content", t1, p),
			contentFactRowAt("f-legacy", "s-9", "g-9", "content", t1, p),
		}},
	}
	loaded, stats, err := LoadAnchorScopedRelationshipFactsBudgetPaged(
		context.Background(), q, catalog, catalog, RelationshipFactLoadBudget{}, 4,
	)
	if err != nil {
		t.Fatalf("cross-arm dedup load: %v", err)
	}
	want := []string{"f-legacy", "f-shared"}
	if len(loaded) != len(want) || stats.Rows != 2 {
		t.Fatalf("loaded=%d stats.Rows=%d, want 2 (%v)", len(loaded), stats.Rows, want)
	}
	for i, id := range want {
		if loaded[i].FactID != id {
			t.Fatalf("loaded[%d] = %q, want %q", i, loaded[i].FactID, id)
		}
	}
}
