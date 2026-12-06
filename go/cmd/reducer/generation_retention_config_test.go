// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestLoadGenerationRetentionConfigDefaults(t *testing.T) {
	cfg := loadGenerationRetentionConfig(func(string) string { return "" })

	require.True(t, cfg.Enabled)
	require.Equal(t, time.Hour, cfg.Runner.PollInterval)
	require.Equal(t, 5, cfg.Runner.Policy.MinSupersededGenerations)
	require.Equal(t, 2, cfg.Runner.Policy.VulnIntelMinSupersededGenerations)
	require.Equal(t, 7*24*time.Hour, cfg.Runner.Policy.MaxSupersededAge)
	require.Equal(t, 24*time.Hour, cfg.Runner.Policy.DeactivatedMaxSupersededAge)
	require.Equal(t, 7*24*time.Hour, cfg.Runner.Policy.FailedMaxAge)
	require.Equal(t, 90*24*time.Hour, cfg.Runner.Policy.HardMaxSupersededAge)
	require.False(t, cfg.HardMaxSupersededAgeLifted)
	require.Equal(t, 100, cfg.Runner.Policy.BatchGenerationLimit)
	require.Equal(t, 100_000, cfg.Runner.Policy.BatchRowLimit)
	require.Equal(t, "global", cfg.Runner.Policy.PolicyScope)
	require.Equal(t, "global-default-v1", cfg.Runner.Policy.PolicyRevision)
	require.True(t, cfg.Runner.Policy.SearchIndexReindexEnabled)
	require.Equal(t, 30*time.Minute, cfg.Runner.Policy.SearchIndexReindexTimeout)
	require.Equal(t, 24*time.Hour, cfg.Runner.Policy.SearchIndexReindexCooldown)
	require.Equal(t, int64(4)<<30, cfg.Runner.Policy.SearchIndexReindexMinIndexBytes)
	require.Equal(t, int64(8)<<10, cfg.Runner.Policy.SearchIndexReindexMinIndexBytesPerRow)
	require.NoError(t, validateGenerationRetentionConfig(func(string) string { return "" }, cfg))
}

func TestLoadGenerationRetentionConfigOverrides(t *testing.T) {
	env := map[string]string{
		generationRetentionEnabledEnv:                               "true",
		generationRetentionPollIntervalEnv:                          "15m",
		generationRetentionMinSupersededGenerationsEnv:              "12",
		generationRetentionVulnIntelMinSupersededGenerationsEnv:     "3",
		generationRetentionMaxSupersededAgeEnv:                      "72h",
		generationRetentionDeactivatedMaxSupersededAgeEnv:           "48h",
		generationRetentionFailedMaxAgeEnv:                          "96h",
		generationRetentionHardMaxSupersededAgeEnv:                  "720h",
		generationRetentionBatchGenerationLimitEnv:                  "25",
		generationRetentionBatchRowLimitEnv:                         "5000",
		generationRetentionPolicyScopeEnv:                           "collector-kind",
		generationRetentionPolicyRevisionEnv:                        "revision-2",
		generationRetentionSearchIndexReindexEnabledEnv:             "false",
		generationRetentionSearchIndexReindexTimeoutEnv:             "15m",
		generationRetentionSearchIndexReindexCooldownEnv:            "12h",
		generationRetentionSearchIndexReindexMinIndexBytesEnv:       "8589934592",
		generationRetentionSearchIndexReindexMinIndexBytesPerRowEnv: "16384",
	}
	cfg := loadGenerationRetentionConfig(func(key string) string { return env[key] })

	require.True(t, cfg.Enabled)
	require.Equal(t, 15*time.Minute, cfg.Runner.PollInterval)
	require.Equal(t, 12, cfg.Runner.Policy.MinSupersededGenerations)
	require.Equal(t, 3, cfg.Runner.Policy.VulnIntelMinSupersededGenerations)
	require.Equal(t, 72*time.Hour, cfg.Runner.Policy.MaxSupersededAge)
	require.Equal(t, 48*time.Hour, cfg.Runner.Policy.DeactivatedMaxSupersededAge)
	require.Equal(t, 96*time.Hour, cfg.Runner.Policy.FailedMaxAge)
	require.Equal(t, 720*time.Hour, cfg.Runner.Policy.HardMaxSupersededAge)
	require.Equal(t, 25, cfg.Runner.Policy.BatchGenerationLimit)
	require.Equal(t, 5000, cfg.Runner.Policy.BatchRowLimit)
	require.Equal(t, "collector-kind", cfg.Runner.Policy.PolicyScope)
	require.Equal(t, "revision-2", cfg.Runner.Policy.PolicyRevision)
	require.False(t, cfg.Runner.Policy.SearchIndexReindexEnabled)
	require.Equal(t, 15*time.Minute, cfg.Runner.Policy.SearchIndexReindexTimeout)
	require.Equal(t, 12*time.Hour, cfg.Runner.Policy.SearchIndexReindexCooldown)
	require.Equal(t, int64(8)<<30, cfg.Runner.Policy.SearchIndexReindexMinIndexBytes)
	require.Equal(t, int64(16)<<10, cfg.Runner.Policy.SearchIndexReindexMinIndexBytesPerRow)
	require.NoError(t, validateGenerationRetentionConfig(func(key string) string { return env[key] }, cfg))
}

func TestLoadGenerationRetentionConfigRejectsHardCeilingBelowSoftAge(t *testing.T) {
	env := map[string]string{
		generationRetentionMaxSupersededAgeEnv:     "168h",
		generationRetentionHardMaxSupersededAgeEnv: "24h",
	}
	cfg := loadGenerationRetentionConfig(func(key string) string { return env[key] })

	require.ErrorContains(t,
		validateGenerationRetentionConfig(func(key string) string { return env[key] }, cfg),
		"ESHU_GENERATION_RETENTION_HARD_MAX_SUPERSEDED_AGE")
}

// TestLoadGenerationRetentionConfigDerivesHardCeilingFromLongSoftAge pins
// #7611: an unset hard ceiling resolves to the soft window when that is longer
// than 2160h, so a deployment that holds retention with a long soft window and
// never sets the hard ceiling still starts. The check runs before the Enabled
// early return, so the disabled local path must pass too.
func TestLoadGenerationRetentionConfigDerivesHardCeilingFromLongSoftAge(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
	}{
		{name: "enabled", env: map[string]string{
			generationRetentionMaxSupersededAgeEnv: "87600h",
		}},
		{name: "disabled local profile", env: map[string]string{
			generationRetentionEnabledEnv:          "false",
			generationRetentionMaxSupersededAgeEnv: "87600h",
			queryProfileEnv:                        "local_authoritative",
		}},
		{name: "invalid hard value falls back to derived", env: map[string]string{
			generationRetentionMaxSupersededAgeEnv:     "87600h",
			generationRetentionHardMaxSupersededAgeEnv: "abc",
		}},
		{name: "non-positive hard value falls back to derived", env: map[string]string{
			generationRetentionMaxSupersededAgeEnv:     "87600h",
			generationRetentionHardMaxSupersededAgeEnv: "-1h",
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(key string) string { return tc.env[key] }
			cfg := loadGenerationRetentionConfig(getenv)

			require.Equal(t, 87600*time.Hour, cfg.Runner.Policy.HardMaxSupersededAge)
			require.True(t, cfg.HardMaxSupersededAgeLifted)
			require.NoError(t, validateGenerationRetentionConfig(getenv, cfg))
		})
	}
}

// TestLoadGenerationRetentionConfigKeepsExplicitHardCeilingBelowSoftAgeFatal
// proves #7611 only changes the unset case: an explicit hard ceiling below a
// long soft window still fails closed.
func TestLoadGenerationRetentionConfigKeepsExplicitHardCeilingBelowSoftAgeFatal(t *testing.T) {
	env := map[string]string{
		generationRetentionMaxSupersededAgeEnv:     "87600h",
		generationRetentionHardMaxSupersededAgeEnv: "2160h",
	}
	getenv := func(key string) string { return env[key] }
	cfg := loadGenerationRetentionConfig(getenv)

	require.Equal(t, 2160*time.Hour, cfg.Runner.Policy.HardMaxSupersededAge)
	require.False(t, cfg.HardMaxSupersededAgeLifted)
	require.ErrorContains(t, validateGenerationRetentionConfig(getenv, cfg),
		"ESHU_GENERATION_RETENTION_HARD_MAX_SUPERSEDED_AGE")
}

func TestLoadGenerationRetentionConfigAllowsLocalDisable(t *testing.T) {
	cfg := loadGenerationRetentionConfig(func(key string) string {
		if key == generationRetentionEnabledEnv {
			return "false"
		}
		return ""
	})

	require.False(t, cfg.Enabled)
}

func TestGenerationRetentionRunnerForConfig(t *testing.T) {
	disabled := generationRetentionRunnerFor(&fakeReducerDB{}, nil, generationRetentionConfig{}, nil, nil)
	require.Nil(t, disabled)

	enabled := generationRetentionRunnerFor(&fakeReducerDB{}, nil, generationRetentionConfig{
		Enabled: true,
		Runner:  loadGenerationRetentionConfig(func(string) string { return "" }).Runner,
	}, nil, nil)
	require.NotNil(t, enabled)
	require.Equal(t, time.Hour, enabled.Config.PollInterval)
}

// fakeReducerBeginnerDB is a fakeReducerDB that can also begin transactions,
// as the production SQLDB and InstrumentedDB do.
type fakeReducerBeginnerDB struct{ fakeReducerDB }

func (*fakeReducerBeginnerDB) Begin(context.Context) (db.Transaction, error) {
	return nil, errors.New("not used")
}

// TestGenerationRetentionRunnerForWiresOrphanSweeper pins the #7427 PR2
// wiring: a database that can begin batch transactions gets the search index
// orphan sweeper; one that cannot keeps the runner without it.
func TestGenerationRetentionRunnerForWiresOrphanSweeper(t *testing.T) {
	cfg := generationRetentionConfig{
		Enabled: true,
		Runner:  loadGenerationRetentionConfig(func(string) string { return "" }).Runner,
	}
	require.Nil(t, generationRetentionRunnerFor(&fakeReducerDB{}, nil, cfg, nil, nil).OrphanSweeper)
	require.NotNil(t, generationRetentionRunnerFor(&fakeReducerBeginnerDB{}, nil, cfg, nil, nil).OrphanSweeper)
}

type fakeReducerConnDB struct{ fakeReducerBeginnerDB }

func (*fakeReducerConnDB) Conn(context.Context) (*sql.Conn, error) {
	return nil, errors.New("not used")
}

func TestGenerationRetentionRunnerForWiresPartitionReindexer(t *testing.T) {
	cfg := generationRetentionConfig{
		Enabled: true,
		Runner:  loadGenerationRetentionConfig(func(string) string { return "" }).Runner,
	}
	require.Nil(t, generationRetentionRunnerFor(&fakeReducerBeginnerDB{}, nil, cfg, nil, nil).PartitionReindexer)
	require.NotNil(t, generationRetentionRunnerFor(&fakeReducerConnDB{}, nil, cfg, nil, nil).PartitionReindexer)
}
