// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rolechain

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/stream"
)

// TestServeStreamsEveryIntentAndACompleteTerminal runs the binary's stdio
// path in process and reads the output with the same stream.Read the host
// uses, so framing, counts, claim echo, and the guard all apply.
func TestServeStreamsEveryIntentAndACompleteTerminal(t *testing.T) {
	t.Parallel()
	facts := chainFacts()
	facts[6] = tombstone(facts[6]) // c no longer trusts b: one retract path
	req := testRequest(t, facts...)
	want, err := Reduce(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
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
	if terminal.State != reducer.StateComplete || terminal.IntentCount != len(want) || len(got) != len(want) {
		t.Fatalf("terminal = %+v, read %d intents, want %d", terminal, len(got), len(want))
	}
	wantOrder, _ := reducer.CanonicalOrder(want)
	gotOrder, _ := reducer.CanonicalOrder(got)
	if len(wantOrder) != len(gotOrder) {
		t.Fatalf("canonical sets differ: %d vs %d", len(wantOrder), len(gotOrder))
	}
	for i := range wantOrder {
		if wantOrder[i] != gotOrder[i] {
			t.Fatalf("intent %d differs after the wire", i)
		}
	}
	var upserts, retracts float64
	for _, c := range terminal.Telemetry.Counters {
		switch c.Labels["op"] {
		case "upsert":
			upserts = c.Value
		case "retract":
			retracts = c.Value
		}
	}
	if upserts+retracts != float64(len(want)) || retracts == 0 {
		t.Fatalf("telemetry upserts=%v retracts=%v, want %d total with retracts", upserts, retracts, len(want))
	}
}

func TestServeRefusesAnExpiredClaim(t *testing.T) {
	t.Parallel()
	req := testRequest(t, chainFacts()...)
	req.Claim.Deadline = testObserved // long past
	raw, _ := json.Marshal(req)
	var out bytes.Buffer
	if err := Serve(context.Background(), bytes.NewReader(raw), &out); err == nil {
		t.Fatal("an expired claim must not run")
	}
	if out.Len() != 0 {
		t.Fatalf("an expired claim wrote %d bytes", out.Len())
	}
}

func TestHandleFailsClosedPastTheHopBound(t *testing.T) {
	t.Parallel()
	req := testRequest(t, hopChain(MaxHops+1)...)
	raw, _ := json.Marshal(req)
	var out bytes.Buffer
	if err := Serve(context.Background(), bytes.NewReader(raw), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	intents := 0
	terminal, err := stream.Read(context.Background(), &out, stream.ReadOptions{
		MaxFrameBytes: stream.DefaultMaxFrameBytes, ExpectedClaim: &req.Claim, Quotas: &req.Quotas, Contract: &req.Contract,
	}, func(reducer.Intent) error { intents++; return nil }, nil)
	if err != nil {
		t.Fatalf("stream.Read: %v", err)
	}
	if terminal.State != reducer.StateTerminal || intents != 0 {
		t.Fatalf("state = %s with %d intents, want terminal with none", terminal.State, intents)
	}
	if c := terminal.Telemetry.Counters; len(c) != 1 || c[0].Name != FailClosedMetric || c[0].Labels["reason"] != "hop_bound_exceeded" {
		t.Fatalf("telemetry = %+v", c)
	}
}
