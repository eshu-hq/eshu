// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import "testing"

func TestClassifyAndExtractSurface(t *testing.T) {
	if got := Classify(&ResourceRow{ARN: "arn:1"}, nil, nil); got != FindingKindOrphanedCloudResource {
		t.Fatalf("orphaned = %q", got)
	}
	if len(ValueAttributeAllowlistFor("aws_instance")) == 0 {
		t.Fatal("aws_instance allowlist must be non-empty")
	}
	res := ExtractDeclaredContainerImages(`[{"image":"nginx:1.25"}]`)
	if len(res.Images) != 1 || res.Images[0] != "nginx:1.25" {
		t.Fatalf("ExtractDeclaredContainerImages = %+v", res)
	}
	obs := ExtractObservedContainerImages([]any{map[string]any{"image": "nginx:1.25"}})
	if len(obs.Images) != 1 || obs.Images[0] != "nginx:1.25" {
		t.Fatalf("ExtractObservedContainerImages = %+v", obs)
	}
	_ = AddressedRow{}
}
