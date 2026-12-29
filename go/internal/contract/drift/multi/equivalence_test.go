// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package multi

import (
	"testing"

	cloudruntime "github.com/eshu-hq/eshu/go/internal/contract/drift/cloud"
)

func TestRowResolveAndClassify(t *testing.T) {
	r := Row{
		Provider:    "aws",
		RawIdentity: "arn:aws:ec2:us-east-1:123456789012:instance/i-1234",
		Cloud:       &cloudruntime.ResourceRow{ARN: "arn:aws:ec2:us-east-1:123456789012:instance/i-1234"},
	}
	uid, ok := r.ResolveUID()
	if !ok || uid == "" {
		t.Fatalf("ResolveUID = (%q, %v)", uid, ok)
	}
	if got := r.EffectiveFindingKind(); got != cloudruntime.FindingKindOrphanedCloudResource {
		t.Fatalf("EffectiveFindingKind = %q", got)
	}
}
