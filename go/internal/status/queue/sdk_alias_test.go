// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package queue

import (
	"testing"

	sdkqueue "github.com/eshu-hq/eshu-sdk/runtimecontract/status/queue"
)

var (
	_ *Blockage        = (*sdkqueue.Blockage)(nil)
	_ *FailureSnapshot = (*sdkqueue.FailureSnapshot)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	if got, want := FailureText(nil), sdkqueue.FailureText(nil); got != want {
		t.Fatalf("FailureText(nil) = %q, want %q", got, want)
	}
	if len(RenderBlockageLines(nil)) != len(sdkqueue.RenderBlockageLines(nil)) {
		t.Fatal("RenderBlockageLines(nil) diverged from pinned runtimecontract SDK")
	}
	if CloneFailure(nil) != sdkqueue.CloneFailure(nil) {
		t.Fatal("CloneFailure(nil) diverged from pinned runtimecontract SDK")
	}
}
