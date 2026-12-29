// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ec2instance

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

func TestEC2InstanceNodeRowRegionNormalization(t *testing.T) {
	t.Parallel()
	cases := map[string]string{"US-EAST-1": "us-east-1", " US-EAST-1 ": "us-east-1", "": ""}
	for in, want := range cases {
		payload := sampleEC2PosturePayload("i-1")
		payload["region"] = in
		rows, _, err := ExtractEC2InstanceNodeRows([]facts.Envelope{ec2InstancePostureEnvelope(payload)})
		if err != nil || len(rows) != 1 {
			t.Fatalf("ec2 region %q: rows=%v err=%v", in, rows, err)
		}
		if got := payloadcore.AnyToString(rows[0]["region"]); got != want {
			t.Fatalf("ec2 region %q = %q, want %q", in, got, want)
		}
	}
}

// TestEC2InstanceNodeMaterializationRetractPreservesRawRegion verifies that
// while persisted EC2Instance rows lowercase region, generation-diff retract
// candidates preserve the raw trimmed posture region so the Postgres global
// liveness check matches exact payload->>'region' casing across scopes.
func TestEC2InstanceNodeMaterializationRetractPreservesRawRegion(t *testing.T) {
	t.Parallel()

	keptPayload := sampleEC2PosturePayload("i-kept")
	keptPayload["region"] = " US-EAST-1 "
	deletedPayload := sampleEC2PosturePayload("i-deleted")
	deletedPayload["region"] = " US-EAST-1 "

	kept := ec2InstancePostureEnvelope(keptPayload)
	deleted := ec2InstancePostureEnvelope(deletedPayload)

	writer := &recordingEC2InstanceNodeWriter{}
	retracter := &recordingEC2InstanceNodeRetracter{retracted: 1}
	handler := EC2InstanceNodeMaterializationHandler{
		FactLoader: &generationScopedPostureLoader{byGeneration: map[string][]facts.Envelope{
			"gen-2": {kept},
			"gen-1": {kept, deleted},
		}},
		NodeWriter:      writer,
		NodeRetracter:   retracter,
		PriorGeneration: func(context.Context, string, string) (string, bool, error) { return "gen-1", true, nil },
	}

	if _, err := handler.Handle(context.Background(), retractTestIntent()); err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if len(writer.rows) != 1 {
		t.Fatalf("written rows = %d, want 1", len(writer.rows))
	}
	if got := payloadcore.AnyToString(writer.rows[0]["region"]); got != "us-east-1" {
		t.Fatalf("written row region = %q, want %q", got, "us-east-1")
	}
	if len(retracter.candidates) != 1 {
		t.Fatalf("retract candidates = %v, want 1", retracter.candidates)
	}
	if got := retracter.candidates[0].Region; got != "US-EAST-1" {
		t.Fatalf("retract candidate region = %q, want raw trimmed %q", got, "US-EAST-1")
	}
}
