// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"testing"
	"time"

	contractfenced "github.com/eshu-hq/eshu/go/internal/contract/model/fenced"
)

func TestFenceExactAliasOfContractFenced(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	shared := contractfenced.Fence{GenerationID: "g1", Token: 3, ObservedAt: t0}

	// Direct assignment and pointer interchange without conversion compile only
	// when workitem.Fence is an exact type alias of contract/model/fenced.Fence.
	acceptShared := func(f contractfenced.Fence) Fence { return f }
	acceptAliasedPtr := func(f *Fence) *contractfenced.Fence { return f }

	aliased := acceptShared(shared)
	sharedPtr := acceptAliasedPtr(&aliased)
	if !sharedPtr.Equal(shared) {
		t.Fatalf("aliased Fence = %+v, want Equal(%+v)", *sharedPtr, shared)
	}

	node := Node{UID: "wi-1", Fence: shared}
	deletion := Deletion{UID: "wi-1", Fence: aliased}
	row := TrackingRow{UID: "wi-1", ScopeID: "scope-1", Fence: shared}
	if !node.Fence.Equal(deletion.Fence) || !row.Fence.Equal(aliased) {
		t.Fatalf("struct Fence fields diverged: node=%+v deletion=%+v row=%+v", node.Fence, deletion.Fence, row.Fence)
	}
}

func TestFenceAfterOrderingSemantics(t *testing.T) {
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
			name: "same gen equal instant different location is not after",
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
			name: "cross gen equal instant higher token wins",
			a:    Fence{GenerationID: "g1", Token: 3, ObservedAt: t0PlusZone},
			b:    Fence{GenerationID: "g2", Token: 2, ObservedAt: t0},
			want: true,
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
