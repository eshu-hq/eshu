// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package instance

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func TestEC2InstanceIdentityNodeRowReturnsFalseOnMalformedAttributes(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{
		FactID:   "f-bad-attrs",
		FactKind: cloud.AWSResourceFactKind,
		Payload: map[string]any{
			"account_id":    "123456789012",
			"region":        "us-east-1",
			"resource_type": "aws_ec2_instance",
			"resource_id":   "i-0123456789abcdef0",
			"attributes": map[string]any{
				"ami_id": 12345, // wrong type triggers DecodeResourceEC2InstanceAttributes error
			},
		},
	}
	row, uid, ok, err := ec2InstanceIdentityNodeRow(env)
	if err == nil {
		t.Fatal("ec2InstanceIdentityNodeRow expected attribute decode error, got nil")
	}
	if ok || row != nil || uid != "" {
		t.Fatalf("ec2InstanceIdentityNodeRow on decode error = (row=%v, uid=%q, ok=%v), want (nil, \"\", false)", row, uid, ok)
	}
}
