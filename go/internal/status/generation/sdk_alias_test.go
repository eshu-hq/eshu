// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

import (
	"testing"

	sdkgeneration "github.com/eshu-hq/eshu-sdk/runtimecontract/status/generation"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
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

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/status/generation",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/status/generation",
		Pins: map[string]sdklockstep.Pin{
			"DefaultLifecycleLimit": {Local: DefaultLifecycleLimit, SDK: sdkgeneration.DefaultLifecycleLimit, Want: 50},
			"MaxLifecycleLimit":     {Local: MaxLifecycleLimit, SDK: sdkgeneration.MaxLifecycleLimit, Want: 500},
			"MaxLifecycleOffset":    {Local: MaxLifecycleOffset, SDK: sdkgeneration.MaxLifecycleOffset, Want: 10000},
		},
	})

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
