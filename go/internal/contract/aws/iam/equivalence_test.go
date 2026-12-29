// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam

import "testing"

func TestCrossScopeTargetSnapshotType(t *testing.T) {
	t.Parallel()

	snap := CrossScopeTargetSnapshot[string]{
		Scopes:    []CrossScopeTargetScope{{ScopeID: "aws:123:us-east-1", GenerationActive: true}},
		Resources: map[string][]string{"aws:123:us-east-1": {"arn:aws:s3:::bucket"}},
	}
	if len(snap.Scopes) != 1 || len(snap.Resources["aws:123:us-east-1"]) != 1 {
		t.Fatalf("unexpected snapshot %+v", snap)
	}
}
