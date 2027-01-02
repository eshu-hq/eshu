// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"testing"
	"time"
)

func liveReducerGrant() ReducerGrant {
	return ReducerGrant{
		ProducerID: "dev.example.reducer.pick",
		Version:    "0.1.0",
		Surface:    ReducerSurfaceLabel,
		Name:       "Workload",
		Domain:     "example_domain",
		Scope:      "repository",
		ExpiresAt:  time.Now().Add(time.Hour).UTC(),
	}
}

func queryFor(g ReducerGrant) ReducerSurfaceQuery {
	return ReducerSurfaceQuery{
		ProducerID: g.ProducerID,
		Version:    g.Version,
		Surface:    g.Surface,
		Name:       g.Name,
		Domain:     g.Domain,
		Scope:      g.Scope,
	}
}

// TestGrantReasonWireValuesArePinned pins the closed decision-reason strings.
// They are persisted in telemetry labels and operator-facing decisions, so a
// rename is a contract change.
func TestGrantReasonWireValuesArePinned(t *testing.T) {
	t.Parallel()

	want := map[GrantReason]string{
		GrantReasonGranted:          "granted",
		GrantReasonNoMatchingGrant:  "no_matching_grant",
		GrantReasonRevoked:          "revoked",
		GrantReasonExpired:          "expired",
		GrantReasonScopeMismatch:    "scope_mismatch",
		GrantReasonDomainMismatch:   "domain_mismatch",
		GrantReasonGrantsUnreadable: "grants_unreadable",
	}
	for reason, text := range want {
		if string(reason) != text {
			t.Errorf("GrantReason %q = %q, want %q", reason, string(reason), text)
		}
	}
}

func TestReducerSurfaceValidIsClosed(t *testing.T) {
	t.Parallel()

	for _, s := range []ReducerSurface{ReducerSurfaceLabel, ReducerSurfaceEdgeType, ReducerSurfaceFindingKind} {
		if !s.Valid() {
			t.Errorf("surface %q must be valid", s)
		}
	}
	for _, s := range []ReducerSurface{"", "Label", "node", "edge"} {
		if s.Valid() {
			t.Errorf("surface %q must be invalid", s)
		}
	}
}

func TestReducerGrantSameKeyNormalizesVersionOnly(t *testing.T) {
	t.Parallel()

	base := liveReducerGrant()
	twin := base
	twin.Version = "v0.1.0"
	twin.ExpiresAt = base.ExpiresAt.Add(time.Hour)
	twin.Revoked = true
	if !base.SameKey(twin) {
		t.Fatal("v-prefixed version, expiry, and revoked state must not change the storage key")
	}
	for name, mutate := range map[string]func(*ReducerGrant){
		"producer": func(g *ReducerGrant) { g.ProducerID = "dev.example.other" },
		"version":  func(g *ReducerGrant) { g.Version = "0.2.0" },
		"surface":  func(g *ReducerGrant) { g.Surface = ReducerSurfaceEdgeType },
		"name":     func(g *ReducerGrant) { g.Name = "Other" },
		"domain":   func(g *ReducerGrant) { g.Domain = "other_domain" },
		"scope":    func(g *ReducerGrant) { g.Scope = "account" },
	} {
		other := base
		mutate(&other)
		if base.SameKey(other) {
			t.Errorf("a different %s must change the storage key", name)
		}
	}
}

func TestNormalizeGrantVersion(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]string{"0.1.0": "v0.1.0", "v0.1.0": "v0.1.0", "  0.1.0 ": "v0.1.0", " v0.1.0\t": "v0.1.0"} {
		if got := NormalizeGrantVersion(in); got != want {
			t.Errorf("NormalizeGrantVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestClassifyReducerSurfaceGrantsALiveMatchingGrant(t *testing.T) {
	t.Parallel()

	grant := liveReducerGrant()
	now := time.Now()
	if got := ClassifyReducerSurface([]ReducerGrant{grant}, queryFor(grant), now); got != GrantReasonGranted {
		t.Fatalf("ClassifyReducerSurface() = %q, want granted", got)
	}
	if !AuthorizesReducerSurface([]ReducerGrant{grant}, queryFor(grant), now) {
		t.Fatal("AuthorizesReducerSurface() = false, want true")
	}
}

func TestClassifyReducerSurfaceVersionSpellingsShareIdentity(t *testing.T) {
	t.Parallel()

	grant := liveReducerGrant()
	grant.Version = "v0.1.0"
	query := queryFor(grant)
	query.Version = "0.1.0"
	if got := ClassifyReducerSurface([]ReducerGrant{grant}, query, time.Now()); got != GrantReasonGranted {
		t.Fatalf("v-prefixed grant vs bare query = %q, want granted", got)
	}
}

// TestClassifyReducerSurfaceDeniesEveryMismatch proves each grant field is
// load-bearing: one deviation from a live matching grant denies with a single
// closed reason, and nothing grants by default.
func TestClassifyReducerSurfaceDeniesEveryMismatch(t *testing.T) {
	t.Parallel()

	now := time.Now()
	cases := []struct {
		name   string
		grant  func(*ReducerGrant)
		query  func(*ReducerSurfaceQuery)
		reason GrantReason
	}{
		{name: "no grants at all", grant: func(g *ReducerGrant) { g.Name = "Other" }, reason: GrantReasonNoMatchingGrant},
		{name: "different producer", grant: func(g *ReducerGrant) { g.ProducerID = "dev.example.other" }, reason: GrantReasonNoMatchingGrant},
		{name: "different version", grant: func(g *ReducerGrant) { g.Version = "0.2.0" }, reason: GrantReasonNoMatchingGrant},
		{name: "different surface", grant: func(g *ReducerGrant) { g.Surface = ReducerSurfaceEdgeType }, reason: GrantReasonNoMatchingGrant},
		{name: "revoked", grant: func(g *ReducerGrant) { g.Revoked = true }, reason: GrantReasonRevoked},
		{name: "expired", grant: func(g *ReducerGrant) { g.ExpiresAt = now.Add(-time.Second) }, reason: GrantReasonExpired},
		{name: "zero expiry", grant: func(g *ReducerGrant) { g.ExpiresAt = time.Time{} }, reason: GrantReasonExpired},
		{name: "expires exactly now", grant: func(g *ReducerGrant) { g.ExpiresAt = now }, reason: GrantReasonExpired},
		{name: "wrong domain", grant: func(g *ReducerGrant) { g.Domain = "other_domain" }, reason: GrantReasonDomainMismatch},
		{name: "wrong scope", grant: func(g *ReducerGrant) { g.Scope = "account" }, reason: GrantReasonScopeMismatch},
		{name: "empty scope never matches", grant: func(g *ReducerGrant) { g.Scope = "" }, query: func(q *ReducerSurfaceQuery) { q.Scope = "" }, reason: GrantReasonScopeMismatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			grant := liveReducerGrant()
			query := queryFor(grant)
			tc.grant(&grant)
			if tc.query != nil {
				tc.query(&query)
			}
			got := ClassifyReducerSurface([]ReducerGrant{grant}, query, now)
			if got != tc.reason {
				t.Fatalf("ClassifyReducerSurface() = %q, want %q", got, tc.reason)
			}
			if AuthorizesReducerSurface([]ReducerGrant{grant}, query, now) {
				t.Fatal("AuthorizesReducerSurface() = true, want false")
			}
		})
	}
	if got := ClassifyReducerSurface(nil, queryFor(liveReducerGrant()), now); got != GrantReasonNoMatchingGrant {
		t.Fatalf("nil grants = %q, want no_matching_grant", got)
	}
}

// TestClassifyReducerSurfaceAnyDomainScopeIgnoresDomainAndScopeOnly proves the
// install-time query ignores domain and scope but keeps every other gate: a
// revoked or expired grant still denies, and a live one for another domain
// satisfies it.
func TestClassifyReducerSurfaceAnyDomainScopeIgnoresDomainAndScopeOnly(t *testing.T) {
	t.Parallel()

	now := time.Now()
	grant := liveReducerGrant()
	grant.Domain = "some_other_domain"
	grant.Scope = "account"
	query := queryFor(liveReducerGrant())
	query.AnyDomainScope = true
	if got := ClassifyReducerSurface([]ReducerGrant{grant}, query, now); got != GrantReasonGranted {
		t.Fatalf("live grant for another domain/scope = %q, want granted", got)
	}
	grant.Revoked = true
	if got := ClassifyReducerSurface([]ReducerGrant{grant}, query, now); got != GrantReasonRevoked {
		t.Fatalf("revoked grant = %q, want revoked", got)
	}
	grant.Revoked = false
	grant.ExpiresAt = now.Add(-time.Minute)
	if got := ClassifyReducerSurface([]ReducerGrant{grant}, query, now); got != GrantReasonExpired {
		t.Fatalf("expired grant = %q, want expired", got)
	}
	grant.ExpiresAt = now.Add(time.Hour)
	grant.Name = "Other"
	if got := ClassifyReducerSurface([]ReducerGrant{grant}, query, now); got != GrantReasonNoMatchingGrant {
		t.Fatalf("grant for another name = %q, want no_matching_grant", got)
	}
}

func TestClassifyReducerSurfaceAnyLiveGrantWinsOverRevokedTwin(t *testing.T) {
	t.Parallel()

	live := liveReducerGrant()
	revoked := liveReducerGrant()
	revoked.Revoked = true
	if got := ClassifyReducerSurface([]ReducerGrant{revoked, live}, queryFor(live), time.Now()); got != GrantReasonGranted {
		t.Fatalf("revoked twin beside a live grant = %q, want granted", got)
	}
}
