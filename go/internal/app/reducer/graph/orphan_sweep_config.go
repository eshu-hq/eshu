// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/orphan"
	sweeporphan "github.com/eshu-hq/eshu/go/internal/storage/cypher/sweep/orphan"
)

const (
	graphOrphanSweepEnabledEnv      = "ESHU_GRAPH_ORPHAN_SWEEP_ENABLED"
	graphOrphanSweepPollIntervalEnv = "ESHU_GRAPH_ORPHAN_SWEEP_POLL_INTERVAL"
	graphOrphanSweepTTLEnv          = "ESHU_GRAPH_ORPHAN_SWEEP_TTL"
	graphOrphanSweepBatchLimitEnv   = "ESHU_GRAPH_ORPHAN_SWEEP_BATCH_LIMIT"
	graphOrphanSweepCountLimitEnv   = "ESHU_GRAPH_ORPHAN_SWEEP_COUNT_LIMIT"
	graphOrphanSweepLeaseOwnerEnv   = "ESHU_GRAPH_ORPHAN_SWEEP_LEASE_OWNER"
	graphOrphanSweepLeaseTTLEnv     = "ESHU_GRAPH_ORPHAN_SWEEP_LEASE_TTL"

	defaultGraphOrphanSweepPollInterval = time.Hour
	defaultGraphOrphanSweepTTL          = 7 * 24 * time.Hour
	defaultGraphOrphanSweepBatchLimit   = 100
	defaultGraphOrphanSweepCountLimit   = 10_000
	// 10m so the lease outlasts the 300s graph write budget with margin
	// (#7047); mirrors orphan.defaultGraphOrphanSweepLeaseTTL.
	defaultGraphOrphanSweepLeaseTTL = 10 * time.Minute
)

// OrphanSweepConfig configures the bounded zero-relationship graph orphan sweep.
type OrphanSweepConfig struct {
	Enabled bool
	Runner  orphan.Config
}

// LoadOrphanSweepConfig reads the ESHU_GRAPH_ORPHAN_SWEEP_* settings.
func LoadOrphanSweepConfig(getenv func(string) string) OrphanSweepConfig {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	return OrphanSweepConfig{
		Enabled: loadBoolOrDefault(getenv, graphOrphanSweepEnabledEnv, true),
		Runner: orphan.Config{
			PollInterval: loadDurationOrDefault(getenv, graphOrphanSweepPollIntervalEnv, defaultGraphOrphanSweepPollInterval),
			LeaseOwner:   loadStringOrDefault(getenv, graphOrphanSweepLeaseOwnerEnv, defaultGraphOrphanSweepLeaseOwner()),
			LeaseTTL:     loadDurationOrDefault(getenv, graphOrphanSweepLeaseTTLEnv, defaultGraphOrphanSweepLeaseTTL),
			Policy: orphan.Policy{
				OrphanTTL:  loadDurationOrDefault(getenv, graphOrphanSweepTTLEnv, defaultGraphOrphanSweepTTL),
				BatchLimit: loadPositiveIntOrDefault(getenv, graphOrphanSweepBatchLimitEnv, defaultGraphOrphanSweepBatchLimit),
				CountLimit: loadPositiveIntOrDefault(getenv, graphOrphanSweepCountLimitEnv, defaultGraphOrphanSweepCountLimit),
				Labels:     defaultGraphOrphanSweepLabels(),
			},
		},
	}
}

func defaultGraphOrphanSweepLabels() []string {
	labels := sweeporphan.DefaultOrphanSweepLabels()
	values := make([]string, 0, len(labels))
	for _, label := range labels {
		values = append(values, string(label))
	}
	return values
}

func defaultGraphOrphanSweepLeaseOwner() string {
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "unknown-host"
	}
	return fmt.Sprintf("graph-orphan-sweep-runner:%s:%d", hostname, os.Getpid())
}

func loadStringOrDefault(getenv func(string) string, key string, defaultValue string) string {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return defaultValue
	}
	return raw
}

func loadDurationOrDefault(getenv func(string) string, key string, defaultValue time.Duration) time.Duration {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return defaultValue
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		return defaultValue
	}
	return value
}

func loadPositiveIntOrDefault(getenv func(string) string, key string, defaultValue int) int {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return defaultValue
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return defaultValue
	}
	return value
}

func loadBoolOrDefault(getenv func(string) string, key string, defaultValue bool) bool {
	raw := strings.TrimSpace(strings.ToLower(getenv(key)))
	switch raw {
	case "":
		return defaultValue
	case "1", "true", "t", "yes", "y", "on":
		return true
	case "0", "false", "f", "no", "n", "off":
		return false
	default:
		return defaultValue
	}
}
