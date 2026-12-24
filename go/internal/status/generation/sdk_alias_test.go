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

	if DefaultLifecycleLimit != sdkgeneration.DefaultLifecycleLimit ||
		MaxLifecycleLimit != sdkgeneration.MaxLifecycleLimit {
		t.Fatal("generation constant alias diverged from pinned runtimecontract SDK")
	}
	if got, want := TransitionsText(nil), sdkgeneration.TransitionsText(nil); got != want {
		t.Fatalf("TransitionsText(nil) = %q, want %q", got, want)
	}
}
