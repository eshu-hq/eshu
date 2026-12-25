// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package bootstrapauth

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"
)

// DefaultRefreshBatchSize bounds how many stale OIDC sessions one refresh pass
// processes so the worker never performs an unbounded table scan.
const DefaultRefreshBatchSize = 200

// DefaultRefreshWindow is the bounded staleness window applied to a session's
// external provider proof when active-session refresh re-confirms authorization.
const DefaultRefreshWindow = 15 * time.Minute

// GrantQuery asks the Eshu-owned group-to-role mapping store for concrete grants.
type GrantQuery struct {
	ProviderConfigID string
	TenantID         string
	WorkspaceID      string
	GroupHashes      []string
	RoleIDs          []string
	AsOf             time.Time
}

// GrantResolution is the Eshu-owned role and concrete grant result.
type GrantResolution struct {
	RoleIDs                      []string
	PolicyRevisionHash           string
	AllScopes                    bool
	PermissionCatalogEnforced    bool
	AllowedScopeIDs              []string
	AllowedRepositoryIDs         []string
	AllowedPermissionFeatures    []string
	AllowedPermissionDataClasses []string
}

// StaleSession is the hash-only projection of one OIDC-backed browser session
// whose external provider proof has reached its bounded staleness window.
type StaleSession struct {
	SessionHash              string
	ExternalProviderConfigID string
	ExternalSubjectIDHash    string
	TenantID                 string
	WorkspaceID              string
	PolicyRevisionHash       string
	ExternalGroupHashes      []string
	RoleIDs                  []string
	AllScopes                bool
	AllowedScopeIDs          []string
	AllowedRepositoryIDs     []string
	ExternalAuthValidatedAt  time.Time
	ExternalAuthStaleAfter   time.Time
}

// SessionAuthProofUpdate is the new hash-only authorization snapshot and bounded
// proof window written back to one session when refresh re-confirms it.
type SessionAuthProofUpdate struct {
	SessionHash                  string
	ExternalAuthValidatedAt      time.Time
	ExternalAuthStaleAfter       time.Time
	PolicyRevisionHash           string
	ExternalGroupHashes          []string
	RoleIDs                      []string
	AllScopes                    bool
	AllowedScopeIDs              []string
	AllowedRepositoryIDs         []string
	AllowedPermissionFeatures    []string
	AllowedPermissionDataClasses []string
	UpdatedAt                    time.Time
}

// SessionRefreshStore is the bounded read/write surface the refresher needs over
// OIDC-backed browser sessions. Implementations must keep RevokeSession and
// UpdateSessionAuthProof idempotent under concurrent and duplicate delivery.
type SessionRefreshStore interface {
	ListStaleSessions(ctx context.Context, asOf time.Time, limit int) ([]StaleSession, error)
	RevokeSession(ctx context.Context, sessionHash string, revokedAt time.Time) error
	UpdateSessionAuthProof(ctx context.Context, update SessionAuthProofUpdate) error
}

// RoleGrantResolver re-resolves whether a session's stored external group
// hashes still map to concrete grants under current policy.
type RoleGrantResolver interface {
	ResolveGroupGrants(ctx context.Context, query GrantQuery) (GrantResolution, bool, error)
}

// ExternalSubjectLookup reports whether the hashed external subject is still an
// active, non-disabled, non-tombstoned identity for the provider config.
type ExternalSubjectLookup interface {
	ExternalSubjectActive(ctx context.Context, providerConfigID string, subjectIDHash string) (bool, error)
}

// RefreshConfig configures one bounded active-session refresh.
type RefreshConfig struct {
	BatchSize     int
	Window        time.Duration
	SubjectLookup ExternalSubjectLookup
}

// RefreshOutcome reports per-pass counts for telemetry and operator visibility.
type RefreshOutcome struct {
	Scanned             int
	Refreshed           int
	Revoked             int
	ProviderUnavailable int
}

// Refresher performs bounded active-session revocation refresh for OIDC-backed
// browser sessions.
type Refresher struct {
	store     SessionRefreshStore
	resolver  RoleGrantResolver
	lookup    ExternalSubjectLookup
	batchSize int
	window    time.Duration
	now       func() time.Time
}

// RefreshOption customizes Refresher behavior for tests and wiring.
type RefreshOption func(*Refresher)

// WithRefreshNow overrides the clock used for proof timestamps.
func WithRefreshNow(now func() time.Time) RefreshOption {
	return func(r *Refresher) {
		if now != nil {
			r.now = now
		}
	}
}

// NewRefresher constructs a bounded OIDC session revocation refresher.
func NewRefresher(
	store SessionRefreshStore,
	resolver RoleGrantResolver,
	config RefreshConfig,
	options ...RefreshOption,
) *Refresher {
	batchSize := config.BatchSize
	if batchSize <= 0 {
		batchSize = DefaultRefreshBatchSize
	}
	window := config.Window
	if window <= 0 {
		window = DefaultRefreshWindow
	}
	refresher := &Refresher{
		store:     store,
		resolver:  resolver,
		lookup:    config.SubjectLookup,
		batchSize: batchSize,
		window:    window,
		now:       func() time.Time { return time.Now().UTC() },
	}
	for _, option := range options {
		option(refresher)
	}
	return refresher
}

// RefreshOnce runs one bounded refresh pass and returns its outcome counts.
func (r *Refresher) RefreshOnce(ctx context.Context) (RefreshOutcome, error) {
	if r == nil || r.store == nil || r.resolver == nil {
		return RefreshOutcome{}, errors.New("oidc session refresher is not configured")
	}
	now := r.now().UTC()
	sessions, err := r.store.ListStaleSessions(ctx, now, r.batchSize)
	if err != nil {
		return RefreshOutcome{}, fmt.Errorf("list stale sessions: %w", err)
	}
	outcome := RefreshOutcome{Scanned: len(sessions)}
	for _, session := range sessions {
		decision, err := r.evaluate(ctx, session, now)
		if err != nil {
			outcome.ProviderUnavailable++
			continue
		}
		switch decision.action {
		case refreshActionRevoke:
			if err := r.store.RevokeSession(ctx, session.SessionHash, now); err != nil {
				outcome.ProviderUnavailable++
				continue
			}
			outcome.Revoked++
		case refreshActionExtend:
			if err := r.store.UpdateSessionAuthProof(ctx, decision.update); err != nil {
				outcome.ProviderUnavailable++
				continue
			}
			outcome.Refreshed++
		}
	}
	return outcome, nil
}

type refreshAction int

const (
	refreshActionRevoke refreshAction = iota
	refreshActionExtend
)

type refreshDecision struct {
	action refreshAction
	update SessionAuthProofUpdate
}

func (r *Refresher) evaluate(
	ctx context.Context,
	session StaleSession,
	now time.Time,
) (refreshDecision, error) {
	if r.lookup != nil {
		active, err := r.lookup.ExternalSubjectActive(
			ctx,
			session.ExternalProviderConfigID,
			session.ExternalSubjectIDHash,
		)
		if err != nil {
			return refreshDecision{}, fmt.Errorf("check external subject active: %w", err)
		}
		if !active {
			return refreshDecision{action: refreshActionRevoke}, nil
		}
	}
	groupHashes := sortedCopy(session.ExternalGroupHashes)
	if len(groupHashes) == 0 {
		return refreshDecision{action: refreshActionRevoke}, nil
	}
	resolution, ok, err := r.resolver.ResolveGroupGrants(ctx, GrantQuery{
		ProviderConfigID: session.ExternalProviderConfigID,
		TenantID:         session.TenantID,
		WorkspaceID:      session.WorkspaceID,
		GroupHashes:      groupHashes,
		AsOf:             now,
	})
	if err != nil {
		return refreshDecision{}, fmt.Errorf("resolve group grants: %w", err)
	}
	if !ok || len(resolution.RoleIDs) == 0 {
		return refreshDecision{action: refreshActionRevoke}, nil
	}
	if resolution.PolicyRevisionHash != "" && session.PolicyRevisionHash != "" &&
		resolution.PolicyRevisionHash != session.PolicyRevisionHash {
		return refreshDecision{action: refreshActionRevoke}, nil
	}
	policyRevisionHash := resolution.PolicyRevisionHash
	if policyRevisionHash == "" {
		policyRevisionHash = session.PolicyRevisionHash
	}
	return refreshDecision{
		action: refreshActionExtend,
		update: SessionAuthProofUpdate{
			SessionHash:                  session.SessionHash,
			ExternalAuthValidatedAt:      now,
			ExternalAuthStaleAfter:       now.Add(r.window),
			PolicyRevisionHash:           policyRevisionHash,
			ExternalGroupHashes:          groupHashes,
			RoleIDs:                      sortedCopy(resolution.RoleIDs),
			AllScopes:                    resolution.AllScopes,
			AllowedScopeIDs:              sortedCopy(resolution.AllowedScopeIDs),
			AllowedRepositoryIDs:         sortedCopy(resolution.AllowedRepositoryIDs),
			AllowedPermissionFeatures:    sortedCopy(resolution.AllowedPermissionFeatures),
			AllowedPermissionDataClasses: sortedCopy(resolution.AllowedPermissionDataClasses),
			UpdatedAt:                    now,
		},
	}, nil
}

func sortedCopy(values []string) []string {
	copied := append([]string(nil), values...)
	sort.Strings(copied)
	return copied
}
