// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"testing"
	"time"
)

func TestAssetDirtyTriggerConsumerConfigDefaultsAndOverrides(t *testing.T) {
	t.Parallel()

	cfg := loadAssetDirtyTriggerConsumerConfig(func(string) string { return "" }, true)
	if !cfg.Enabled || cfg.Workers != 2 || cfg.BatchSize != 32 ||
		cfg.LeaseDuration != 60*time.Second || cfg.PollInterval != 2*time.Second || cfg.BackoffDuration != 30*time.Second {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	env := map[string]string{
		assetDirtyTriggerConsumerEnabledEnv:       "false",
		assetDirtyTriggerConsumerWorkersEnv:       "4",
		assetDirtyTriggerConsumerBatchSizeEnv:     "64",
		assetDirtyTriggerConsumerLeaseDurationEnv: "90s",
		assetDirtyTriggerConsumerPollIntervalEnv:  "500ms",
		assetDirtyTriggerConsumerBackoffEnv:       "15s",
	}
	cfg = loadAssetDirtyTriggerConsumerConfig(func(k string) string { return env[k] }, true)
	if cfg.Enabled || cfg.Workers != 4 || cfg.BatchSize != 64 ||
		cfg.LeaseDuration != 90*time.Second || cfg.PollInterval != 500*time.Millisecond || cfg.BackoffDuration != 15*time.Second {
		t.Fatalf("unexpected overrides: %+v", cfg)
	}
	// Invalid/below-floor values preserve defaults.
	bad := map[string]string{
		assetDirtyTriggerConsumerWorkersEnv:       "0",
		assetDirtyTriggerConsumerBatchSizeEnv:     "-5",
		assetDirtyTriggerConsumerLeaseDurationEnv: "1s",
		assetDirtyTriggerConsumerPollIntervalEnv:  "10ms",
		assetDirtyTriggerConsumerBackoffEnv:       "100ms",
	}
	cfg = loadAssetDirtyTriggerConsumerConfig(func(k string) string { return bad[k] }, false)
	if cfg.Enabled || cfg.Workers != 2 || cfg.BatchSize != 32 ||
		cfg.LeaseDuration != 60*time.Second || cfg.PollInterval != 2*time.Second || cfg.BackoffDuration != 30*time.Second {
		t.Fatalf("invalid values did not preserve defaults: %+v", cfg)
	}
}

func TestAssetDirtyTriggerConsumerDomainDefaultAndStartGuard(t *testing.T) {
	t.Parallel()

	if !claimsSupplyChainImpactDomain(func(k string) string {
		if k == reducerClaimDomainsEnv {
			return "supply_chain_impact,code_call_materialization"
		}
		return ""
	}) {
		t.Fatal("expected claimsSupplyChainImpactDomain=true for supply_chain_impact lane")
	}
	if claimsSupplyChainImpactDomain(func(k string) string {
		if k == reducerClaimDomainsEnv {
			return "code_call_materialization"
		}
		return ""
	}) {
		t.Fatal("expected claimsSupplyChainImpactDomain=false for non-impact lane")
	}

	started := false
	wait := startSupplyChainImpactAssetDirtyTriggerConsumer(context.Background(), assetDirtyTriggerConsumerConfig{Enabled: false}, func(context.Context) error {
		started = true
		return nil
	}, nil)
	wait()
	if started {
		t.Fatal("disabled consumer started runner")
	}
}

func TestSupplyChainImpactStage2BConfigDefaultsFalseAndParsesOverrides(t *testing.T) {
	t.Parallel()

	cfg := loadSupplyChainImpactStage2BConfig(func(string) string { return "" })
	if cfg.AssetIndexBackfillEnabled || cfg.AssetOwnedEvaluationEnabled || cfg.VulnIntelCutoverEnabled {
		t.Fatalf("Stage 2B flags must default to false, got %+v", cfg)
	}
	env := map[string]string{
		assetIndexBackfillEnabledEnv:   "true",
		assetOwnedEvaluationEnabledEnv: "true",
		vulnIntelCutoverEnabledEnv:     "true",
	}
	cfg = loadSupplyChainImpactStage2BConfig(func(k string) string { return env[k] })
	if !cfg.AssetIndexBackfillEnabled || !cfg.AssetOwnedEvaluationEnabled || !cfg.VulnIntelCutoverEnabled {
		t.Fatalf("Stage 2B flags did not parse true overrides: %+v", cfg)
	}
}
