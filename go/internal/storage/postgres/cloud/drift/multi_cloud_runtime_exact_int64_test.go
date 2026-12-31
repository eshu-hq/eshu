// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// TestMultiCloudObservedRowPreservesExactInt64Tag proves a numeric tag value
// above 2^53 renders exactly through string coercion instead of the float64
// scientific form.
func TestMultiCloudObservedRowPreservesExactInt64Tag(t *testing.T) {
	t.Parallel()

	arn := "arn:aws:ec2:us-east-1:123456789012:instance/i-0123456789abcdef0"
	payload := []byte(`{
		"arn": "` + arn + `",
		"resource_type": "aws_ec2_instance",
		"tags": {"build": 9007199254740993}
	}`)
	row, ok := multiCloudObservedRowFromRow("aws:123456789012:us-east-1:ec2", cloud.AWSResourceFactKind, arn, payload)
	if !ok {
		t.Fatal("multiCloudObservedRowFromRow() ok = false, want true")
	}
	if got := row.resource.Tags["build"]; got != "9007199254740993" {
		t.Fatalf("Tags[build] = %q, want %q", got, "9007199254740993")
	}
}
