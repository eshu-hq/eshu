// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraform

import (
	"context"
	"reflect"
	"strings"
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

type stubBackendOwnershipResolver struct {
	answers map[string]struct {
		repoID     string
		backendUID string
		outcome    canonical.TerraformStateOwnershipOutcome
	}
}

func (s *stubBackendOwnershipResolver) ResolveOwningRepoID(
	_ context.Context, backendKind, locatorHash string,
) (string, canonical.TerraformStateOwnershipOutcome) {
	ans := s.answers[backendKind+":"+locatorHash]
	return ans.repoID, ans.outcome
}

func (s *stubBackendOwnershipResolver) ResolveOwningBackend(
	_ context.Context, backendKind, locatorHash string,
) (string, string, canonical.TerraformStateOwnershipOutcome) {
	ans := s.answers[backendKind+":"+locatorHash]
	return ans.repoID, ans.backendUID, ans.outcome
}

func TestResolveTerraformStateBackendOwnershipAndMatchTarget(t *testing.T) {
	t.Parallel()

	resolver := &stubBackendOwnershipResolver{
		answers: map[string]struct {
			repoID     string
			backendUID string
			outcome    canonical.TerraformStateOwnershipOutcome
		}{
			"s3:unique-hash": {
				repoID:     "repo-mono",
				backendUID: "backend-uid-1",
				outcome:    canonical.TerraformStateOwnershipResolved,
			},
			"s3:dup-block-hash": {
				repoID:     "repo-mono",
				backendUID: "",
				outcome:    canonical.TerraformStateOwnershipResolved,
			},
		},
	}

	resolved := ResolveTerraformStateOwnership(context.Background(), []canonical.TerraformStateResourceRow{
		{UID: "u1", BackendKind: "s3", ScopeLocatorHash: "unique-hash"},
		{UID: "u2", BackendKind: "s3", ScopeLocatorHash: "dup-block-hash"},
	}, resolver)
	if resolved[0].OwningRepoID != "repo-mono" || resolved[0].OwningBackendUID != "backend-uid-1" {
		t.Fatalf("unique row = %+v, want repo-mono + backend-uid-1", resolved[0])
	}
	if resolved[1].OwningRepoID != "repo-mono" || resolved[1].OwningBackendUID != "" {
		t.Fatalf("duplicate block row = %+v, want repo-mono + blank backend UID", resolved[1])
	}

	if addr, method, ok := ResolveTerraformStateMatchTarget("aws_s3_bucket.logs"); !ok || addr != "aws_s3_bucket.logs" || method != ResolutionMethodExactAddress {
		t.Fatalf("root match = (%q, %q, %v), want (aws_s3_bucket.logs, %q, true)", addr, method, ok, ResolutionMethodExactAddress)
	}
	if addr, method, ok := ResolveTerraformStateMatchTarget(`module.net["prod"].aws_subnet.priv[key:a]`); !ok || addr != "aws_subnet.priv" || method != ResolutionMethodResolvedModuleAddress {
		t.Fatalf("module match = (%q, %q, %v), want (aws_subnet.priv, %q, true)", addr, method, ok, ResolutionMethodResolvedModuleAddress)
	}
	if addr, method, ok := ResolveTerraformStateMatchTarget("module..aws_subnet.priv"); ok || addr != "" || method != "" {
		t.Fatalf("malformed address = (%q, %q, %v), want empty/false", addr, method, ok)
	}
	if !strings.Contains(TerraformStateTracksStateEdgeRetractCypher, "WHERE s.uid IN $uids\nCALL {") {
		t.Fatalf("retract template missing anchored CALL subquery:\n%s", TerraformStateTracksStateEdgeRetractCypher)
	}
}
