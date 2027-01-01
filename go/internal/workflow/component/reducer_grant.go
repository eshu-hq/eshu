// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import (
	"strings"
	"time"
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

// GrantReasonDomainMismatch marks a reducer deny where a live grant names the
// producer, version, surface, and name, but for a different reducer domain.
const GrantReasonDomainMismatch GrantReason = "domain_mismatch"

// ReducerGrant is the core-issued authorization for an out-of-process reducer
// plugin to write one core-owned graph surface. Delegation never transfers
// canonical ownership: the grant names who may write, which label, edge type,
// or finding kind, for which reducer domain, and for claims over which scope
// kind. Anything outside the grant fails closed at install, activation, and
// emission.
//
// Versions compare in normalized form (see NormalizeGrantVersion), exactly like
// ProducerGrant, so "v0.1.0" and "0.1.0" name the same grant.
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

// sameGrant reports whether two grants share the storage key: producer,
// normalized version, surface, name, domain, and scope.
func (g ReducerGrant) sameGrant(other ReducerGrant) bool {
	return g.ProducerID == other.ProducerID &&
		normalizeSemver(g.Version) == normalizeSemver(other.Version) &&
		g.Surface == other.Surface &&
		g.Name == other.Name &&
		g.Domain == other.Domain &&
		g.Scope == other.Scope
}

func (g ReducerGrant) validate() error {
	for field, value := range map[string]string{
		"producer_id": g.ProducerID,
		"version":     g.Version,
		"name":        g.Name,
		"domain":      g.Domain,
		"scope":       g.Scope,
	} {
		if strings.TrimSpace(value) == "" {
			return Errorf(ErrorCodeInvalidInput, "reducer grant %s is required", field)
		}
	}
	if !g.Surface.Valid() {
		return Errorf(ErrorCodeInvalidInput, "reducer grant surface %q is not one of label, edge_type, finding_kind", g.Surface)
	}
	return nil
}

// RecordReducerGrant persists a reducer grant in the registry home. Re-issuing
// the same producer, version, surface, name, domain, and scope replaces the
// stored grant so rotation and revocation converge on one record per key. A
// malformed grant is rejected before any write.
func (r Registry) RecordReducerGrant(grant ReducerGrant) error {
	if err := grant.validate(); err != nil {
		return err
	}
	state, err := r.load()
	if err != nil {
		return err
	}
	replaced := false
	for i, existing := range state.ReducerGrants {
		if existing.sameGrant(grant) {
			state.ReducerGrants[i] = grant
			replaced = true
		}
	}
	if !replaced {
		state.ReducerGrants = append(state.ReducerGrants, grant)
	}
	return r.save(state)
}

// RevokeReducerGrant marks the stored grant revoked so subsequent emissions fail
// closed. It reports grant_not_found when no matching grant exists so rollback
// automation cannot mistake a typo for a completed revocation.
func (r Registry) RevokeReducerGrant(producerID, version string, surface ReducerSurface, name, domain, scope string) error {
	state, err := r.load()
	if err != nil {
		return err
	}
	key := ReducerGrant{
		ProducerID: producerID, Version: version, Surface: surface, Name: name, Domain: domain, Scope: scope,
	}
	revoked := false
	for i, existing := range state.ReducerGrants {
		if existing.sameGrant(key) {
			state.ReducerGrants[i].Revoked = true
			revoked = true
		}
	}
	if !revoked {
		return NewError(ErrorCodeGrantNotFound, "no reducer grant for revocation")
	}
	return r.save(state)
}

// ReducerGrants returns the registry's durable reducer authorizations. A missing
// registry file means no grants. A corrupt or unreadable registry returns an
// error that callers must treat as a denial of every core-owned surface rather
// than as an empty grant set.
func (r Registry) ReducerGrants() ([]ReducerGrant, error) {
	state, err := r.load()
	if err != nil {
		return nil, err
	}
	return append([]ReducerGrant(nil), state.ReducerGrants...), nil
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
	version := normalizeSemver(query.Version)
	var matched, unrevoked, live, inDomain bool
	for _, grant := range grants {
		if grant.ProducerID != query.ProducerID ||
			normalizeSemver(grant.Version) != version ||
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
