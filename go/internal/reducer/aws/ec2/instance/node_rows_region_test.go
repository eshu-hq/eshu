// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package instance

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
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

// TestEC2InstanceNodeRowUIDPreservesRawRegionContract pins the deliberate
// separation between the lowercased region facet property (#13513) and
// CloudResourceUID, which continues to fold raw posture region casing so node
// UIDs stay aligned with every edge projector computing CloudResourceUID.
func TestEC2InstanceNodeRowUIDPreservesRawRegionContract(t *testing.T) {
	t.Parallel()

	upperPayload := sampleEC2PosturePayload("i-uid-case")
	upperPayload["region"] = "US-EAST-1"
	lowerPayload := sampleEC2PosturePayload("i-uid-case")
	lowerPayload["region"] = "us-east-1"

	upperRows, _, err := ExtractEC2InstanceNodeRows([]facts.Envelope{ec2InstancePostureEnvelope(upperPayload)})
	if err != nil || len(upperRows) != 1 {
		t.Fatalf("upper rows = %v err = %v", upperRows, err)
	}
	lowerRows, _, err := ExtractEC2InstanceNodeRows([]facts.Envelope{ec2InstancePostureEnvelope(lowerPayload)})
	if err != nil || len(lowerRows) != 1 {
		t.Fatalf("lower rows = %v err = %v", lowerRows, err)
	}
	if got := payloadcore.AnyToString(upperRows[0]["region"]); got != "us-east-1" {
		t.Fatalf("upper row region = %q, want us-east-1", got)
	}
	if got := payloadcore.AnyToString(lowerRows[0]["region"]); got != "us-east-1" {
		t.Fatalf("lower row region = %q, want us-east-1", got)
	}
	upperUID := payloadcore.AnyToString(upperRows[0]["uid"])
	lowerUID := payloadcore.AnyToString(lowerRows[0]["uid"])
	if upperUID == lowerUID {
		t.Fatalf("expected raw-region CloudResourceUID contract to stay distinct across casing without lockstep edge-projector migration; both=%q", upperUID)
	}
}
