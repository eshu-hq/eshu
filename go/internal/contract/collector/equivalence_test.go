// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"testing"
)

func TestCommitDispositionTransitions(t *testing.T) {
	ctx, box := WithCommitDisposition(context.Background())
	if box.Kind() != CommitDispositionCommitted {
		t.Fatalf("initial Kind = %q, want committed", box.Kind())
	}
	MarkCommitRefused(ctx, CommitRefusal{Reason: "r1", Rule: "rule1"})
	if ref, ok := box.Refusal(); !ok || ref.Reason != "r1" || ref.Rule != "rule1" {
		t.Fatalf("Refusal = (%+v, %v)", ref, ok)
	}
	MarkCommitFreshnessSkip(ctx)
	if !box.IsFreshnessSkip() || box.IsFinalizedReplay() {
		t.Fatalf("freshness skip flags: fresh=%v finalized=%v", box.IsFreshnessSkip(), box.IsFinalizedReplay())
	}
	MarkCommitFinalizedReplay(ctx)
	if box.IsFreshnessSkip() || !box.IsFinalizedReplay() {
		t.Fatalf("finalized replay flags: fresh=%v finalized=%v", box.IsFreshnessSkip(), box.IsFinalizedReplay())
	}
}
