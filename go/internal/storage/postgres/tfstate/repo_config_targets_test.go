// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"reflect"
	"testing"
)

func TestRepoBackendTargetsEncodeDecodeAndMerge(t *testing.T) {
	t.Parallel()

	encodedEmpty, err := EncodeRepoBackendTargets(nil)
	if err != nil {
		t.Fatalf("EncodeRepoBackendTargets(nil) error = %v", err)
	}
	if string(encodedEmpty) != "[]" {
		t.Fatalf("EncodeRepoBackendTargets(nil) = %q, want []", string(encodedEmpty))
	}

	prior := []RepoTerraformBackendTarget{
		{ScopeID: " state_snapshot:s3:bbb ", BackendKind: " s3 ", LocatorHash: " bbb "},
		{ScopeID: "", BackendKind: "s3", LocatorHash: "invalid"},
	}
	current := []RepoTerraformBackendTarget{
		{ScopeID: "state_snapshot:gcs:aaa", BackendKind: "gcs", LocatorHash: "aaa"},
		{ScopeID: "state_snapshot:s3:bbb", BackendKind: "s3", LocatorHash: "bbb"},
	}
	merged := MergeRepoBackendTargets(prior, current)
	want := []RepoTerraformBackendTarget{
		{ScopeID: "state_snapshot:gcs:aaa", BackendKind: "gcs", LocatorHash: "aaa"},
		{ScopeID: "state_snapshot:s3:bbb", BackendKind: "s3", LocatorHash: "bbb"},
	}
	if !reflect.DeepEqual(merged, want) {
		t.Fatalf("MergeRepoBackendTargets = %+v, want %+v", merged, want)
	}

	raw, err := EncodeRepoBackendTargets(merged)
	if err != nil {
		t.Fatalf("EncodeRepoBackendTargets error = %v", err)
	}
	decoded, err := DecodeRepoBackendTargets(raw)
	if err != nil {
		t.Fatalf("DecodeRepoBackendTargets error = %v", err)
	}
	if !reflect.DeepEqual(decoded, want) {
		t.Fatalf("DecodeRepoBackendTargets = %+v, want %+v", decoded, want)
	}
	if ids, wantIDs := ScopeIDsForTargets(decoded), []string{"state_snapshot:gcs:aaa", "state_snapshot:s3:bbb"}; !reflect.DeepEqual(ids, wantIDs) {
		t.Fatalf("ScopeIDsForTargets = %v, want %v", ids, wantIDs)
	}
}
