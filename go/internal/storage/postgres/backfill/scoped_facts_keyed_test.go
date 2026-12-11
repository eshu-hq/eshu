// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func contentFactRowAt(factID, scopeID, generationID, factKind string, at time.Time, payload string) []any {
	row := contentFactRow(factID, scopeID, generationID, factKind, payload)
	row[13] = at
	return row
}

type keyedCutoverFakeQueryer struct {
	ready           bool
	v2Ready         bool
	readyErr        error
	readyProbes     int
	queryACalls     []fakeQueryCall
	queryBKeyedCall []fakeQueryCall
	queryBCalls     []fakeQueryCall
	legacyCalls     []fakeQueryCall
	queryAPages     [][][]any
	queryBPages     [][][]any
	legacyPages     [][][]any
}

func (f *keyedCutoverFakeQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	switch query {
	case RelationshipReferenceCandidateKeysReadySQL:
		f.readyProbes++
		if f.readyErr != nil {
			return nil, f.readyErr
		}
		marker, _ := args[0].(string)
		switch marker {
		case RelationshipReferenceCandidateKeyBackfillMarker:
			return &queueFakeRows{rows: [][]any{{f.ready}}}, nil
		case RelationshipReferenceCandidateKeyV2BackfillMarker:
			return &queueFakeRows{rows: [][]any{{f.v2Ready}}}, nil
		default:
			return &queueFakeRows{rows: [][]any{{false}}}, nil
		}
	case ListKeyedUnconditionalMarkerRelationshipFactRecordsFirstPageQuery,
		ListKeyedUnconditionalMarkerRelationshipFactRecordsCursorPageQuery:
		f.queryACalls = append(f.queryACalls, fakeQueryCall{query: query, args: args})
		if len(f.queryAPages) == 0 {
			return &queueFakeRows{}, nil
		}
		page := f.queryAPages[0]
		f.queryAPages = f.queryAPages[1:]
		return &queueFakeRows{rows: page}, nil
	case ListKeyedCatalogAnchorRelationshipFactRecordsFirstPageQuery,
		ListKeyedCatalogAnchorRelationshipFactRecordsCursorPageQuery:
		f.queryBKeyedCall = append(f.queryBKeyedCall, fakeQueryCall{query: query, args: args})
		if len(f.queryBPages) == 0 {
			return &queueFakeRows{}, nil
		}
		page := f.queryBPages[0]
		f.queryBPages = f.queryBPages[1:]
		return &queueFakeRows{rows: page}, nil
	case ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery,
		ListOnboardedRepoScopedRelationshipFactRecordsCursorPageQuery:
		if (f.ready || f.v2Ready) && f.readyErr == nil {
			f.queryBCalls = append(f.queryBCalls, fakeQueryCall{query: query, args: args})
			if len(f.queryBPages) == 0 {
				return &queueFakeRows{}, nil
			}
			page := f.queryBPages[0]
			f.queryBPages = f.queryBPages[1:]
			return &queueFakeRows{rows: page}, nil
		}
		f.legacyCalls = append(f.legacyCalls, fakeQueryCall{query: query, args: args})
		if len(f.legacyPages) == 0 {
			return &queueFakeRows{}, nil
		}
		page := f.legacyPages[0]
		f.legacyPages = f.legacyPages[1:]
		return &queueFakeRows{rows: page}, nil
	default:
		return nil, errors.New("unexpected query: " + query)
	}
}

func TestKeyedCutoverQueryShapesAndTombstoneGuards(t *testing.T) {
	t.Parallel()

	if RelationshipReferenceCandidateKeyBackfillMarker != "relationship_reference_candidate_keys_v3" {
		t.Fatalf("marker = %q, want relationship_reference_candidate_keys_v3", RelationshipReferenceCandidateKeyBackfillMarker)
	}
	if RelationshipReferenceCandidateKeyV2BackfillMarker != "relationship_reference_candidate_keys_v2" {
		t.Fatalf("v2 marker = %q, want relationship_reference_candidate_keys_v2", RelationshipReferenceCandidateKeyV2BackfillMarker)
	}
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

func TestLoadAnchorScopedRelationshipFactsEmptyAnchorsSkipsReadinessProbe(t *testing.T) {
	t.Parallel()

	q := &keyedCutoverFakeQueryer{ready: true}
	loaded, stats, err := LoadAnchorScopedRelationshipFactsBudget(
		context.Background(), q, nil, nil, RelationshipFactLoadBudget{},
	)
	if err != nil || loaded != nil || stats.Rows != 0 || stats.Bytes != 0 {
		t.Fatalf("got (%v, %+v, %v), want (nil, zero, nil)", loaded, stats, err)
	}
	if q.readyProbes != 0 || len(q.queryACalls) != 0 || len(q.queryBCalls) != 0 || len(q.legacyCalls) != 0 {
		t.Fatalf("empty anchors must issue zero queries: probes=%d A=%d B=%d legacy=%d",
			q.readyProbes, len(q.queryACalls), len(q.queryBCalls), len(q.legacyCalls))
	}
}

func TestLoadAnchorScopedRelationshipFactsReadinessProbeErrorFailsOpenToLegacy(t *testing.T) {
	logs := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, nil)
	})

	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "payments-api"}},
	}
	payload := `{"content_path":"main.tf","content_body":"payments-api"}`
	q := &keyedCutoverFakeQueryer{
		readyErr:    errors.New("marker table missing"),
		legacyPages: [][][]any{{contentFactRow("f-1", "s-1", "g-1", "content", payload)}},
	}

	loaded, _, err := LoadAnchorScopedRelationshipFactsBudget(
		context.Background(), q, catalog, catalog, RelationshipFactLoadBudget{},
	)
	if err != nil {
		t.Fatalf("expected fail-open to legacy on probe error, got %v", err)
	}
	if q.readyProbes != 1 || len(q.legacyCalls) != 1 || len(q.queryACalls) != 0 {
		t.Fatalf("probes=%d legacy=%d A=%d, want 1/1/0", q.readyProbes, len(q.legacyCalls), len(q.queryACalls))
	}
	if len(loaded) != 1 || loaded[0].FactID != "f-1" {
		t.Fatalf("loaded = %+v, want [f-1]", loaded)
	}
	logged := logs.String()
	if !strings.Contains(logged, "event_name=relationship_reference_candidate_keys.readiness_probe_failed") ||
		!strings.Contains(logged, "marker table missing") {
		t.Fatalf("expected readiness_probe_failed log line, got %q", logged)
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
		ready: true,
		queryAPages: [][][]any{
			{
				contentFactRowAt("f-overlap", "s-1", "g-1", "content", t2, pOverlap),
				contentFactRowAt("f-marker", "s-1", "g-1", "content", t3, pMarker),
			},
		},
		queryBPages: [][][]any{
			{
				contentFactRowAt("f-anchor", "s-1", "g-1", "content", t1, pAnchor),
				// Duplicate of f-overlap returned by Query B as well; must not double-charge budget!
				contentFactRowAt("f-overlap", "s-1", "g-1", "content", t2, pOverlap),
			},
		},
	}

	exactUniqueBytes := int64(len(pOverlap) + len(pMarker) + len(pAnchor))
	loaded, stats, err := LoadAnchorScopedRelationshipFactsBudget(
		context.Background(), q, catalog, catalog, RelationshipFactLoadBudget{MaxBytes: exactUniqueBytes},
	)
	if err != nil {
		t.Fatalf("keyed load with exact unique budget failed: %v", err)
	}
	if q.readyProbes != 1 || len(q.queryACalls) != 1 || len(q.queryBKeyedCall) != 1 || len(q.queryBCalls) != 0 {
		t.Fatalf("probes=%d A=%d B_keyed=%d B_legacy=%d, want 1/1/1/0",
			q.readyProbes, len(q.queryACalls), len(q.queryBKeyedCall), len(q.queryBCalls))
	}
	// Verify keyed Query B receives exact raw tokens (no % wrapping and no unconditional markers).
	tokenArgs := q.queryBKeyedCall[0].args[0].(array.StringArray)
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
		ready:       true,
		queryAPages: [][][]any{{contentFactRowAt("f-overlap", "s-1", "g-1", "content", t2, pOverlap)}},
		queryBPages: [][][]any{{contentFactRowAt("f-anchor", "s-1", "g-1", "content", t1, pAnchor)}},
	}
	_, _, err = LoadAnchorScopedRelationshipFactsBudget(
		context.Background(), qTight, catalog, catalog, RelationshipFactLoadBudget{MaxBytes: int64(len(pOverlap))},
	)
	if !errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) {
		t.Fatalf("tight budget err = %v, want ErrRelationshipFactLoadBudgetExceeded", err)
	}
}

func TestLoadAnchorScopedRelationshipFactsV2FallbackDuringV3Rollout(t *testing.T) {
	t.Parallel()

	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "payments-api"}},
	}
	q := &keyedCutoverFakeQueryer{
		ready:       false,
		v2Ready:     true,
		queryAPages: [][][]any{{contentFactRow("f-um", "s-1", "g-1", "content", `{"content_body":"kind: Application"}`)}},
		queryBPages: [][][]any{{contentFactRow("f-anc", "s-2", "g-2", "content", `{"content_body":"payments-api"}`)}},
	}

	loaded, _, err := LoadAnchorScopedRelationshipFactsBudget(
		context.Background(), q, catalog, catalog, RelationshipFactLoadBudget{},
	)
	if err != nil {
		t.Fatalf("v2 fallback load failed: %v", err)
	}
	if q.readyProbes != 2 || len(q.queryACalls) != 1 || len(q.queryBKeyedCall) != 0 || len(q.queryBCalls) != 1 || len(q.legacyCalls) != 0 {
		t.Fatalf("probes=%d A=%d B_keyed=%d B_legacy=%d legacy=%d, want 2/1/0/1/0",
			q.readyProbes, len(q.queryACalls), len(q.queryBKeyedCall), len(q.queryBCalls), len(q.legacyCalls))
	}
	if len(loaded) != 2 {
		t.Fatalf("loaded %d facts, want 2", len(loaded))
	}
}

func TestLoadAnchorScopedRelationshipFactsRoutesOversizedAnchorsToLegacyArm(t *testing.T) {
	t.Parallel()

	oversizedAlias := strings.Repeat("a", relationships.MaxCatalogReferenceTokenBytes+16)
	catalog := []relationships.CatalogEntry{
		{RepoID: "repository:r_1", Aliases: []string{"repository:r_1", "payments-api", oversizedAlias}},
	}
	q := &keyedCutoverFakeQueryer{
		ready:       true,
		queryAPages: [][][]any{{}},
		queryBPages: [][][]any{
			{contentFactRow("f-keyed", "s-1", "g-1", "content", `{"content_body":"payments-api"}`)},
			{contentFactRow("f-oversized", "s-2", "g-2", "content", `{"content_body":"`+oversizedAlias+`"}`)},
		},
	}

	loaded, _, err := LoadAnchorScopedRelationshipFactsBudget(
		context.Background(), q, catalog, catalog, RelationshipFactLoadBudget{},
	)
	if err != nil {
		t.Fatalf("mixed normal+oversized load failed: %v", err)
	}
	if q.readyProbes != 1 || len(q.queryACalls) != 1 || len(q.queryBKeyedCall) != 1 || len(q.queryBCalls) != 1 {
		t.Fatalf("probes=%d A=%d B_keyed=%d B_legacy=%d, want 1/1/1/1",
			q.readyProbes, len(q.queryACalls), len(q.queryBKeyedCall), len(q.queryBCalls))
	}
	keyedTerms := q.queryBKeyedCall[0].args[0].(array.StringArray)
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
