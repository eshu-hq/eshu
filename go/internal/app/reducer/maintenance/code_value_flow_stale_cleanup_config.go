// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/value/cleanup"
)

const (
	codeValueFlowStaleCleanupEnabledEnv          = "ESHU_CODE_VALUE_FLOW_STALE_CLEANUP_ENABLED"
	codeValueFlowStaleCleanupPollIntervalEnv     = "ESHU_CODE_VALUE_FLOW_STALE_CLEANUP_POLL_INTERVAL"
	codeValueFlowStaleCleanupScopeBatchLimitEnv  = "ESHU_CODE_VALUE_FLOW_STALE_CLEANUP_SCOPE_BATCH_LIMIT"
	codeValueFlowStaleCleanupDeleteBatchLimitEnv = "ESHU_CODE_VALUE_FLOW_STALE_CLEANUP_DELETE_BATCH_LIMIT"
	codeValueFlowStaleCleanupLeaseOwnerEnv       = "ESHU_CODE_VALUE_FLOW_STALE_CLEANUP_LEASE_OWNER"
	codeValueFlowStaleCleanupLeaseTTLEnv         = "ESHU_CODE_VALUE_FLOW_STALE_CLEANUP_LEASE_TTL"

	defaultCodeValueFlowStaleCleanupPollInterval     = time.Hour
	defaultCodeValueFlowStaleCleanupScopeBatchLimit  = 100
	defaultCodeValueFlowStaleCleanupDeleteBatchLimit = 500
	// 10m so the lease outlasts the 300s graph write budget with margin
	// (#7047); mirrors cleanup.defaultLeaseTTL.
	defaultCodeValueFlowStaleCleanupLeaseTTL = 10 * time.Minute
)

// CodeValueFlowStaleCleanupConfig configures the periodic code value-flow stale
// cleanup runner.
type CodeValueFlowStaleCleanupConfig struct {
	Enabled bool
	Runner  cleanup.RunnerConfig
}

// LoadCodeValueFlowStaleCleanupConfig parses code value-flow stale cleanup
// settings from getenv with production defaults.
func LoadCodeValueFlowStaleCleanupConfig(getenv func(string) string) CodeValueFlowStaleCleanupConfig {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	return CodeValueFlowStaleCleanupConfig{
		Enabled: LoadBoolOrDefault(getenv, codeValueFlowStaleCleanupEnabledEnv, true),
		Runner: cleanup.RunnerConfig{
			PollInterval: LoadDurationOrDefault(
				getenv,
				codeValueFlowStaleCleanupPollIntervalEnv,
				defaultCodeValueFlowStaleCleanupPollInterval,
			),
			LeaseOwner: LoadStringOrDefault(
				getenv,
				codeValueFlowStaleCleanupLeaseOwnerEnv,
				defaultCodeValueFlowStaleCleanupLeaseOwner(),
			),
			LeaseTTL: LoadDurationOrDefault(
				getenv,
				codeValueFlowStaleCleanupLeaseTTLEnv,
				defaultCodeValueFlowStaleCleanupLeaseTTL,
			),
			ScopeBatchLimit: LoadPositiveIntOrDefault(
				getenv,
				codeValueFlowStaleCleanupScopeBatchLimitEnv,
				defaultCodeValueFlowStaleCleanupScopeBatchLimit,
			),
			DeleteBatchLimit: LoadPositiveIntOrDefault(
				getenv,
				codeValueFlowStaleCleanupDeleteBatchLimitEnv,
				defaultCodeValueFlowStaleCleanupDeleteBatchLimit,
			),
		},
	}
}

func defaultCodeValueFlowStaleCleanupLeaseOwner() string {
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "unknown-host"
	}
	return fmt.Sprintf("code-value-flow-stale-cleanup-runner:%s:%d", hostname, os.Getpid())
}
