// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package recovery

import (
	"fmt"
	"testing"
)

// TestFilterValidateBoundsScopeIDsAndLimit pins issue #10203 finding L8:
// every operator-facing recovery filter rejects an unbounded scope list and
// an excessive or negative Limit before any store call, while Limit == 0
// keeps its documented "no limit" meaning.
func TestFilterValidateBoundsScopeIDsAndLimit(t *testing.T) {
	t.Parallel()

	manyScopes := make([]string, maxFilterScopeIDs+1)
	for i := range manyScopes {
		manyScopes[i] = fmt.Sprintf("scope-%d", i)
	}
	atCapScopes := manyScopes[:maxFilterScopeIDs]

	cases := []struct {
		name    string
		err     error
		wantErr bool
	}{
		{name: "replay oversized scopes", err: ReplayFilter{Stage: StageProjector, ScopeIDs: manyScopes}.Validate(), wantErr: true},
		{name: "replay scopes at cap", err: ReplayFilter{Stage: StageProjector, ScopeIDs: atCapScopes}.Validate()},
		{name: "replay negative limit", err: ReplayFilter{Stage: StageProjector, Limit: -1}.Validate(), wantErr: true},
		{name: "replay excessive limit", err: ReplayFilter{Stage: StageProjector, Limit: maxFilterLimit + 1}.Validate(), wantErr: true},
		{name: "replay limit at cap", err: ReplayFilter{Stage: StageProjector, Limit: maxFilterLimit}.Validate()},
		{name: "replay zero limit stays unlimited", err: ReplayFilter{Stage: StageProjector, Limit: 0}.Validate()},
		{name: "drain oversized scopes", err: DrainFilter{Stage: StageReducer, ScopeIDs: manyScopes}.Validate(), wantErr: true},
		{name: "drain negative limit", err: DrainFilter{Stage: StageReducer, Limit: -5}.Validate(), wantErr: true},
		{name: "drain excessive limit", err: DrainFilter{Stage: StageReducer, Limit: maxFilterLimit + 1}.Validate(), wantErr: true},
		{name: "drain zero limit stays unlimited", err: DrainFilter{Stage: StageReducer, Limit: 0}.Validate()},
		{name: "refinalize oversized scopes", err: RefinalizeFilter{ScopeIDs: manyScopes}.Validate(), wantErr: true},
		{name: "refinalize scopes at cap", err: RefinalizeFilter{ScopeIDs: atCapScopes}.Validate()},
		{name: "collector oversized scopes", err: CollectorGenerationReplayFilter{CollectorKind: "git", ScopeIDs: manyScopes}.Validate(), wantErr: true},
		{name: "collector negative limit", err: CollectorGenerationReplayFilter{CollectorKind: "git", Limit: -1}.Validate(), wantErr: true},
		{name: "collector excessive limit", err: CollectorGenerationReplayFilter{CollectorKind: "git", Limit: maxFilterLimit + 1}.Validate(), wantErr: true},
		{name: "collector zero limit stays store-defaulted", err: CollectorGenerationReplayFilter{CollectorKind: "git", Limit: 0}.Validate()},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.wantErr && tc.err == nil {
				t.Fatal("Validate() = nil, want a bounds error")
			}
			if !tc.wantErr && tc.err != nil {
				t.Fatalf("Validate() = %v, want nil", tc.err)
			}
		})
	}
}
