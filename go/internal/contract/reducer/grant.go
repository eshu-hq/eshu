// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"strings"
	"time"
)

// GrantReason is the closed decision reason for a core-issued grant check:
// GrantReasonGranted for an allow, otherwise exactly one deny reason. The
// component registry aliases this type so producer and reducer grant decisions
// share one reason vocabulary.
type GrantReason string

// The closed set of grant-decision reasons shared by producer and reducer
// grants. The producer-only schema_not_covered reason lives with the producer
// grant classifier in go/internal/workflow/component.
const (
	// GrantReasonGranted marks an allow: a live grant covers the request.
	GrantReasonGranted GrantReason = "granted"
	// GrantReasonNoMatchingGrant marks a deny with no grant naming the
	// requested producer, version, and surface or kind.
	GrantReasonNoMatchingGrant GrantReason = "no_matching_grant"
	// GrantReasonRevoked marks a deny where every matching grant is revoked.
	GrantReasonRevoked GrantReason = "revoked"
	// GrantReasonExpired marks a deny where every unrevoked matching grant is
	// past its expiry.
	GrantReasonExpired GrantReason = "expired"
	// GrantReasonScopeMismatch marks a deny where a live grant exists but for
	// another scope.
	GrantReasonScopeMismatch GrantReason = "scope_mismatch"
	// GrantReasonDomainMismatch marks a reducer deny where a live grant names
	// the producer, version, surface, and name, but for a different reducer
	// domain.
	GrantReasonDomainMismatch GrantReason = "domain_mismatch"
	// GrantReasonGrantsUnreadable marks a fail-closed deny because the grant
	// set could not be read.
	GrantReasonGrantsUnreadable GrantReason = "grants_unreadable"
)

// ReducerSurface names the kind of graph surface a ReducerGrant authorizes. The
// set is closed and matches the three surfaces a reducer-sdk/v1alpha1 intent can
// touch.
type ReducerSurface string

// The closed set of reducer grant surfaces.
const (
	// ReducerSurfaceLabel authorizes a node label (node intents and edge
	// endpoints).
	ReducerSurfaceLabel ReducerSurface = "label"
	// ReducerSurfaceEdgeType authorizes a relationship type.
	ReducerSurfaceEdgeType ReducerSurface = "edge_type"
	// ReducerSurfaceFindingKind authorizes a finding kind.
	ReducerSurfaceFindingKind ReducerSurface = "finding_kind"
)

// Valid reports whether the surface is one of the closed set.
func (s ReducerSurface) Valid() bool {
	switch s {
	case ReducerSurfaceLabel, ReducerSurfaceEdgeType, ReducerSurfaceFindingKind:
		return true
	default:
		return false
	}
}

// ReducerGrant is the core-issued authorization for an out-of-process reducer
// plugin to write one core-owned graph surface. Delegation never transfers
// canonical ownership: the grant names who may write, which label, edge type,
// or finding kind, for which reducer domain, and for claims over which scope
// kind. Anything outside the grant fails closed at install, activation, and
// emission.
//
// Versions compare in normalized form (see NormalizeGrantVersion), so
// "v0.1.0" and "0.1.0" name the same grant.
type ReducerGrant struct {
	// ProducerID is the manifest metadata.id of the granted component.
	ProducerID string `json:"producer_id"`
	// Version pins the granted manifest metadata.version.
	Version string `json:"version"`
	// Surface is the kind of graph surface the grant covers.
	Surface ReducerSurface `json:"surface"`
	// Name is the label, edge type, or finding kind the grant covers.
	Name string `json:"name"`
	// Domain is the reducer domain the grant is valid for.
	Domain string `json:"domain"`
	// Scope is the claim scope kind the grant is valid for. Empty never
	// matches.
	Scope string `json:"scope"`
	// ExpiresAt bounds the grant lifetime. Zero means already expired.
	ExpiresAt time.Time `json:"expires_at"`
	// Revoked marks a withdrawn grant. Revoked grants never match. The key is
	// always present so live grants report an explicit false.
	Revoked bool `json:"revoked"`
}

// ReducerSurfaceQuery names one surface a reducer claim wants to write. It is
// the unit both the activation and emission gates ask the grants about.
type ReducerSurfaceQuery struct {
	ProducerID string
	Version    string
	Surface    ReducerSurface
	Name       string
	Domain     string
	// Scope is the claim's scope kind.
	Scope string
	// AnyDomainScope ignores Domain and Scope. Install and activation ask
	// "could this component ever write this surface"; only a claim knows its
	// domain and scope kind, so claim-time gates leave it false.
	AnyDomainScope bool
}

// NormalizeGrantVersion canonicalizes a grant version for identity comparison:
// surrounding whitespace is ignored and the v prefix is optional, so "v0.1.0"
// and "0.1.0" name the same grant. It matches the manifest metadata.version
// rule the component registry applies.
func NormalizeGrantVersion(version string) string {
	trimmed := strings.TrimSpace(version)
	if strings.HasPrefix(trimmed, "v") {
		return trimmed
	}
	return "v" + trimmed
}

// SameKey reports whether two grants share the storage key: producer,
// normalized version, surface, name, domain, and scope. Expiry and revocation
// are not part of the key, so re-issuing a grant replaces the stored one.
func (g ReducerGrant) SameKey(other ReducerGrant) bool {
	return g.ProducerID == other.ProducerID &&
		NormalizeGrantVersion(g.Version) == NormalizeGrantVersion(other.Version) &&
		g.Surface == other.Surface &&
		g.Name == other.Name &&
		g.Domain == other.Domain &&
		g.Scope == other.Scope
}

// AuthorizesReducerSurface reports whether the grants authorize the query at
// now: a live grant naming the producer, version, surface, name, domain, and
// claim scope kind, neither revoked nor expired. Anything else fails closed.
func AuthorizesReducerSurface(grants []ReducerGrant, query ReducerSurfaceQuery, now time.Time) bool {
	return ClassifyReducerSurface(grants, query, now) == GrantReasonGranted
}

// ClassifyReducerSurface returns GrantReasonGranted when a live grant covers the
// query, else the single deny reason naming the furthest gate a matching grant
// cleared: no grant for the producer, version, surface, and name; every match
// revoked; every unrevoked match expired; a live match for another domain; or a
// live match for another scope kind. Empty scopes never match.
func ClassifyReducerSurface(grants []ReducerGrant, query ReducerSurfaceQuery, now time.Time) GrantReason {
	version := NormalizeGrantVersion(query.Version)
	var matched, unrevoked, live, inDomain bool
	for _, grant := range grants {
		if grant.ProducerID != query.ProducerID ||
			NormalizeGrantVersion(grant.Version) != version ||
			grant.Surface != query.Surface ||
			grant.Name != query.Name {
			continue
		}
		matched = true
		if grant.Revoked {
			continue
		}
		unrevoked = true
		if !now.Before(grant.ExpiresAt) {
			continue
		}
		live = true
		if query.AnyDomainScope {
			return GrantReasonGranted
		}
		if grant.Domain != query.Domain {
			continue
		}
		inDomain = true
		if strings.TrimSpace(grant.Scope) != "" && grant.Scope == query.Scope {
			return GrantReasonGranted
		}
	}
	switch {
	case !matched:
		return GrantReasonNoMatchingGrant
	case !unrevoked:
		return GrantReasonRevoked
	case !live:
		return GrantReasonExpired
	case !inDomain:
		return GrantReasonDomainMismatch
	default:
		return GrantReasonScopeMismatch
	}
}
