// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package docs

import "testing"

func TestProjectionInputHoldsAllLanes(t *testing.T) {
	t.Parallel()

	input := ProjectionInput{
		ContentEntities:  []ContentEntity{{EntityID: "e1", RepoID: "r1"}},
		ContentFiles:     []ContentFile{{RepoID: "r1", RelativePath: "a.go"}},
		RuntimeSummaries: []RuntimeSummary{{ID: "s1", RepoID: "r1"}},
	}
	if len(input.ContentEntities) != 1 || len(input.ContentFiles) != 1 || len(input.RuntimeSummaries) != 1 {
		t.Fatalf("unexpected ProjectionInput %+v", input)
	}
}
