// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"strings"
	"testing"
	"time"
)

func testIntakeEnv(values map[string]string) func(string) string {
	return func(key string) string {
		return values[key]
	}
}

// The intake host fails closed without a Bearer: an intake API without
// authentication must never serve.
func TestLoadWebhookIntakeConfigRequiresToken(t *testing.T) {
	t.Parallel()

	for name, values := range map[string]map[string]string{
		"missing": {},
		"empty":   {"ESHU_WEBHOOK_INTAKE_TOKEN": ""},
		"blank":   {"ESHU_WEBHOOK_INTAKE_TOKEN": "   "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if _, err := loadWebhookIntakeConfig(testIntakeEnv(values)); err == nil {
				t.Fatal("loadWebhookIntakeConfig() error = nil, want fail-closed error")
			}
		})
	}
}

func TestLoadWebhookIntakeConfigDefaultsBodyCap(t *testing.T) {
	t.Parallel()

	cfg, err := loadWebhookIntakeConfig(testIntakeEnv(map[string]string{
		"ESHU_WEBHOOK_INTAKE_TOKEN": "serve-token",
	}))
	if err != nil {
		t.Fatalf("loadWebhookIntakeConfig() error = %v, want nil", err)
	}
	if cfg.IntakeToken != "serve-token" {
		t.Fatalf("IntakeToken = %q, want %q", cfg.IntakeToken, "serve-token")
	}
	if cfg.MaxRequestBodyBytes != defaultMaxWebhookIntakeBodyBytes {
		t.Fatalf("MaxRequestBodyBytes = %d, want %d", cfg.MaxRequestBodyBytes, int64(defaultMaxWebhookIntakeBodyBytes))
	}
}

func TestLoadWebhookIntakeConfigHonorsBodyCap(t *testing.T) {
	t.Parallel()

	cfg, err := loadWebhookIntakeConfig(testIntakeEnv(map[string]string{
		"ESHU_WEBHOOK_INTAKE_TOKEN":   "serve-token",
		"ESHU_WEBHOOK_MAX_BODY_BYTES": "2048",
	}))
	if err != nil {
		t.Fatalf("loadWebhookIntakeConfig() error = %v, want nil", err)
	}
	if cfg.MaxRequestBodyBytes != 2048 {
		t.Fatalf("MaxRequestBodyBytes = %d, want 2048", cfg.MaxRequestBodyBytes)
	}
}

func TestLoadWebhookIntakeConfigRejectsNonPositiveBodyCap(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{"0", "-10", "not-a-number"} {
		if _, err := loadWebhookIntakeConfig(testIntakeEnv(map[string]string{
			"ESHU_WEBHOOK_INTAKE_TOKEN":   "serve-token",
			"ESHU_WEBHOOK_MAX_BODY_BYTES": raw,
		})); err == nil {
			t.Fatalf("loadWebhookIntakeConfig(body=%q) error = nil, want positive-bytes error", raw)
		}
	}
}

// The Bearer value must never appear in an error: config failures are
// operator-visible and the token lives in a secret only.
func TestLoadWebhookIntakeConfigNeverLeaksToken(t *testing.T) {
	t.Parallel()

	const token = "super-secret-intake-token"
	_, err := loadWebhookIntakeConfig(testIntakeEnv(map[string]string{
		"ESHU_WEBHOOK_INTAKE_TOKEN":   token,
		"ESHU_WEBHOOK_MAX_BODY_BYTES": "0",
	}))
	if err == nil {
		t.Fatal("loadWebhookIntakeConfig() error = nil, want body-cap error")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("error %q contains the Bearer, want redacted", err.Error())
	}
}

func TestLoadWebhookIntakeConfigClaimPlaneURL(t *testing.T) {
	t.Parallel()

	t.Run("unset_is_allowed", func(t *testing.T) {
		t.Parallel()
		cfg, err := loadWebhookIntakeConfig(testIntakeEnv(map[string]string{
			"ESHU_WEBHOOK_INTAKE_TOKEN": "serve-token",
		}))
		if err != nil {
			t.Fatalf("loadWebhookIntakeConfig() error = %v", err)
		}
		if cfg.ClaimPlaneURL != "" {
			t.Fatalf("ClaimPlaneURL = %q, want empty", cfg.ClaimPlaneURL)
		}
	})

	t.Run("normalizes_trailing_slash", func(t *testing.T) {
		t.Parallel()
		cfg, err := loadWebhookIntakeConfig(testIntakeEnv(map[string]string{
			"ESHU_WEBHOOK_INTAKE_TOKEN":     "serve-token",
			"ESHU_WORKFLOW_CLAIM_PLANE_URL": " https://workflow.internal:8443/ ",
		}))
		if err != nil {
			t.Fatalf("loadWebhookIntakeConfig() error = %v", err)
		}
		if cfg.ClaimPlaneURL != "https://workflow.internal:8443" {
			t.Fatalf("ClaimPlaneURL = %q, want https://workflow.internal:8443", cfg.ClaimPlaneURL)
		}
	})

	for name, raw := range map[string]string{
		"bad_scheme":    "ftp://workflow:8080",
		"credentials":   "http://user:secret-pass@workflow:8080",
		"missing_host":  "http://",
		"non_ascii":     "http://wörkflow:8080",
		"bad_port_zero": "http://workflow:0",
		"bad_port_high": "http://workflow:70000",
		"query":         "http://workflow:8080?x=1",
		"fragment":      "http://workflow:8080#frag",
		"path":          "http://workflow:8080/api",
	} {
		t.Run("rejects_"+name, func(t *testing.T) {
			t.Parallel()
			_, err := loadWebhookIntakeConfig(testIntakeEnv(map[string]string{
				"ESHU_WEBHOOK_INTAKE_TOKEN":     "serve-token",
				"ESHU_WORKFLOW_CLAIM_PLANE_URL": raw,
			}))
			if err == nil {
				t.Fatalf("loadWebhookIntakeConfig(%s=%q) error = nil, want error", envClaimPlaneURL, raw)
			}
			if !strings.Contains(err.Error(), envClaimPlaneURL) {
				t.Fatalf("error %q does not name %s", err.Error(), envClaimPlaneURL)
			}
			if strings.Contains(err.Error(), "secret-pass") {
				t.Fatalf("error %q leaked credential", err.Error())
			}
		})
	}
}

func TestLoadWebhookIntakeConfigAWSFreshnessMinInterval(t *testing.T) {
	t.Parallel()

	cfg, err := loadWebhookIntakeConfig(testIntakeEnv(map[string]string{
		"ESHU_WEBHOOK_INTAKE_TOKEN": "serve-token",
	}))
	if err != nil {
		t.Fatalf("default loadWebhookIntakeConfig() error = %v", err)
	}
	if cfg.AWSComponentMinInterval != time.Hour {
		t.Fatalf("default AWSComponentMinInterval = %s, want 1h", cfg.AWSComponentMinInterval)
	}

	cfgCustom, err := loadWebhookIntakeConfig(testIntakeEnv(map[string]string{
		"ESHU_WEBHOOK_INTAKE_TOKEN":                            "serve-token",
		"ESHU_WORKFLOW_COORDINATOR_AWS_FRESHNESS_MIN_INTERVAL": "15m",
	}))
	if err != nil {
		t.Fatalf("custom loadWebhookIntakeConfig() error = %v", err)
	}
	if cfgCustom.AWSComponentMinInterval != 15*time.Minute {
		t.Fatalf("custom AWSComponentMinInterval = %s, want 15m", cfgCustom.AWSComponentMinInterval)
	}

	for name, raw := range map[string]string{
		"too_short": "30s",
		"too_long":  "25h",
		"negative":  "-5m",
		"invalid":   "not-a-duration",
	} {
		t.Run("rejects_"+name, func(t *testing.T) {
			t.Parallel()
			_, err := loadWebhookIntakeConfig(testIntakeEnv(map[string]string{
				"ESHU_WEBHOOK_INTAKE_TOKEN":                            "serve-token",
				"ESHU_WORKFLOW_COORDINATOR_AWS_FRESHNESS_MIN_INTERVAL": raw,
			}))
			if err == nil {
				t.Fatalf("loadWebhookIntakeConfig(%s=%q) error = nil, want error", envAWSFreshnessMinInterval, raw)
			}
			if !strings.Contains(err.Error(), envAWSFreshnessMinInterval) {
				t.Fatalf("error %q does not name %s", err.Error(), envAWSFreshnessMinInterval)
			}
		})
	}
}

// TestWebhookIntakeConfigFromEnvDarkByDefault pins the ingester gate:
// with neither the listen address nor the Bearer set, the intake lane
// stays dark and the ingester runs collector/projector only.
func TestWebhookIntakeConfigFromEnvDarkByDefault(t *testing.T) {
	t.Parallel()

	cfg, err := webhookIntakeConfigFromEnv(testIntakeEnv(map[string]string{}))
	if err != nil {
		t.Fatalf("webhookIntakeConfigFromEnv() error = %v, want nil (dark lane)", err)
	}
	if cfg != nil {
		t.Fatalf("webhookIntakeConfigFromEnv() = %+v, want nil (dark lane)", cfg)
	}
}

// TestWebhookIntakeConfigFromEnvHalfWiredFailsClosed pins the other
// half of the gate: exactly one of listen/token set must refuse
// startup, so the ingester never claims work behind an intake surface
// it cannot serve (or serves unauthenticated).
func TestWebhookIntakeConfigFromEnvHalfWiredFailsClosed(t *testing.T) {
	t.Parallel()

	for name, values := range map[string]map[string]string{
		"token without listen": {"ESHU_WEBHOOK_INTAKE_TOKEN": "satellite-secret"},
		"listen without token": {"ESHU_WEBHOOK_INTAKE_LISTEN": "127.0.0.1:8080"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg, err := webhookIntakeConfigFromEnv(testIntakeEnv(values))
			if err == nil {
				t.Fatalf("webhookIntakeConfigFromEnv() = %+v, nil error; want fail-closed", cfg)
			}
			if strings.Contains(err.Error(), "satellite-secret") {
				t.Fatalf("error leaks the Bearer: %v", err)
			}
		})
	}
}

// TestWebhookIntakeConfigFromEnvEnabled pins the enabled path: both
// variables set yield a config carrying the listen address alongside
// the parsed intake settings, and a malformed listen address (paired
// positive case below) fails closed.
func TestWebhookIntakeConfigFromEnvEnabled(t *testing.T) {
	t.Parallel()

	cfg, err := webhookIntakeConfigFromEnv(testIntakeEnv(map[string]string{
		"ESHU_WEBHOOK_INTAKE_LISTEN": "127.0.0.1:8080",
		"ESHU_WEBHOOK_INTAKE_TOKEN":  "satellite-secret",
	}))
	if err != nil {
		t.Fatalf("webhookIntakeConfigFromEnv() error = %v, want nil", err)
	}
	if cfg == nil || cfg.ListenAddr != "127.0.0.1:8080" || cfg.IntakeToken != "satellite-secret" {
		t.Fatalf("webhookIntakeConfigFromEnv() = %+v, want listen+token carried through", cfg)
	}

	if _, err := webhookIntakeConfigFromEnv(testIntakeEnv(map[string]string{
		"ESHU_WEBHOOK_INTAKE_LISTEN": "not-a-listen-addr",
		"ESHU_WEBHOOK_INTAKE_TOKEN":  "satellite-secret",
	})); err == nil {
		t.Fatal("webhookIntakeConfigFromEnv(malformed listen) error = nil, want fail-closed")
	}
}
