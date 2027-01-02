// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package plugin

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu-sdk/reducer"
)

func nodes(t *testing.T, intents []reducer.Intent) map[string]reducer.NodeIntent {
	t.Helper()
	out := map[string]reducer.NodeIntent{}
	for _, in := range intents {
		n, ok := in.(reducer.NodeIntent)
		if !ok {
			t.Fatalf("intent %T, want only node intents", in)
		}
		out[n.Identity["id"]] = n
	}
	return out
}

func TestReduceUpsertsOneNamespacedNodePerLiveFact(t *testing.T) {
	t.Parallel()
	out, err := Reduce(context.Background(), testRequest(t, resource("r-2", "aws_s3_bucket"), resource("r-1", "aws_iam_role")))
	if err != nil {
		t.Fatal(err)
	}
	got := nodes(t, out)
	if len(got) != 2 {
		t.Fatalf("got %d nodes, want 2", len(got))
	}
	n := got["r-1"]
	if n.Op != reducer.OpUpsert || n.Label != NodeLabel || n.Properties["resource_type"] != "aws_iam_role" {
		t.Fatalf("node r-1 = %+v", n)
	}
	if out[0].(reducer.NodeIntent).Identity["id"] != "r-1" {
		t.Fatal("intents must be in stable-key order")
	}
}

func TestReduceRetractsTombstonedFacts(t *testing.T) {
	t.Parallel()
	out, err := Reduce(context.Background(), testRequest(t, resource("r-1", "aws_iam_role"), tombstone(resource("r-2", "aws_s3_bucket"))))
	if err != nil {
		t.Fatal(err)
	}
	got := nodes(t, out)
	if got["r-1"].Op != reducer.OpUpsert || got["r-2"].Op != reducer.OpRetract || len(got["r-2"].Properties) != 0 {
		t.Fatalf("nodes = %+v, want r-1 upsert and a bare r-2 retract", got)
	}
}

// A live fact wins over a tombstone for the same key: the resource still
// exists in this generation.
func TestReduceKeepsALiveFactOverItsTombstone(t *testing.T) {
	t.Parallel()
	out, err := Reduce(context.Background(), testRequest(t, tombstone(resource("r-1", "aws_iam_role")), resource("r-1", "aws_iam_role")))
	if err != nil {
		t.Fatal(err)
	}
	if got := nodes(t, out); len(got) != 1 || got["r-1"].Op != reducer.OpUpsert {
		t.Fatalf("nodes = %+v, want one upsert", got)
	}
}

func TestReduceIgnoresOtherFactKinds(t *testing.T) {
	t.Parallel()
	other := resource("x", "aws_iam_role")
	other.Kind = "aws_iam_permission"
	out, err := Reduce(context.Background(), testRequest(t, other, resource("r-1", "aws_iam_role")))
	if err != nil {
		t.Fatal(err)
	}
	if got := nodes(t, out); len(got) != 1 || got["r-1"].Op != reducer.OpUpsert {
		t.Fatalf("nodes = %+v, want only r-1", got)
	}
}

func TestReduceFailsClosedPastTheIntentQuota(t *testing.T) {
	t.Parallel()
	req := testRequest(t, resource("r-1", "aws_iam_role"), resource("r-2", "aws_iam_role"))
	req.Quotas.MaxIntentsPerClaim = 1
	if _, err := Reduce(context.Background(), req); !errors.Is(err, ErrIntentQuotaExceeded) {
		t.Fatalf("err = %v, want ErrIntentQuotaExceeded", err)
	}
	req.Quotas.MaxIntentsPerClaim = 2
	if _, err := Reduce(context.Background(), req); err != nil {
		t.Fatalf("at the quota: %v", err)
	}
}

func TestReduceHonoursCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Reduce(ctx, testRequest(t, resource("r-1", "aws_iam_role"))); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}
