// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package queue

import (
	"testing"

	sdkqueue "github.com/eshu-hq/eshu-sdk/runtimecontract/status/queue"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
)

var (
	_ *Blockage        = (*sdkqueue.Blockage)(nil)
	_ *FailureSnapshot = (*sdkqueue.FailureSnapshot)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/status/queue",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/status/queue",
		Pins:     map[string]sdklockstep.Pin{},
	})

	if got, want := FailureText(nil), sdkqueue.FailureText(nil); got != want || got != "" {
		t.Fatalf("FailureText(nil) = %q (sdk=%q), want empty", got, want)
	}
	if got := RenderBlockageLines(nil); len(got) != 0 || len(sdkqueue.RenderBlockageLines(nil)) != 0 {
		t.Fatalf("RenderBlockageLines(nil) = %v, want empty", got)
	}
	if CloneFailure(nil) != nil || sdkqueue.CloneFailure(nil) != nil {
		t.Fatal("CloneFailure(nil) != nil")
	}
}
