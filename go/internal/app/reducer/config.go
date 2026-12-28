// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"
	cpubudget "github.com/eshu-hq/eshu/go/internal/contract/cpu"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	runtimeprofile "github.com/eshu-hq/eshu/go/internal/runtime/profile"
)

const (
	reducerRetryDelayEnv                    = "ESHU_REDUCER_RETRY_DELAY"
	reducerMaxAttemptsEnv                   = "ESHU_REDUCER_MAX_ATTEMPTS"
	reducerWorkersEnv                       = maintenance.ReducerWorkersEnv
	reducerBatchClaimEnv                    = "ESHU_REDUCER_BATCH_CLAIM_SIZE"
	reducerBatchPrefetchDepthEnv            = "ESHU_REDUCER_BATCH_PREFETCH_DEPTH"
	reducerBatchClaimFunnelEnabledEnv       = "ESHU_REDUCER_BATCH_CLAIM_FUNNEL_ENABLED"
	reducerClaimDomainEnv                   = maintenance.ReducerClaimDomainEnv
	reducerClaimDomainsEnv                  = maintenance.ReducerClaimDomainsEnv
	queryProfileEnv                         = maintenance.QueryProfileEnv
	sharedProjectionLeaseOwnerEnv           = "ESHU_SHARED_PROJECTION_LEASE_OWNER"

	idAnchorCensusEnabledEnv      = "ESHU_ID_ANCHOR_CENSUS_ENABLED"
	idAnchorCensusPollIntervalEnv = "ESHU_ID_ANCHOR_CENSUS_POLL_INTERVAL"
	idAnchorCensusTimeoutEnv      = "ESHU_ID_ANCHOR_CENSUS_TIMEOUT"

	// defaultIDAnchorCensusPollInterval spaces the AllNodesScan: about 1.95 s
	// over 1,130,424 nodes on the QA graph (image sha-57167b0, 2026-10-08), so an
	// hourly pass is well under 0.1% of one core per replica.
	defaultIDAnchorCensusPollInterval = time.Hour
	// defaultIDAnchorCensusTimeout bounds one pass at about 60 times the
	// measured scan, so a graph that grows several-fold still finishes while a
	// wedged read cannot hold the loop.
	defaultIDAnchorCensusTimeout = 2 * time.Minute
)

func loadReducerQueueConfig(getenv func(string) string) (runtimecfg.RetryPolicyConfig, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	return runtimecfg.LoadRetryPolicyConfig(getenv, "REDUCER")
}

func loadReducerBatchClaimSize(getenv func(string) string, workers int, _ runtimecfg.GraphBackend) int {
	if raw := strings.TrimSpace(getenv(reducerBatchClaimEnv)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	n := workers * 4
	if n > 64 {
		n = 64
	}
	if n < 4 {
		n = 4
	}
	return n
}

// loadReducerBatchPrefetchDepth resolves the lookahead buffer depth (#10867):
// workers <= 0 (maintenance-only mode, #11939) always returns 0; unset,
// unparsable, or negative keeps the worker count capped by the claim size;
// explicit 0 disables the buffer and keeps idle-only claiming; a positive value
// is capped by the claim size so one ClaimBatch call never hands out more than
// it asked for.
func loadReducerBatchPrefetchDepth(getenv func(string) string, workers int, batchClaimSize int) int {
	if workers <= 0 {
		return 0
	}
	defaultDepth := workers
	if defaultDepth > batchClaimSize {
		defaultDepth = batchClaimSize
	}
	if getenv == nil {
		return defaultDepth
	}
	if raw := strings.TrimSpace(getenv(reducerBatchPrefetchDepthEnv)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			if n > batchClaimSize {
				return batchClaimSize
			}
			return n
		}
	}
	return defaultDepth
}

func loadReducerClaimDomain(getenv func(string) string) (reducercontract.Domain, error) {
	return maintenance.LoadClaimDomain(getenv)
}

func loadReducerClaimDomains(getenv func(string) string) ([]reducercontract.Domain, error) {
	return maintenance.LoadClaimDomains(getenv)
}

// loadReducerBatchClaimFunnelEnabled reads
// ESHU_REDUCER_BATCH_CLAIM_FUNNEL_ENABLED (default false). When true, the
// reducer registers an async periodic batch-claim funnel snapshot source on
// the Postgres gauge refresher (#12919); ClaimBatch never runs the census
// synchronously. A value that does not parse stops startup with an error
// naming the variable.
func loadReducerBatchClaimFunnelEnabled(getenv func(string) string) (bool, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	raw := strings.TrimSpace(getenv(reducerBatchClaimFunnelEnabledEnv))
	if raw == "" {
		return false, nil
	}
	enabled, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s=%q: want a strconv.ParseBool value (true/false, 1/0, t/f spellings)", reducerBatchClaimFunnelEnabledEnv, raw)
	}
	return enabled, nil
}

func loadReducerProjectorDrainGate(
	getenv func(string) string,
	_ runtimecfg.GraphBackend,
) (bool, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	if _, err := runtimeprofile.ParseQueryProfile(getenv(queryProfileEnv)); err != nil {
		return false, err
	}
	return false, nil
}

func loadReducerWorkerCount(getenv func(string) string, _ runtimecfg.GraphBackend) int {
	if getenv != nil {
		if raw := strings.TrimSpace(getenv(reducerWorkersEnv)); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
				return n
			}
		}
	}
	n := cpubudget.UsableCPUs()
	if n > 4 {
		n = 4
	}
	if n < 1 {
		n = 1
	}
	return n
}

// defaultCollectorEvidenceSummaryLeaseOwner builds a per-instance lease owner for
// the #3466 collector-evidence-summary maintainer.
func defaultCollectorEvidenceSummaryLeaseOwner() string {
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "unknown-host"
	}
	return fmt.Sprintf("collector-evidence-summary-maintainer:%s:%d", hostname, os.Getpid())
}

func defaultCrossScopeCompletionLeaseOwner() string {
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "unknown-host"
	}
	return fmt.Sprintf("cross-scope-completion-runner:%s:%d", hostname, os.Getpid())
}

// identityCacheMaxBytes reads ESHU_IDENTITY_CACHE_MAX_BYTES. Zero or unset
// uses the evidence-based default (500 MiB). Negative disables the cache
// entirely (returns -1 so NewIdentityEpochCache returns nil, nil).
func identityCacheMaxBytes(getenv func(string) string) int64 {
	raw := strings.TrimSpace(getenv("ESHU_IDENTITY_CACHE_MAX_BYTES"))
	if raw == "" {
		return 0 // use default
	}
	val, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || val == 0 {
		return 0 // use default
	}
	return val // negative -> disable, positive -> override
}

// idAnchorCensusConfig configures the periodic id-anchor census (#7212).
type idAnchorCensusConfig struct {
	// Enabled turns the census on. It still runs only on Neo4j.
	Enabled bool
	// PollInterval is the delay between passes.
	PollInterval time.Duration
	// Timeout bounds one pass.
	Timeout time.Duration
}

func loadIDAnchorCensusConfig(getenv func(string) string) idAnchorCensusConfig {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	return idAnchorCensusConfig{
		Enabled:      maintenance.LoadBoolOrDefault(getenv, idAnchorCensusEnabledEnv, true),
		PollInterval: maintenance.LoadDurationOrDefault(getenv, idAnchorCensusPollIntervalEnv, defaultIDAnchorCensusPollInterval),
		Timeout:      maintenance.LoadDurationOrDefault(getenv, idAnchorCensusTimeoutEnv, defaultIDAnchorCensusTimeout),
	}
}

// idAnchorCensusShouldRun reports whether the census runs: enabled, and on
// Neo4j.
func idAnchorCensusShouldRun(cfg idAnchorCensusConfig, backend runtimecfg.GraphBackend) bool {
	return cfg.Enabled && backend == runtimecfg.GraphBackendNeo4j
}
