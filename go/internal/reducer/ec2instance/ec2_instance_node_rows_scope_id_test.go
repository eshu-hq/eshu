// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ec2instance

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestExtractEC2InstanceNodeRowsCarrySourceScopeID pins that the EC2 instance
// CloudResource row carries the source fact's scope_id (#12427), so the
// owner-gated EC2 writer stamps the winning contributor's scope on the node.
func TestExtractEC2InstanceNodeRowsCarrySourceScopeID(t *testing.T) {
	t.Parallel()

	env := ec2InstancePostureEnvelope(sampleEC2PosturePayload("i-0abc123"))
	env.ScopeID = "aws:111122223333:us-east-1"
	env.GenerationID = "gen-ec2-1"
	rows, _, err := ExtractEC2InstanceNodeRows([]facts.Envelope{env})
	if err != nil {
		t.Fatalf("ExtractEC2InstanceNodeRows() error = %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	if got := rows[0]["scope_id"]; got != env.ScopeID {
		t.Fatalf("row scope_id = %#v, want %q", got, env.ScopeID)
	}
	// #12438 shape A': generation and verdict stamps ride the same row.
	if got := rows[0]["generation_id"]; got != env.GenerationID {
		t.Fatalf("row generation_id = %#v, want %q", got, env.GenerationID)
	}
	if got := rows[0]["source_is_tombstone"]; got != false {
		t.Fatalf("row source_is_tombstone = %#v, want false", got)
	}
	if got := rows[0]["source_payload_appsync_key"]; got != false {
		t.Fatalf("row source_payload_appsync_key = %#v, want false", got)
	}
}
