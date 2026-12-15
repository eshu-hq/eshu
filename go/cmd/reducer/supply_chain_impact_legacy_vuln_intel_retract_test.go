// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"testing"
	"time"
)

// TestLegacyVulnIntelRetractConfigDefaultsAndOverrides pins the retraction
// sweep tuning: defaults keep each step WAL-paced, and operators can override
// batch sizes and poll interval via the environment.
func TestLegacyVulnIntelRetractConfigDefaultsAndOverrides(t *testing.T) {
	t.Parallel()

	cfg := loadLegacyVulnIntelRetractConfig(func(string) string { return "" })
	if cfg.Scopes != defaultLegacyVulnIntelRetractScopes || cfg.Rows != defaultLegacyVulnIntelRetractRows || cfg.Poll != defaultLegacyVulnIntelRetractPoll {
		t.Fatalf("defaults = %+v, want scopes=%d rows=%d poll=%v",
			cfg, defaultLegacyVulnIntelRetractScopes, defaultLegacyVulnIntelRetractRows, defaultLegacyVulnIntelRetractPoll)
	}
	env := map[string]string{
		legacyVulnIntelRetractScopesEnv: "20",
		legacyVulnIntelRetractRowsEnv:   "500",
		legacyVulnIntelRetractPollEnv:   time.Minute.String(),
	}
	cfg = loadLegacyVulnIntelRetractConfig(func(k string) string { return env[k] })
	if cfg.Scopes != 20 || cfg.Rows != 500 || cfg.Poll != time.Minute {
		t.Fatalf("overrides = %+v, want scopes=20 rows=500 poll=1m", cfg)
	}
}
