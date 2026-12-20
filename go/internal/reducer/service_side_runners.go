// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"sync"
)

type serviceSideRunner interface {
	Run(context.Context) error
}

func (s Service) startSideRunners(
	ctx context.Context,
	wg *sync.WaitGroup,
	recordErr func(error),
) {
	if s.SharedProjectionRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.SharedProjectionRunner)
	}
	if s.SupplyChainImpactWinnersMaintainer != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.SupplyChainImpactWinnersMaintainer)
	}
	if s.AdvisoryCatalogRollupMaintainer != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.AdvisoryCatalogRollupMaintainer)
	}
	if s.CollectorEvidenceSummaryMaintainer != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.CollectorEvidenceSummaryMaintainer)
	}
	if s.CodeCallProjectionRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.CodeCallProjectionRunner)
	}
	if s.RepoDependencyProjectionRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.RepoDependencyProjectionRunner)
	}
	if s.CodeReachabilityProjectionRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.CodeReachabilityProjectionRunner)
	}
	if s.GraphProjectionPhaseRepairer != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.GraphProjectionPhaseRepairer)
	}
	if s.GenerationRetentionRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.GenerationRetentionRunner)
	}
	if s.ChangedSinceLinkRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.ChangedSinceLinkRunner)
	}
	if s.InfraInventoryReconcileRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.InfraInventoryReconcileRunner)
	}
	if s.InfraInventoryBackfillRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.InfraInventoryBackfillRunner)
	}
	if s.CloudResourceStampBackfillRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.CloudResourceStampBackfillRunner)
	}
	if s.CloudResourceOriginBackfillRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.CloudResourceOriginBackfillRunner)
	}
	if s.ConfigArtifactWalkerRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.ConfigArtifactWalkerRunner)
	}
	if s.StatusSummaryWriter != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.StatusSummaryWriter)
	}
	if s.GenerationLivenessRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.GenerationLivenessRunner)
	}
	if s.PoisonLivenessRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.PoisonLivenessRunner)
	}
	if s.ActivationObligationRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.ActivationObligationRunner)
	}
	if s.ProducerActivationRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.ProducerActivationRunner)
	}
	if s.GraphOrphanSweepRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.GraphOrphanSweepRunner)
	}
	if s.ScopeRetirementRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.ScopeRetirementRunner)
	}
	if s.CodeValueFlowStaleCleanupRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.CodeValueFlowStaleCleanupRunner)
	}
	if s.SearchVectorBuildRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.SearchVectorBuildRunner)
	}
	if s.CrossScopeCompletionRunner != nil {
		startServiceSideRunner(ctx, wg, recordErr, s.CrossScopeCompletionRunner)
	}
}

func startServiceSideRunner(
	ctx context.Context,
	wg *sync.WaitGroup,
	recordErr func(error),
	runner serviceSideRunner,
) {
	if runner == nil {
		return
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := runner.Run(ctx); err != nil {
			recordErr(err)
		}
	}()
}
