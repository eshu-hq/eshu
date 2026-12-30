// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/registry"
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
		if k == ReducerClaimDomainsEnv {
			return "supply_chain_impact,code_call_materialization"
		}
		return ""
	}) {
		t.Fatal("expected claimsSupplyChainImpactDomain=true for supply_chain_impact lane")
	}
	if claimsSupplyChainImpactDomain(func(k string) string {
		if k == ReducerClaimDomainsEnv {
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

// TestSupplyChainImpactStage2BConfigDefaultsTrueAndParsesOverrides pins the
// #12921 promotion: unset env defaults all three Stage 2B-1 flags on, while
// an explicit false on any flag still opts that flag out for rollback.
func TestSupplyChainImpactStage2BConfigDefaultsTrueAndParsesOverrides(t *testing.T) {
	t.Parallel()

	cfg := loadSupplyChainImpactStage2BConfig(func(string) string { return "" })
	if !cfg.AssetIndexBackfillEnabled || !cfg.AssetOwnedEvaluationEnabled || !cfg.VulnIntelCutoverEnabled {
		t.Fatalf("Stage 2B flags must default to true, got %+v", cfg)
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
	off := map[string]string{
		assetIndexBackfillEnabledEnv:   "false",
		assetOwnedEvaluationEnabledEnv: "false",
		vulnIntelCutoverEnabledEnv:     "false",
	}
	cfg = loadSupplyChainImpactStage2BConfig(func(k string) string { return off[k] })
	if cfg.AssetIndexBackfillEnabled || cfg.AssetOwnedEvaluationEnabled || cfg.VulnIntelCutoverEnabled {
		t.Fatalf("explicit false must override each Stage 2B flag, got %+v", cfg)
	}
	// One explicit false opts out only that flag; the rest keep the default.
	partial := map[string]string{vulnIntelCutoverEnabledEnv: "false"}
	cfg = loadSupplyChainImpactStage2BConfig(func(k string) string { return partial[k] })
	if !cfg.AssetIndexBackfillEnabled || !cfg.AssetOwnedEvaluationEnabled || cfg.VulnIntelCutoverEnabled {
		t.Fatalf("single false override = %+v, want only cutover off", cfg)
	}
	// Unparsable values preserve the default-on posture.
	cfg = loadSupplyChainImpactStage2BConfig(func(string) string { return "not-a-bool" })
	if !cfg.AssetIndexBackfillEnabled || !cfg.AssetOwnedEvaluationEnabled || !cfg.VulnIntelCutoverEnabled {
		t.Fatalf("invalid values must preserve default true, got %+v", cfg)
	}
}

// TestWithSupplyChainImpactStage2BFlagsWiringDefaults proves the cmd/reducer
// wiring stamps the promoted defaults onto the handlers and still honors an
// explicit false opt-out. The handler struct zero value stays false, so
// internal/reducer unit tests remain isolated from the promoted defaults.
func TestWithSupplyChainImpactStage2BFlagsWiringDefaults(t *testing.T) {
	t.Parallel()

	handlers := WithSupplyChainImpactStage2BFlags(registry.SupplyChainSecurityHandlers{}, func(string) string { return "" })
	if !handlers.SupplyChainImpactAssetIndexBackfillEnabled ||
		!handlers.SupplyChainImpactAssetOwnedEvaluationEnabled ||
		!handlers.SupplyChainImpactVulnIntelCutoverEnabled {
		t.Fatalf("wired handlers must default all Stage 2B flags on, got %+v", handlers)
	}
	handlers = WithSupplyChainImpactStage2BFlags(registry.SupplyChainSecurityHandlers{}, func(string) string { return "false" })
	if handlers.SupplyChainImpactAssetIndexBackfillEnabled ||
		handlers.SupplyChainImpactAssetOwnedEvaluationEnabled ||
		handlers.SupplyChainImpactVulnIntelCutoverEnabled {
		t.Fatalf("explicit false must wire all Stage 2B flags off, got %+v", handlers)
	}
}
