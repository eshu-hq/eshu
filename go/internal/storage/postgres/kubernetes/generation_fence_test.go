// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

// The generation-aware fence: a newer generation on its first lease
// (token 1, later observed_at) must outrank an older generation that
// retried (token 2), a late retry of the older generation (token 3) must
// not regress it, and within one generation the higher token still wins
// even under clock skew.
func TestGenerationAwareFenceDedup(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC)
	obj := func(gen string, token int64, observed time.Time, name string) Object {
		return Object{
			ClusterID: "cluster-a", ObjectID: "obj-1", GenerationID: gen,
			FencingToken: token, ObservedAt: observed, Name: name,
		}
	}
	cases := []struct {
		name string
		in   []Object
		want string
	}{
		{"newer generation beats retried older", []Object{
			obj("gen-1", 2, t0, "old"), obj("gen-2", 1, t0.Add(time.Minute), "new"),
		}, "new"},
		{"newer generation beats retried older reversed", []Object{
			obj("gen-2", 1, t0.Add(time.Minute), "new"), obj("gen-1", 2, t0, "old"),
		}, "new"},
		{"late retry of older does not regress newer", []Object{
			obj("gen-2", 1, t0.Add(time.Minute), "new"), obj("gen-1", 3, t0, "old"),
		}, "new"},
		{"same generation retry beats stale lease under skew", []Object{
			obj("gen-1", 1, t0, "stale"), obj("gen-1", 2, t0.Add(-time.Second), "retry"),
		}, "retry"},
		{"identical replay converges", []Object{
			obj("gen-1", 1, t0, "same"), obj("gen-1", 1, t0, "same"),
		}, "same"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, err := normalizeObjects("cluster-a", "gen-2", tc.in)
			if err != nil {
				t.Fatalf("normalizeObjects: %v", err)
			}
			if len(out) != 1 || out[0].Name != tc.want {
				t.Fatalf("dedup winner = %+v, want name %q", out, tc.want)
			}
		})
	}
}

func TestGenerationAwareFenceSQLShape(t *testing.T) {
	t.Parallel()
	upsertWant := fenced.WinsSQL("kubernetes_live_objects_current.generation_id",
		"kubernetes_live_objects_current.fencing_token", "kubernetes_live_objects_current.observed_at",
		"EXCLUDED.generation_id", "EXCLUDED.fencing_token", "EXCLUDED.observed_at", true)
	if !strings.Contains(upsertObjectsSQL, upsertWant) {
		t.Fatalf("upsert SQL lacks generation-aware fence:\n%s", upsertObjectsSQL)
	}
	deleteWant := fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
		"d.generation_id", "d.fencing_token_raw::bigint", "d.observed_at_raw::timestamptz", true)
	if !strings.Contains(deleteTombstonesSQL, deleteWant) ||
		!strings.Contains(deleteTombstonesSQL, "AS d(object_id, generation_id, fencing_token_raw, observed_at_raw)") {
		t.Fatalf("tombstone SQL lacks generation-aware fence:\n%s", deleteTombstonesSQL)
	}
	pruneWant := fenced.WinsSQL("generation_id", "fencing_token", "observed_at", "$4", "$5", "$6", false)
	if !strings.Contains(pruneAbsentObjectsSQL, pruneWant) {
		t.Fatalf("prune SQL lacks generation-aware fence:\n%s", pruneAbsentObjectsSQL)
	}
}
