// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintgate"
	"github.com/eshu-hq/eshu/go/internal/searchembedruntime"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	linkstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
)

// TestBuildReducerServiceThreadsMaintGateIntoSideRunners pins #12922
// Wave 48B: the one shared *maintgate.Gate reaches all six heavy
// service-side scan runners, so a dropped assignment cannot silently
// ungate a loop again.
func TestBuildReducerServiceThreadsMaintGateIntoSideRunners(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	gate := maintgate.New(maintgate.Config{
		Probe: func(context.Context) (postgres.StableKeyFillPauseState, error) {
			return postgres.StableKeyFillPauseState{}, nil
		},
	})
	env := map[string]string{
		linkstore.EnabledEnv:                "true",
		searchembedruntime.EnvLocalEmbedder: "hash",
	}
	service, err := buildReducerServiceWithLSNReader(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		postgres.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string { return env[key] }),
		nil, nil, nil, nil, nil, gate,
	)
	if err != nil {
		t.Fatalf("buildReducerServiceWithLSNReader() error = %v", err)
	}
	if service.ChangedSinceLinkRunner == nil || service.ChangedSinceLinkRunner.Gate != gate {
		t.Errorf("ChangedSinceLinkRunner gate = %v, want the shared gate", service.ChangedSinceLinkRunner)
	}
	if service.InfraInventoryReconcileRunner == nil || service.InfraInventoryReconcileRunner.Gate != gate {
		t.Errorf("InfraInventoryReconcileRunner gate not threaded: %+v", service.InfraInventoryReconcileRunner)
	}
	if service.ConfigArtifactWalkerRunner == nil || service.ConfigArtifactWalkerRunner.Gate != gate {
		t.Errorf("ConfigArtifactWalkerRunner gate not threaded: %+v", service.ConfigArtifactWalkerRunner)
	}
	if service.GraphOrphanSweepRunner == nil || service.GraphOrphanSweepRunner.Gate != gate {
		t.Errorf("GraphOrphanSweepRunner gate not threaded: %+v", service.GraphOrphanSweepRunner)
	}
	if service.CodeValueFlowStaleCleanupRunner == nil || service.CodeValueFlowStaleCleanupRunner.Gate != gate {
		t.Errorf("CodeValueFlowStaleCleanupRunner gate not threaded: %+v", service.CodeValueFlowStaleCleanupRunner)
	}
	if service.SearchVectorBuildRunner == nil || service.SearchVectorBuildRunner.Gate != gate {
		t.Errorf("SearchVectorBuildRunner gate not threaded: %+v", service.SearchVectorBuildRunner)
	}
	if service.CollectorEvidenceSummaryMaintainer == nil || service.CollectorEvidenceSummaryMaintainer.Gate != gate {
		t.Errorf("CollectorEvidenceSummaryMaintainer gate not threaded: %+v", service.CollectorEvidenceSummaryMaintainer)
	}
}

// TestBuildReducerServiceNilGateLeavesSideRunnersUngated pins the nil
// half of the contract: with no gate the runners stay literally ungated
// (a nil interface, not a typed-nil *Gate).
func TestBuildReducerServiceNilGateLeavesSideRunnersUngated(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	env := map[string]string{
		linkstore.EnabledEnv:                "true",
		searchembedruntime.EnvLocalEmbedder: "hash",
	}
	service, err := buildReducerServiceWithLSNReader(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		postgres.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string { return env[key] }),
		nil, nil, nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerServiceWithLSNReader() error = %v", err)
	}
	if service.ChangedSinceLinkRunner == nil || service.ChangedSinceLinkRunner.Gate != nil {
		t.Errorf("ChangedSinceLinkRunner gate want nil: %+v", service.ChangedSinceLinkRunner)
	}
	if service.InfraInventoryReconcileRunner == nil || service.InfraInventoryReconcileRunner.Gate != nil {
		t.Errorf("InfraInventoryReconcileRunner gate want nil: %+v", service.InfraInventoryReconcileRunner)
	}
	if service.ConfigArtifactWalkerRunner == nil || service.ConfigArtifactWalkerRunner.Gate != nil {
		t.Errorf("ConfigArtifactWalkerRunner gate want nil: %+v", service.ConfigArtifactWalkerRunner)
	}
	if service.GraphOrphanSweepRunner == nil || service.GraphOrphanSweepRunner.Gate != nil {
		t.Errorf("GraphOrphanSweepRunner gate want nil: %+v", service.GraphOrphanSweepRunner)
	}
	if service.CodeValueFlowStaleCleanupRunner == nil || service.CodeValueFlowStaleCleanupRunner.Gate != nil {
		t.Errorf("CodeValueFlowStaleCleanupRunner gate want nil: %+v", service.CodeValueFlowStaleCleanupRunner)
	}
	if service.SearchVectorBuildRunner == nil || service.SearchVectorBuildRunner.Gate != nil {
		t.Errorf("SearchVectorBuildRunner gate want nil: %+v", service.SearchVectorBuildRunner)
	}
	if service.CollectorEvidenceSummaryMaintainer == nil || service.CollectorEvidenceSummaryMaintainer.Gate != nil {
		t.Errorf("CollectorEvidenceSummaryMaintainer gate want nil: %+v", service.CollectorEvidenceSummaryMaintainer)
	}
}

// TestSharedMaintGate18LoopContentionZeroDeadlockOrStarvation proves all 18
// reducer maintenance loops contending on one shared MaxConcurrent=2 gate stay
// bounded to at most 2 concurrent passes with zero deadlocks and zero starvation.
func TestSharedMaintGate18LoopContentionZeroDeadlockOrStarvation(t *testing.T) {
	t.Parallel()

	loops := []string{
		"package_manifest_backfill",
		"security_alert_key_backfill",
		"relationship_reference_key_backfill",
		"argocd_manifest_scope_index",
		"relationship_maintenance_backstop",
		"search_document_sweeper",
		"config_state_drift_catchup_sweeper",
		"secret_lines_repair",
		"infra_resource_entity_backfill",
		"cloud_resource_stamp_backfill",
		"cloud_resource_origin_backfill",
		"changed_since_link",
		"infra_inventory_reconcile",
		"config_artifact_walker",
		"graph_orphan_sweep",
		"code_value_flow_stale_cleanup",
		"search_vector_build",
		"collector_evidence_summary",
	}
	gate := maintgate.New(maintgate.Config{
		MaxConcurrent: 2,
		Probe: func(context.Context) (postgres.StableKeyFillPauseState, error) {
			return postgres.StableKeyFillPauseState{}, nil
		},
	})

	const passesPerLoop = 5
	var inFlight, maxObserved, pauses atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, loop := range loops {
		wg.Add(1)
		go func(loopName string) {
			defer wg.Done()
			<-start
			done := 0
			for done < passesPerLoop {
				release, reason, err := gate.Acquire(context.Background(), loopName)
				if err != nil {
					t.Errorf("%s: Acquire() error = %v", loopName, err)
					return
				}
				if reason != "" {
					if reason != maintgate.PauseReasonConcurrencyLimit {
						t.Errorf("%s: unexpected pause reason %q", loopName, reason)
						return
					}
					pauses.Add(1)
					runtime.Gosched()
					continue
				}
				func() {
					defer release()
					cur := inFlight.Add(1)
					for {
						prev := maxObserved.Load()
						if cur <= prev || maxObserved.CompareAndSwap(prev, cur) {
							break
						}
					}
					runtime.Gosched()
					inFlight.Add(-1)
				}()
				done++
			}
		}(loop)
	}
	close(start)
	wg.Wait()

	if got := inFlight.Load(); got != 0 {
		t.Fatalf("final inFlight = %d, want 0 (leaked slot)", got)
	}
	if got := maxObserved.Load(); got > 2 {
		t.Fatalf("peak concurrency = %d, want <= 2", got)
	}
	if got := pauses.Load(); got == 0 {
		t.Fatal("observed 0 concurrency_limit pauses across 18 contending loops; contention was not exercised")
	}
}
