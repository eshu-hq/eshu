// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/changedsince"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
)

// TestComputeChangedSinceDeltaRefusesDeltaGenerationWithoutDiff pins the
// #7282 refusal at the reader: when either end of the window is a delta
// generation, the reader answers baseline_not_comparable from the two resolve
// statements and never issues the fact_records diff.
func TestComputeChangedSinceDeltaRefusesDeltaGenerationWithoutDiff(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, 9, 26, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name         string
		currentDelta bool
		sinceDelta   bool
	}{
		{name: "delta current generation", currentDelta: true},
		{name: "delta since generation", sinceDelta: true},
		{name: "both delta", currentDelta: true, sinceDelta: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			responses := []fakeRows{
				{rows: [][]any{{"scope-r", "repository", "repo-r", "gen-current", observed, tt.currentDelta, false}}},
				{rows: [][]any{{"gen-prior", observed.Add(-time.Hour), tt.sinceDelta}}},
			}
			wantStatements := 2
			if tt.currentDelta && !tt.sinceDelta {
				// Legacy delta without a recorded baseline resolves to
				// no_baseline from scope_generations alone, without reading
				// fact_records.
				responses = append(responses, fakeRows{rows: [][]any{{true, "", "", false, "active", "gen-current"}}})
				wantStatements = 3
			}
			queryer := &fakeQueryer{responses: responses}
			summary, err := NewStatusStore(queryer).ComputeChangedSinceDelta(context.Background(), changedsince.Filter{
				ScopeID: "scope-r", SinceGenerationID: "gen-prior", SampleLimit: 25,
			})
			if err != nil {
				t.Fatalf("ComputeChangedSinceDelta() error = %v", err)
			}
			if !summary.Unavailable || summary.UnavailableReason != changedsince.UnavailableBaselineNotComparable {
				t.Fatalf("unavailable=%v reason=%q, want baseline_not_comparable", summary.Unavailable, summary.UnavailableReason)
			}
			if summary.SinceIsDelta != tt.sinceDelta || summary.CurrentIsDelta != tt.currentDelta {
				t.Fatalf("since_is_delta=%v current_is_delta=%v, want %v and %v",
					summary.SinceIsDelta, summary.CurrentIsDelta, tt.sinceDelta, tt.currentDelta)
			}
			if tt.currentDelta && !tt.sinceDelta && summary.CurrentDeltaBaseReason != deltachain.ReasonNoBaseline {
				t.Fatalf("current_delta_base_reason = %q, want %q", summary.CurrentDeltaBaseReason, deltachain.ReasonNoBaseline)
			}
			if summary.SinceGenerationID != "gen-prior" || summary.CurrentActiveGenerationID != "gen-current" {
				t.Fatalf("window = %s -> %s, want gen-prior -> gen-current", summary.SinceGenerationID, summary.CurrentActiveGenerationID)
			}
			for _, category := range summary.Categories {
				if !category.Unavailable {
					t.Fatalf("category %s unavailable = false, want true", category.Category)
				}
			}
			if len(queryer.queries) != wantStatements {
				t.Fatalf("statements = %d, want %d (no fact_records diff)", len(queryer.queries), wantStatements)
			}
			for _, query := range queryer.queries {
				if strings.Contains(query, "fact_records") {
					t.Fatalf("a refused window must not read fact_records:\n%s", query)
				}
			}
		})
	}
}

func TestChangedSinceDeltaActiveCategoriesPagePaginationArgs(t *testing.T) {
	t.Parallel()

	t.Run("offset zero uses delta-active query", func(t *testing.T) {
		t.Parallel()

		queryer := &fakeQueryer{responses: []fakeRows{{}}}
		if _, err := NewStatusStore(queryer).changedSinceDeltaCategoriesPage(
			context.Background(), "scope-1", "gen-prior", "gen-delta",
			deltachain.ReadResolution{BaseGenerationID: "gen-base", TouchedPaths: []string{"src/a.go"}}, 10, 0,
		); err != nil {
			t.Fatalf("changedSinceDeltaCategoriesPage() error = %v", err)
		}
		if len(queryer.queries) != 1 || queryer.queries[0] != ChangedSinceDeltaActiveQuery {
			t.Fatalf("queries = %d, want ChangedSinceDeltaActiveQuery", len(queryer.queries))
		}
		if len(queryer.args) != 1 || len(queryer.args[0]) != 6 {
			t.Fatalf("args = %v, want 6 args", queryer.args)
		}
		if got, ok := queryer.args[0][5].(int); !ok || got != 11 {
			t.Fatalf("args[5] = %#v, want 11", queryer.args[0][5])
		}
	})

	t.Run("positive offset uses delta-active offset query", func(t *testing.T) {
		t.Parallel()

		queryer := &fakeQueryer{responses: []fakeRows{{}}}
		if _, err := NewStatusStore(queryer).changedSinceDeltaCategoriesPage(
			context.Background(), "scope-1", "gen-prior", "gen-delta",
			deltachain.ReadResolution{BaseGenerationID: "gen-base"}, 10, 5,
		); err != nil {
			t.Fatalf("changedSinceDeltaCategoriesPage() error = %v", err)
		}
		if len(queryer.queries) != 1 || queryer.queries[0] != changedSinceDeltaActiveOffsetQuery {
			t.Fatalf("queries = %d, want changedSinceDeltaActiveOffsetQuery", len(queryer.queries))
		}
		if len(queryer.args) != 1 || len(queryer.args[0]) != 7 {
			t.Fatalf("args = %v, want 7 args", queryer.args)
		}
		if touched, ok := queryer.args[0][4].([]string); !ok || touched == nil {
			t.Fatalf("args[4] = %#v, want non-nil []string", queryer.args[0][4])
		}
		if got, ok := queryer.args[0][6].(int); !ok || got != 5 {
			t.Fatalf("args[6] = %#v, want 5", queryer.args[0][6])
		}
	})
}

// TestChangedSinceResolveQueriesReadIsDeltaFromTheResolvedRow pins that each
// is_delta flag comes from the same scope_generations row as the generation id
// it guards, so the check and the id cannot come from different reads.
func TestChangedSinceResolveQueriesReadIsDeltaFromTheResolvedRow(t *testing.T) {
	t.Parallel()

	if !strings.Contains(resolveChangedSinceScopeQuery, "COALESCE(active_generation.is_delta, false) AS current_is_delta") {
		t.Fatalf("scope resolve must read is_delta from the active generation row:\n%s", resolveChangedSinceScopeQuery)
	}
	if !strings.Contains(resolveChangedSinceGenerationQuery, "generation.is_delta") {
		t.Fatalf("prior resolve must read is_delta from the resolved generation row:\n%s", resolveChangedSinceGenerationQuery)
	}
}

func TestChangedSinceCategoriesPagePaginationArgs(t *testing.T) {
	t.Parallel()

	t.Run("offset zero uses base delta query with limit plus one", func(t *testing.T) {
		t.Parallel()

		queryer := &fakeQueryer{responses: []fakeRows{{}}}
		if _, err := NewStatusStore(queryer).ChangedSinceCategoriesPage(
			context.Background(), "scope-1", "gen-prior", "gen-current", 10, 0,
		); err != nil {
			t.Fatalf("ChangedSinceCategoriesPage() error = %v", err)
		}
		if len(queryer.queries) != 1 || queryer.queries[0] != ChangedSinceDeltaQuery {
			t.Fatalf("queries = %d, want ChangedSinceDeltaQuery", len(queryer.queries))
		}
		if len(queryer.args) != 1 || len(queryer.args[0]) != 4 {
			t.Fatalf("args = %v, want 4 args", queryer.args)
		}
		if got, ok := queryer.args[0][3].(int); !ok || got != 11 {
			t.Fatalf("args[3] = %#v, want 11", queryer.args[0][3])
		}
	})

	t.Run("positive offset uses offset delta query with limit plus one and offset", func(t *testing.T) {
		t.Parallel()

		queryer := &fakeQueryer{responses: []fakeRows{{}}}
		if _, err := NewStatusStore(queryer).ChangedSinceCategoriesPage(
			context.Background(), "scope-1", "gen-prior", "gen-current", 10, 5,
		); err != nil {
			t.Fatalf("ChangedSinceCategoriesPage() error = %v", err)
		}
		if len(queryer.queries) != 1 || queryer.queries[0] != changedSinceDeltaOffsetQuery {
			t.Fatalf("queries = %d, want changedSinceDeltaOffsetQuery", len(queryer.queries))
		}
		if len(queryer.args) != 1 || len(queryer.args[0]) != 5 {
			t.Fatalf("args = %v, want 5 args", queryer.args)
		}
		if got, ok := queryer.args[0][3].(int); !ok || got != 11 {
			t.Fatalf("args[3] = %#v, want 11", queryer.args[0][3])
		}
		if got, ok := queryer.args[0][4].(int); !ok || got != 5 {
			t.Fatalf("args[4] = %#v, want 5", queryer.args[0][4])
		}
	})
}

func TestComputeChangedSinceDeltaFullToDeltaActivePaths(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, 9, 26, 10, 0, 0, 0, time.UTC)
	repoFactPayload := []byte(`{"delta_generation":true,"repo_path":"/repo","delta_relative_paths":["a.go"]}`)

	baseResponses := func(baseHasFacts bool, diffResp fakeRows) []fakeRows {
		out := []fakeRows{
			{rows: [][]any{{"scope-r", "repository", "repo-r", "gen-delta", observed, true, false}}},
			{rows: [][]any{{"gen-prior", observed.Add(-time.Hour), false}}},
			{rows: [][]any{{true, "commit-base", "", false, "active", "gen-delta"}}},
			{rows: [][]any{{"scope-r", "gen-base", "active"}}},
			{rows: [][]any{{"repository", repoFactPayload}}},
			{rows: [][]any{{baseHasFacts}}},
		}
		if baseHasFacts {
			out = append(out, diffResp)
		}
		return out
	}

	t.Run("serves full to delta active diff on non-empty base", func(t *testing.T) {
		t.Parallel()

		queryer := &fakeQueryer{responses: baseResponses(true, fakeRows{
			rows: [][]any{{"files", "added", int64(2), "file:a.go", "file"}},
		})}
		summary, err := NewStatusStore(queryer).ComputeChangedSinceDelta(context.Background(), changedsince.Filter{
			ScopeID: "scope-r", SinceGenerationID: "gen-prior", SampleLimit: 10,
		})
		if err != nil {
			t.Fatalf("ComputeChangedSinceDelta() error = %v", err)
		}
		if summary.Unavailable {
			t.Fatalf("summary.Unavailable = true (reason=%q), want false", summary.UnavailableReason)
		}
		if len(queryer.queries) != 7 || queryer.queries[6] != ChangedSinceDeltaActiveQuery {
			t.Fatalf("queries = %d, want 7 ending in ChangedSinceDeltaActiveQuery", len(queryer.queries))
		}
		var filesDelta changedsince.CategoryDelta
		for _, cat := range summary.Categories {
			if cat.Category == changedsince.CategoryFiles {
				filesDelta = cat
			}
		}
		if filesDelta.Counts.Added != 2 || len(filesDelta.Samples[changedsince.Added]) != 1 || filesDelta.Samples[changedsince.Added][0].StableFactKey != "file:a.go" {
			t.Fatalf("files category = %+v, want added=2 with sample file:a.go", filesDelta)
		}
	})

	t.Run("refuses when resolved delta base has no facts", func(t *testing.T) {
		t.Parallel()

		queryer := &fakeQueryer{responses: baseResponses(false, fakeRows{})}
		summary, err := NewStatusStore(queryer).ComputeChangedSinceDelta(context.Background(), changedsince.Filter{
			ScopeID: "scope-r", SinceGenerationID: "gen-prior", SampleLimit: 10,
		})
		if err != nil {
			t.Fatalf("ComputeChangedSinceDelta() error = %v", err)
		}
		if !summary.Unavailable || summary.UnavailableReason != changedsince.UnavailableBaselineNotComparable {
			t.Fatalf("unavailable=%v reason=%q, want baseline_not_comparable", summary.Unavailable, summary.UnavailableReason)
		}
		if summary.CurrentDeltaBaseGenerationID != "gen-base" || summary.CurrentDeltaBaseCommit != "commit-base" || summary.CurrentDeltaBaseReason != deltachain.ReasonBaseEmpty {
			t.Fatalf("delta base detail = (%q, %q, %q), want (gen-base, commit-base, %q)",
				summary.CurrentDeltaBaseGenerationID, summary.CurrentDeltaBaseCommit, summary.CurrentDeltaBaseReason, deltachain.ReasonBaseEmpty)
		}
		if len(queryer.queries) != 6 {
			t.Fatalf("queries = %d, want 6 (must stop before diff query)", len(queryer.queries))
		}
	})

	t.Run("wraps delta active diff query error", func(t *testing.T) {
		t.Parallel()

		sentinel := errors.New("delta active diff timeout")
		queryer := &fakeQueryer{responses: baseResponses(true, fakeRows{err: sentinel})}
		_, err := NewStatusStore(queryer).ComputeChangedSinceDelta(context.Background(), changedsince.Filter{
			ScopeID: "scope-r", SinceGenerationID: "gen-prior", SampleLimit: 10,
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("error = %v, want wrapped %v", err, sentinel)
		}
	})
}
