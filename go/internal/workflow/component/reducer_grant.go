// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package component

import (
	"strings"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
)

// ReducerSurface names the kind of graph surface a ReducerGrant authorizes. The
// type and the grant classifier are defined by the Layer 0 reducer contract so
// go/internal/reducer/extensionhost can evaluate grants without importing
// workflow state; this package owns only their durable registry persistence.
type ReducerSurface = reducercontract.ReducerSurface

// The closed set of reducer grant surfaces.
const (
	// ReducerSurfaceLabel authorizes a node label (node intents and edge
	// endpoints).
	ReducerSurfaceLabel = reducercontract.ReducerSurfaceLabel
	// ReducerSurfaceEdgeType authorizes a relationship type.
	ReducerSurfaceEdgeType = reducercontract.ReducerSurfaceEdgeType
	// ReducerSurfaceFindingKind authorizes a finding kind.
	ReducerSurfaceFindingKind = reducercontract.ReducerSurfaceFindingKind
)

// ReducerGrant is the core-issued authorization for an out-of-process reducer
// plugin to write one core-owned graph surface. See the contract type for the
// field semantics; the registry persists it in reducer_grants.
type ReducerGrant = reducercontract.ReducerGrant

// ReducerSurfaceQuery names one surface a reducer claim wants to write.
type ReducerSurfaceQuery = reducercontract.ReducerSurfaceQuery

// AuthorizesReducerSurface reports whether the grants authorize the query at
// now. It forwards to the Layer 0 contract classifier.
func AuthorizesReducerSurface(grants []ReducerGrant, query ReducerSurfaceQuery, now time.Time) bool {
	return reducercontract.AuthorizesReducerSurface(grants, query, now)
}

// ClassifyReducerSurface returns GrantReasonGranted when a live grant covers the
// query, else the single deny reason. It forwards to the Layer 0 contract
// classifier.
func ClassifyReducerSurface(grants []ReducerGrant, query ReducerSurfaceQuery, now time.Time) GrantReason {
	return reducercontract.ClassifyReducerSurface(grants, query, now)
}

// validateReducerGrant rejects a grant with a blank identity field or a
// surface outside the closed set.
func validateReducerGrant(g ReducerGrant) error {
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
	if err := validateReducerGrant(grant); err != nil {
		return err
	}
	state, err := r.load()
	if err != nil {
		return err
	}
	replaced := false
	for i, existing := range state.ReducerGrants {
		if existing.SameKey(grant) {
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
		if existing.SameKey(key) {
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
