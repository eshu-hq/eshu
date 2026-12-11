// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readcache

import (
	"testing"
	"time"
)

func TestConfigFromEnvDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := ConfigFromEnv(nil)
	if err != nil {
		t.Fatalf("ConfigFromEnv(nil) error = %v", err)
	}
	want := DefaultConfig()
	if cfg != want {
		t.Fatalf("ConfigFromEnv(nil) = %+v, want %+v", cfg, want)
	}

	cfg, err = ConfigFromEnv(func(string) string { return "   " })
	if err != nil {
		t.Fatalf("ConfigFromEnv(blank) error = %v", err)
	}
	if cfg != want {
		t.Fatalf("ConfigFromEnv(blank) = %+v, want %+v", cfg, want)
	}
}

func TestConfigFromEnvOverrides(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		EnvEnabled:        "false",
		EnvTTL:            "0s",
		EnvMaxEntries:     "512",
		EnvMaxBytes:       "1048576",
		EnvMaxEntryBytes:  "65536",
		EnvBackendTimeout: "120s",
	}
	cfg, err := ConfigFromEnv(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("ConfigFromEnv() error = %v", err)
	}
	if cfg.Enabled {
		t.Fatalf("Enabled = true, want false")
	}
	if cfg.TTL != 0 {
		t.Fatalf("TTL = %s, want 0s", cfg.TTL)
	}
	if cfg.MaxEntries != 512 {
		t.Fatalf("MaxEntries = %d, want 512", cfg.MaxEntries)
	}
	if cfg.MaxBytes != 1048576 {
		t.Fatalf("MaxBytes = %d, want 1048576", cfg.MaxBytes)
	}
	if cfg.MaxEntryBytes != 65536 {
		t.Fatalf("MaxEntryBytes = %d, want 65536", cfg.MaxEntryBytes)
	}
	if cfg.BackendFetchTimeout != 120*time.Second {
		t.Fatalf("BackendFetchTimeout = %s, want 120s", cfg.BackendFetchTimeout)
	}
}

func TestConfigFromEnvRejectsInvalidValues(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		env  map[string]string
	}{
		{name: "bad_enabled", env: map[string]string{EnvEnabled: "yes"}},
		{name: "bad_ttl_syntax", env: map[string]string{EnvTTL: "15"}},
		{name: "ttl_negative", env: map[string]string{EnvTTL: "-1s"}},
		{name: "ttl_too_high", env: map[string]string{EnvTTL: "61s"}},
		{name: "bad_max_entries", env: map[string]string{EnvMaxEntries: "abc"}},
		{name: "zero_max_entries", env: map[string]string{EnvMaxEntries: "0"}},
		{name: "bad_max_bytes", env: map[string]string{EnvMaxBytes: "abc"}},
		{name: "zero_max_bytes", env: map[string]string{EnvMaxBytes: "0"}},
		{name: "bad_max_entry_bytes", env: map[string]string{EnvMaxEntryBytes: "abc"}},
		{name: "zero_max_entry_bytes", env: map[string]string{EnvMaxEntryBytes: "0"}},
		{name: "bad_timeout_syntax", env: map[string]string{EnvBackendTimeout: "fast"}},
		{name: "timeout_too_low", env: map[string]string{EnvBackendTimeout: "500ms"}},
		{name: "timeout_too_high", env: map[string]string{EnvBackendTimeout: "121s"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := ConfigFromEnv(func(k string) string { return tc.env[k] }); err == nil {
				t.Fatalf("ConfigFromEnv(%v) error = nil, want non-nil", tc.env)
			}
		})
	}
}
