// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// keyedStreamFakeQueryer serves the #12951 single-pass key scans and the
// cross-partition hydration statement. Hydration emulates the SQL contract
// against facts: the inner join on fact_id, the per-candidate scope_id and
// generation_id match, the fact_kind and is_tombstone filters, and
// ORDER BY candidate.ord (rows come back in key order).
type keyedStreamFakeQueryer struct {
	queryAKeys   [][]any
	queryBKeys   [][]any
	facts        map[string][]any
	hydratePages [][][]any
	legacyPages  [][][]any
	keySleep     time.Duration
	hydrateSleep time.Duration
	keyErr       error
	hydrateErr   error

	totalQueries int
	queryACalls  []fakeQueryCall
	queryBCalls  []fakeQueryCall
	hydrateCalls []fakeQueryCall
	legacyCalls  []fakeQueryCall
}

func sleepOrDone(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// advancingFakeRows consumes a row even when Scan fails, the way database/sql
// rows advance on Next. queueFakeRows does not, so a swallowed scan error
// would otherwise spin forever instead of failing the test.
type advancingFakeRows struct {
	queueFakeRows
}

func (r *advancingFakeRows) Scan(dest ...any) error {
	err := r.queueFakeRows.Scan(dest...)
	if err != nil {
		r.index++
	}
	return err
}

func fakeRows(rows [][]any) *advancingFakeRows {
	return &advancingFakeRows{queueFakeRows: queueFakeRows{rows: rows}}
}

func (f *keyedStreamFakeQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	f.totalQueries++
	if f.totalQueries > 64 {
		// Panic rather than return an error: a regression that swallows a
		// query error and retries would otherwise loop until the test timeout.
		panic("keyedStreamFakeQueryer exceeded 64 queries")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch query {
	case RelationshipReferenceCandidateKeysReadySQL:
		marker, _ := args[0].(string)
		return fakeRows([][]any{{marker == RelationshipReferenceCandidateKeyBackfillMarker}}), nil
	case ListKeyedUnconditionalMarkerCandidateKeysQuery, ListKeyedCatalogAnchorCandidateKeysQuery:
		if err := sleepOrDone(ctx, f.keySleep); err != nil {
			return nil, err
		}
		call := fakeQueryCall{query: query, args: args}
		keys := f.queryAKeys
		if query == ListKeyedCatalogAnchorCandidateKeysQuery {
			f.queryBCalls = append(f.queryBCalls, call)
			keys = f.queryBKeys
		} else {
			f.queryACalls = append(f.queryACalls, call)
		}
		if f.keyErr != nil {
			return nil, f.keyErr
		}
		return fakeRows(keys), nil
	case HydratePartitionRelationshipFactRecordsQuery:
		if err := sleepOrDone(ctx, f.hydrateSleep); err != nil {
			return nil, err
		}
		f.hydrateCalls = append(f.hydrateCalls, fakeQueryCall{query: query, args: args})
		if f.hydrateErr != nil {
			return nil, f.hydrateErr
		}
		if len(f.hydratePages) > 0 {
			page := f.hydratePages[0]
			f.hydratePages = f.hydratePages[1:]
			return fakeRows(page), nil
		}
		ids := args[0].(array.StringArray)
		scopes := args[1].(array.StringArray)
		generations := args[2].(array.StringArray)
		var rows [][]any
		for i := range ids {
			row, ok := f.facts[ids[i]]
			if !ok || row[1] != scopes[i] || row[2] != generations[i] || row[14] == true {
				continue
			}
			if kind := row[3].(string); kind != "content" && kind != "file" && kind != "gcp_cloud_relationship" {
				continue
			}
			rows = append(rows, row)
		}
		return fakeRows(rows), nil
	case ListOnboardedRepoScopedRelationshipFactRecordsByPartitionFirstPageQuery,
		ListOnboardedRepoScopedRelationshipFactRecordsByPartitionCursorPageQuery:
		f.legacyCalls = append(f.legacyCalls, fakeQueryCall{query: query, args: args})
		if len(f.legacyPages) == 0 {
			return fakeRows(nil), nil
		}
		page := f.legacyPages[0]
		f.legacyPages = f.legacyPages[1:]
		return fakeRows(page), nil
	default:
		return nil, errors.New("unexpected query: " + query)
	}
}

func keyRow(scopeID, generationID, factID string) []any {
	return []any{scopeID, generationID, factID}
}

func factsByID(rows ...[]any) map[string][]any {
	out := make(map[string][]any, len(rows))
	for _, row := range rows {
		out[row[0].(string)] = row
	}
	return out
}

func hydrateIDs(t *testing.T, calls []fakeQueryCall) []string {
	t.Helper()
	out := make([]string, len(calls))
	for i, call := range calls {
		ids := call.args[0].(array.StringArray)
		scopes := call.args[1].(array.StringArray)
		generations := call.args[2].(array.StringArray)
		if len(call.args) != 3 || len(scopes) != len(ids) || len(generations) != len(ids) {
			t.Fatalf("hydrate call %d args = %#v, want three parallel arrays", i, call.args)
		}
		keys := make([]string, len(ids))
		for j := range ids {
			keys[j] = scopes[j] + "/" + generations[j] + ":" + ids[j]
		}
		out[i] = strings.Join(keys, ",")
	}
	return out
}

type visitedPartition struct {
	part ScopeGenerationPartition
	ids  []string
}

func recordVisits(out *[]visitedPartition) func(context.Context, ScopeGenerationPartition, []facts.Envelope) error {
	return func(_ context.Context, part ScopeGenerationPartition, group []facts.Envelope) error {
		ids := make([]string, len(group))
		for i, env := range group {
			ids[i] = env.FactID
		}
		*out = append(*out, visitedPartition{part: part, ids: ids})
		return nil
	}
}

func TestPartitionKeyQueryShapes(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		query, matchCTE, predicate string
	}{
		"query_a_keys": {ListKeyedUnconditionalMarkerCandidateKeysQuery, "matched_markers", "ref.um_flux_git_repositories"},
		"query_b_keys": {ListKeyedCatalogAnchorCandidateKeysQuery, "matched_refs", "ref.reference_tokens && $1::text[]"},
	} {
		q := tc.query
		matchIdx := strings.Index(q, "WITH "+tc.matchCTE+" AS MATERIALIZED (")
		predIdx := strings.Index(q, tc.predicate)
		activeIdx := strings.Index(q, "active_scopes AS MATERIALIZED (")
		distinctIdx := strings.Index(q, "FROM (SELECT DISTINCT scope_id FROM "+tc.matchCTE+") AS matched")
		joinIdx := strings.Index(q, "JOIN active_scopes AS active")
		if matchIdx != 0 || predIdx < matchIdx || activeIdx < predIdx || distinctIdx < activeIdx || joinIdx < distinctIdx {
			t.Fatalf("%s pieces out of order (match=%d pred=%d active=%d distinct=%d join=%d):\n%s",
				name, matchIdx, predIdx, activeIdx, distinctIdx, joinIdx, q)
		}
		// The GIN/marker scan stays isolated from the scope joins: no ingestion_scopes
		// join, no cursor, and no LIMIT appear inside the matched CTE.
		if matched := q[:activeIdx]; strings.Contains(matched, "ingestion_scopes") || strings.Contains(matched, "LIMIT") {
			t.Fatalf("%s matched CTE must not join scopes or LIMIT:\n%s", name, matched)
		}
		for _, banned := range []string{"domain_family", "fact_records", ") > ("} {
			if strings.Contains(q, banned) {
				t.Fatalf("%s must not contain %q:\n%s", name, banned, q)
			}
		}
		for _, want := range []string{
			"COALESCE(scope.active_generation_id, latest_gen.generation_id) AS generation_id",
			"ORDER BY generation.ingested_at DESC, generation.generation_id DESC",
			"ON active.scope_id = ref.scope_id",
			"AND active.generation_id = ref.generation_id",
			"SELECT ref.scope_id, ref.generation_id, ref.fact_id\nFROM " + tc.matchCTE + " AS ref",
			`ORDER BY ref.scope_id COLLATE "C" ASC, ref.generation_id COLLATE "C" ASC, ref.fact_id COLLATE "C" ASC`,
		} {
			if !strings.Contains(q, want) {
				t.Fatalf("%s missing %q:\n%s", name, want, q)
			}
		}
	}
	if !strings.Contains(ListKeyedUnconditionalMarkerCandidateKeysQuery, "WHERE ref.keys_version >= 2") ||
		!strings.Contains(ListKeyedCatalogAnchorCandidateKeysQuery, "WHERE ref.keys_version >= 3") {
		t.Fatal("key scans must keep their partial-index keys_version predicates")
	}

	h := HydratePartitionRelationshipFactRecordsQuery
	for _, want := range []string{
		"FROM UNNEST($1::text[], $2::text[], $3::text[]) WITH ORDINALITY AS candidate(fact_id, scope_id, generation_id, ord)",
		"JOIN LATERAL (",
		"(SELECT f.* FROM fact_records AS f WHERE f.domain_family = 'code' AND f.fact_id = candidate.fact_id AND f.fact_kind IN ('content', 'file'))",
		"UNION ALL",
		"(SELECT f.* FROM fact_records AS f WHERE f.domain_family = 'cloud_infra' AND f.fact_id = candidate.fact_id AND f.fact_kind = 'gcp_cloud_relationship')",
		"LIMIT 1",
		") AS fact ON TRUE",
		"WHERE fact.scope_id = candidate.scope_id",
		"AND fact.generation_id = candidate.generation_id",
		"ORDER BY candidate.ord",
		"AND fact.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')",
		"AND fact.is_tombstone = FALSE",
		"COALESCE(fact.source_uri, ''),",
		"fact.payload\nFROM",
	} {
		if !strings.Contains(h, want) {
			t.Fatalf("hydrate query missing %q:\n%s", want, h)
		}
	}
	if strings.Contains(h, "domain_family IS NULL") || strings.Contains(h, "LEFT JOIN") {
		t.Fatalf("hydrate query must not carry a domain_family IS NULL arm or LEFT JOIN:\n%s", h)
	}
	// The projection is the 16-column ScanFactEnvelope shape of the legacy body.
	hEnd, bodyEnd := strings.Index(h, "\nFROM"), strings.Index(anchorScopedRelationshipFactSelectBody, "\nFROM")
	if hEnd < 0 || bodyEnd < 0 {
		t.Fatalf("projection boundary missing (hydrate=%d body=%d)", hEnd, bodyEnd)
	}
	if got, want := h[:hEnd], anchorScopedRelationshipFactSelectBody[:bodyEnd]; got != want {
		t.Fatalf("hydrate projection drifted from the legacy select body:\n%s\nwant:\n%s", got, want)
	}
}

// TestHydratePartitionRelationshipFactRecordsArmsDeriveFromDomainFamily parses
// the outer fact.fact_kind IN (...) list and isolates the JOIN LATERAL body so
// adding a kind or removing an arm-local fact_kind filter fails this test.
func TestHydratePartitionRelationshipFactRecordsArmsDeriveFromDomainFamily(t *testing.T) {
	t.Parallel()

	h := HydratePartitionRelationshipFactRecordsQuery
	latStart, latEnd := strings.Index(h, "JOIN LATERAL ("), strings.Index(h, "LIMIT 1")
	if latStart < 0 || latEnd <= latStart {
		t.Fatalf("lateral body boundary missing:\n%s", h)
	}
	outerMatch := regexp.MustCompile(`fact\.fact_kind IN \(([^)]+)\)`).FindStringSubmatch(h[latEnd:])
	if len(outerMatch) != 2 {
		t.Fatalf("outer fact.fact_kind IN (...) clause missing:\n%s", h)
	}
	kindMatches := regexp.MustCompile(`'([^']+)'`).FindAllStringSubmatch(outerMatch[1], -1)
	if len(kindMatches) == 0 {
		t.Fatalf("outer fact.fact_kind IN (...) list is empty:\n%s", h)
	}
	families := make(map[string][]string)
	for _, m := range kindMatches {
		family, err := facts.DomainFamilyForFactKind(m[1])
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q) error = %v", m[1], err)
		}
		families[family] = append(families[family], m[1])
	}
	arms := strings.Split(h[latStart:latEnd], "UNION ALL")
	if len(arms) != len(families) {
		t.Fatalf("lateral has %d UNION ALL arms, want %d:\n%s", len(arms), len(families), h)
	}
	for family, familyKinds := range families {
		familyPred := "f.domain_family = '" + family + "'"
		var matchedArm string
		for _, arm := range arms {
			if strings.Contains(arm, familyPred) {
				matchedArm = arm
				break
			}
		}
		if matchedArm == "" {
			t.Fatalf("no lateral arm with %q covering %v:\n%s", familyPred, familyKinds, h)
		}
		for otherFamily, otherKinds := range families {
			for _, kind := range otherKinds {
				has := strings.Contains(matchedArm, "'"+kind+"'")
				if otherFamily == family && !has {
					t.Fatalf("arm %q missing kind %q:\n%s", family, kind, matchedArm)
				}
				if otherFamily != family && has {
					t.Fatalf("arm %q unexpectedly includes kind %q:\n%s", family, kind, matchedArm)
				}
			}
		}
	}
}

func TestSummarizePartitionKeys(t *testing.T) {
	t.Parallel()

	keys := []partitionFactKey{
		{"s-a", "g-1", "f-1"},
		{"s-a", "g-1", "f-2"},
		{"s-a", "g-1", "f-3"},
		{"s-a", "g-2", "f-1"},
		{"s-b", "g-2", "f-1"},
		{"s-b", "g-2", "f-2"},
	}
	for _, tc := range []struct {
		pageSize, partitions, chunks int
	}{
		{1, 3, 6}, {2, 3, 3}, {4, 3, 2}, {5, 3, 2}, {6, 3, 1}, {10, 3, 1},
	} {
		partitions, chunks := summarizePartitionKeys(keys, tc.pageSize)
		if partitions != tc.partitions || chunks != tc.chunks {
			t.Fatalf("pageSize=%d got (%d, %d), want (%d, %d)", tc.pageSize, partitions, chunks, tc.partitions, tc.chunks)
		}
	}
	if partitions, chunks := summarizePartitionKeys(nil, 5); partitions != 0 || chunks != 0 {
		t.Fatalf("empty keys got (%d, %d), want (0, 0)", partitions, chunks)
	}
}

func TestStreamKeyedPartitionsSinglePassMultiChunk(t *testing.T) {
	t.Parallel()

	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "payments-api"}},
	}
	p := `{"content_path":"ci.yaml","content_body":"payments-api"}`
	t1 := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	q := &keyedStreamFakeQueryer{
		// Query A is deliberately unsorted: the stream owns the bytewise order.
		queryAKeys: [][]any{
			keyRow("git:scope_002", "gen-2", "um-1"),
			keyRow("git:scope-001", "gen-1", "f-shared"),
			keyRow("git:scope-001", "gen-1", "f-a"),
			keyRow("git:scope-001", "gen-0", "f-gen0"),
		},
		queryBKeys: [][]any{
			keyRow("git:scope-001", "gen-1", "f-b"),
			keyRow("git:scope-001", "gen-1", "f-c"),
			keyRow("git:scope-001", "gen-1", "f-orphan"),
			keyRow("git:scope-001", "gen-1", "f-shared"),
			keyRow("git:scope-001", "gen-1", "f-wrong-kind"),
			keyRow("git:scope-003", "gen-3", "f-tomb"),
		},
		facts: factsByID(
			contentFactRowAt("f-a", "git:scope-001", "gen-1", "content", t2, p),
			contentFactRowAt("f-b", "git:scope-001", "gen-1", "file", t1, p),
			contentFactRowAt("f-c", "git:scope-001", "gen-1", "gcp_cloud_relationship", t2, p),
			contentFactRowAt("f-shared", "git:scope-001", "gen-1", "content", t1, p),
			contentFactRowAt("f-gen0", "git:scope-001", "gen-0", "content", t1, p),
			contentFactRow("f-wrong-kind", "git:scope-001", "gen-1", "repository", p),
			tombstoneContentSentinelRow("f-tomb", "git:scope-003", "gen-3"),
			contentFactRow("um-1", "git:scope_002", "gen-2", "content", p),
		),
	}
	var visits []visitedPartition
	stats, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), q, catalog, RelationshipFactLoadBudget{MaxBytes: int64(4 * len(p))}, 2, recordVisits(&visits),
	)
	if err != nil {
		t.Fatalf("keyed stream failed: %v", err)
	}
	want := []visitedPartition{
		{ScopeGenerationPartition{"git:scope-001", "gen-0"}, []string{"f-gen0"}},
		{ScopeGenerationPartition{"git:scope-001", "gen-1"}, []string{"f-b", "f-shared", "f-a", "f-c"}},
		{ScopeGenerationPartition{"git:scope_002", "gen-2"}, []string{"um-1"}},
	}
	if !reflect.DeepEqual(visits, want) {
		t.Fatalf("visits = %+v\nwant %+v", visits, want)
	}
	if stats.Rows != 6 || stats.Bytes != int64(6*len(p)) {
		t.Fatalf("stats = %+v, want rows=6 bytes=%d", stats, 6*len(p))
	}
	if len(q.queryACalls) != 1 || len(q.queryBCalls) != 1 || len(q.legacyCalls) != 0 {
		t.Fatalf("key scans A=%d B=%d legacy=%d, want 1/1/0", len(q.queryACalls), len(q.queryBCalls), len(q.legacyCalls))
	}
	if len(q.queryACalls[0].args) != 0 {
		t.Fatalf("Query A keys args = %#v, want none", q.queryACalls[0].args)
	}
	indexed, _ := splitCatalogAnchorsByTokenCap(relationships.CatalogPayloadAnchors(catalog))
	if got := []string(q.queryBCalls[0].args[0].(array.StringArray)); len(q.queryBCalls[0].args) != 1 || !slices.Equal(got, indexed) {
		t.Fatalf("Query B keys args = %#v, want [%v]", q.queryBCalls[0].args, indexed)
	}
	// Chunks hold pageSize consecutive keys and cross partition boundaries.
	wantHydrate := []string{
		"git:scope-001/gen-0:f-gen0,git:scope-001/gen-1:f-a",
		"git:scope-001/gen-1:f-b,git:scope-001/gen-1:f-c",
		"git:scope-001/gen-1:f-orphan,git:scope-001/gen-1:f-shared",
		"git:scope-001/gen-1:f-wrong-kind,git:scope-003/gen-3:f-tomb",
		"git:scope_002/gen-2:um-1",
	}
	if got := hydrateIDs(t, q.hydrateCalls); !slices.Equal(got, wantHydrate) {
		t.Fatalf("hydration chunks = %v\nwant %v", got, wantHydrate)
	}
	if q.totalQueries != 1+2+len(wantHydrate) {
		t.Fatalf("total queries = %d, want %d (probe + one scan per key query + chunks)", q.totalQueries, 1+2+len(wantHydrate))
	}
}

func TestStreamKeyedPartitionsSkipQueryBWhenEveryAnchorIsOversized(t *testing.T) {
	t.Parallel()

	oversized := strings.Repeat("y", relationships.MaxCatalogReferenceTokenBytes+8)
	catalog := []relationships.CatalogEntry{{RepoID: oversized, Aliases: []string{oversized}}}
	p := `{"content_body":"` + oversized + `"}`
	q := &keyedStreamFakeQueryer{
		queryAKeys:  [][]any{keyRow("s-1", "g-1", "f-um")},
		facts:       factsByID(contentFactRow("f-um", "s-1", "g-1", "content", p)),
		legacyPages: [][][]any{{contentFactRow("f-legacy", "s-1", "g-1", "content", p)}},
	}
	var visits []visitedPartition
	if _, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), q, catalog, RelationshipFactLoadBudget{}, 10, recordVisits(&visits),
	); err != nil {
		t.Fatalf("stream failed: %v", err)
	}
	if len(q.queryACalls) != 1 || len(q.queryBCalls) != 0 || len(q.legacyCalls) != 1 {
		t.Fatalf("A=%d B=%d legacy=%d, want 1/0/1", len(q.queryACalls), len(q.queryBCalls), len(q.legacyCalls))
	}
	want := []visitedPartition{{ScopeGenerationPartition{"s-1", "g-1"}, []string{"f-legacy", "f-um"}}}
	if !reflect.DeepEqual(visits, want) {
		t.Fatalf("visits = %+v, want %+v", visits, want)
	}
}

func TestStreamKeyedPartitionsMergeWithOversizedLegacyStream(t *testing.T) {
	t.Parallel()

	oversized := strings.Repeat("x", relationships.MaxCatalogReferenceTokenBytes+8)
	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "payments-api", oversized}},
	}
	p := `{"content_body":"payments-api"}`
	pOver := `{"content_body":"` + oversized + `"}`
	q := &keyedStreamFakeQueryer{
		queryAKeys: [][]any{keyRow("s-1", "g-1", "f-k1")},
		queryBKeys: [][]any{keyRow("s-1", "g-1", "f-shared"), keyRow("s-3", "g-3", "f-k3")},
		facts: factsByID(
			contentFactRow("f-k1", "s-1", "g-1", "content", p),
			contentFactRow("f-shared", "s-1", "g-1", "content", pOver),
			contentFactRow("f-k3", "s-3", "g-3", "content", p),
		),
		legacyPages: [][][]any{
			{
				contentFactRow("f-shared", "s-1", "g-1", "content", pOver),
				contentFactRow("f-l2", "s-2", "g-2", "content", pOver),
			},
			{contentFactRow("f-l4", "s-4", "g-4", "content", pOver)},
		},
	}
	var visits []visitedPartition
	stats, err := StreamAnchorScopedRelationshipFactsByPartitionPaged(
		context.Background(), q, catalog, RelationshipFactLoadBudget{}, 2, recordVisits(&visits),
	)
	if err != nil {
		t.Fatalf("merged stream failed: %v", err)
	}
	want := []visitedPartition{
		{ScopeGenerationPartition{"s-1", "g-1"}, []string{"f-k1", "f-shared"}},
		{ScopeGenerationPartition{"s-2", "g-2"}, []string{"f-l2"}},
		{ScopeGenerationPartition{"s-3", "g-3"}, []string{"f-k3"}},
		{ScopeGenerationPartition{"s-4", "g-4"}, []string{"f-l4"}},
	}
	if !reflect.DeepEqual(visits, want) {
		t.Fatalf("visits = %+v\nwant %+v", visits, want)
	}
	wantBytes := int64(2*len(p) + 3*len(pOver))
	if stats.Rows != 5 || stats.Bytes != wantBytes {
		t.Fatalf("stats = %+v, want rows=5 bytes=%d (cross-stream duplicate charged once)", stats, wantBytes)
	}
	if terms := q.legacyCalls[0].args[0].(array.StringArray); len(terms) != 1 || terms[0] != "%"+oversized+"%" {
		t.Fatalf("legacy terms = %v, want only the oversized anchor", []string(terms))
	}
	if len(q.queryACalls) != 1 || len(q.queryBCalls) != 1 || len(q.legacyCalls) != 2 {
		t.Fatalf("A=%d B=%d legacy=%d, want 1/1/2", len(q.queryACalls), len(q.queryBCalls), len(q.legacyCalls))
	}
}
