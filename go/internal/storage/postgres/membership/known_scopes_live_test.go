// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package membershipstore_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #7625 disposable PostgreSQL 18 proof of the github_org host filter on KnownScopes: with host github.com only the org's github.com scopes are known (HTTPS and normalized SSH remotes), and gitlab.com, GitHub Enterprise, and remote-less scopes drop out; with an empty host the read keeps the slug-only org partition. Enrolled in the live-postgres-readiness runner; 1.58-1.61s of test time on postgres:18.6 on 2026-10-08; wall time is logged, not gated
//eshu:readiness:env ESHU_GENERATION_RETENTION_PROOF_DISPOSABLE ESHU_GENERATION_RETENTION_PROOF_DSN

import (
	"slices"
	"testing"

	repositoryidentity "github.com/eshu-hq/eshu/go/internal/contract/repo/identity"
	repomembership "github.com/eshu-hq/eshu/go/internal/scope/membership"
)

// TestKnownScopesHostFilterLive proves the github_org host filter against
// real Postgres: with host github.com only github.com scopes of the org are
// known, whether their remote was HTTPS or SSH (both stored normalized), and
// gitlab.com, GitHub Enterprise, and remote-less scopes drop out. With no host
// (explicit selectors) the read keeps the slug-only org partition.
//
// Runs in the live-postgres-readiness runner; see TestObservationStoreLive.
func TestKnownScopesHostFilterLive(t *testing.T) {
	ctx, sqlDB, store := openLiveStore(t)

	seedScopeRemote(ctx, t, sqlDB, "scope:gh-https", "repository", "git", "acme/a", "https://github.com/acme/a")
	seedScopeRemote(ctx, t, sqlDB, "scope:gh-ssh", "repository", "git", "acme/b",
		repositoryidentity.NormalizeRemoteURL("git@github.com:Acme/b.git"))
	seedScopeRemote(ctx, t, sqlDB, "scope:gitlab", "repository", "git", "acme/x", "https://gitlab.com/acme/x")
	seedScopeRemote(ctx, t, sqlDB, "scope:ghe", "repository", "git", "acme/y", "https://ghe.corp/acme/y")
	seedScopeRemote(ctx, t, sqlDB, "scope:no-remote", "repository", "git", "acme/z", "")

	for _, tc := range []struct {
		host string
		want []string
	}{
		{host: "github.com", want: []string{"scope:gh-https", "scope:gh-ssh"}},
		{host: "", want: []string{"scope:gh-https", "scope:gh-ssh", "scope:ghe", "scope:gitlab", "scope:no-remote"}},
	} {
		known, err := store.KnownScopes(ctx, repomembership.Partition{Owner: "acme", Host: tc.host})
		if err != nil {
			t.Fatalf("KnownScopes(acme, %q) error = %v", tc.host, err)
		}
		var got []string
		for _, scope := range known {
			got = append(got, scope.ScopeID)
		}
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Fatalf("KnownScopes(acme, %q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}
