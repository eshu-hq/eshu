// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

// TestLoadRuntimeConfigDefaultsClaimLeaseToNVDEnvelope pins the lane-B code
// knob for eshu-hq/eshu#10446 (option B: 600s NVD claim envelope with
// coherent lease TTL). The extracted worker's lease fallback must cover the
// measured NVD walk floor (>=546s for the 4566-record / 92-page head window),
// so an unset ESHU_COMPONENT_COLLECTOR_CLAIM_LEASE_TTL can never shrink the
// satellite envelope back to the 60s workflow default that wedged the
// rolling NVD stream on context-deadline launch failures.
func TestLoadRuntimeConfigDefaultsClaimLeaseToNVDEnvelope(t *testing.T) {
	t.Parallel()

	componentHome := t.TempDir()
	configPath := writeComponentExtensionConfig(t)
	installEnabledComponent(t, componentHome, "process", configPath)

	config, err := loadRuntimeConfig(mapEnv(map[string]string{
		envComponentHome:            componentHome,
		envComponentTrustMode:       component.TrustModeAllowlist,
		envComponentAllowIDs:        "dev.eshu.examples.scorecard",
		envComponentAllowPublishers: "eshu-hq",
		envComponentCoreVersion:     "dev",
		envCollectorInstanceID:      "scorecard-local",
		envCollectorOwnerID:         "component-owner-a",
	}))
	if err != nil {
		t.Fatalf("loadRuntimeConfig() error = %v, want nil", err)
	}
	// Changed knob: the extracted-worker lease fallback. The deployed
	// overlay carries the matching per-activation value on the
	// vulnerability-intelligence worker; the fallback must agree so an
	// unset env keeps the ruled envelope instead of restoring the
	// shorter wedge.
	if got, want := config.ClaimLeaseTTL, 600*time.Second; got != want {
		t.Fatalf("ClaimLeaseTTL = %v, want %v (ruled 600s NVD envelope, eshu-hq/eshu#10446)", got, want)
	}
	// Coherent lease: the heartbeat fallback must stay well under the lease
	// so the worker keeps renewing through a full ~546s+ paced walk.
	if config.HeartbeatInterval >= config.ClaimLeaseTTL {
		t.Fatalf("HeartbeatInterval = %v must be less than ClaimLeaseTTL = %v", config.HeartbeatInterval, config.ClaimLeaseTTL)
	}
	// Decoupled execution ceiling (#12854): defaults to 30m (> 600s lease TTL).
	if got, want := config.MaxExecutionDuration, 30*time.Minute; got != want {
		t.Fatalf("MaxExecutionDuration = %v, want %v", got, want)
	}
}

func TestLoadRuntimeConfigMaxExecutionDurationOverridesAndValidation(t *testing.T) {
	t.Parallel()

	componentHome := t.TempDir()
	configPath := writeComponentExtensionConfig(t)
	installEnabledComponent(t, componentHome, "process", configPath)

	base := func(extra map[string]string) map[string]string {
		env := map[string]string{
			envComponentHome:            componentHome,
			envComponentTrustMode:       component.TrustModeAllowlist,
			envComponentAllowIDs:        "dev.eshu.examples.scorecard",
			envComponentAllowPublishers: "eshu-hq",
			envComponentCoreVersion:     "dev",
			envCollectorInstanceID:      "scorecard-local",
			envCollectorOwnerID:         "component-owner-a",
		}
		for k, v := range extra {
			env[k] = v
		}
		return env
	}

	// Explicit override applies directly.
	cfg, err := loadRuntimeConfig(mapEnv(base(map[string]string{
		envCollectorMaxExecutionDuration: "45m",
	})))
	if err != nil {
		t.Fatalf("loadRuntimeConfig(45m) error = %v", err)
	}
	if got, want := cfg.MaxExecutionDuration, 45*time.Minute; got != want {
		t.Fatalf("MaxExecutionDuration = %v, want %v", got, want)
	}

	// When unset, fallback never shrinks below a larger configured lease TTL.
	cfg, err = loadRuntimeConfig(mapEnv(base(map[string]string{
		envCollectorClaimLeaseTTL: "45m",
	})))
	if err != nil {
		t.Fatalf("loadRuntimeConfig(lease=45m) error = %v", err)
	}
	if got, want := cfg.MaxExecutionDuration, 45*time.Minute; got != want {
		t.Fatalf("MaxExecutionDuration = %v, want %v (at least ClaimLeaseTTL)", got, want)
	}

	// Non-positive or malformed duration fails startup naming the variable.
	for _, raw := range []string{"0s", "-5m", "not-a-duration"} {
		if _, err := loadRuntimeConfig(mapEnv(base(map[string]string{
			envCollectorMaxExecutionDuration: raw,
		}))); err == nil {
			t.Fatalf("loadRuntimeConfig(%q) error = nil, want rejection", raw)
		}
	}
}

func TestLoadRuntimeConfigFactQuotaOverride(t *testing.T) {
	t.Parallel()

	componentHome := t.TempDir()
	configPath := writeComponentExtensionConfig(t)
	installEnabledComponent(t, componentHome, "process", configPath)

	base := func(extra map[string]string) map[string]string {
		env := map[string]string{
			envComponentHome:            componentHome,
			envComponentTrustMode:       component.TrustModeAllowlist,
			envComponentAllowIDs:        "dev.eshu.examples.scorecard",
			envComponentAllowPublishers: "eshu-hq",
			envComponentCoreVersion:     "dev",
			envCollectorInstanceID:      "scorecard-local",
			envCollectorOwnerID:         "component-owner-a",
		}
		for k, v := range extra {
			env[k] = v
		}
		return env
	}

	cfg, err := loadRuntimeConfig(mapEnv(base(nil)))
	if err != nil {
		t.Fatalf("loadRuntimeConfig() error = %v, want nil", err)
	}
	if cfg.FactQuotaOverride.MaxFactsPerGeneration != nil {
		t.Fatalf("FactQuotaOverride = %+v, want unset when env is blank", cfg.FactQuotaOverride)
	}

	cfg, err = loadRuntimeConfig(mapEnv(base(map[string]string{
		envComponentQuotaMaxFactsPerGeneration: "7",
	})))
	if err != nil {
		t.Fatalf("loadRuntimeConfig(7) error = %v, want nil", err)
	}
	if cfg.FactQuotaOverride.MaxFactsPerGeneration == nil || *cfg.FactQuotaOverride.MaxFactsPerGeneration != 7 {
		t.Fatalf("FactQuotaOverride = %+v, want maxFactsPerGeneration 7", cfg.FactQuotaOverride)
	}

	for _, raw := range []string{"0", "-3", "nope"} {
		if _, err := loadRuntimeConfig(mapEnv(base(map[string]string{
			envComponentQuotaMaxFactsPerGeneration: raw,
		}))); err == nil {
			t.Fatalf("loadRuntimeConfig(%q) error = nil, want rejection", raw)
		}
	}
}
