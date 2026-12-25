// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main //nolint:filelength // 544 lines (base 498): reducer env/flag loading for the claim path; the #10565 funnel flag loader stays next to the flags it describes.

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/cpubudget"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/awscloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/liveness"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/orphan"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/poison"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/retention"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	runtimeprofile "github.com/eshu-hq/eshu/go/internal/runtime/profile"
	sweeporphan "github.com/eshu-hq/eshu/go/internal/storage/cypher/sweep/orphan"
	indexretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/search/index/retention"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	reducerRetryDelayEnv                    = "ESHU_REDUCER_RETRY_DELAY"
	reducerMaxAttemptsEnv                   = "ESHU_REDUCER_MAX_ATTEMPTS"
	reducerWorkersEnv                       = "ESHU_REDUCER_WORKERS"
	reducerBatchClaimEnv                    = "ESHU_REDUCER_BATCH_CLAIM_SIZE"
	reducerBatchPrefetchDepthEnv            = "ESHU_REDUCER_BATCH_PREFETCH_DEPTH"
	reducerBatchClaimFunnelEnabledEnv       = "ESHU_REDUCER_BATCH_CLAIM_FUNNEL_ENABLED"
	reducerClaimDomainEnv                   = "ESHU_REDUCER_CLAIM_DOMAIN"
	reducerClaimDomainsEnv                  = "ESHU_REDUCER_CLAIM_DOMAINS"
	queryProfileEnv                         = "ESHU_QUERY_PROFILE"
	reducerExpectedSourceLocalProjectorsEnv = "ESHU_REDUCER_EXPECTED_SOURCE_LOCAL_PROJECTORS"
	reducerSemanticEntityClaimLimitEnv      = "ESHU_REDUCER_SEMANTIC_ENTITY_CLAIM_LIMIT"
	sharedProjectionLeaseOwnerEnv           = "ESHU_SHARED_PROJECTION_LEASE_OWNER"

	generationRetentionEnabledEnv                  = "ESHU_GENERATION_RETENTION_ENABLED"
	generationRetentionPollIntervalEnv             = "ESHU_GENERATION_RETENTION_POLL_INTERVAL"
	generationRetentionMinSupersededGenerationsEnv = "ESHU_GENERATION_RETENTION_MIN_SUPERSEDED_GENERATIONS"
	generationRetentionMaxSupersededAgeEnv         = "ESHU_GENERATION_RETENTION_MAX_SUPERSEDED_AGE"
	generationRetentionHardMaxSupersededAgeEnv     = "ESHU_GENERATION_RETENTION_HARD_MAX_SUPERSEDED_AGE"
	generationRetentionBatchGenerationLimitEnv     = "ESHU_GENERATION_RETENTION_BATCH_GENERATION_LIMIT"
	generationRetentionBatchRowLimitEnv            = "ESHU_GENERATION_RETENTION_BATCH_ROW_LIMIT"
	generationRetentionPolicyScopeEnv              = "ESHU_GENERATION_RETENTION_POLICY_SCOPE"
	generationRetentionPolicyRevisionEnv           = "ESHU_GENERATION_RETENTION_POLICY_REVISION"
	// generationRetentionSearchIndexSupersededSweepEnabledEnv opts into the
	// #8231 superseded search index sweep. Default is false: with the switch
	// off the sweep issues no SQL. Enablement stays held until the issue's
	// gate-(b) dead-tuple/bloat evidence lands.
	generationRetentionSearchIndexSupersededSweepEnabledEnv = "ESHU_GENERATION_RETENTION_SEARCH_INDEX_SUPERSEDED_SWEEP_ENABLED"

	// Automated per-leaf online PK reindex knobs (#11944 Stage 2).
	generationRetentionSearchIndexReindexEnabledEnv             = "ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_ENABLED"
	generationRetentionSearchIndexReindexTimeoutEnv             = "ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_TIMEOUT"
	generationRetentionSearchIndexReindexCooldownEnv            = "ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_COOLDOWN"
	generationRetentionSearchIndexReindexMinIndexBytesEnv       = "ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MIN_INDEX_BYTES"
	generationRetentionSearchIndexReindexMaxIndexBytesEnv       = "ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MAX_INDEX_BYTES"
	generationRetentionSearchIndexReindexMinIndexBytesPerRowEnv = "ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MIN_INDEX_BYTES_PER_ROW"

	generationLivenessEnabledEnv            = "ESHU_GENERATION_LIVENESS_ENABLED"
	generationLivenessPollIntervalEnv       = "ESHU_GENERATION_LIVENESS_POLL_INTERVAL"
	generationLivenessActivationDeadlineEnv = "ESHU_GENERATION_LIVENESS_ACTIVATION_DEADLINE"
	generationLivenessMaxRecoverAttemptsEnv = "ESHU_GENERATION_LIVENESS_MAX_RECOVER_ATTEMPTS"
	generationLivenessBatchLimitEnv         = "ESHU_GENERATION_LIVENESS_BATCH_LIMIT"
	generationLivenessProgressWindowEnv     = "ESHU_GENERATION_LIVENESS_PROGRESS_WINDOW"

	// poisonLivenessAutoRetryEnabledEnv opts into the bounded auto-retry sweep
	// for the dead-letter/poison class (#4740). Default is false: the poison
	// stuck-gauge is always active regardless of this flag, but the sweep loop
	// itself — and therefore any dead_letter -> pending re-enqueue write — only
	// runs when an operator explicitly opts in. This is the deliberate
	// surface-only default posture the ticket asked for.
	poisonLivenessAutoRetryEnabledEnv   = "ESHU_POISON_LIVENESS_AUTO_RETRY_ENABLED"
	poisonLivenessPollIntervalEnv       = "ESHU_POISON_LIVENESS_POLL_INTERVAL"
	poisonLivenessMaxRecoverAttemptsEnv = "ESHU_POISON_LIVENESS_MAX_RECOVER_ATTEMPTS"
	poisonLivenessBatchLimitEnv         = "ESHU_POISON_LIVENESS_BATCH_LIMIT"

	graphOrphanSweepEnabledEnv      = "ESHU_GRAPH_ORPHAN_SWEEP_ENABLED"
	graphOrphanSweepPollIntervalEnv = "ESHU_GRAPH_ORPHAN_SWEEP_POLL_INTERVAL"
	graphOrphanSweepTTLEnv          = "ESHU_GRAPH_ORPHAN_SWEEP_TTL"
	graphOrphanSweepBatchLimitEnv   = "ESHU_GRAPH_ORPHAN_SWEEP_BATCH_LIMIT"
	graphOrphanSweepCountLimitEnv   = "ESHU_GRAPH_ORPHAN_SWEEP_COUNT_LIMIT"
	graphOrphanSweepLeaseOwnerEnv   = "ESHU_GRAPH_ORPHAN_SWEEP_LEASE_OWNER"
	graphOrphanSweepLeaseTTLEnv     = "ESHU_GRAPH_ORPHAN_SWEEP_LEASE_TTL"

	driftPriorConfigDepthEnv = "ESHU_DRIFT_PRIOR_CONFIG_DEPTH"

	awsDriftEvidenceCacheMaxBytesEnv = "ESHU_AWS_DRIFT_EVIDENCE_CACHE_MAX_BYTES"

	defaultGenerationRetentionPollInterval = time.Hour

	defaultGenerationLivenessPollInterval       = 5 * time.Minute
	defaultGenerationLivenessActivationDeadline = 30 * time.Minute
	defaultGenerationLivenessMaxRecoverAttempts = 5
	defaultGenerationLivenessBatchLimit         = 200
	defaultGenerationLivenessProgressWindow     = 10 * time.Minute

	defaultPoisonLivenessPollInterval       = 5 * time.Minute
	defaultPoisonLivenessMaxRecoverAttempts = 1
	defaultPoisonLivenessBatchLimit         = 200

	defaultGraphOrphanSweepPollInterval = time.Hour
	defaultGraphOrphanSweepTTL          = 7 * 24 * time.Hour
	defaultGraphOrphanSweepBatchLimit   = 100
	defaultGraphOrphanSweepCountLimit   = 10_000
	// 10m so the lease outlasts the 300s graph write budget with margin
	// (#7047); mirrors orphan.defaultGraphOrphanSweepLeaseTTL.
	defaultGraphOrphanSweepLeaseTTL = 10 * time.Minute
)

type generationRetentionConfig struct {
	Enabled bool
	Runner  retention.Config
	// HardMaxSupersededAgeLifted reports that the hard ceiling env var gave no
	// valid value and the derived default rose above the flat 2160h because
	// the soft window is longer (#7611).
	HardMaxSupersededAgeLifted bool
}

type generationLivenessConfig struct {
	Enabled bool
	Runner  liveness.Config
	// ProgressWindowClampedFrom is the configured progress window when it was
	// below the poll interval and was raised to it; zero when no clamp applied.
	ProgressWindowClampedFrom time.Duration
}

// poisonLivenessConfig configures the #4740 dead-letter/poison bounded
// recovery arm. The runner is only constructed (see poisonLivenessRunnerFor)
// when Runner.AutoRetryEnabled is true; the stuck-gauge is wired independently
// in registerReducerObservableGauges and is always active.
type poisonLivenessConfig struct {
	Runner poison.Config
}

type graphOrphanSweepConfig struct {
	Enabled bool
	Runner  orphan.Config
}

func loadReducerQueueConfig(getenv func(string) string) (runtimecfg.RetryPolicyConfig, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}

	return runtimecfg.LoadRetryPolicyConfig(getenv, "REDUCER")
}

func loadReducerBatchClaimSize(getenv func(string) string, workers int, graphBackend runtimecfg.GraphBackend) int {
	if raw := strings.TrimSpace(getenv(reducerBatchClaimEnv)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	if graphBackend == runtimecfg.GraphBackendNornicDB {
		return workers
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
	domains, err := loadReducerClaimDomains(getenv)
	if err != nil {
		return "", err
	}
	if len(domains) == 0 {
		return "", nil
	}
	if len(domains) > 1 {
		return "", fmt.Errorf("%s supports exactly one reducer domain; set %s for multiple domains and wire the plural claim-domain configuration", reducerClaimDomainEnv, reducerClaimDomainsEnv)
	}
	return domains[0], nil
}

func loadReducerClaimDomains(getenv func(string) string) ([]reducercontract.Domain, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	legacyRaw := strings.TrimSpace(getenv(reducerClaimDomainEnv))
	raw := strings.TrimSpace(getenv(reducerClaimDomainsEnv))
	sourceEnv := reducerClaimDomainsEnv
	if legacyRaw != "" && raw != "" {
		return nil, fmt.Errorf("%s and %s cannot both be set", reducerClaimDomainEnv, reducerClaimDomainsEnv)
	}
	if raw == "" {
		raw = legacyRaw
		sourceEnv = reducerClaimDomainEnv
	}
	if raw == "" {
		return nil, nil
	}

	parts := strings.Split(raw, ",")
	domains := make([]reducercontract.Domain, 0, len(parts))
	seen := make(map[reducercontract.Domain]struct{}, len(parts))
	for _, part := range parts {
		value := strings.TrimSpace(part)
		if value == "" {
			return nil, fmt.Errorf("%s contains an empty reducer domain", sourceEnv)
		}
		domain, err := reducer.ParseDomain(value)
		if err != nil {
			return nil, fmt.Errorf("%s contains invalid reducer domain %q: %w", sourceEnv, value, err)
		}
		if _, ok := seen[domain]; ok {
			continue
		}
		seen[domain] = struct{}{}
		domains = append(domains, domain)
	}
	return domains, nil
}

func loadReducerExpectedSourceLocalProjectors(getenv func(string) string) int {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	raw := strings.TrimSpace(getenv(reducerExpectedSourceLocalProjectorsEnv))
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func loadReducerSemanticEntityClaimLimit(
	getenv func(string) string,
	_ runtimecfg.GraphBackend,
) int {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	raw := strings.TrimSpace(getenv(reducerSemanticEntityClaimLimitEnv))
	if raw != "" {
		n, err := strconv.Atoi(raw)
		if err == nil && n > 0 {
			return n
		}
	}
	return 0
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
	graphBackend runtimecfg.GraphBackend,
) (bool, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	profile, err := runtimeprofile.ParseQueryProfile(getenv(queryProfileEnv))
	if err != nil {
		return false, err
	}
	return graphBackend == runtimecfg.GraphBackendNornicDB &&
		profile == runtimeprofile.ProfileLocalAuthoritative, nil
}

func loadReducerWorkerCount(getenv func(string) string, graphBackend runtimecfg.GraphBackend) int {
	if getenv != nil {
		if raw := strings.TrimSpace(getenv(reducerWorkersEnv)); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
				return n
			}
		}
	}
	if graphBackend == runtimecfg.GraphBackendNornicDB {
		n := cpubudget.UsableCPUs()
		if n < 1 {
			n = 1
		}
		return n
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

func loadPoisonLivenessConfig(getenv func(string) string) poisonLivenessConfig {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	return poisonLivenessConfig{
		Runner: poison.Config{
			AutoRetryEnabled: loadBoolOrDefault(getenv, poisonLivenessAutoRetryEnabledEnv, false),
			PollInterval:     loadDurationOrDefault(getenv, poisonLivenessPollIntervalEnv, defaultPoisonLivenessPollInterval),
			Policy: poison.Policy{
				MaxRecoverAttempts: loadPositiveIntOrDefault(getenv, poisonLivenessMaxRecoverAttemptsEnv, defaultPoisonLivenessMaxRecoverAttempts),
				BatchLimit:         loadPositiveIntOrDefault(getenv, poisonLivenessBatchLimitEnv, defaultPoisonLivenessBatchLimit),
			},
		},
	}
}

func loadGraphOrphanSweepConfig(getenv func(string) string) graphOrphanSweepConfig {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	return graphOrphanSweepConfig{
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

// defaultSupplyChainImpactWinnersLeaseOwner derives a per-process lease owner for
// the impact canonical winners maintainer (#3389). A unique owner per pod/process
// is required: the shared partition-lease SQL treats a live lease with the same
// owner as re-claimable, so a shared default would let every resolution-engine
// instance resweep the winners table concurrently each cadence, defeating the
// single-owner guard.
func defaultSupplyChainImpactWinnersLeaseOwner() string {
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "unknown-host"
	}
	return fmt.Sprintf("supply-chain-impact-winners-maintainer:%s:%d", hostname, os.Getpid())
}

// defaultCollectorEvidenceSummaryLeaseOwner builds a per-instance lease owner for
// the #3466 collector-evidence-summary maintainer. As with the winners maintainer,
// a per-instance owner is required: the shared partition-lease SQL treats a live
// lease with the same owner as re-claimable, so a shared default would let every
// reducer instance resweep the summary table concurrently each cadence, defeating
// the single-owner guard.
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

// defaultAdvisoryCatalogRollupLeaseOwner derives a unique per-process lease
// owner for the #11492 advisory catalog rollup maintainer.
func defaultAdvisoryCatalogRollupLeaseOwner() string {
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "unknown-host"
	}
	return fmt.Sprintf("advisory-catalog-rollup-maintainer:%s:%d", hostname, os.Getpid())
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
	return val // negative → disable, positive → override
}

// awsDriftEvidenceCacheMaxBytes reads ESHU_AWS_DRIFT_EVIDENCE_CACHE_MAX_BYTES.
// Empty, zero, negative, or non-integer input returns the evidence-based
// default (awscloud.DefaultAWSDriftEvidenceCacheMaxBytes) with a WARN log so
// a typo cannot disable sharing or blow the budget — operator error is
// observable but non-fatal.
func awsDriftEvidenceCacheMaxBytes(getenv func(string) string, logger *slog.Logger) int64 {
	raw := strings.TrimSpace(getenv(awsDriftEvidenceCacheMaxBytesEnv))
	if raw == "" {
		return awscloud.DefaultAWSDriftEvidenceCacheMaxBytes
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		if logger != nil {
			logger.LogAttrs(
				context.Background(), slog.LevelWarn,
				"invalid ESHU_AWS_DRIFT_EVIDENCE_CACHE_MAX_BYTES; falling back to default",
				slog.String("raw", raw),
				slog.String(telemetry.LogKeyFailureClass, "env_parse"),
			)
		}
		return awscloud.DefaultAWSDriftEvidenceCacheMaxBytes
	}
	return n
}

// parsePriorConfigDepth converts the ESHU_DRIFT_PRIOR_CONFIG_DEPTH env value
// into the loader's bound. Empty input and explicit "0" both return 0 (the
// loader interprets 0 as "use defaultPriorConfigDepth", currently 10).
// Negative or non-integer values emit a WARN log and also fall back to 0 so
// a typo cannot disable drift detection — operator error is observable but
// non-fatal.
func parsePriorConfigDepth(raw string, logger *slog.Logger) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		if logger != nil {
			logger.LogAttrs(
				context.Background(), slog.LevelWarn,
				"invalid ESHU_DRIFT_PRIOR_CONFIG_DEPTH; falling back to default",
				slog.String("raw", raw),
				slog.String(telemetry.LogKeyFailureClass, "env_parse"),
			)
		}
		return 0
	}
	return n
}

const (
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
		Enabled:      loadBoolOrDefault(getenv, idAnchorCensusEnabledEnv, true),
		PollInterval: loadDurationOrDefault(getenv, idAnchorCensusPollIntervalEnv, defaultIDAnchorCensusPollInterval),
		Timeout:      loadDurationOrDefault(getenv, idAnchorCensusTimeoutEnv, defaultIDAnchorCensusTimeout),
	}
}

func loadPositiveInt64OrDefault(getenv func(string) string, key string, defaultValue int64) int64 {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return defaultValue
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return defaultValue
	}
	return value
}

func applySearchIndexReindexPolicy(getenv func(string) string, policy *retention.Policy) {
	enabled := false
	if raw := strings.TrimSpace(getenv(generationRetentionSearchIndexReindexEnabledEnv)); raw != "" {
		if parsed, err := strconv.ParseBool(raw); err == nil {
			enabled = parsed
		}
	}
	policy.SearchIndexReindexEnabled = enabled
	policy.SearchIndexReindexTimeout = loadDurationOrDefault(getenv, generationRetentionSearchIndexReindexTimeoutEnv, indexretention.DefaultReindexTimeout)
	policy.SearchIndexReindexCooldown = loadDurationOrDefault(getenv, generationRetentionSearchIndexReindexCooldownEnv, indexretention.DefaultReindexCooldown)
	policy.SearchIndexReindexMinIndexBytes = loadPositiveInt64OrDefault(getenv, generationRetentionSearchIndexReindexMinIndexBytesEnv, indexretention.DefaultReindexMinIndexBytes)
	policy.SearchIndexReindexMaxIndexBytes = loadPositiveInt64OrDefault(getenv, generationRetentionSearchIndexReindexMaxIndexBytesEnv, indexretention.DefaultReindexMaxIndexBytes)
	policy.SearchIndexReindexMinIndexBytesPerRow = loadPositiveInt64OrDefault(getenv, generationRetentionSearchIndexReindexMinIndexBytesPerRowEnv, indexretention.DefaultReindexMinIndexBytesPerRow)
}

func validateSearchIndexReindexConfig(getenv func(string) string, policy retention.Policy) error {
	if raw := strings.TrimSpace(getenv(generationRetentionSearchIndexReindexEnabledEnv)); raw != "" {
		if _, err := strconv.ParseBool(raw); err != nil {
			return fmt.Errorf("%s=%q: want a strconv.ParseBool value (true/false, 1/0, t/f spellings)", generationRetentionSearchIndexReindexEnabledEnv, raw)
		}
	}
	for _, key := range []string{
		generationRetentionSearchIndexReindexTimeoutEnv,
		generationRetentionSearchIndexReindexCooldownEnv,
	} {
		if raw := strings.TrimSpace(getenv(key)); raw != "" {
			d, err := time.ParseDuration(raw)
			if err != nil || d <= 0 {
				return fmt.Errorf("%s=%q: want a positive Go duration (e.g. 30m)", key, raw)
			}
		}
	}
	for _, key := range []string{
		generationRetentionSearchIndexReindexMinIndexBytesEnv,
		generationRetentionSearchIndexReindexMinIndexBytesPerRowEnv,
		generationRetentionSearchIndexReindexMaxIndexBytesEnv,
	} {
		if raw := strings.TrimSpace(getenv(key)); raw != "" {
			v, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || v <= 0 {
				return fmt.Errorf("%s=%q: want a positive integer byte count", key, raw)
			}
		}
	}
	minIndexBytes := policy.SearchIndexReindexMinIndexBytes
	if minIndexBytes <= 0 {
		minIndexBytes = indexretention.DefaultReindexMinIndexBytes
	}
	if raw := strings.TrimSpace(getenv(generationRetentionSearchIndexReindexMinIndexBytesEnv)); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			minIndexBytes = v
		}
	}
	maxIndexBytes := policy.SearchIndexReindexMaxIndexBytes
	if maxIndexBytes <= 0 {
		maxIndexBytes = indexretention.DefaultReindexMaxIndexBytes
	}
	if raw := strings.TrimSpace(getenv(generationRetentionSearchIndexReindexMaxIndexBytesEnv)); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			maxIndexBytes = v
		}
	}
	if maxIndexBytes < minIndexBytes {
		return fmt.Errorf("%s (%d) must not be below %s (%d)",
			generationRetentionSearchIndexReindexMaxIndexBytesEnv, maxIndexBytes,
			generationRetentionSearchIndexReindexMinIndexBytesEnv, minIndexBytes)
	}
	return nil
}

type searchIndexPartitionReindexer struct {
	opener indexretention.ConnOpener
}

func (r searchIndexPartitionReindexer) ReindexSearchIndexPartition(
	ctx context.Context,
	req retention.SearchIndexReindexRequest,
) (retention.SearchIndexReindexResult, error) {
	report, err := indexretention.ReindexPartition(ctx, r.opener, indexretention.ReindexRequest{
		Leaf:          req.Leaf,
		EstimatedRows: req.EstimatedRows,
		Timeout:       req.Timeout,
	})
	res := retention.SearchIndexReindexResult{
		Leaf:             report.Leaf,
		Partition:        report.Partition,
		IndexBytesBefore: report.IndexBytesBefore,
		IndexBytesAfter:  report.IndexBytesAfter,
		BytesReclaimed:   report.BytesReclaimed,
		Duration:         report.Duration,
		Outcome:          string(report.Outcome),
		CleanupErr:       report.CleanupErr,
	}
	if err != nil {
		return res, fmt.Errorf("search index partition reindex: %w", err)
	}
	return res, nil
}

// idAnchorCensusShouldRun reports whether the census runs: enabled, and on
// Neo4j. The labeled anchor is a Neo4j statement; the NornicDB loop keeps the
// unlabeled fallback, so the invariant is not its contract.
func idAnchorCensusShouldRun(cfg idAnchorCensusConfig, backend runtimecfg.GraphBackend) bool {
	return cfg.Enabled && backend == runtimecfg.GraphBackendNeo4j
}
