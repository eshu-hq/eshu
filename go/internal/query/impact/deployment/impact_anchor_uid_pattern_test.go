// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deployment

import "testing"

// TestResolvedImpactAnchorCloudResourceAnchorsOnUID is the #12428 regression.
// CloudResource.id has no Neo4j index; only uid (unique constraint) does. An
// `{id: $start_id}` start pattern let the planner seed a scoped
// trace_resource_to_code traversal from the granted Repository side and
// expand `[*1..8]` backwards (93M db hits, ~30s on a seeded 30k-resource
// graph). A resolved CloudResource that carries a uid must anchor on
// `{uid: ...}` and bind that uid, so the start is a NodeUniqueIndexSeek.
func TestResolvedImpactAnchorCloudResourceAnchorsOnUID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		anchor      ResolvedImpactAnchor
		wantPattern string
		wantValue   string
	}{
		{
			name:        "cloud resource with uid anchors on uid",
			anchor:      ResolvedImpactAnchor{ID: "aws:ec2:instance:i-1", UID: "aws:ec2:instance:i-1", Label: "CloudResource"},
			wantPattern: "(start:CloudResource {uid: $start_id})",
			wantValue:   "aws:ec2:instance:i-1",
		},
		{
			name:        "cloud resource binds uid even when id differs",
			anchor:      ResolvedImpactAnchor{ID: "legacy-id", UID: "canonical-uid", Label: "CloudResource"},
			wantPattern: "(start:CloudResource {uid: $start_id})",
			wantValue:   "canonical-uid",
		},
		{
			name:        "cloud resource without uid keeps the id anchor",
			anchor:      ResolvedImpactAnchor{ID: "resource:queue", Label: "CloudResource"},
			wantPattern: "(start:CloudResource {id: $start_id})",
			wantValue:   "resource:queue",
		},
		{
			name:        "dns record keeps the uid pattern and binds id",
			anchor:      ResolvedImpactAnchor{ID: "dns:a", UID: "dns:a", Label: "DNSRecord"},
			wantPattern: "(start:DNSRecord {uid: $start_id})",
			wantValue:   "dns:a",
		},
		{
			name:        "container image with uid anchors on uid",
			anchor:      ResolvedImpactAnchor{ID: "oci:manifest:sha256:abc", UID: "oci:manifest:sha256:abc", Label: "ContainerImage"},
			wantPattern: "(start:ContainerImage {uid: $start_id})",
			wantValue:   "oci:manifest:sha256:abc",
		},
		{
			name:        "terraform state resource with uid anchors on uid",
			anchor:      ResolvedImpactAnchor{ID: "tsr:1", UID: "tsr:uid-1", Label: "TerraformStateResource"},
			wantPattern: "(start:TerraformStateResource {uid: $start_id})",
			wantValue:   "tsr:uid-1",
		},
		{
			name:        "terraform resource with uid anchors on uid",
			anchor:      ResolvedImpactAnchor{ID: "tf:1", UID: "tf:uid-1", Label: "TerraformResource"},
			wantPattern: "(start:TerraformResource {uid: $start_id})",
			wantValue:   "tf:uid-1",
		},
		{
			name:        "kubernetes workload with uid anchors on uid",
			anchor:      ResolvedImpactAnchor{ID: "kw:1", UID: "kw:uid-1", Label: "KubernetesWorkload"},
			wantPattern: "(start:KubernetesWorkload {uid: $start_id})",
			wantValue:   "kw:uid-1",
		},
		{
			name:        "workload keeps the id anchor",
			anchor:      ResolvedImpactAnchor{ID: "wl-1", UID: "wl-uid", Label: "Workload"},
			wantPattern: "(start:Workload {id: $start_id})",
			wantValue:   "wl-1",
		},
		{
			name:        "other labels keep the id anchor even with a uid",
			anchor:      ResolvedImpactAnchor{ID: "repo-1", UID: "repo-uid", Label: "Repository"},
			wantPattern: "(start:Repository {id: $start_id})",
			wantValue:   "repo-1",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.anchor.Pattern("start", "start_id"); got != tc.wantPattern {
				t.Fatalf("Pattern() = %q, want %q", got, tc.wantPattern)
			}
			if got := tc.anchor.AnchorValue(); got != tc.wantValue {
				t.Fatalf("AnchorValue() = %q, want %q", got, tc.wantValue)
			}
		})
	}
}

func TestSamePhysicalNodeDistinguishesCloudResourceUIDs(t *testing.T) {
	t.Parallel()
	a := ResolvedImpactAnchor{ID: "", Name: "bucket-1", Label: "CloudResource", UID: "uid-1"}
	b := ResolvedImpactAnchor{ID: "", Name: "bucket-2", Label: "CloudResource", UID: "uid-2"}
	if a.SamePhysicalNode(b) {
		t.Fatalf("SamePhysicalNode() = true for distinct CloudResource UIDs (%q vs %q), want false", a.UID, b.UID)
	}
	same := ResolvedImpactAnchor{ID: "legacy-id", Name: "bucket-1", Label: "CloudResource", UID: "uid-1"}
	if !a.SamePhysicalNode(same) {
		t.Fatalf("SamePhysicalNode() = false for matching CloudResource UID %q, want true", a.UID)
	}
	empty := ResolvedImpactAnchor{ID: "", Label: "CloudResource"}
	if empty.SamePhysicalNode(empty) {
		t.Fatalf("SamePhysicalNode() = true for empty anchors, want false")
	}
	// Multi-label CloudResource:Workload resolved via each label with ID != UID is the same node.
	multiAsCloud := ResolvedImpactAnchor{ID: "legacy-id", UID: "uid-1", Label: "CloudResource", Labels: []string{"CloudResource", "Workload"}}
	multiAsWL := ResolvedImpactAnchor{ID: "legacy-id", UID: "uid-1", Label: "Workload", Labels: []string{"CloudResource", "Workload"}}
	if !multiAsCloud.SamePhysicalNode(multiAsWL) {
		t.Fatalf("SamePhysicalNode() = false for same multi-label node across CloudResource/Workload, want true")
	}
	// Distinct nodes where a multi-label CloudResource's UID happens to equal another Workload's ID must NOT collide.
	cloudNode := ResolvedImpactAnchor{ID: "wl-a", UID: "shared-key", Label: "CloudResource", Labels: []string{"CloudResource", "Workload"}}
	otherWL := ResolvedImpactAnchor{ID: "shared-key", Label: "Workload", Labels: []string{"Workload"}}
	if cloudNode.SamePhysicalNode(otherWL) {
		t.Fatalf("SamePhysicalNode() = true for distinct CloudResource(uid=shared-key) vs Workload(id=shared-key), want false")
	}
}
