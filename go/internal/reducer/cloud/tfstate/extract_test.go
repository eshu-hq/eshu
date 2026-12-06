// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestCollectCloudCandidatesDeduplicatesAndExtractsARNs(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		awsResourceFact("f-ec2-ignored", "111111111111", "us-east-1", "aws_ec2_instance", "i-abc123", "arn:aws:ec2:us-east-1:111111111111:instance/i-abc123"),
		ec2PostureFact("f-ec2-posture", "111111111111", "us-east-1", "i-abc123", "arn:aws:ec2:us-east-1:111111111111:instance/i-abc123"),
		awsResourceFact("f-s3", "111111111111", "us-east-1", "aws_s3_bucket", "app-bucket", "arn:aws:s3:::app-bucket"),
		{FactKind: "aws_resource", FactID: "f-tomb", IsTombstone: true},
	}

	candidates, hasEC2, skipped, quarantined, err := collectCloudCandidates(envelopes)
	if err != nil {
		t.Fatalf("collectCloudCandidates: %v", err)
	}
	if !hasEC2 {
		t.Fatal("hasEC2 = false, want true")
	}
	if skipped != 1 {
		t.Fatalf("skipped = %d, want 1", skipped)
	}
	if len(quarantined) != 0 {
		t.Fatalf("quarantined = %#v, want none", quarantined)
	}
	if len(candidates) != 2 {
		t.Fatalf("candidates = %d, want 2 (%#v)", len(candidates), candidates)
	}
}
