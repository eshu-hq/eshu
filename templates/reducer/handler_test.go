// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/stream"
)

func serve(t *testing.T, req reducer.Request) (stream.Terminal, []reducer.Intent) {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Serve(context.Background(), bytes.NewReader(raw), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	var got []reducer.Intent
	terminal, err := stream.Read(context.Background(), &out, stream.ReadOptions{
		MaxFrameBytes: stream.DefaultMaxFrameBytes, ExpectedClaim: &req.Claim, Quotas: &req.Quotas, Contract: &req.Contract,
	}, func(in reducer.Intent) error { got = append(got, in); return nil }, nil)
	if err != nil {
		t.Fatalf("stream.Read: %v", err)
	}
	return terminal, got
}

// TestServeRoundTrip runs the binary's stdio path in process and reads it
// back with the stream.Read the core host uses, so framing, counts, claim
// echo, and the guard all apply.
func TestServeRoundTrip(t *testing.T) {
	t.Parallel()
	req := testRequest(t, resource("r-1", "aws_iam_role"), tombstone(resource("r-2", "aws_s3_bucket")))
	terminal, got := serve(t, req)
	if terminal.State != reducer.StateComplete || terminal.IntentCount != 2 || len(got) != 2 {
		t.Fatalf("terminal = %+v with %d intents, want complete with 2", terminal, len(got))
	}
	counts := map[string]float64{}
	for _, c := range terminal.Telemetry.Counters {
		if c.Name != NodesMetric {
			t.Fatalf("counter %q, want %q", c.Name, NodesMetric)
		}
		counts[c.Labels["op"]] = c.Value
	}
	if counts["upsert"] != 1 || counts["retract"] != 1 {
		t.Fatalf("counters = %v, want one upsert and one retract", counts)
	}
}

func TestServeFailsClosedPastTheIntentQuota(t *testing.T) {
	t.Parallel()
	req := testRequest(t, resource("r-1", "aws_iam_role"), resource("r-2", "aws_iam_role"))
	req.Quotas.MaxIntentsPerClaim = 1
	terminal, got := serve(t, req)
	if terminal.State != reducer.StateTerminal || len(got) != 0 {
		t.Fatalf("state %s with %d intents, want terminal with none", terminal.State, len(got))
	}
	if c := terminal.Telemetry.Counters; len(c) != 1 || c[0].Name != FailClosedMetric || c[0].Labels["reason"] != "intent_quota_exceeded" {
		t.Fatalf("telemetry = %+v", c)
	}
}

func TestServeRefusesAnExpiredClaim(t *testing.T) {
	t.Parallel()
	req := testRequest(t, resource("r-1", "aws_iam_role"))
	req.Claim.Deadline = testObserved
	raw, _ := json.Marshal(req)
	var out bytes.Buffer
	if err := Serve(context.Background(), bytes.NewReader(raw), &out); err == nil {
		t.Fatal("an expired claim must not run")
	}
	if out.Len() != 0 {
		t.Fatalf("an expired claim wrote %d bytes", out.Len())
	}
}
