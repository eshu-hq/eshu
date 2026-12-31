// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// observedAppReadsInfraState is appReadsInfraState with the reader's read
// observed in (scope-app, generationID), the partition the reader scan saw.
func observedAppReadsInfraState(generationID string) relationships.TerraformRemoteStateIndex {
	index := appReadsInfraState()
	index.Reads[0].ReaderScopeID = "scope-app"
	index.Reads[0].ReaderGenerationID = generationID
	return index
}

// runWholePassWithIndex runs the whole pass over newBlockPassStore with index
// and returns the evidence recorder and a reader for the retraction counter.
func runWholePassWithIndex(
	t *testing.T,
	index relationships.TerraformRemoteStateIndex,
	deleted int64,
) (*recordingEvidenceStore, func(kind string) int64) {
	t.Helper()
	store, _ := newBlockPassStore(t)
	evidence := &recordingEvidenceStore{retractDeleted: deleted}
	store.NewEvidenceStore = func(db.Transaction) EvidenceStore { return evidence }
	instruments, reader := newTestArgoCDInstruments(t)
	store.Instruments = instruments
	store.LoadTerraformRemoteState = func(context.Context) (relationships.TerraformRemoteStateIndex, error) {
		return index, nil
	}
	if _, err := store.RunAllRelationshipEvidence(context.Background(), nil, instruments); err != nil {
		t.Fatalf("RunAllRelationshipEvidence() error = %v", err)
	}
	return evidence, func(kind string) int64 {
		return sumCounterByAttrs(t, reader, "eshu_dp_relationship_generation_retractions_total",
			map[string]string{"kind": kind})
	}
}

// TestRunAllRelationshipEvidenceRetractsRemoteStateWhenOwnerDropsKey pins
// #12724: when no repository owns the key any more, the whole pass deletes
// the reader generation's stale TERRAFORM_REMOTE_STATE rows (an empty keep
// set) under the generation the index observed the read in, and counts it.
func TestRunAllRelationshipEvidenceRetractsRemoteStateWhenOwnerDropsKey(t *testing.T) {
	t.Parallel()

	index := observedAppReadsInfraState("gen-app")
	index.Owners = nil
	evidence, count := runWholePassWithIndex(t, index, 1)
	if len(evidence.retracts) != 1 {
		t.Fatalf("retract calls = %#v, want one for repo-app", evidence.retracts)
	}
	call := evidence.retracts[0]
	if call.generationID != "gen-app" || call.sourceRepoID != "repo-app" || len(call.keep) != 0 {
		t.Fatalf("retract call = %#v, want gen-app/repo-app with an empty keep set", call)
	}
	if n := count("remote_state_evidence_deleted"); n != 1 {
		t.Fatalf("remote_state_evidence_deleted = %d, want 1", n)
	}
}

// TestRunAllRelationshipEvidenceRetractKeepsLinkedRemoteStateEvidence pins
// the keep set: a still-linked read keeps its own evidence fact, so the
// delete only removes rows that resolution no longer produces.
func TestRunAllRelationshipEvidenceRetractKeepsLinkedRemoteStateEvidence(t *testing.T) {
	t.Parallel()

	evidence, count := runWholePassWithIndex(t, observedAppReadsInfraState("gen-app"), 0)
	if len(evidence.retracts) != 1 {
		t.Fatalf("retract calls = %#v, want one for repo-app", evidence.retracts)
	}
	keep := evidence.retracts[0].keep
	if len(keep) != 1 || keep[0].TargetRepoID != "repo-infra" ||
		keep[0].EvidenceKind != relationships.EvidenceKindTerraformRemoteState {
		t.Fatalf("keep = %#v, want the one linked remote-state fact", keep)
	}
	if n := count("remote_state_evidence_deleted"); n != 0 {
		t.Fatalf("remote_state_evidence_deleted = %d, want 0 on an unchanged pass", n)
	}
}

// TestRunAllRelationshipEvidenceSkipsRetractForStaleIndexGeneration pins the
// stale-index guard: when the index observed the reader in a generation other
// than the one current under the batch lock, the desired set may be
// incomplete, so the pass never deletes under the current generation and
// counts the skip instead.
func TestRunAllRelationshipEvidenceSkipsRetractForStaleIndexGeneration(t *testing.T) {
	t.Parallel()

	index := observedAppReadsInfraState("gen-app-old")
	index.Owners = nil
	evidence, count := runWholePassWithIndex(t, index, 1)
	if len(evidence.retracts) != 0 {
		t.Fatalf("retract calls = %#v, want none for a stale index generation", evidence.retracts)
	}
	if n := count("remote_state_retract_skipped_stale_index"); n != 1 {
		t.Fatalf("remote_state_retract_skipped_stale_index = %d, want 1", n)
	}
}

// TestRunAllRelationshipEvidenceNeverRetractsUnobservedReads pins that a read
// with no observed partition (a synthetic read) never drives a delete.
func TestRunAllRelationshipEvidenceNeverRetractsUnobservedReads(t *testing.T) {
	t.Parallel()

	index := appReadsInfraState()
	index.Owners = nil
	evidence, _ := runWholePassWithIndex(t, index, 1)
	if len(evidence.retracts) != 0 {
		t.Fatalf("retract calls = %#v, want none for an unobserved read", evidence.retracts)
	}
}

// TestDeferredBackfillBatchCountsRetractedRowsAsChanged pins that deleted rows
// revise the memo-hit set exactly like inserted rows: a batch that only
// deletes still reports its partition changed, so the partition reopens and
// site B owes it.
func TestDeferredBackfillBatchCountsRetractedRowsAsChanged(t *testing.T) {
	t.Parallel()

	store, _ := newBlockPassStore(t)
	evidence := &recordingEvidenceStore{retractDeleted: 2}
	store.NewEvidenceStore = func(db.Transaction) EvidenceStore { return evidence }
	store = store.WithTerraformRemoteStateRetraction(TerraformRemoteStateRetractionFor(
		observedAppReadsInfraState("gen-app"), nil), nil)
	_, changed, err := store.writeDeferredBackfillBatchWith(
		context.Background(), []string{"repo-app"}, nil, nil, LoadAllActiveRepositoryGenerations)
	if err != nil {
		t.Fatalf("writeDeferredBackfillBatchWith() error = %v", err)
	}
	partition := ScopeGenerationPartition{ScopeID: "scope-app", GenerationID: "gen-app"}
	if changed[partition] != 2 {
		t.Fatalf("changed rows = %#v, want 2 under %v", changed, partition)
	}
}

// TestTerraformRemoteStateRetractionForRefusesConflictingObservations pins
// that a reader observed in two generations gets no retraction target, and
// that a scoped plan only covers in-scope readers.
func TestTerraformRemoteStateRetractionForRefusesConflictingObservations(t *testing.T) {
	t.Parallel()

	index := observedAppReadsInfraState("gen-app")
	second := index.Reads[0]
	second.ReaderGenerationID = "gen-app-2"
	index.Reads = append(index.Reads, second)
	plan := TerraformRemoteStateRetractionFor(index, nil)
	if generation, ok := plan["repo-app"]; !ok || generation != "" {
		t.Fatalf("plan = %#v, want repo-app present with no generation", plan)
	}
	if scoped := TerraformRemoteStateRetractionFor(observedAppReadsInfraState("gen-app"),
		map[string]struct{}{"repo-other": {}}); len(scoped) != 0 {
		t.Fatalf("scoped plan = %#v, want empty when the reader is out of scope", scoped)
	}
}

// TestRetractionRecordsThroughPlanInstrumentsWhenStoreHasNone pins that the
// retraction counter records through the instruments the plan carries. The
// partition-scoped pass runs its backfill.Store with nil Instruments, so a
// counter read from the store would drop every targeted retraction.
func TestRetractionRecordsThroughPlanInstrumentsWhenStoreHasNone(t *testing.T) {
	t.Parallel()

	inst, reader := newTestArgoCDInstruments(t)
	store, _ := newBlockPassStore(t)
	store.Instruments = nil
	evidence := &recordingEvidenceStore{retractDeleted: 3}
	store.NewEvidenceStore = func(db.Transaction) EvidenceStore { return evidence }
	store = store.WithTerraformRemoteStateRetraction(TerraformRemoteStateRetractionFor(
		observedAppReadsInfraState("gen-app"), nil), inst)
	if _, _, err := store.writeDeferredBackfillBatchWith(
		context.Background(), []string{"repo-app"}, nil, nil, LoadAllActiveRepositoryGenerations); err != nil {
		t.Fatalf("writeDeferredBackfillBatchWith() error = %v", err)
	}
	got := sumCounterByAttrs(t, reader, "eshu_dp_relationship_generation_retractions_total",
		map[string]string{"kind": RetractionKindRemoteStateEvidenceDeleted})
	if got != 3 {
		t.Fatalf("remote_state_evidence_deleted = %d, want 3", got)
	}
}

// TestTerraformModuleSourceRetractionPlansExcludeSkippedAndParked pins #13678:
// only partitions whose source facts loaded in full (excluding memo-skipped
// and budget-parked partitions) enter the TERRAFORM_MODULE_SOURCE retraction
// plan.
func TestTerraformModuleSourceRetractionPlansExcludeSkippedAndParked(t *testing.T) {
	t.Parallel()

	pLoaded := ScopeGenerationPartition{ScopeID: "scope-a", GenerationID: "gen-a"}
	pSkipped := ScopeGenerationPartition{ScopeID: "scope-b", GenerationID: "gen-b"}
	pParked := ScopeGenerationPartition{ScopeID: "scope-c", GenerationID: "gen-c"}

	snapPlan := TerraformModuleSourceRetractionForSnapshot(
		map[string]string{"scope-a": "gen-a", "scope-b": "gen-b"},
		map[ScopeGenerationPartition]struct{}{pSkipped: {}},
	)
	if _, ok := snapPlan[pLoaded]; !ok || len(snapPlan) != 1 {
		t.Fatalf("snapshot plan = %#v, want only %v", snapPlan, pLoaded)
	}

	targetedPlan := TerraformModuleSourceRetractionForTargeted(
		map[ScopeGenerationPartition]struct{}{pLoaded: {}, pSkipped: {}, pParked: {}},
		map[ScopeGenerationPartition]struct{}{pSkipped: {}},
		map[ScopeGenerationPartition]struct{}{pParked: {}},
	)
	if _, ok := targetedPlan[pLoaded]; !ok || len(targetedPlan) != 1 {
		t.Fatalf("targeted plan = %#v, want only %v", targetedPlan, pLoaded)
	}
}

// TestRetractStaleTerraformModuleSourceEvidenceFiltersKeepAndCounts pins
// #13678: a fully-loaded partition retracts stale TERRAFORM_MODULE_SOURCE
// USES_MODULE rows outside the pass's keep set, skips memo-hit partitions,
// counts deleted rows as changed (reopening deployment_mapping), and records
// terraform_module_source_evidence_deleted on the plan instruments.
func TestRetractStaleTerraformModuleSourceEvidenceFiltersKeepAndCounts(t *testing.T) {
	t.Parallel()

	inst, reader := newTestArgoCDInstruments(t)
	store, _ := newBlockPassStore(t)
	store.Instruments = nil
	evidence := &recordingEvidenceStore{moduleSourceRetractDeleted: 4}
	store.NewEvidenceStore = func(db.Transaction) EvidenceStore { return evidence }

	partition := ScopeGenerationPartition{ScopeID: "scope-app", GenerationID: "gen-app"}
	store = store.WithTerraformModuleSourceRetraction(
		TerraformModuleSourceRetraction{partition: {}}, inst)

	keptMod := relationships.EvidenceFact{
		EvidenceKind:     relationships.EvidenceKindTerraformModuleSource,
		RelationshipType: relationships.RelUsesModule,
		SourceRepoID:     "repo-app",
		TargetRepoID:     "repo-real-mod",
	}
	unrelated := relationships.EvidenceFact{
		EvidenceKind:     relationships.EvidenceKindTerraformRemoteState,
		RelationshipType: relationships.RelReadsConfigFrom,
		SourceRepoID:     "repo-app",
		TargetRepoID:     "repo-infra",
	}
	wrongRelType := relationships.EvidenceFact{
		EvidenceKind:     relationships.EvidenceKindTerraformModuleSource,
		RelationshipType: relationships.RelDeploysFrom,
		SourceRepoID:     "repo-app",
		TargetRepoID:     "repo-other",
	}

	_, changed, err := store.writeDeferredBackfillBatchWith(
		context.Background(),
		[]string{"repo-app"},
		map[string][]relationships.EvidenceFact{"repo-app": {keptMod, unrelated, wrongRelType}},
		map[string]string{"scope-app": "gen-app"},
		LoadAllActiveRepositoryGenerations,
	)
	if err != nil {
		t.Fatalf("writeDeferredBackfillBatchWith() error = %v", err)
	}
	if len(evidence.moduleSourceRetracts) != 1 {
		t.Fatalf("moduleSourceRetracts = %#v, want 1 call", evidence.moduleSourceRetracts)
	}
	call := evidence.moduleSourceRetracts[0]
	if call.generationID != "gen-app" || call.sourceRepoID != "repo-app" || len(call.keep) != 1 || call.keep[0].TargetRepoID != "repo-real-mod" {
		t.Fatalf("moduleSourceRetract call = %#v, want gen-app/repo-app keeping only repo-real-mod", call)
	}
	// UpsertEvidenceFactsCounted reports 3 inserted + 4 retracted = 7 changed.
	if changed[partition] != 7 {
		t.Fatalf("changed[%v] = %d, want 7", partition, changed[partition])
	}
	got := sumCounterByAttrs(t, reader, "eshu_dp_relationship_generation_retractions_total",
		map[string]string{"kind": RetractionKindTerraformModuleSourceEvidenceDeleted})
	if got != 4 {
		t.Fatalf("terraform_module_source_evidence_deleted = %d, want 4", got)
	}

	// Unplanned (memo-hit) partition must never retract.
	evidence.moduleSourceRetracts = nil
	memoSkippedStore := store.WithTerraformModuleSourceRetraction(TerraformModuleSourceRetraction{}, inst)
	if _, _, err := memoSkippedStore.writeDeferredBackfillBatchWith(
		context.Background(),
		[]string{"repo-app"},
		nil,
		map[string]string{"scope-app": "gen-app"},
		LoadAllActiveRepositoryGenerations,
	); err != nil {
		t.Fatalf("writeDeferredBackfillBatchWith(memo-hit) error = %v", err)
	}
	if len(evidence.moduleSourceRetracts) != 0 {
		t.Fatalf("memo-hit moduleSourceRetracts = %#v, want none", evidence.moduleSourceRetracts)
	}
}

// TestRunAllRelationshipEvidenceRetractsStaleModuleSourceOnLoadedPartition
// drives the whole-pass RunAllRelationshipEvidence entrypoint end-to-end so
// omitting WithTerraformModuleSourceRetraction from engine.go fails this test,
// and proves budget-parked and memo-hit partitions are excluded (#13678).
func TestRunAllRelationshipEvidenceRetractsStaleModuleSourceOnLoadedPartition(t *testing.T) {
	t.Parallel()

	t.Run("all_loaded_partitions_retract", func(t *testing.T) {
		t.Parallel()
		store, _ := newBlockPassStore(t)
		evidence := &recordingEvidenceStore{moduleSourceRetractDeleted: 2}
		store.NewEvidenceStore = func(db.Transaction) EvidenceStore { return evidence }
		instruments, reader := newTestArgoCDInstruments(t)
		store.Instruments = instruments
		store.LoadTerraformRemoteState = func(context.Context) (relationships.TerraformRemoteStateIndex, error) {
			return relationships.TerraformRemoteStateIndex{}, nil
		}
		if _, err := store.RunAllRelationshipEvidence(context.Background(), nil, instruments); err != nil {
			t.Fatalf("RunAllRelationshipEvidence() error = %v", err)
		}
		seen := make(map[string]bool, len(evidence.moduleSourceRetracts))
		for _, call := range evidence.moduleSourceRetracts {
			seen[call.generationID+"|"+call.sourceRepoID] = true
		}
		for _, want := range []string{"gen-app|repo-app", "gen-infra|repo-infra"} {
			if !seen[want] {
				t.Fatalf("whole-pass moduleSourceRetracts missing %s: %#v", want, evidence.moduleSourceRetracts)
			}
		}
		got := sumCounterByAttrs(t, reader, "eshu_dp_relationship_generation_retractions_total",
			map[string]string{"kind": RetractionKindTerraformModuleSourceEvidenceDeleted})
		if got != 4 {
			t.Fatalf("terraform_module_source_evidence_deleted = %d, want 4", got)
		}
	})

	t.Run("parked_partition_excluded_from_retraction", func(t *testing.T) {
		t.Parallel()
		store, database := newBlockPassStore(t)
		database.factErrByScope = map[string]error{
			"scope-infra": ErrRelationshipFactLoadBudgetExceeded,
		}
		evidence := &recordingEvidenceStore{moduleSourceRetractDeleted: 1}
		store.NewEvidenceStore = func(db.Transaction) EvidenceStore { return evidence }
		store.LoadTerraformRemoteState = func(context.Context) (relationships.TerraformRemoteStateIndex, error) {
			return relationships.TerraformRemoteStateIndex{}, nil
		}
		if _, err := store.RunAllRelationshipEvidence(context.Background(), nil, nil); err != nil {
			t.Fatalf("RunAllRelationshipEvidence() error = %v", err)
		}
		if len(evidence.moduleSourceRetracts) != 1 || evidence.moduleSourceRetracts[0].sourceRepoID != "repo-app" {
			t.Fatalf("parked pass moduleSourceRetracts = %#v, want only repo-app (parked repo-infra excluded)", evidence.moduleSourceRetracts)
		}
	})

	t.Run("memo_hit_partition_excluded_from_retraction", func(t *testing.T) {
		t.Parallel()
		store, database := newBlockPassStore(t)
		catalog, _, err := LoadRepositoryCatalog(context.Background(), database)
		if err != nil {
			t.Fatalf("LoadRepositoryCatalog() error = %v", err)
		}
		params, _ := BuildDeferredScopedFactQueryParams(catalog)
		fp := DeferredCatalogFingerprint(params)
		database.memoRows = [][]any{{"scope-app", "gen-app", fp}}
		evidence := &recordingEvidenceStore{moduleSourceRetractDeleted: 1}
		store.NewEvidenceStore = func(db.Transaction) EvidenceStore { return evidence }
		store.LoadTerraformRemoteState = func(context.Context) (relationships.TerraformRemoteStateIndex, error) {
			return relationships.TerraformRemoteStateIndex{}, nil
		}
		if _, err := store.RunAllRelationshipEvidence(context.Background(), nil, nil); err != nil {
			t.Fatalf("RunAllRelationshipEvidence() error = %v", err)
		}
		if len(evidence.moduleSourceRetracts) != 1 || evidence.moduleSourceRetracts[0].sourceRepoID != "repo-infra" {
			t.Fatalf("memo-hit pass moduleSourceRetracts = %#v, want only repo-infra (memo-hit repo-app excluded)", evidence.moduleSourceRetracts)
		}
	})
}
