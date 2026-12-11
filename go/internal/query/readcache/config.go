// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readcache

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Environment variable names controlling query read caching and coalescing.
const (
	EnvEnabled        = "ESHU_QUERY_READ_CACHE_ENABLED"
	EnvTTL            = "ESHU_QUERY_READ_CACHE_TTL"
	EnvMaxEntries     = "ESHU_QUERY_READ_CACHE_MAX_ENTRIES"
	EnvMaxBytes       = "ESHU_QUERY_READ_CACHE_MAX_BYTES"
	EnvMaxEntryBytes  = "ESHU_QUERY_READ_CACHE_MAX_ENTRY_BYTES"
	EnvBackendTimeout = "ESHU_QUERY_READ_CACHE_BACKEND_TIMEOUT"
)

// Default and validation bounds for Config.
const (
	DefaultTTL            = 15 * time.Second
	MinTTL                = time.Duration(0)
	MaxTTL                = 60 * time.Second
	DefaultMaxEntries     = 2048
	DefaultMaxBytes       = int64(64 << 20) // 64 MiB
	DefaultMaxEntryBytes  = 2 << 20         // 2 MiB
	DefaultBackendTimeout = 30 * time.Second
	MinBackendTimeout     = 1 * time.Second
	MaxBackendTimeout     = 120 * time.Second
)

// Config controls query read-cache sizing, TTL, and singleflight backend bounds.
type Config struct {
	Enabled             bool
	TTL                 time.Duration
	MaxEntries          int
	MaxBytes            int64
	MaxEntryBytes       int
	BackendFetchTimeout time.Duration
}

// DefaultConfig returns the production defaults for the query read cache.
func DefaultConfig() Config {
	return Config{
		Enabled:             true,
		TTL:                 DefaultTTL,
		MaxEntries:          DefaultMaxEntries,
		MaxBytes:            DefaultMaxBytes,
		MaxEntryBytes:       DefaultMaxEntryBytes,
		BackendFetchTimeout: DefaultBackendTimeout,
	}
}

// Validate checks that every configured bound is within supported limits.
func (c Config) Validate() error {
	if c.TTL < MinTTL || c.TTL > MaxTTL {
		return fmt.Errorf("%s must be between %s and %s, got %s", EnvTTL, MinTTL, MaxTTL, c.TTL)
	}
	if c.MaxEntries < 1 {
		return fmt.Errorf("%s must be >= 1, got %d", EnvMaxEntries, c.MaxEntries)
	}
	if c.MaxBytes < 1 {
		return fmt.Errorf("%s must be >= 1, got %d", EnvMaxBytes, c.MaxBytes)
	}
	if c.MaxEntryBytes < 1 {
		return fmt.Errorf("%s must be >= 1, got %d", EnvMaxEntryBytes, c.MaxEntryBytes)
	}
	if c.BackendFetchTimeout < MinBackendTimeout || c.BackendFetchTimeout > MaxBackendTimeout {
		return fmt.Errorf("%s must be between %s and %s, got %s", EnvBackendTimeout, MinBackendTimeout, MaxBackendTimeout, c.BackendFetchTimeout)
	}
	return nil
}

// ConfigFromEnv parses and validates Config from environment variables.
// Unset or blank variables keep their DefaultConfig values; malformed or
// out-of-range values return a wrapped error so startup fails closed.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	cfg := DefaultConfig()
	if getenv == nil {
		return cfg, nil
	}

	if raw := strings.TrimSpace(getenv(EnvEnabled)); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("parse %s=%q: %w", EnvEnabled, raw, err)
		}
		cfg.Enabled = v
	}

	if raw := strings.TrimSpace(getenv(EnvTTL)); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("parse %s=%q: %w", EnvTTL, raw, err)
		}
		cfg.TTL = d
	}

	if raw := strings.TrimSpace(getenv(EnvMaxEntries)); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return Config{}, fmt.Errorf("parse %s=%q: %w", EnvMaxEntries, raw, err)
		}
		cfg.MaxEntries = n
	}

	if raw := strings.TrimSpace(getenv(EnvMaxBytes)); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("parse %s=%q: %w", EnvMaxBytes, raw, err)
		}
		cfg.MaxBytes = n
	}

	if raw := strings.TrimSpace(getenv(EnvMaxEntryBytes)); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return Config{}, fmt.Errorf("parse %s=%q: %w", EnvMaxEntryBytes, raw, err)
		}
		cfg.MaxEntryBytes = n
	}

	if raw := strings.TrimSpace(getenv(EnvBackendTimeout)); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("parse %s=%q: %w", EnvBackendTimeout, raw, err)
		}
		cfg.BackendFetchTimeout = d
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}
