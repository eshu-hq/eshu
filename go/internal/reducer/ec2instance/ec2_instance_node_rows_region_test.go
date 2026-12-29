// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ec2instance

import (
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
