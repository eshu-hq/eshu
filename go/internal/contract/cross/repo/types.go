// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repo

import (
	"context"
	"slices"
	"time"

	relcontract "github.com/eshu-hq/eshu/go/internal/contract/relationship"
)

// Own-gate producer failure classes.
const (
	DeployableUnitCorrelationProducerDeadLetteredFailureClass = "deployable_unit_correlation_producer_dead_lettered"
	WorkloadMaterializationProducerDeadLetteredFailureClass   = "workload_materialization_producer_dead_lettered"
	DeployableUnitCorrelationProducerMissingFailureClass      = "deployable_unit_correlation_producer_missing"
	WorkloadMaterializationProducerMissingFailureClass        = "workload_materialization_producer_missing"
)

// Cross-repo resolution readiness and contention failure classes.
const (
	CrossRepoBackwardEvidenceNotReadyFailureClass = "cross_repo_backward_evidence_not_ready"
	CompletionWakeLockContentionFailureClass      = "completion_wake_lock_contention"
	CompletionWakeLockContentionStaleFailureClass = "completion_wake_lock_contention_stale"
)

type ownGateEntry struct {
	domain       string
	deadLettered string
	missing      string
}

var ownGateEntries = []ownGateEntry{
	{
		domain:       "deployable_unit_correlation",
		deadLettered: DeployableUnitCorrelationProducerDeadLetteredFailureClass,
		missing:      DeployableUnitCorrelationProducerMissingFailureClass,
	},
	{
		domain:       "workload_materialization",
		deadLettered: WorkloadMaterializationProducerDeadLetteredFailureClass,
		missing:      WorkloadMaterializationProducerMissingFailureClass,
	},
}

// ProducerDeadLetteredFailureClasses returns every producer-dead-lettered
// failure class, sorted.
func ProducerDeadLetteredFailureClasses() []string {
	out := make([]string, 0, len(ownGateEntries))
	for _, entry := range ownGateEntries {
		out = append(out, entry.deadLettered)
	}
	slices.Sort(out)
	return out
}

// ProducerMissingFailureClasses returns every producer-missing failure class,
// sorted.
func ProducerMissingFailureClasses() []string {
	out := make([]string, 0, len(ownGateEntries))
	for _, entry := range ownGateEntries {
		out = append(out, entry.missing)
	}
	slices.Sort(out)
	return out
}

// OwnGateConsumerDomains returns the own-gate consumer domains, sorted.
func OwnGateConsumerDomains[D ~string]() []D {
	out := make([]D, 0, len(ownGateEntries))
	for _, entry := range ownGateEntries {
		out = append(out, D(entry.domain))
	}
	slices.Sort(out)
	return out
}

// ProducerState is the newest deployment_mapping work item of one scope
// generation, plus the scope's active generation and relationship_generations
// status.
type ProducerState struct {
	ScopeActiveGenerationID      string
	WorkItemID                   string
	Status                       string
	FailureClass                 string
	RelationshipGenerationStatus string
}

// ProducerLookup reads the ProducerState of one scope generation.
type ProducerLookup func(ctx context.Context, scopeID, generationID string) (ProducerState, error)

// ResolvedUpsertResult reports what one UpsertResolved call wrote and the
// repository scope it covered.
type ResolvedUpsertResult struct {
	Inserted int64
	RepoIDs  []string
}

// CompletionWakeResult reports what one completion wake transaction did.
type CompletionWakeResult struct {
	Reopened      int64
	ReplayFlagged int64
}

// ScopeRepositoryReader lists the git repository IDs whose facts belong to a
// scope generation.
type ScopeRepositoryReader interface {
	ListScopeRepositoryIDs(ctx context.Context, scopeID, generationID string) ([]string, error)
}

// RepoDependencyReplaceClaim names the reducer claim a replace is fenced on.
type RepoDependencyReplaceClaim struct {
	WorkItemID string
	ClaimedAt  time.Time
}

// RepoDependencyGenerationReplace is one resolution's authoritative write of
// its generation, parameterized over the shared-intent row type Row.
type RepoDependencyGenerationReplace[Row any] struct {
	ScopeID      string
	GenerationID string
	SourceRunID  string
	Rows         []Row
	RetractRows  []Row
	Resolved     []relcontract.ResolvedRelationship
	Candidates   []relcontract.Candidate
	RetractRow   func(acceptanceUnitID string) Row
	Claim        *RepoDependencyReplaceClaim
}

// RepoDependencyGenerationReplaceResult reports what a replace took back.
type RepoDependencyGenerationReplaceResult struct {
	PrunedIntents        int64
	PrunedResolved       int64
	PrunedCandidates     int64
	ReopenedRetractUnits []string
	PrunedRepoIDs        []string
	Resolved             ResolvedUpsertResult
}

// RepoDependencyIntentWriter persists durable repo-dependency projection
// intents plus their authoritative acceptance rows.
type RepoDependencyIntentWriter[Row any] interface {
	UpsertIntents(ctx context.Context, rows []Row) error
	ReplaceRepoDependencyGenerationIntents(ctx context.Context, req RepoDependencyGenerationReplace[Row]) (RepoDependencyGenerationReplaceResult, error)
}
