// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/app/reducer/handlers"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"

	"github.com/stretchr/testify/require"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	runtimeprofile "github.com/eshu-hq/eshu/go/internal/runtime/profile"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestGenerationRetentionBatchCooldownAndLeaseConfig(t *testing.T) {
	t.Parallel()

	defaults := maintenance.LoadGenerationRetentionConfig(func(string) string { return "" })
	require.Equal(t, 5*time.Second, defaults.Runner.BatchCooldown)
	require.Equal(t, 5*time.Minute, defaults.Runner.LeaseTTL)
	require.True(t, strings.HasPrefix(defaults.Runner.LeaseOwner, "generation-retention-runner:"))
	require.NoError(t, maintenance.ValidateGenerationRetentionConfig(func(string) string { return "" }, defaults))

	zeroEnv := func(key string) string {
		if key == generationRetentionBatchCooldownEnv {
			return "0"
		}
		return ""
	}
	zeroCfg := maintenance.LoadGenerationRetentionConfig(zeroEnv)
	require.Zero(t, zeroCfg.Runner.BatchCooldown)
	require.NoError(t, maintenance.ValidateGenerationRetentionConfig(zeroEnv, zeroCfg))

	overrideEnv := map[string]string{
		generationRetentionBatchCooldownEnv: "12s",
		generationRetentionLeaseOwnerEnv:    "retention-lane",
		generationRetentionLeaseTTLEnv:      "8m",
	}
	overrideGetenv := func(key string) string { return overrideEnv[key] }
	overrideCfg := maintenance.LoadGenerationRetentionConfig(overrideGetenv)
	require.Equal(t, 12*time.Second, overrideCfg.Runner.BatchCooldown)
	require.Equal(t, 8*time.Minute, overrideCfg.Runner.LeaseTTL)
	require.True(t, strings.HasPrefix(overrideCfg.Runner.LeaseOwner, "retention-lane:"))
	require.NoError(t, maintenance.ValidateGenerationRetentionConfig(overrideGetenv, overrideCfg))

	for _, bad := range []string{"-1s", "5", "nope"} {
		badEnv := func(key string) string {
			if key == generationRetentionBatchCooldownEnv {
				return bad
			}
			return ""
		}
		badCfg := maintenance.LoadGenerationRetentionConfig(badEnv)
		require.ErrorContains(t, maintenance.ValidateGenerationRetentionConfig(badEnv, badCfg), generationRetentionBatchCooldownEnv, "bad cooldown %q", bad)
	}
}

func TestBuildReducerServiceWiresRetentionLeaseAndCooldown(t *testing.T) {
	t.Parallel()

	db := &fakeReducerTransactionalDB{}
	intentStore := postgres.NewSharedIntentStore(db)
	service, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentStore,
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }),
		nil,
		nil,
		nil,
		nil,
	)
	require.NoError(t, err)
	require.NotNil(t, service.GenerationRetentionRunner)
	require.Equal(t, intentStore, service.GenerationRetentionRunner.LeaseManager)
	require.Equal(t, 5*time.Second, service.GenerationRetentionRunner.Config.BatchCooldown)
	require.Equal(t, 5*time.Minute, service.GenerationRetentionRunner.Config.LeaseTTL)
	require.True(t, strings.HasPrefix(service.GenerationRetentionRunner.Config.LeaseOwner, "generation-retention-runner:"))
}

func TestBuildReducerServiceDisablesGeneralMaintenanceOnDomainRestrictedLane(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		reducerClaimDomainsEnv:            string(reducer.DomainSupplyChainImpact),
		reducerMaintenanceEnabledEnv:      "false",
		queryProfileEnv:                   string(runtimeprofile.ProfileProduction),
		statusSummaryWriterEnabledEnv:     "true",
		generationRetentionEnabledEnv:     "false",
		changedSinceLinkEnabledEnv:        "true",
		poisonLivenessAutoRetryEnabledEnv: "true",
	}
	getenv := func(key string) string { return env[key] }

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	db := &fakeReducerBeginnerDB{}
	intentStore := postgres.NewSharedIntentStore(db)
	service, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentStore,
		stubCypherReader{},
		stubCypherReader{},
		getenv,
		nil,
		nil,
		logger,
		nil,
	)
	require.NoError(t, err)

	logOutput := logBuf.String()
	require.Contains(t, logOutput, "level=WARN")
	require.Contains(t, logOutput, "reducer general maintenance side runners disabled")
	require.Contains(t, logOutput, "generation retention")
	require.Contains(t, logOutput, "liveness sweep")
	require.Contains(t, logOutput, "poison recovery")
	require.Contains(t, logOutput, "status-summary maintenance")
	require.Contains(t, logOutput, "ESHU_REDUCER_MAINTENANCE_ENABLED=true")

	// General maintenance side runners must all be disabled on this lane.
	require.Nil(t, service.GenerationRetentionRunner)
	require.Nil(t, service.ChangedSinceLinkRunner)
	require.Nil(t, service.InfraInventoryReconcileRunner)
	require.Nil(t, service.ConfigArtifactWalkerRunner)
	require.Nil(t, service.GenerationLivenessRunner)
	require.Nil(t, service.PoisonLivenessRunner)
	require.Nil(t, service.GraphOrphanSweepRunner)
	require.Nil(t, service.CodeValueFlowStaleCleanupRunner)
	require.Nil(t, service.SearchVectorBuildRunner)
	require.Nil(t, service.SharedProjectionRunner)
	require.Nil(t, service.CodeCallProjectionRunner)
	require.Nil(t, service.RepoDependencyProjectionRunner)
	require.Nil(t, service.CodeReachabilityProjectionRunner)
	require.Nil(t, service.GraphProjectionPhaseRepairer)
	require.Nil(t, service.CollectorEvidenceSummaryMaintainer)
	require.Nil(t, service.CrossScopeCompletionRunner)
	require.Nil(t, service.ActivationObligationRunner)
	require.Nil(t, service.ProducerActivationRunner)

	// Vulnerability-lane maintainers stay enabled by default.
	require.NotNil(t, service.SupplyChainImpactWinnersMaintainer)
	require.NotNil(t, service.AdvisoryCatalogRollupMaintainer)

	// Status summary writer must also stay nil when maintenance is disabled.
	maintEnabled, err := maintenance.LoadReducerMaintenanceEnabled(getenv)
	require.NoError(t, err)
	withSummary, err := handlers.WithStatusSummaryWriter(service, maintEnabled, getenv, db, nil, nil, nil)
	require.NoError(t, err)
	require.Nil(t, withSummary.StatusSummaryWriter)
}

func TestBuildReducerServiceRejectsDisabledMaintenanceWithoutClaimDomainsInProduction(t *testing.T) {
	t.Parallel()

	for _, profile := range []string{"", string(runtimeprofile.ProfileProduction)} {
		profile := profile
		t.Run("profile_"+profile, func(t *testing.T) {
			t.Parallel()
			env := map[string]string{
				reducerMaintenanceEnabledEnv:           "false",
				queryProfileEnv:                        profile,
				activationObligationConsumerEnabledEnv: "false",
				producerActivationConsumerEnabledEnv:   "false",
			}
			db := &fakeReducerTransactionalDB{}
			_, err := buildReducerService(
				context.Background(),
				db,
				stubGraphExecutor{},
				stubCypherExecutor{},
				postgres.NewSharedIntentStore(db),
				stubCypherReader{},
				stubCypherReader{},
				func(key string) string { return env[key] },
				nil,
				nil,
				nil,
				nil,
			)
			require.Error(t, err)
			require.ErrorContains(t, err, reducerMaintenanceEnabledEnv)
			require.ErrorContains(t, err, reducerClaimDomainsEnv)
		})
	}

	t.Run("invalid boolean fails closed", func(t *testing.T) {
		t.Parallel()
		db := &fakeReducerTransactionalDB{}
		_, err := buildReducerService(
			context.Background(),
			db,
			stubGraphExecutor{},
			stubCypherExecutor{},
			postgres.NewSharedIntentStore(db),
			stubCypherReader{},
			stubCypherReader{},
			obligationConsumerDisabledGetenv(func(key string) string {
				if key == reducerMaintenanceEnabledEnv {
					return "not-a-bool"
				}
				return ""
			}),
			nil,
			nil,
			nil,
			nil,
		)
		require.ErrorContains(t, err, reducerMaintenanceEnabledEnv)
	})

	t.Run("allowed on explicit local profile without claim domains", func(t *testing.T) {
		t.Parallel()
		env := map[string]string{
			reducerMaintenanceEnabledEnv: "false",
			queryProfileEnv:              string(runtimeprofile.ProfileLocalAuthoritative),
		}
		db := &fakeReducerTransactionalDB{}
		service, err := buildReducerService(
			context.Background(),
			db,
			stubGraphExecutor{},
			stubCypherExecutor{},
			postgres.NewSharedIntentStore(db),
			stubCypherReader{},
			stubCypherReader{},
			func(key string) string { return env[key] },
			nil,
			nil,
			nil,
			nil,
		)
		require.NoError(t, err)
		require.Nil(t, service.GenerationRetentionRunner)
		require.Nil(t, service.SharedProjectionRunner)
	})
}

func TestBuildReducerServiceWinnersAndRollupLaneOptOuts(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		supplyChainImpactWinnersEnabledEnv:     "false",
		advisoryCatalogRollupEnabledEnv:        "false",
		activationObligationConsumerEnabledEnv: "false",
		producerActivationConsumerEnabledEnv:   "false",
	}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	db := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		postgres.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		func(key string) string { return env[key] },
		nil,
		nil,
		logger,
		nil,
	)
	require.NoError(t, err)
	require.Nil(t, service.SupplyChainImpactWinnersMaintainer)
	require.Nil(t, service.AdvisoryCatalogRollupMaintainer)
	// General maintenance runners stay active on the general lane.
	require.NotNil(t, service.GenerationRetentionRunner)
	require.NotNil(t, service.SharedProjectionRunner)
	require.NotNil(t, service.GraphOrphanSweepRunner)

	logOutput := logBuf.String()
	require.Contains(t, logOutput, "level=WARN")
	require.Contains(t, logOutput, "ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_ENABLED=false")
	require.Contains(t, logOutput, "supply-chain impact winners reconciliation and stale-access rebuild are stopped on this lane")
	require.Contains(t, logOutput, "ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_ENABLED=true")
	require.Contains(t, logOutput, "ESHU_ADVISORY_CATALOG_ROLLUP_ENABLED=false")
	require.Contains(t, logOutput, "advisory catalog rollup reconciliation is stopped on this lane")
	require.Contains(t, logOutput, "ESHU_ADVISORY_CATALOG_ROLLUP_ENABLED=true")
}
