// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	tfremote "github.com/eshu-hq/eshu/go/internal/tfstate/remote"
)

// TerraformRemoteStateLoader loads the canonical terraform_remote_state index:
// every remote-state read in the active git corpus plus every canonical owner
// of the state keys those reads name (issue #12701). The root seam wires
// tfstate.PostgresTerraformBackendQuery.LoadTerraformRemoteStateIndex.
type TerraformRemoteStateLoader func(ctx context.Context) (tfremote.TerraformRemoteStateIndex, error)

// ErrTerraformRemoteStateLoaderRequired reports a Store built without its
// TerraformRemoteStateLoader. Both maintenance passes refuse to run without
// it: a pass that skipped the step would publish backward-evidence readiness
// over a partial result and silently drop every remote-state edge.
var ErrTerraformRemoteStateLoaderRequired = errors.New("terraform remote-state loader is required")

// Bounded direction labels for eshu_dp_terraform_remote_state_resolution_total.
const (
	remoteStateDirectionForward = "forward"
	remoteStateDirectionReverse = "reverse"
)

// LoadTerraformRemoteStateIndex runs the store's remote-state loader once.
// Callers load it at most once per pass and reuse it for both directions.
func (s Store) LoadTerraformRemoteStateIndex(ctx context.Context) (tfremote.TerraformRemoteStateIndex, error) {
	if s.LoadTerraformRemoteState == nil {
		return tfremote.TerraformRemoteStateIndex{}, ErrTerraformRemoteStateLoaderRequired
	}
	index, err := s.LoadTerraformRemoteState(ctx)
	if err != nil {
		return tfremote.TerraformRemoteStateIndex{}, fmt.Errorf("load terraform remote-state index: %w", err)
	}
	return index, nil
}

// RecordTerraformRemoteStateResolution emits the resolution tallies on
// eshu_dp_terraform_remote_state_resolution_total and the active span, and
// one deferred_backfill_terraform_remote_state log line naming the pass. A
// nil Instruments records no metric.
func RecordTerraformRemoteStateResolution(
	ctx context.Context,
	instruments *telemetry.Instruments,
	pass string,
	reads int,
	resolution tfremote.TerraformRemoteStateResolution,
) {
	if instruments != nil && instruments.TerraformRemoteStateResolution != nil {
		counter := instruments.TerraformRemoteStateResolution
		for direction, stats := range map[string]tfremote.TerraformRemoteStateResolutionStats{
			remoteStateDirectionForward: resolution.Forward,
			remoteStateDirectionReverse: resolution.Reverse,
		} {
			for outcome, count := range map[string]int{
				"linked": stats.Linked, "ambiguous": stats.Ambiguous, "unresolved": stats.Unresolved,
			} {
				if count > 0 {
					counter.Add(ctx, int64(count), metric.WithAttributes(
						telemetry.AttrDirection(direction), telemetry.AttrOutcome(outcome)))
				}
			}
		}
	}
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.Int("terraform_remote_state_reads", reads),
		attribute.Int("terraform_remote_state_evidence", len(resolution.Evidence)),
	)
	log.Printf(
		"deferred_backfill_terraform_remote_state pass=%s reads=%d evidence=%d forward_linked=%d forward_ambiguous=%d forward_unresolved=%d reverse_linked=%d reverse_ambiguous=%d reverse_unresolved=%d",
		pass, reads, len(resolution.Evidence),
		resolution.Forward.Linked, resolution.Forward.Ambiguous, resolution.Forward.Unresolved,
		resolution.Reverse.Linked, resolution.Reverse.Ambiguous, resolution.Reverse.Unresolved,
	)
}

// appendTerraformRemoteStateEvidence is the whole pass's remote-state step:
// it resolves every read in the corpus (all forward, since every partition is
// in the pass) and adds the evidence to evidenceBySourceRepo, so it flows
// through the same batch writer, readiness fan-in, and reopen as discovered
// evidence. It does not depend on the memo: a memo-hit partition that gains
// a row is un-skipped by ExcludePartitionsWithNewEvidence. It returns the
// number of evidence facts added and the retraction plan for every observed
// reader (#12724), which the caller installs before the batch writer runs.
func (s Store) appendTerraformRemoteStateEvidence(
	ctx context.Context,
	evidenceBySourceRepo map[string][]relationships.EvidenceFact,
	instruments *telemetry.Instruments,
) (int64, TerraformRemoteStateRetraction, error) {
	index, err := s.LoadTerraformRemoteStateIndex(ctx)
	if err != nil {
		return 0, nil, err
	}
	resolution := tfremote.ResolveTerraformRemoteStateEvidence(index, nil)
	RecordTerraformRemoteStateResolution(ctx, instruments, "whole", len(index.Reads), resolution)
	var added int64
	for _, fact := range resolution.Evidence {
		if strings.TrimSpace(fact.SourceRepoID) == "" || strings.TrimSpace(fact.TargetRepoID) == "" {
			continue
		}
		evidenceBySourceRepo[fact.SourceRepoID] = append(evidenceBySourceRepo[fact.SourceRepoID], fact)
		added++
	}
	return added, TerraformRemoteStateRetractionFor(index, nil), nil
}

// TerraformRemoteStateRetraction maps each reader repository a pass is
// authoritative for to the generation the canonical index observed its
// terraform_remote_state reads in (issue #12724). An empty generation marks a
// reader observed in more than one generation: it is never retracted.
//
// A pass that resolves a reader's reads forward computes that reader's whole
// remote-state evidence set, so any TERRAFORM_REMOTE_STATE row under the
// observed generation outside that set is stale: its owner dropped or moved
// the key, or a second owner made the key ambiguous. The batch writer deletes
// those rows under the reader's lock, only when the reader's active generation
// at lock time is still the observed one.
type TerraformRemoteStateRetraction map[string]string

// TerraformRemoteStateRetractionFor builds the retraction plan for the readers
// of index that observed a partition. A nil readers covers every reader (the
// whole pass); otherwise only readers in readers are planned (the targeted
// pass plans its affected readers, whose reads it resolves forward). A read
// with no observed generation (a synthetic read) plans nothing.
func TerraformRemoteStateRetractionFor(
	index tfremote.TerraformRemoteStateIndex,
	readers map[string]struct{},
) TerraformRemoteStateRetraction {
	plan := TerraformRemoteStateRetraction{}
	for _, read := range index.Reads {
		repoID := strings.TrimSpace(read.ReaderRepoID)
		generationID := strings.TrimSpace(read.ReaderGenerationID)
		if repoID == "" || generationID == "" {
			continue
		}
		if readers != nil {
			if _, ok := readers[repoID]; !ok {
				continue
			}
		}
		if prior, seen := plan[repoID]; seen && prior != generationID {
			plan[repoID] = ""
			continue
		}
		plan[repoID] = generationID
	}
	return plan
}

// WithTerraformRemoteStateRetraction returns a copy of s whose batch writer
// applies plan (issue #12724) and records
// eshu_dp_relationship_generation_retractions_total through instruments (nil
// records nothing). Both passes install the plan built from the same index
// their remote-state evidence came from, with the instruments of their own
// pass: the partition-scoped pass runs its Store with nil Instruments.
func (s Store) WithTerraformRemoteStateRetraction(plan TerraformRemoteStateRetraction, instruments *telemetry.Instruments) Store {
	s.remoteStateRetraction = plan
	s.remoteStateRetractionInstruments = instruments
	return s
}

// Bounded kind labels for eshu_dp_relationship_generation_retractions_total
// recorded by the deferred backfill.
const (
	RetractionKindRemoteStateEvidenceDeleted           = "remote_state_evidence_deleted"
	RetractionKindRemoteStateSkippedStale              = "remote_state_retract_skipped_stale_index"
	RetractionKindTerraformModuleSourceEvidenceDeleted = "terraform_module_source_evidence_deleted"
)

// TerraformModuleSourceRetraction is the set of (scope_id, generation_id)
// partitions whose full source facts were loaded in this pass (neither skipped
// by the partition memo gate nor parked on the fact-load budget), so their
// discovered TERRAFORM_MODULE_SOURCE facts are authoritative and stale rows
// from older discovery rules can be retracted safely (#13678).
type TerraformModuleSourceRetraction map[ScopeGenerationPartition]struct{}

// TerraformModuleSourceRetractionForSnapshot builds the whole-pass
// TERRAFORM_MODULE_SOURCE retraction set from snapshotGenerations minus any
// memo-skipped partitions (#13678). A nil snapshot returns an empty plan.
func TerraformModuleSourceRetractionForSnapshot(
	snapshotGenerations map[string]string,
	skipped map[ScopeGenerationPartition]struct{},
) TerraformModuleSourceRetraction {
	plan := TerraformModuleSourceRetraction{}
	for scopeID, generationID := range snapshotGenerations {
		p := ScopeGenerationPartition{ScopeID: scopeID, GenerationID: generationID}
		if _, isSkipped := skipped[p]; isSkipped {
			continue
		}
		plan[p] = struct{}{}
	}
	return plan
}

// TerraformModuleSourceRetractionForTargeted builds the partition-scoped
// TERRAFORM_MODULE_SOURCE retraction set from closure.load minus memo-skipped
// and budget-parked partitions (#13678).
func TerraformModuleSourceRetractionForTargeted(
	loaded, skipped, parked map[ScopeGenerationPartition]struct{},
) TerraformModuleSourceRetraction {
	plan := TerraformModuleSourceRetraction{}
	for p := range loaded {
		if _, isSkipped := skipped[p]; isSkipped {
			continue
		}
		if _, isParked := parked[p]; isParked {
			continue
		}
		plan[p] = struct{}{}
	}
	return plan
}

// WithTerraformModuleSourceRetraction returns a copy of s whose batch writer
// retracts stale TERRAFORM_MODULE_SOURCE USES_MODULE rows for partitions in
// plan (#13678) and records eshu_dp_relationship_generation_retractions_total
// through instruments.
func (s Store) WithTerraformModuleSourceRetraction(
	plan TerraformModuleSourceRetraction,
	instruments *telemetry.Instruments,
) Store {
	s.moduleSourceRetraction = plan
	s.moduleSourceRetractionInstruments = instruments
	return s
}

// retractStaleTerraformModuleSourceEvidence deletes repoID's stale
// TERRAFORM_MODULE_SOURCE USES_MODULE rows under partition when partition's
// source facts were loaded in full in this pass (#13678). Memo-skipped and
// parked partitions are absent from s.moduleSourceRetraction and untouched.
func (s Store) retractStaleTerraformModuleSourceEvidence(
	ctx context.Context,
	store EvidenceStore,
	repoID string,
	partition ScopeGenerationPartition,
	evidence []relationships.EvidenceFact,
) (int64, error) {
	if _, loaded := s.moduleSourceRetraction[partition]; !loaded {
		return 0, nil
	}
	keep := make([]relationships.EvidenceFact, 0, len(evidence))
	for _, fact := range evidence {
		if fact.EvidenceKind == relationships.EvidenceKindTerraformModuleSource &&
			fact.RelationshipType == relationships.RelUsesModule {
			keep = append(keep, fact)
		}
	}
	deleted, err := store.RetractTerraformModuleSourceEvidence(ctx, partition.GenerationID, repoID, keep)
	if err != nil {
		return 0, fmt.Errorf("retract stale terraform_module_source evidence for repo %q: %w", repoID, err)
	}
	if deleted > 0 {
		recordRetraction(ctx, s.moduleSourceRetractionInstruments, RetractionKindTerraformModuleSourceEvidenceDeleted, deleted)
		log.Printf(
			"deferred_backfill_terraform_module_source_retracted source_repo_id=%q generation_id=%q deleted=%d kept=%d",
			repoID, partition.GenerationID, deleted, len(keep),
		)
	}
	return deleted, nil
}

// retractStaleTerraformRemoteStateEvidence deletes repoID's stale
// TERRAFORM_REMOTE_STATE rows under generationID, the reader's active
// generation re-read under the batch lock. evidence is the repository's full
// evidence for this pass; its remote-state facts are the keep set. A reader
// outside the plan is untouched. A reader the index observed in another
// generation is skipped and counted: its keep set may come from reads the
// current generation no longer (or not yet) holds, and deleting under it could
// remove rows a fresher pass wrote correctly.
func (s Store) retractStaleTerraformRemoteStateEvidence(
	ctx context.Context,
	store EvidenceStore,
	repoID, generationID string,
	evidence []relationships.EvidenceFact,
) (int64, error) {
	observed, planned := s.remoteStateRetraction[repoID]
	if !planned {
		return 0, nil
	}
	if observed != generationID {
		recordRetraction(ctx, s.remoteStateRetractionInstruments, RetractionKindRemoteStateSkippedStale, 1)
		log.Printf(
			"deferred_backfill_terraform_remote_state_retract_skipped reader_repo_id=%q generation_id=%q observed_generation_id=%q reason=%q",
			repoID, generationID, observed, "stale_index_generation",
		)
		return 0, nil
	}
	keep := make([]relationships.EvidenceFact, 0, len(evidence))
	for _, fact := range evidence {
		if fact.EvidenceKind == relationships.EvidenceKindTerraformRemoteState {
			keep = append(keep, fact)
		}
	}
	deleted, err := store.RetractTerraformRemoteStateEvidence(ctx, generationID, repoID, keep)
	if err != nil {
		return 0, fmt.Errorf("retract stale terraform_remote_state evidence for repo %q: %w", repoID, err)
	}
	if deleted > 0 {
		recordRetraction(ctx, s.remoteStateRetractionInstruments, RetractionKindRemoteStateEvidenceDeleted, deleted)
		log.Printf(
			"deferred_backfill_terraform_remote_state_retracted reader_repo_id=%q generation_id=%q deleted=%d kept=%d",
			repoID, generationID, deleted, len(keep),
		)
	}
	return deleted, nil
}

// recordRetraction adds n to eshu_dp_relationship_generation_retractions_total
// under kind. A nil Instruments records nothing.
func recordRetraction(ctx context.Context, instruments *telemetry.Instruments, kind string, n int64) {
	if instruments == nil || instruments.RelationshipGenerationRetractions == nil || n <= 0 {
		return
	}
	instruments.RelationshipGenerationRetractions.Add(ctx, n, metric.WithAttributes(telemetry.AttrKind(kind)))
}
