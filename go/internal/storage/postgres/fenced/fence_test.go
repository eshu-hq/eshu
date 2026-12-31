// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fenced

import (
	"strings"
	"testing"
	"time"
)

func TestFenceAfterGenerationAware(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		a, b Fence
		want bool
	}{
		{"same gen higher token wins despite earlier clock", Fence{GenerationID: "g1", Token: 5, ObservedAt: t0}, Fence{GenerationID: "g1", Token: 4, ObservedAt: t0.Add(time.Hour)}, true},
		{"same gen same token later obs wins", Fence{GenerationID: "g1", Token: 4, ObservedAt: t0.Add(time.Second)}, Fence{GenerationID: "g1", Token: 4, ObservedAt: t0}, true},
		{"same gen equal is not after", Fence{GenerationID: "g1", Token: 4, ObservedAt: t0}, Fence{GenerationID: "g1", Token: 4, ObservedAt: t0}, false},
		{"newer gen on first lease beats older retried gen", Fence{GenerationID: "g2", Token: 1, ObservedAt: t0.Add(time.Minute)}, Fence{GenerationID: "g1", Token: 9, ObservedAt: t0}, true},
		{"late retry of older gen never regresses newer", Fence{GenerationID: "g1", Token: 9, ObservedAt: t0}, Fence{GenerationID: "g2", Token: 1, ObservedAt: t0.Add(time.Minute)}, false},
		{"cross gen tie broken by generation id", Fence{GenerationID: "g2", Token: 1, ObservedAt: t0}, Fence{GenerationID: "g1", Token: 1, ObservedAt: t0}, true},
		{"cross gen tie antisymmetric", Fence{GenerationID: "g1", Token: 1, ObservedAt: t0}, Fence{GenerationID: "g2", Token: 1, ObservedAt: t0}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.a.After(tc.b); got != tc.want {
				t.Fatalf("After() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFenceOrGenerationAndCells(t *testing.T) {
	t.Parallel()
	obs := time.Date(2026, 12, 1, 1, 2, 3, 4, time.FixedZone("x", 3600))
	got := Fence{Token: 7, ObservedAt: obs}.Cells("gen-write")
	want := []string{"gen-write", "7", "2026-12-01T00:02:03.000000004Z"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Cells() = %v, want %v", got, want)
	}
	own := Fence{GenerationID: "gen-old", Token: 1, ObservedAt: obs}.OrGeneration("gen-write")
	if own.GenerationID != "gen-old" {
		t.Fatalf("OrGeneration overwrote a bound generation: %q", own.GenerationID)
	}
}

func TestWinsSQLShape(t *testing.T) {
	t.Parallel()
	sql := WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at", "EXCLUDED.generation_id", "EXCLUDED.fencing_token", "EXCLUDED.observed_at", true)
	for _, want := range []string{
		"coalesce(t.generation_id, '') = EXCLUDED.generation_id",
		"EXCLUDED.fencing_token > t.fencing_token OR (EXCLUDED.fencing_token = t.fencing_token AND EXCLUDED.observed_at >= t.observed_at)",
		"coalesce(t.generation_id, '') <> EXCLUDED.generation_id",
		"EXCLUDED.observed_at > t.observed_at OR (EXCLUDED.observed_at = t.observed_at",
		`EXCLUDED.generation_id COLLATE "C" > coalesce(t.generation_id, '') COLLATE "C"`,
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("WinsSQL missing %q:\n%s", want, sql)
		}
	}
	strict := WinsSQL("a", "b", "c", "d", "e", "f", false)
	if strings.Contains(strict, ">=") {
		t.Fatalf("strict WinsSQL admits equal fence:\n%s", strict)
	}
}
