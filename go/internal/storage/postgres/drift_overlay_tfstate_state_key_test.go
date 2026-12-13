// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

// TestStateKeyOwnersFromDriftRowsAnchorsLiveGeneration pins issue #12701 on
// the delta overlay: a backend whose bucket is interpolated still owns its
// literal key, the owner row anchors at the scope's live delta generation,
// and a backend with a different key is not returned.
func TestStateKeyOwnersFromDriftRowsAnchorsLiveGeneration(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)
	rows := []driftOverlayRow{
		{
			factID: "f-1", repoID: "repo-owner", scopeID: "scope-owner", generationID: "gen-base",
			observedAt: observed, repoLocalPath: "/repos/repo-owner",
			contextPayload: []byte(`{"terraform_backends":[{"backend_kind":"s3","bucket":"${var.env}-tfstate","bucket_is_literal":false,` +
				`"key":"stack-a/terraform.tfstate","key_is_literal":true,"path":"/repos/repo-owner/backend.tf","line_number":3,"uid":"tb-owner"}]}`),
		},
		{
			factID: "f-2", repoID: "repo-other", scopeID: "scope-other", generationID: "gen-other",
			observedAt: observed, repoLocalPath: "/repos/repo-other",
			contextPayload: []byte(`{"terraform_backends":[{"backend_kind":"s3","bucket":"tfstate","bucket_is_literal":true,` +
				`"key":"stack-b/terraform.tfstate","key_is_literal":true,"path":"/repos/repo-other/backend.tf","line_number":3,"uid":"tb-other"}]}`),
		},
	}
	targets := []deltaOverlayTarget{{scopeID: "scope-owner", generationID: "gen-delta"}}
	key := tfstatebackend.BackendStateKey{BackendKind: "s3", StateKey: "stack-a/terraform.tfstate"}
	out := map[tfstatebackend.BackendStateKey][]tfstatebackend.StateKeyOwner{}

	if err := stateKeyOwnersFromDriftRows(rows, targets, map[tfstatebackend.BackendStateKey]struct{}{key: {}}, out); err != nil {
		t.Fatalf("stateKeyOwnersFromDriftRows() error = %v", err)
	}
	owners := out[key]
	if len(owners) != 1 || len(out) != 1 {
		t.Fatalf("owners = %#v, want exactly one owner for stack-a", out)
	}
	got := owners[0]
	if got.Row.RepoID != "repo-owner" || got.Row.CommitID != "gen-delta" || got.Row.BackendUID != "tb-owner" {
		t.Fatalf("owner row = %#v, want repo-owner at live generation gen-delta with uid tb-owner", got.Row)
	}
	if got.BucketExact || got.Row.LocatorHash != tfstate.StateKeyLocatorHash("s3", key.StateKey) {
		t.Fatalf("owner = %#v, want unresolved bucket with the key-scoped locator hash", got)
	}
}

func TestListTerraformBackendsByStateKeysRequiresStore(t *testing.T) {
	t.Parallel()

	if _, err := (TerraformDriftOverlay{}).ListTerraformBackendsByStateKeys(context.Background(), nil); err == nil {
		t.Fatal("ListTerraformBackendsByStateKeys() error = nil, want a missing-store error")
	}
}

// TestGroupDriftCanonicalRowsOrdersGroupsByRepoThenScope pins that the
// canonical groups come back in a deterministic (repo, scope) order whatever
// order the rows arrive in, so the owner list built from them and the
// ambiguity decision over it never depend on query row order (#12701).
func TestGroupDriftCanonicalRowsOrdersGroupsByRepoThenScope(t *testing.T) {
	t.Parallel()

	observed := time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)
	empty := []byte(`{"terraform_backends":[]}`)
	rows := []driftOverlayRow{
		{factID: "f-1", repoID: "repo-b", scopeID: "scope-a", generationID: "gen-1", observedAt: observed, contextPayload: empty},
		{factID: "f-2", repoID: "repo-a", scopeID: "scope-z", generationID: "gen-1", observedAt: observed, contextPayload: empty},
		{factID: "f-3", repoID: "repo-a", scopeID: "scope-b", generationID: "gen-1", observedAt: observed, contextPayload: empty},
	}

	groups, err := groupDriftCanonicalRows(rows, nil)
	if err != nil {
		t.Fatalf("groupDriftCanonicalRows() error = %v", err)
	}
	var got []string
	for _, group := range groups {
		got = append(got, group.repoID+"/"+group.scopeID)
	}
	want := []string{"repo-a/scope-b", "repo-a/scope-z", "repo-b/scope-a"}
	if !slices.Equal(got, want) {
		t.Fatalf("group order = %v, want %v", got, want)
	}
}
