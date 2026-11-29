// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/scopedtoken"
)

// TestWriteGrantedTokenRegistryResolvesThroughTheProductLoader proves the registry the seed
// writes is one the API processes accept (#11801): the product loader reads it, the granted
// key resolves to a scoped caller holding the coverage repository, and that caller routes a
// findings call to supports_grant. Any other key stays unrecognized, so the file grants nothing
// beyond the one key.
func TestWriteGrantedTokenRegistryResolvesThroughTheProductLoader(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "scoped-tokens.json")
	const key = "granted-token-test-key"
	if err := WriteGrantedTokenRegistry(path, key); err != nil {
		t.Fatalf("WriteGrantedTokenRegistry: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), key) {
		t.Fatal("the registry stores the raw key; it must hold only the SHA-256")
	}
	registry, err := scopedtoken.LoadRegistryFromFile(path)
	if err != nil {
		t.Fatalf("LoadRegistryFromFile rejected the seeded registry: %v", err)
	}
	authCtx, ok, err := registry.ResolveScopedToken(context.Background(), key)
	if err != nil || !ok {
		t.Fatalf("ResolveScopedToken(granted key) = ok %v err %v, want resolved", ok, err)
	}
	if authCtx.Mode != auth.AuthModeScoped || authCtx.AllScopes {
		t.Fatalf("granted caller mode %q all_scopes %v, want a scoped caller without all scopes", authCtx.Mode, authCtx.AllScopes)
	}
	access := querycontract.RepositoryAccessFilterFromContext(auth.ContextWithAuthContext(context.Background(), authCtx))
	if !access.Scoped() || !slices.Equal(access.AllowedRepositoryIDs, []string{coverageGrantedRepositoryID}) {
		t.Fatalf("granted caller access = %+v, want scoped to %s", access, coverageGrantedRepositoryID)
	}
	if got := impact.RouteForCall(true, access.Scoped(), "", impact.ProfileComprehensive); got != impact.RouteSupportsGrant {
		t.Fatalf("granted caller routes a findings call to %q, want supports_grant", got)
	}
	if _, ok, _ := registry.ResolveScopedToken(context.Background(), "some-other-key"); ok {
		t.Fatal("an unrelated key resolved through the seeded registry")
	}
}

// TestGrantedCoverageRepositoryHoldsTheCoverageGroup pins the grant to seed group 0, the group
// every coverage request names, so the granted read is not an empty page.
func TestGrantedCoverageRepositoryHoldsTheCoverageGroup(t *testing.T) {
	t.Parallel()

	if got := winnersFindingPayload(0, 0)["repository_id"]; got != coverageGrantedRepositoryID {
		t.Fatalf("seed group 0 repository_id = %v, want the granted %s", got, coverageGrantedRepositoryID)
	}
}

// TestWriteGrantedTokenRegistryRefusesAnEmptyKey keeps the seed from writing a registry that
// grants nothing while the sweep reports the granted label as reachable.
func TestWriteGrantedTokenRegistryRefusesAnEmptyKey(t *testing.T) {
	t.Parallel()

	if err := WriteGrantedTokenRegistry(filepath.Join(t.TempDir(), "r.json"), "  "); err == nil {
		t.Fatal("an empty granted key was accepted")
	}
}

// TestValidateRunOptionsNeedsAGrantedKeyForTheRegistry refuses a registry with no key to grant.
func TestValidateRunOptionsNeedsAGrantedKeyForTheRegistry(t *testing.T) {
	t.Parallel()

	opts := runOptions{postgresDSN: "postgres://x", winnersFactCount: 1, coverage: coverageSettings{scopedTokensFile: "/x.json"}}
	if err := validateRunOptions(opts); err == nil || !strings.Contains(err.Error(), "-granted-api-key") {
		t.Fatalf("validateRunOptions = %v, want the missing granted key named", err)
	}
}

// TestValidateRunOptionsRefusesAScopedTokensFileWithSkipSeed fails loudly instead of ignoring
// the flag: the registry is written by the seed, so a run that skips the seed would sweep with
// no granted caller and the supports_grant label would read as unreachable.
func TestValidateRunOptionsRefusesAScopedTokensFileWithSkipSeed(t *testing.T) {
	t.Parallel()

	opts := runOptions{postgresDSN: "postgres://x", skipSeed: true, coverage: coverageSettings{scopedTokensFile: "/x.json", grantedAPIKey: "k"}}
	if err := validateRunOptions(opts); err == nil || !strings.Contains(err.Error(), "-scoped-tokens-file") || !strings.Contains(err.Error(), "-skip-seed") {
		t.Fatalf("validateRunOptions = %v, want -scoped-tokens-file and -skip-seed named", err)
	}
	opts.skipSeed = false
	opts.winnersFactCount = 1
	if err := validateRunOptions(opts); err != nil && strings.Contains(err.Error(), "-scoped-tokens-file") {
		t.Fatalf("a seeding run with a scoped tokens file was refused: %v", err)
	}
}
