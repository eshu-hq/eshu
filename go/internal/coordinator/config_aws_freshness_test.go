// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"strings"
	"testing"
	"time"
)

func loadConfigWithAWSFreshnessMinInterval(value string) (Config, error) {
	return LoadConfig(func(key string) string {
		if key == "ESHU_WORKFLOW_COORDINATOR_AWS_FRESHNESS_MIN_INTERVAL" {
			return value
		}
		return ""
	})
}

// TestLoadConfigAWSFreshnessMinIntervalDefaultsToOneHour pins the #12470
// burst bound default: unset means one triggered run per activation per hour.
func TestLoadConfigAWSFreshnessMinIntervalDefaultsToOneHour(t *testing.T) {
	t.Parallel()

	cfg, err := loadConfigWithAWSFreshnessMinInterval("")
	if err != nil {
		t.Fatalf("LoadConfig() error = %v, want nil", err)
	}
	if cfg.AWSFreshnessMinInterval != time.Hour {
		t.Fatalf("AWSFreshnessMinInterval = %s, want 1h", cfg.AWSFreshnessMinInterval)
	}
	if got := (Service{Config: Config{}}).awsFreshnessMinInterval(); got != time.Hour {
		t.Fatalf("zero-config awsFreshnessMinInterval() = %s, want 1h", got)
	}
}

func TestLoadConfigAWSFreshnessMinIntervalAcceptsRange(t *testing.T) {
	t.Parallel()

	for value, want := range map[string]time.Duration{"1m": time.Minute, "90m": 90 * time.Minute, "24h": 24 * time.Hour} {
		cfg, err := loadConfigWithAWSFreshnessMinInterval(value)
		if err != nil {
			t.Fatalf("LoadConfig(%s) error = %v, want nil", value, err)
		}
		if cfg.AWSFreshnessMinInterval != want {
			t.Fatalf("AWSFreshnessMinInterval(%s) = %s, want %s", value, cfg.AWSFreshnessMinInterval, want)
		}
	}
}

// TestLoadConfigRefusesAWSFreshnessMinIntervalOutsideRange proves an invalid
// value fails startup instead of falling back to the default.
func TestLoadConfigRefusesAWSFreshnessMinIntervalOutsideRange(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"bogus", "59s", "0s", "-1h", "25h"} {
		_, err := loadConfigWithAWSFreshnessMinInterval(value)
		if err == nil || !strings.Contains(err.Error(), awsFreshnessMinIntervalEnv) {
			t.Fatalf("LoadConfig(%s) error = %v, want a refusal naming %s", value, err, awsFreshnessMinIntervalEnv)
		}
	}
}

// TestConfigValidateRefusesAWSFreshnessMinIntervalOutsideRange proves the
// range check also guards a Config built in code, not only the env loader:
// Validate refuses a bound outside 1m..24h. Zero is not in the set: it means
// unset and withDefaults fills the 1h default.
func TestConfigValidateRefusesAWSFreshnessMinIntervalOutsideRange(t *testing.T) {
	t.Parallel()

	cfg, err := loadConfigWithAWSFreshnessMinInterval("")
	if err != nil {
		t.Fatalf("LoadConfig() error = %v, want nil", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() with the default bound error = %v, want nil", err)
	}
	for _, interval := range []time.Duration{-time.Minute, 59 * time.Second, 24*time.Hour + time.Second} {
		invalid := cfg
		invalid.AWSFreshnessMinInterval = interval
		if err := invalid.Validate(); err == nil || !strings.Contains(err.Error(), awsFreshnessMinIntervalEnv) {
			t.Fatalf("Validate(%s) error = %v, want a refusal naming %s", interval, err, awsFreshnessMinIntervalEnv)
		}
	}
}
