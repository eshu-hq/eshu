// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraform

import (
	"context"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

type stubTerraformStateOwnershipResolver struct {
	calls   []struct{ kind, hash string }
	answers map[string]struct {
		repoID  string
		outcome canonical.TerraformStateOwnershipOutcome
	}
}

func (s *stubTerraformStateOwnershipResolver) ResolveOwningRepoID(
	_ context.Context,
	backendKind string,
	locatorHash string,
) (string, canonical.TerraformStateOwnershipOutcome) {
	s.calls = append(s.calls, struct{ kind, hash string }{kind: backendKind, hash: locatorHash})
	ans := s.answers[backendKind+":"+locatorHash]
	return ans.repoID, ans.outcome
}

func TestResolveTerraformStateOwnershipUsesScopeLocatorHash(t *testing.T) {
	t.Parallel()

	resolver := &stubTerraformStateOwnershipResolver{
		answers: map[string]struct {
			repoID  string
			outcome canonical.TerraformStateOwnershipOutcome
		}{
			"s3:scope-hash-v0": {
				repoID:  "repo-infra",
				outcome: canonical.TerraformStateOwnershipResolved,
			},
			"s3:fallback-hash": {
				repoID:  "repo-legacy",
				outcome: canonical.TerraformStateOwnershipResolved,
			},
		},
	}

	rows := []canonical.TerraformStateResourceRow{
		{
			UID:              "uid-1",
			BackendKind:      "s3",
			ScopeLocatorHash: "scope-hash-v0",
			LocatorHash:      "versioned-hash-v1",
		},
		{
			UID:              "uid-2",
			BackendKind:      "s3",
			ScopeLocatorHash: "scope-hash-v0",
			LocatorHash:      "versioned-hash-v2",
		},
		{
			UID:              "uid-3",
			BackendKind:      "s3",
			ScopeLocatorHash: "",
			LocatorHash:      "fallback-hash",
		},
	}

	resolved := ResolveTerraformStateOwnership(context.Background(), rows, resolver)
	wantCalls := []struct{ kind, hash string }{
		{kind: "s3", hash: "scope-hash-v0"},
		{kind: "s3", hash: "fallback-hash"},
	}
	if !reflect.DeepEqual(resolver.calls, wantCalls) {
		t.Fatalf("resolver calls = %+v, want %+v", resolver.calls, wantCalls)
	}
	if resolved[0].OwningRepoID != "repo-infra" || resolved[1].OwningRepoID != "repo-infra" {
		t.Fatalf("resolved ScopeLocatorHash rows = (%q, %q), want repo-infra", resolved[0].OwningRepoID, resolved[1].OwningRepoID)
	}
	if resolved[2].OwningRepoID != "repo-legacy" {
		t.Fatalf("fallback LocatorHash row OwningRepoID = %q, want repo-legacy", resolved[2].OwningRepoID)
	}
}
