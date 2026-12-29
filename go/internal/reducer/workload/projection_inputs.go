// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"context"

	reducerrootcontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// CandidateSelectionReason is the closed taxonomy for a zero-or-more
// selection outcome (#7384). A bare selected count misleads because
// foreign-key intents legitimately select zero, so the reason is mandatory:
// no_keys means the intent carried no entity keys; no_admitted_candidates
// means the scope admitted nothing to select from (legitimate empty);
// key_match means at least one candidate selected; no_key_match means keys
// and admitted candidates exist but select nothing (the mismatch signal);
// foreign_key_expected means the keys reference repositories outside this
// scope, which is legitimate for cross-repo references (refined by callers
// that hold the scope repository set; the filter itself reports
// no_key_match).
type CandidateSelectionReason string

// Closed set of candidate selection reasons emitted by workload and deployable-unit filters.
const (
	SelectionNoKeys               CandidateSelectionReason = "no_keys"
	SelectionNoAdmittedCandidates CandidateSelectionReason = "no_admitted_candidates"
	SelectionKeyMatch             CandidateSelectionReason = "key_match"
	SelectionNoKeyMatch           CandidateSelectionReason = "no_key_match"
	SelectionForeignKeyExpected   CandidateSelectionReason = "foreign_key_expected"
)

// CandidateSelectionReport splits a selection outcome into admitted vs
// selected counts plus the reason, so a zero selection is distinguishable
// from a mismatch. It is pure data (no timestamps, no logging) so Ifá's
// direct-call contract on the extract seam keeps holding.
type CandidateSelectionReport struct {
	Admitted int
	Selected int
	Reason   CandidateSelectionReason
}

// ResolvedRelationshipLoader loads resolved repo relationships for one scope.
type ResolvedRelationshipLoader interface {
	GetResolvedRelationships(
		ctx context.Context,
		scopeID string,
	) ([]relationships.ResolvedRelationship, error)
}

// GenerationScopedResolvedRelationshipLoader can return resolved
// relationships for one exact scope generation, avoiding mixed active
// snapshots when multiple relationship generations exist for the same scope.
type GenerationScopedResolvedRelationshipLoader interface {
	GetResolvedRelationshipsForGeneration(
		ctx context.Context,
		scopeID string,
		generationID string,
	) ([]relationships.ResolvedRelationship, error)
}

// RepositoryScopedResolvedRelationshipLoader returns active resolved
// relationships touching one or more repositories, regardless of which
// repository generation produced the relationship evidence.
type RepositoryScopedResolvedRelationshipLoader interface {
	GetResolvedRelationshipsForRepos(
		ctx context.Context,
		repoIDs []string,
	) ([]relationships.ResolvedRelationship, error)
}

// RepoScopeIdentity aliases the Layer 0 repository scope identity.
type RepoScopeIdentity = reducerrootcontract.RepoScopeIdentity

// DeploymentRepoScopeResolver aliases the Layer 0 deployment repo scope resolver port.
type DeploymentRepoScopeResolver = reducerrootcontract.DeploymentRepoScopeResolver

// WorkloadProjectionInputLoader can provide already-correlated workload
// candidates and environment overlays for workload materialization.
type WorkloadProjectionInputLoader interface {
	LoadWorkloadProjectionInputs(
		ctx context.Context,
		intent reducercontract.Intent,
	) ([]WorkloadCandidate, map[string][]string, error)
}

// WorkloadProjectionInputs is what one workload materialization intent loads.
type WorkloadProjectionInputs struct {
	// Candidates are the admitted candidates selected by the intent's entity
	// keys: what this intent writes.
	Candidates []WorkloadCandidate
	// ScopeCandidates are the scope generation's complete admitted set, taken
	// before the entity-key filter. The #7285 stale-edge retract builds its
	// keep-list from these and never from Candidates.
	ScopeCandidates []WorkloadCandidate
	// DeploymentEnvironments overlays environments by repository id.
	DeploymentEnvironments map[string][]string
	// Selection splits the admitted-vs-selected outcome with its reason, so
	// a zero selection is distinguishable from a mismatch (#7384). The
	// correlated loader reports SelectionNoKeys when the intent carries no
	// entity keys; loaders that do not filter leave the zero value.
	Selection CandidateSelectionReport
	// ResolvedFingerprint is the narrowed corpus-fenced read's input
	// fingerprint when the loader ran the fingerprinted restricted read
	// (#10877 parity with #8283); ResolvedFingerprinted reports it describes
	// exactly the rows the handler may now materialize. The handler
	// records it on success so the reopen gate can restart the item when a
	// late-arriving scope changes its input. Zero when the loader ran the
	// global path.
	ResolvedFingerprint   reducercontract.ResolvedReadFingerprint
	ResolvedFingerprinted bool
}

// ScopeWorkloadProjectionInputLoader is a WorkloadProjectionInputLoader that
// can also supply the scope generation's complete admitted set. The handler
// retracts stale repository edges only through a loader with this capability;
// with any other loader it skips the retract and warns.
type ScopeWorkloadProjectionInputLoader interface {
	LoadWorkloadProjectionScopeInputs(ctx context.Context, intent reducercontract.Intent) (WorkloadProjectionInputs, error)
}

// InfrastructurePlatformLookup loads platforms provisioned by infrastructure
// repositories that have already materialized PROVISIONS_PLATFORM graph edges.
type InfrastructurePlatformLookup interface {
	ListProvisionedPlatforms(
		ctx context.Context,
		repoIDs []string,
	) (map[string][]cloud.InfrastructurePlatformRow, error)
}
