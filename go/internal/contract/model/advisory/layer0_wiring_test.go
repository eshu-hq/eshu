// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"testing"
)

func TestLayer0AdvisoryContract(t *testing.T) {
	if EntityKeyPrefix != "advisory_group:" {
		t.Fatalf("EntityKeyPrefix = %q, want %q", EntityKeyPrefix, "advisory_group:")
	}
	if got := EntityKey("g1"); got != EntityKeyPrefix+"g1" {
		t.Fatalf("EntityKey = %q, want prefix+g1", got)
	}
	id, ok := GroupIDFromEntityKey(EntityKey("g1"))
	if !ok || id != "g1" {
		t.Fatalf("GroupIDFromEntityKey round-trip = %q,%v, want g1,true", id, ok)
	}
	if _, ok := GroupIDFromEntityKey("bogus"); ok {
		t.Fatalf("GroupIDFromEntityKey bogus must return false")
	}
	if ExactImageDigest("not-a-digest") {
		t.Fatalf("ExactImageDigest must reject non-digests")
	}
	pinned := "sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	if !ExactImageDigest(pinned) {
		t.Fatalf("ExactImageDigest must accept pinned digest")
	}
	g := Group{ID: "g1", Edges: []Edge{{RepositoryID: "r", PackageID: "p"}}}
	if g.ID == "" || len(g.Edges) != 1 {
		t.Fatalf("Group must carry ID and edges")
	}
	var _ Writer = nil
	var _ ImpactWriter = nil
}
