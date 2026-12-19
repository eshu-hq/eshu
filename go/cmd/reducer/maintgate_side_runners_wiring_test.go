// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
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
}

// TestBuildReducerServiceNilGateLeavesSideRunnersUngated pins the nil
// half of the contract: with no gate the runners stay literally ungated
// (a nil interface, not a typed-nil *Gate).
func TestBuildReducerServiceNilGateLeavesSideRunnersUngated(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	env := map[string]string{linkstore.EnabledEnv: "true"}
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
	if service.GraphOrphanSweepRunner == nil || service.GraphOrphanSweepRunner.Gate != nil {
		t.Errorf("GraphOrphanSweepRunner gate want nil: %+v", service.GraphOrphanSweepRunner)
	}
	if service.CodeValueFlowStaleCleanupRunner == nil || service.CodeValueFlowStaleCleanupRunner.Gate != nil {
		t.Errorf("CodeValueFlowStaleCleanupRunner gate want nil: %+v", service.CodeValueFlowStaleCleanupRunner)
	}
}
