// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fenced

import (
	"slices"
	"testing"
	"time"
)

func TestFenceAfter(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	t0PlusZone := t0.In(time.FixedZone("UTC+2", 2*3600))

	cases := []struct {
		name string
		a, b Fence
		want bool
	}{
		{
			name: "same gen higher token wins despite earlier clock",
			a:    Fence{GenerationID: "g1", Token: 5, ObservedAt: t0},
			b:    Fence{GenerationID: "g1", Token: 4, ObservedAt: t0.Add(time.Hour)},
			want: true,
		},
		{
			name: "same gen lower token loses despite later clock",
			a:    Fence{GenerationID: "g1", Token: 4, ObservedAt: t0.Add(time.Hour)},
			b:    Fence{GenerationID: "g1", Token: 5, ObservedAt: t0},
			want: false,
		},
		{
			name: "same gen same token later observed_at wins",
			a:    Fence{GenerationID: "g1", Token: 4, ObservedAt: t0.Add(time.Second)},
			b:    Fence{GenerationID: "g1", Token: 4, ObservedAt: t0},
			want: true,
		},
		{
			name: "same gen same token earlier observed_at loses",
			a:    Fence{GenerationID: "g1", Token: 4, ObservedAt: t0},
			b:    Fence{GenerationID: "g1", Token: 4, ObservedAt: t0.Add(time.Second)},
			want: false,
		},
		{
			name: "same gen equal fence is not after",
			a:    Fence{GenerationID: "g1", Token: 4, ObservedAt: t0},
			b:    Fence{GenerationID: "g1", Token: 4, ObservedAt: t0PlusZone},
			want: false,
		},
		{
			name: "cross gen later observed_at beats higher token",
			a:    Fence{GenerationID: "g2", Token: 1, ObservedAt: t0.Add(time.Minute)},
			b:    Fence{GenerationID: "g1", Token: 9, ObservedAt: t0},
			want: true,
		},
		{
			name: "cross gen earlier observed_at loses despite higher token",
			a:    Fence{GenerationID: "g1", Token: 9, ObservedAt: t0},
			b:    Fence{GenerationID: "g2", Token: 1, ObservedAt: t0.Add(time.Minute)},
			want: false,
		},
		{
			name: "cross gen equal instant in different location breaks tie by higher token",
			a:    Fence{GenerationID: "g1", Token: 3, ObservedAt: t0PlusZone},
			b:    Fence{GenerationID: "g2", Token: 2, ObservedAt: t0},
			want: true,
		},
		{
			name: "cross gen equal instant lower token loses",
			a:    Fence{GenerationID: "g2", Token: 2, ObservedAt: t0},
			b:    Fence{GenerationID: "g1", Token: 3, ObservedAt: t0PlusZone},
			want: false,
		},
		{
			name: "cross gen equal instant and token breaks tie by greater generation_id",
			a:    Fence{GenerationID: "g2", Token: 1, ObservedAt: t0},
			b:    Fence{GenerationID: "g1", Token: 1, ObservedAt: t0PlusZone},
			want: true,
		},
		{
			name: "cross gen equal instant and token is antisymmetric",
			a:    Fence{GenerationID: "g1", Token: 1, ObservedAt: t0PlusZone},
			b:    Fence{GenerationID: "g2", Token: 1, ObservedAt: t0},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.a.After(tc.b); got != tc.want {
				t.Fatalf("(%+v).After(%+v) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

func TestFenceEqual(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 12, 1, 1, 2, 3, 4, time.UTC)
	sameInstantOtherZone := t0.In(time.FixedZone("UTC+3", 3*3600))
	base := Fence{GenerationID: "g1", Token: 7, ObservedAt: t0}

	cases := []struct {
		name  string
		other Fence
		want  bool
	}{
		{"identical", Fence{GenerationID: "g1", Token: 7, ObservedAt: t0}, true},
		{"same instant different zone", Fence{GenerationID: "g1", Token: 7, ObservedAt: sameInstantOtherZone}, true},
		{"different generation", Fence{GenerationID: "g2", Token: 7, ObservedAt: t0}, false},
		{"different token", Fence{GenerationID: "g1", Token: 8, ObservedAt: t0}, false},
		{"different observed_at", Fence{GenerationID: "g1", Token: 7, ObservedAt: t0.Add(time.Nanosecond)}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := base.Equal(tc.other); got != tc.want {
				t.Fatalf("Equal(%+v) = %v, want %v", tc.other, got, tc.want)
			}
		})
	}
}

func TestFenceOrGenerationAndCells(t *testing.T) {
	t.Parallel()

	obs := time.Date(2026, 12, 1, 1, 2, 3, 4, time.FixedZone("UTC+1", 3600))
	unbound := Fence{Token: 42, ObservedAt: obs}
	resolved := unbound.OrGeneration("gen-write")
	if resolved.GenerationID != "gen-write" || resolved.Token != 42 || !resolved.ObservedAt.Equal(obs) {
		t.Fatalf("OrGeneration(unbound) = %+v, want GenerationID=gen-write Token=42 ObservedAt=%v", resolved, obs)
	}

	bound := Fence{GenerationID: "gen-own", Token: 42, ObservedAt: obs}
	if kept := bound.OrGeneration("gen-write"); kept.GenerationID != "gen-own" {
		t.Fatalf("OrGeneration(bound) overwrote GenerationID: got %q, want %q", kept.GenerationID, "gen-own")
	}

	gotUnboundCells := unbound.Cells("gen-write")
	wantUnboundCells := []string{"gen-write", "42", "2026-12-01T00:02:03.000000004Z"}
	if !slices.Equal(gotUnboundCells, wantUnboundCells) {
		t.Fatalf("unbound.Cells() = %v, want %v", gotUnboundCells, wantUnboundCells)
	}

	gotBoundCells := bound.Cells("gen-write")
	wantBoundCells := []string{"gen-own", "42", "2026-12-01T00:02:03.000000004Z"}
	if !slices.Equal(gotBoundCells, wantBoundCells) {
		t.Fatalf("bound.Cells() = %v, want %v", gotBoundCells, wantBoundCells)
	}
}
