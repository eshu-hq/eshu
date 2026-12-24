// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

import (
	"testing"

	sdkgeneration "github.com/eshu-hq/eshu-sdk/runtimecontract/status/generation"
)

var (
	_ *LifecycleFilter    = (*sdkgeneration.LifecycleFilter)(nil)
	_ *LifecyclePage      = (*sdkgeneration.LifecyclePage)(nil)
	_ *LifecycleRecord    = (*sdkgeneration.LifecycleRecord)(nil)
	_ *QueueStatus        = (*sdkgeneration.QueueStatus)(nil)
	_ *TransitionJSON     = (*sdkgeneration.TransitionJSON)(nil)
	_ *TransitionSnapshot = (*sdkgeneration.TransitionSnapshot)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin historic numeric limits and transition wire rendering from base
	// commit 93fdea6fba alongside SDK alias-identity checks.
	limits := []struct {
		name string
		got  int
		sdk  int
		want int
	}{
		{"DefaultLifecycleLimit", DefaultLifecycleLimit, sdkgeneration.DefaultLifecycleLimit, 50},
		{"MaxLifecycleLimit", MaxLifecycleLimit, sdkgeneration.MaxLifecycleLimit, 500},
		{"MaxLifecycleOffset", MaxLifecycleOffset, sdkgeneration.MaxLifecycleOffset, 10000},
	}
	for _, tc := range limits {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %d (sdk=%d), want %d", tc.name, tc.got, tc.sdk, tc.want)
		}
	}
	if got, want := TransitionsText(nil), sdkgeneration.TransitionsText(nil); got != want || got != "none" {
		t.Fatalf("TransitionsText(nil) = %q (sdk=%q), want %q", got, want, "none")
	}

	sample := []TransitionSnapshot{{
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Status:       "active",
		TriggerKind:  "snapshot",
	}}
	wantRendered := "scope=scope-1 generation=gen-1 status=active trigger=snapshot freshness= observed= activated= superseded= current_active="
	if got := TransitionsText(sample); got != wantRendered || got != sdkgeneration.TransitionsText(sample) {
		t.Fatalf("TransitionsText(sample) = %q, want %q", got, wantRendered)
	}
}
