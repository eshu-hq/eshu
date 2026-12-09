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
}
