// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/projection"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/phase/repair"
	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
)

var projectionLeaseOwnerBootNonce = newProjectionLeaseOwnerBootNonce()

const (
	codeCallProjectionPollIntervalEnv        = "ESHU_CODE_CALL_PROJECTION_POLL_INTERVAL"
	codeCallProjectionLeaseTTLEnv            = "ESHU_CODE_CALL_PROJECTION_LEASE_TTL"
	codeCallProjectionBatchLimitEnv          = "ESHU_CODE_CALL_PROJECTION_BATCH_LIMIT"
	codeCallProjectionAcceptanceScanLimitEnv = "ESHU_CODE_CALL_PROJECTION_ACCEPTANCE_SCAN_LIMIT"
	codeCallProjectionLeaseOwnerEnv          = "ESHU_CODE_CALL_PROJECTION_LEASE_OWNER"
	codeCallProjectionPartitionCountEnv      = "ESHU_CODE_CALL_PROJECTION_PARTITION_COUNT"
	codeCallProjectionWorkersEnv             = "ESHU_CODE_CALL_PROJECTION_WORKERS"
	repoDependencyProjectionPollIntervalEnv  = "ESHU_REPO_DEPENDENCY_PROJECTION_POLL_INTERVAL"
	repoDependencyProjectionLeaseTTLEnv      = "ESHU_REPO_DEPENDENCY_PROJECTION_LEASE_TTL"
	repoDependencyProjectionCycleTimeoutEnv  = "ESHU_REPO_DEPENDENCY_PROJECTION_CYCLE_TIMEOUT"
	repoDependencyProjectionBatchLimitEnv    = "ESHU_REPO_DEPENDENCY_PROJECTION_BATCH_LIMIT"
	repoDependencyProjectionLeaseOwnerEnv    = "ESHU_REPO_DEPENDENCY_PROJECTION_LEASE_OWNER"
	repoDependencyProjectionWorkersEnv       = "ESHU_REPO_DEPENDENCY_PROJECTION_WORKERS"
	repoDependencyRetractStatementTimingEnv  = "ESHU_REPO_DEPENDENCY_RETRACT_STATEMENT_TIMING"
	codeCallEdgeBatchSizeEnv                 = "ESHU_CODE_CALL_EDGE_BATCH_SIZE"
	codeCallEdgeGroupBatchSizeEnv            = "ESHU_CODE_CALL_EDGE_GROUP_BATCH_SIZE"
	inheritanceEdgeGroupBatchSizeEnv         = "ESHU_INHERITANCE_EDGE_GROUP_BATCH_SIZE"
	sqlRelationshipEdgeGroupBatchSizeEnv     = "ESHU_SQL_RELATIONSHIP_EDGE_GROUP_BATCH_SIZE"

	graphProjectionRepairPollIntervalEnv = "ESHU_GRAPH_PROJECTION_REPAIR_POLL_INTERVAL"
	graphProjectionRepairBatchLimitEnv   = "ESHU_GRAPH_PROJECTION_REPAIR_BATCH_LIMIT"
	graphProjectionRepairRetryDelayEnv   = "ESHU_GRAPH_PROJECTION_REPAIR_RETRY_DELAY"

	defaultCodeCallProjectionPollInterval        = 500 * time.Millisecond
	defaultCodeCallProjectionLeaseTTL            = 60 * time.Second
	defaultCodeCallProjectionBatchLimit          = 100
	defaultCodeCallProjectionAcceptanceScanLimit = projection.DefaultAcceptanceScanLimit
	defaultCodeCallProjectionPartitionCount      = 8
	defaultCodeCallProjectionWorkers             = 4
	defaultRepoDependencyProjectionPollInterval  = 500 * time.Millisecond
	defaultRepoDependencyProjectionLeaseTTL      = 5 * time.Minute
	defaultRepoDependencyProjectionCycleTimeout  = 45 * time.Second
	defaultRepoDependencyProjectionBatchLimit    = 100
	defaultRepoDependencyProjectionLeaseOwner    = "repo-dependency-projection-runner"
	defaultCodeCallEdgeBatchSize                 = 1000
	defaultCodeCallEdgeGroupBatchSize            = 1
	defaultInheritanceEdgeGroupBatchSize         = 1
	defaultSQLRelationshipEdgeGroupBatchSize     = 1

	defaultGraphProjectionRepairPollInterval = time.Second
	defaultGraphProjectionRepairBatchLimit   = 100
	defaultGraphProjectionRepairRetryDelay   = time.Minute
)

func loadCodeCallProjectionConfig(getenv func(string) string) projection.RunnerConfig {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}

	return projection.RunnerConfig{
		LeaseOwner: loadProcessUniqueProjectionLeaseOwner(
			getenv, codeCallProjectionLeaseOwnerEnv, projection.DefaultLeaseOwnerPrefix,
		),
		PollInterval:        loadDurationOrDefault(getenv, codeCallProjectionPollIntervalEnv, defaultCodeCallProjectionPollInterval),
		LeaseTTL:            loadDurationOrDefault(getenv, codeCallProjectionLeaseTTLEnv, defaultCodeCallProjectionLeaseTTL),
		BatchLimit:          loadPositiveIntOrDefault(getenv, codeCallProjectionBatchLimitEnv, defaultCodeCallProjectionBatchLimit),
		AcceptanceScanLimit: loadPositiveIntOrDefault(getenv, codeCallProjectionAcceptanceScanLimitEnv, defaultCodeCallProjectionAcceptanceScanLimit),
		PartitionCount:      loadPositiveIntOrDefault(getenv, codeCallProjectionPartitionCountEnv, defaultCodeCallProjectionPartitionCount),
		Workers:             loadPositiveIntOrDefault(getenv, codeCallProjectionWorkersEnv, defaultCodeCallProjectionWorkers),
	}
}

const defaultRepoDependencyGraphQuiescenceBudget = 30 * time.Second

func repoDependencyGraphQuiescenceBudget(getenv func(string) string) time.Duration {
	raw := strings.TrimSpace(getenv(canonicalWriteTimeoutEnv))
	if raw == "" {
		return defaultRepoDependencyGraphQuiescenceBudget
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed <= 0 {
		return defaultRepoDependencyGraphQuiescenceBudget
	}
	return parsed
}

func loadRepoDependencyProjectionConfig(
	getenv func(string) string,
	graphBackend runtimecfg.GraphBackend,
) reducer.RepoDependencyProjectionRunnerConfig {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}

	return reducer.RepoDependencyProjectionRunnerConfig{
		LeaseOwner:            loadRepoDependencyProjectionLeaseOwner(getenv),
		PollInterval:          loadDurationOrDefault(getenv, repoDependencyProjectionPollIntervalEnv, defaultRepoDependencyProjectionPollInterval),
		LeaseTTL:              loadDurationOrDefault(getenv, repoDependencyProjectionLeaseTTLEnv, defaultRepoDependencyProjectionLeaseTTL),
		CycleTimeout:          loadDurationOrDefault(getenv, repoDependencyProjectionCycleTimeoutEnv, defaultRepoDependencyProjectionCycleTimeout),
		GraphQuiescenceBudget: repoDependencyGraphQuiescenceBudget(getenv),
		BatchLimit:            loadPositiveIntOrDefault(getenv, repoDependencyProjectionBatchLimitEnv, defaultRepoDependencyProjectionBatchLimit),
		Workers:               loadRepoDependencyProjectionWorkers(getenv, graphBackend),
	}
}

func loadRepoDependencyProjectionWorkers(getenv func(string) string, _ runtimecfg.GraphBackend) int {
	switch strings.TrimSpace(getenv(repoDependencyProjectionWorkersEnv)) {
	case "1":
		return 1
	case "2":
		return 2
	case "4":
		return 4
	default:
		return 1
	}
}

func loadRepoDependencyProjectionLeaseOwner(getenv func(string) string) string {
	return loadProcessUniqueProjectionLeaseOwner(
		getenv, repoDependencyProjectionLeaseOwnerEnv, defaultRepoDependencyProjectionLeaseOwner,
	)
}

func loadSharedProjectionLeaseOwner(getenv func(string) string) string {
	return loadProcessUniqueProjectionLeaseOwner(
		getenv, sharedProjectionLeaseOwnerEnv, worker.DefaultLeaseOwnerPrefix,
	)
}

// loadProcessUniqueProjectionLeaseOwner treats the operator value as a label
// prefix. The process identity suffix prevents another reducer replica or a
// restarted process from renewing and releasing an active lease as if it were
// the original owner.
func loadProcessUniqueProjectionLeaseOwner(getenv func(string) string, envName, defaultPrefix string) string {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	prefix := loadStringOrDefault(getenv, envName, defaultPrefix)
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "unknown-host"
	}
	return fmt.Sprintf("%s:%s:%d:%s", prefix, hostname, os.Getpid(), projectionLeaseOwnerBootNonce)
}

func newProjectionLeaseOwnerBootNonce() string {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err == nil {
		return hex.EncodeToString(bytes)
	}
	return fmt.Sprintf("%016x", time.Now().UnixNano())
}

func loadCodeCallEdgeWriterTuning(getenv func(string) string) (int, int) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	return loadPositiveIntOrDefault(getenv, codeCallEdgeBatchSizeEnv, defaultCodeCallEdgeBatchSize),
		loadPositiveIntOrDefault(getenv, codeCallEdgeGroupBatchSizeEnv, defaultCodeCallEdgeGroupBatchSize)
}

func loadSharedEdgeWriterGroupTuning(getenv func(string) string) (int, int) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	return loadPositiveIntOrDefault(getenv, inheritanceEdgeGroupBatchSizeEnv, defaultInheritanceEdgeGroupBatchSize),
		loadPositiveIntOrDefault(getenv, sqlRelationshipEdgeGroupBatchSizeEnv, defaultSQLRelationshipEdgeGroupBatchSize)
}

const (
	codeReachabilityProjectionMaxPollIntervalEnv = "ESHU_CODE_REACHABILITY_PROJECTION_MAX_POLL_INTERVAL"
	codeReachabilityProjectionAuditIntervalEnv   = "ESHU_CODE_REACHABILITY_PROJECTION_AUDIT_INTERVAL"
	codeReachabilityProjectionIdleProbeEnv       = "ESHU_CODE_REACHABILITY_PROJECTION_IDLE_PROBE"

	defaultCodeReachabilityProjectionMaxPollInterval = 30 * time.Second
	defaultCodeReachabilityProjectionAuditInterval   = 15 * time.Minute
)

// loadCodeReachabilityProjectionIdleTuning reads the #10870 idle-probe knobs:
// the backoff cap (intent-completion-driven pickup bound), the full-query
// audit cadence (every other transition bound), and the probe kill-switch
// (false restores full-query-every-poll). Unset or unparsable values fall
// back to the owning package's defaults without failing startup.
func loadCodeReachabilityProjectionIdleTuning(getenv func(string) string) (maxPollInterval, auditInterval time.Duration, idleProbeDisabled bool) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	return loadDurationOrDefault(getenv, codeReachabilityProjectionMaxPollIntervalEnv, defaultCodeReachabilityProjectionMaxPollInterval),
		loadDurationOrDefault(getenv, codeReachabilityProjectionAuditIntervalEnv, defaultCodeReachabilityProjectionAuditInterval),
		!loadBoolOrDefault(getenv, codeReachabilityProjectionIdleProbeEnv, true)
}

func loadGraphProjectionPhaseRepairConfig(getenv func(string) string) repair.Config {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}

	return repair.Config{
		PollInterval: loadDurationOrDefault(getenv, graphProjectionRepairPollIntervalEnv, defaultGraphProjectionRepairPollInterval),
		BatchLimit:   loadPositiveIntOrDefault(getenv, graphProjectionRepairBatchLimitEnv, defaultGraphProjectionRepairBatchLimit),
		RetryDelay:   loadDurationOrDefault(getenv, graphProjectionRepairRetryDelayEnv, defaultGraphProjectionRepairRetryDelay),
	}
}
