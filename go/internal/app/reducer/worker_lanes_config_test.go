// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"slices"
	"strings"
	"testing"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/app/reducer/handlers"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"

	"github.com/stretchr/testify/require"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	runtimeprofile "github.com/eshu-hq/eshu/go/internal/runtime/profile"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestLoadReducerWorkerCountExplicitZeroEnablesMaintenanceOnly(t *testing.T) {
	t.Parallel()

	for _, backend := range []runtimecfg.GraphBackend{
		runtimecfg.GraphBackendNeo4j,
		runtimecfg.GraphBackendNeo4j,
	} {
		for _, raw := range []string{"0", " 0 "} {
			got := loadReducerWorkerCount(func(k string) string {
				if k == reducerWorkersEnv {
					return raw
				}
				return ""
			}, backend)
			require.Equal(t, 0, got, "backend=%s raw=%q", backend, raw)
		}

		for _, invalid := range []string{"", "-1", "-5", "not-a-number"} {
			got := loadReducerWorkerCount(func(k string) string {
				if k == reducerWorkersEnv {
					return invalid
				}
				return ""
			}, backend)
			require.GreaterOrEqual(t, got, 1, "backend=%s raw=%q should fall back to positive worker default", backend, invalid)
		}
	}
}

func TestLoadReducerBatchPrefetchDepthReturnsZeroWhenWorkersZero(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{"", "0", "8", "64"} {
		got := loadReducerBatchPrefetchDepth(func(k string) string {
			if k == reducerBatchPrefetchDepthEnv {
				return raw
			}
			return ""
		}, 0, 16)
		require.Equal(t, 0, got, "raw=%q with workers=0 must return 0", raw)
	}
}

func TestCodeReachabilityProjectionRunnerForHandlesZeroWorkersSafely(t *testing.T) {
	t.Parallel()

	db := &fakeReducerDB{}
	runner := codeReachabilityProjectionRunnerFor(db, worker.LoadConfig(func(string) string { return "" }), 0, func(string) string { return "" }, nil, nil)
	require.NotNil(t, runner)
	require.Equal(t, 0, runner.Config.Concurrency)
}

func TestBuildReducerServiceRejectsInvalidMaintenanceOnlyConfigurations(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		env          map[string]string
		wantContains []string
	}{
		{
			name: "workers=0 with maintenance disabled in production",
			env: map[string]string{
				reducerWorkersEnv:            "0",
				reducerMaintenanceEnabledEnv: "false",
				queryProfileEnv:              string(runtimeprofile.ProfileProduction),
			},
			wantContains: []string{reducerWorkersEnv, reducerMaintenanceEnabledEnv},
		},
		{
			name: "workers=0 with maintenance disabled even on local profile",
			env: map[string]string{
				reducerWorkersEnv:            "0",
				reducerMaintenanceEnabledEnv: "false",
				queryProfileEnv:              string(runtimeprofile.ProfileLocalAuthoritative),
			},
			wantContains: []string{reducerWorkersEnv, reducerMaintenanceEnabledEnv},
		},
		{
			name: "workers=0 with plural claim domains set",
			env: map[string]string{
				reducerWorkersEnv:            "0",
				reducerMaintenanceEnabledEnv: "true",
				reducerClaimDomainsEnv:       string(reducer.DomainSupplyChainImpact),
			},
			wantContains: []string{reducerWorkersEnv, reducerClaimDomainsEnv},
		},
		{
			name: "workers=0 with legacy singular claim domain set",
			env: map[string]string{
				reducerWorkersEnv:            "0",
				reducerMaintenanceEnabledEnv: "true",
				reducerClaimDomainEnv:        string(reducer.DomainSupplyChainImpact),
			},
			wantContains: []string{reducerWorkersEnv, reducerClaimDomainEnv},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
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
				obligationConsumerDisabledGetenv(func(key string) string { return tc.env[key] }),
				nil,
				nil,
				nil,
				nil,
			)
			require.Error(t, err)
			for _, sub := range tc.wantContains {
				require.ErrorContains(t, err, sub)
			}
		})
	}
}

func TestCanonicalWorkerLanesParseAndWireWithoutMaintenance(t *testing.T) {
	t.Parallel()

	lanes := reducer.CanonicalWorkerLanes()
	require.Len(t, lanes, 4)

	for _, lane := range lanes {
		lane := lane
		t.Run(lane.Name, func(t *testing.T) {
			t.Parallel()

			joined := strings.Join(reducerDomainStrings(lane.Domains), ",")
			env := map[string]string{
				reducerWorkersEnv:                  "4",
				reducerClaimDomainsEnv:             joined,
				reducerMaintenanceEnabledEnv:       "false",
				supplyChainImpactWinnersEnabledEnv: "false",
				advisoryCatalogRollupEnabledEnv:    "false",
				"ESHU_SECRET_LINES_REPAIR_ENABLED": "false",
				queryProfileEnv:                    string(runtimeprofile.ProfileProduction),
			}
			getenv := func(key string) string { return env[key] }

			parsed, err := loadReducerClaimDomains(getenv)
			require.NoError(t, err)
			require.True(t, slices.Equal(parsed, lane.Domains))

			repairCfg, err := loadSecretLinesRepairConfig(getenv)
			require.NoError(t, err)
			require.False(t, repairCfg.Enabled)

			// Disabled secret-lines repair must return nil pool without dialing Postgres.
			lockPool, err := openSecretLinesLockPool(context.Background(), repairCfg, getenv)
			require.NoError(t, err)
			require.Nil(t, lockPool)

			db := &fakeReducerBeginnerDB{}
			service, err := buildReducerService(
				context.Background(),
				db,
				stubGraphExecutor{},
				stubCypherExecutor{},
				postgres.NewSharedIntentStore(db),
				stubCypherReader{},
				stubCypherReader{},
				getenv,
				nil,
				nil,
				nil,
				nil,
			)
			require.NoError(t, err)
			require.False(t, service.MaintenanceOnly)
			require.Equal(t, 4, service.Workers)

			queue, ok := service.WorkSource.(reducerqueue.ReducerQueue)
			require.True(t, ok)
			require.True(t, slices.Equal(queue.ClaimDomains, lane.Domains))

			// All maintenance, winners, rollup, and status summary runners must be nil.
			require.Nil(t, service.SupplyChainImpactWinnersMaintainer)
			require.Nil(t, service.AdvisoryCatalogRollupMaintainer)
			require.Nil(t, service.GenerationRetentionRunner)
			require.Nil(t, service.SharedProjectionRunner)
			require.Nil(t, service.CodeCallProjectionRunner)
			require.Nil(t, service.RepoDependencyProjectionRunner)
			require.Nil(t, service.CodeReachabilityProjectionRunner)
			require.Nil(t, service.CollectorEvidenceSummaryMaintainer)
			require.Nil(t, service.CrossScopeCompletionRunner)
			require.Nil(t, service.GraphOrphanSweepRunner)

			maintEnabled, err := maintenance.LoadReducerMaintenanceEnabled(getenv)
			require.NoError(t, err)
			withSummary, err := handlers.WithStatusSummaryWriter(service, maintEnabled, getenv, db, nil, nil, nil)
			require.NoError(t, err)
			require.Nil(t, withSummary.StatusSummaryWriter)
		})
	}
}

func TestMaintenanceOnlyLaneWiresMaintenanceRunnersWithZeroWorkers(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		reducerWorkersEnv:                      "0",
		reducerMaintenanceEnabledEnv:           "true",
		supplyChainImpactWinnersEnabledEnv:     "true",
		advisoryCatalogRollupEnabledEnv:        "true",
		"ESHU_SECRET_LINES_REPAIR_ENABLED":     "true",
		activationObligationConsumerEnabledEnv: "false",
		producerActivationConsumerEnabledEnv:   "false",
	}
	getenv := func(key string) string { return env[key] }

	repairCfg, err := loadSecretLinesRepairConfig(getenv)
	require.NoError(t, err)
	require.True(t, repairCfg.Enabled)

	db := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		postgres.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		getenv,
		nil,
		nil,
		nil,
		nil,
	)
	require.NoError(t, err)
	require.True(t, service.MaintenanceOnly)
	require.Equal(t, 0, service.Workers)
	require.Equal(t, 0, service.BatchPrefetchDepth)

	// Maintenance, winners, rollup, and projection runners must all be wired.
	require.NotNil(t, service.SupplyChainImpactWinnersMaintainer)
	require.NotNil(t, service.AdvisoryCatalogRollupMaintainer)
	require.NotNil(t, service.GenerationRetentionRunner)
	require.NotNil(t, service.SharedProjectionRunner)
	require.NotNil(t, service.CodeCallProjectionRunner)
	require.NotNil(t, service.RepoDependencyProjectionRunner)
	require.NotNil(t, service.CodeReachabilityProjectionRunner)
	require.NotNil(t, service.CollectorEvidenceSummaryMaintainer)
	require.NotNil(t, service.CrossScopeCompletionRunner)
	require.NotNil(t, service.GraphOrphanSweepRunner)

	// #12925: the collector evidence maintainer runs incremental refreshes
	// between full resweeps only when the refresher and both watermark
	// lookups are wired; without them every cycle is a full fact scan.
	evidenceMaintainer := service.CollectorEvidenceSummaryMaintainer
	require.NotNil(t, evidenceMaintainer.Rebuilder)
	require.NotNil(t, evidenceMaintainer.Refresher)
	require.NotNil(t, evidenceMaintainer.Freshness)
	require.NotNil(t, evidenceMaintainer.FullFreshness)
}
