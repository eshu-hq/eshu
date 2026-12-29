// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package resolver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// CommitAnchor identifies the latest sealed config snapshot whose
// terraform_backends parser fact matches a state snapshot's
// (backend_kind, locator_hash) composite key. The struct is the resolver's
// single output type; the drift handler converts it into EvidenceAtoms.
type CommitAnchor struct {
	// RepoID is the canonical repo identifier that owns the backend reference.
	RepoID string
	// ScopeID is the repo-snapshot ScopeID corresponding to CommitID.
	ScopeID string
	// CommitID is the commit hash of the selected sealed snapshot.
	CommitID string
	// CommitObservedAt is the snapshot seal time used for deterministic
	// latest-wins selection.
	CommitObservedAt time.Time
	// BackendKind is the Terraform backend kind that produced the join key
	// (s3, gcs, azurerm, local, remote, etc.).
	BackendKind string
	// LocatorHash is the safe locator hash that produced the join key.
	LocatorHash string
	// LocatorDefaulted is true when the config-side candidate's locator was
	// built from an implicit backend default rather than an explicit,
	// authored attribute value — currently only a bare `backend "local" {}`
	// block's "terraform.tfstate" default (issue #5594). Lets a successful
	// resolution log distinguish "resolved via explicit path" from "resolved
	// via implicit default" instead of the two looking identical.
	LocatorDefaulted bool
	// BackendUID identifies the canonical TerraformBackend graph node within the
	// winning commit when uniquely identifiable, or "" if duplicate blocks
	// within the winning commit share the same locator key or UID metadata was
	// absent.
	BackendUID string
	// BackendRelativePath is the repo-relative config file path that declared
	// the winning backend (for example environments/qa/backend.tf) when
	// every row in the winning (scope, commit) agrees on one non-empty path,
	// or "" otherwise. It scopes module-call resolution to the owning
	// stack directory in multi-environment monorepos.
	BackendRelativePath string
}

// TerraformBackendRow is one sealed config-side row from a
// TerraformBackendQuery implementation. The shape mirrors the
// projector.TerraformBackend canonical row plus the owning repo/scope/commit
// metadata the resolver needs to anchor the join.
type TerraformBackendRow struct {
	RepoID           string
	ScopeID          string
	CommitID         string
	CommitObservedAt time.Time
	BackendKind      string
	LocatorHash      string
	// LocatorDefaulted mirrors CommitAnchor.LocatorDefaulted; kept in the
	// same field order as CommitAnchor because ResolveConfigCommitForBackend
	// converts a winning row directly via CommitAnchor(winner).
	LocatorDefaulted bool
	// BackendUID mirrors CommitAnchor.BackendUID in the exact same field position.
	BackendUID string
	// BackendRelativePath mirrors CommitAnchor.BackendRelativePath in the
	// exact same field position.
	BackendRelativePath string
}

// TerraformBackendQuery is the narrow port the resolver depends on. The port
// returns every sealed TerraformBackend row whose (backend_kind, locator_hash)
// matches the input; the resolver groups, sorts, and selects. Keeping this
// interface in the resolver package avoids pulling the storage adapter into
// the relationships layer.
type TerraformBackendQuery interface {
	// ListTerraformBackendsByLocator returns the sealed config-side
	// TerraformBackend rows for the composite key. Implementations MUST NOT
	// pre-filter to a single owner — the resolver must observe ambiguity to
	// emit ErrAmbiguousBackendOwner.
	ListTerraformBackendsByLocator(
		ctx context.Context, backendKind string, locatorHash string,
	) ([]TerraformBackendRow, error)
}

// BackendLocatorKey identifies one (backend_kind, locator_hash) lookup key for
// batched TerraformBackend resolution.
type BackendLocatorKey struct {
	BackendKind string
	LocatorHash string
}

// BatchTerraformBackendQuery is an optional extension of TerraformBackendQuery
// that resolves canonical rows for multiple keys in a single scan/snapshot.
type BatchTerraformBackendQuery interface {
	ListTerraformBackendsByLocators(
		ctx context.Context,
		keys []BackendLocatorKey,
	) (map[BackendLocatorKey][]TerraformBackendRow, error)
}

// BackendCommitResolution holds the commit-anchor resolution outcome for a
// single BackendLocatorKey.
type BackendCommitResolution struct {
	Anchor CommitAnchor
	Err    error
}

// Resolver carries the canonical-row query port and exposes
// ResolveConfigCommitForBackend. Construct with NewResolver; a nil port is
// permitted and causes every resolve call to return
// ErrNoConfigRepoOwnsBackend (matches the Phase 0 stub contract for callers
// that have not yet wired the query backend).
type Resolver struct {
	query TerraformBackendQuery
}

// NewResolver constructs a Resolver around the supplied query port. A nil
// query yields a "no owner" resolver that always returns
// ErrNoConfigRepoOwnsBackend — useful for ingester and runtime paths that do
// not have the canonical-row reader wired yet.
func NewResolver(query TerraformBackendQuery) *Resolver {
	return &Resolver{query: query}
}

// ErrNoConfigRepoOwnsBackend means no sealed config snapshot has emitted a
// terraform_backends parser fact for the requested composite key. The drift
// handler MUST NOT classify drift in this case; the state may be operator
// owned outside Eshu's repo set.
var ErrNoConfigRepoOwnsBackend = errors.New("no config repo owns this backend")

// ErrAmbiguousBackendOwner means more than one distinct repo claims the same
// (backend_kind, locator_hash). The drift handler MUST reject the candidate
// with RejectionReasonStructuralMismatch and emit a structured log with
// failure_class="ambiguous_backend_owner". Future ADRs may add tie breaking.
var ErrAmbiguousBackendOwner = errors.New("ambiguous backend owner")

// AmbiguousBackendOwnerError wraps ErrAmbiguousBackendOwner with every
// competing candidate row. ResolveConfigCommitForBackend returns this type
// (not the bare sentinel) so a caller that needs to record the ambiguity as
// durable, provenance-only evidence — the terraform_config_state_drift
// reducer handler, issue #5442 — can recover which repos were competing.
// errors.Is(err, ErrAmbiguousBackendOwner) still reports true via Unwrap, so
// every pre-existing caller that only checks the sentinel (
// go/internal/storage/postgres/aws_cloud_runtime_drift_evidence.go,
// go/internal/storage/postgres/incident/repository_correlation_loader.go) is
// unaffected.
type AmbiguousBackendOwnerError struct {
	// Candidates holds every distinct-repo row that matched the requested
	// (backend_kind, locator_hash), in the order the query port returned
	// them. No winner is picked — that is the point of surfacing this type.
	Candidates []TerraformBackendRow
}

// Error implements the error interface. The message intentionally matches
// ErrAmbiguousBackendOwner's message so log lines and error-string assertions
// written against the bare sentinel keep working unchanged.
func (e *AmbiguousBackendOwnerError) Error() string {
	return ErrAmbiguousBackendOwner.Error()
}

// Unwrap exposes ErrAmbiguousBackendOwner so errors.Is(err,
// ErrAmbiguousBackendOwner) keeps matching for every caller that does not
// need the candidate rows.
func (e *AmbiguousBackendOwnerError) Unwrap() error {
	return ErrAmbiguousBackendOwner
}

// ResolveConfigCommitForBackend selects the latest sealed config snapshot
// whose terraform_backends parser fact matches the input composite key.
// Inputs must be non-blank. The resolver returns:
//
//   - ErrNoConfigRepoOwnsBackend when zero rows match (state is operator-owned
//     or the parser fact has not yet been ingested).
//   - ErrAmbiguousBackendOwner when two or more distinct RepoIDs claim the
//     composite key (single-owner-per-backend is the v1 policy).
//   - A populated CommitAnchor selected by max(CommitObservedAt) with
//     lexicographic-ascending CommitID tie-break.
//
// The "latest" rule is deterministic and ADR-able: no last-write-wins
// randomness.
func (r *Resolver) ResolveConfigCommitForBackend(
	ctx context.Context,
	backendKind string,
	locatorHash string,
) (CommitAnchor, error) {
	backendKind = strings.TrimSpace(backendKind)
	if backendKind == "" {
		return CommitAnchor{}, errors.New("backend kind must not be blank")
	}
	locatorHash = strings.TrimSpace(locatorHash)
	if locatorHash == "" {
		return CommitAnchor{}, errors.New("locator hash must not be blank")
	}
	if r == nil || r.query == nil {
		return CommitAnchor{}, ErrNoConfigRepoOwnsBackend
	}

	rows, err := r.query.ListTerraformBackendsByLocator(ctx, backendKind, locatorHash)
	if err != nil {
		return CommitAnchor{}, fmt.Errorf("list terraform backends by locator: %w", err)
	}
	return resolveCommitFromRows(rows)
}

// ResolveConfigCommitsForBackends resolves unique ownership for a batch of
// (backend_kind, locator_hash) keys using a single BatchTerraformBackendQuery
// call when supported by the underlying query port, falling back to per-key
// queries otherwise.
func (r *Resolver) ResolveConfigCommitsForBackends(
	ctx context.Context,
	keys []BackendLocatorKey,
) (map[BackendLocatorKey]BackendCommitResolution, error) {
	if len(keys) == 0 {
		return map[BackendLocatorKey]BackendCommitResolution{}, nil
	}
	seen := make(map[BackendLocatorKey]struct{}, len(keys))
	unique := make([]BackendLocatorKey, 0, len(keys))
	for _, key := range keys {
		normalized := BackendLocatorKey{
			BackendKind: strings.TrimSpace(key.BackendKind),
			LocatorHash: strings.TrimSpace(key.LocatorHash),
		}
		if normalized.BackendKind == "" {
			return nil, errors.New("backend kind must not be blank")
		}
		if normalized.LocatorHash == "" {
			return nil, errors.New("locator hash must not be blank")
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		unique = append(unique, normalized)
	}
	slices.SortFunc(unique, func(a, b BackendLocatorKey) int {
		if a.BackendKind != b.BackendKind {
			return cmp.Compare(a.BackendKind, b.BackendKind)
		}
		return cmp.Compare(a.LocatorHash, b.LocatorHash)
	})
	out := make(map[BackendLocatorKey]BackendCommitResolution, len(unique))
	if r == nil || r.query == nil {
		for _, key := range unique {
			out[key] = BackendCommitResolution{Err: ErrNoConfigRepoOwnsBackend}
		}
		return out, nil
	}
	var grouped map[BackendLocatorKey][]TerraformBackendRow
	if batchQuery, ok := r.query.(BatchTerraformBackendQuery); ok {
		var err error
		grouped, err = batchQuery.ListTerraformBackendsByLocators(ctx, unique)
		if err != nil {
			return nil, fmt.Errorf("list terraform backends by locators: %w", err)
		}
	} else {
		grouped = make(map[BackendLocatorKey][]TerraformBackendRow, len(unique))
		for _, key := range unique {
			rows, err := r.query.ListTerraformBackendsByLocator(ctx, key.BackendKind, key.LocatorHash)
			if err != nil {
				return nil, fmt.Errorf("list terraform backends by locator: %w", err)
			}
			grouped[key] = rows
		}
	}
	for _, key := range unique {
		anchor, err := resolveCommitFromRows(grouped[key])
		out[key] = BackendCommitResolution{Anchor: anchor, Err: err}
	}
	return out, nil
}

func resolveCommitFromRows(rows []TerraformBackendRow) (CommitAnchor, error) {
	if len(rows) == 0 {
		return CommitAnchor{}, ErrNoConfigRepoOwnsBackend
	}

	// Group by RepoID; if more than one distinct repo owns the composite
	// key, return the ambiguous error rather than picking a winner.
	repoIDs := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		repoIDs[row.RepoID] = struct{}{}
	}
	if len(repoIDs) > 1 {
		return CommitAnchor{}, &AmbiguousBackendOwnerError{Candidates: slices.Clone(rows)}
	}

	// Single-owner: pick the latest sealed snapshot.
	sorted := slices.Clone(rows)
	slices.SortFunc(sorted, func(a, b TerraformBackendRow) int {
		if !a.CommitObservedAt.Equal(b.CommitObservedAt) {
			// Descending by observed_at: newer first.
			if a.CommitObservedAt.After(b.CommitObservedAt) {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.CommitID, b.CommitID)
	})
	winner := sorted[0]
	winner.BackendUID = resolveUniqueWinningBackendUID(sorted, winner.ScopeID, winner.CommitID)
	winner.BackendRelativePath = resolveUniqueWinningBackendRelativePath(sorted, winner.ScopeID, winner.CommitID)
	return CommitAnchor(winner), nil
}

func resolveUniqueWinningBackendUID(rows []TerraformBackendRow, scopeID, commitID string) string {
	uniqueUID := ""
	for _, row := range rows {
		if row.ScopeID != scopeID || row.CommitID != commitID {
			continue
		}
		uid := strings.TrimSpace(row.BackendUID)
		if uid == "" {
			return ""
		}
		if uniqueUID == "" {
			uniqueUID = uid
			continue
		}
		if uid != uniqueUID {
			return ""
		}
	}
	return uniqueUID
}

// resolveUniqueWinningBackendRelativePath mirrors
// resolveUniqueWinningBackendUID's uniqueness contract for the backend
// config relative path: it returns the cleaned path only when every row in
// the winning (scope, commit) agrees on one non-empty path.
func resolveUniqueWinningBackendRelativePath(rows []TerraformBackendRow, scopeID, commitID string) string {
	uniquePath := ""
	for _, row := range rows {
		if row.ScopeID != scopeID || row.CommitID != commitID {
			continue
		}
		relPath := strings.TrimSpace(row.BackendRelativePath)
		if relPath == "" {
			return ""
		}
		relPath = cleanBackendRelativePath(relPath)
		if relPath == "" {
			return ""
		}
		if uniquePath == "" {
			uniquePath = relPath
			continue
		}
		if relPath != uniquePath {
			return ""
		}
	}
	return uniquePath
}

// cleanBackendRelativePath normalizes a repo-relative config path to
// forward-slash cleaned form without leading or trailing slashes.
func cleanBackendRelativePath(relPath string) string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/")
	for strings.Contains(cleaned, "//") {
		cleaned = strings.ReplaceAll(cleaned, "//", "/")
	}
	cleaned = strings.Trim(strings.TrimPrefix(cleaned, "./"), "/")
	switch cleaned {
	case "", ".":
		return ""
	default:
		return cleaned
	}
}
