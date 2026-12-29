// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observabilityassets

import (
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

func TestGenerationAwareFenceDedup(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC)
	asset := func(gen string, token int64, observed time.Time, title string) Asset {
		return Asset{
			AssetID: "a-1", AssetKind: "dashboard", GenerationID: gen,
			FencingToken: token, ObservedAt: observed, Title: title,
		}
	}
	cases := []struct {
		name string
		in   []Asset
		want string
	}{
		{"newer generation beats retried older", []Asset{
			asset("gen-1", 2, t0, "old"), asset("gen-2", 1, t0.Add(time.Minute), "new"),
		}, "new"},
		{"late retry of older does not regress newer", []Asset{
			asset("gen-2", 1, t0.Add(time.Minute), "new"), asset("gen-1", 3, t0, "old"),
		}, "new"},
		{"same generation retry beats stale lease under skew", []Asset{
			asset("gen-1", 1, t0, "stale"), asset("gen-1", 2, t0.Add(-time.Second), "retry"),
		}, "retry"},
		{"identical replay converges", []Asset{
			asset("gen-1", 1, t0, "same"), asset("gen-1", 1, t0, "same"),
		}, "same"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, err := normalizeAssets(tc.in, "gen-2")
			if err != nil {
				t.Fatalf("normalizeAssets: %v", err)
			}
			if len(out) != 1 || out[0].Title != tc.want {
				t.Fatalf("dedup winner = %+v, want title %q", out, tc.want)
			}
		})
	}
}

func TestGenerationAwareFenceSQLShape(t *testing.T) {
	t.Parallel()
	upsertWant := fenced.WinsSQL("observability_assets_current.generation_id",
		"observability_assets_current.fencing_token", "observability_assets_current.observed_at",
		"EXCLUDED.generation_id", "EXCLUDED.fencing_token", "EXCLUDED.observed_at", true)
	if !strings.Contains(upsertAssetsSQL, upsertWant) {
		t.Fatalf("upsert SQL lacks generation-aware fence:\n%s", upsertAssetsSQL)
	}
	deleteWant := fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
		"d.generation_id", "d.fencing_token_raw::bigint", "d.observed_at_raw::timestamptz", true)
	if !strings.Contains(deleteTombstonesSQL, deleteWant) ||
		!strings.Contains(deleteTombstonesSQL, "AS d(asset_id, generation_id, fencing_token_raw, observed_at_raw)") {
		t.Fatalf("tombstone SQL lacks generation-aware fence:\n%s", deleteTombstonesSQL)
	}
	pruneWant := fenced.WinsSQL("generation_id", "fencing_token", "observed_at", "$3", "$4", "$5", false)
	if !strings.Contains(pruneAbsentAssetsSQL, pruneWant) {
		t.Fatalf("prune SQL lacks generation-aware fence:\n%s", pruneAbsentAssetsSQL)
	}
}
