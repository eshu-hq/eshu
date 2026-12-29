// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/retention"
	runtimeprofile "github.com/eshu-hq/eshu/go/internal/runtime/profile"
	indexretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/search/index/retention"
)

const (
	generationRetentionEnabledEnv                           = "ESHU_GENERATION_RETENTION_ENABLED"
	generationRetentionPollIntervalEnv                      = "ESHU_GENERATION_RETENTION_POLL_INTERVAL"
	generationRetentionMinSupersededGenerationsEnv          = "ESHU_GENERATION_RETENTION_MIN_SUPERSEDED_GENERATIONS"
	generationRetentionMaxSupersededAgeEnv                  = "ESHU_GENERATION_RETENTION_MAX_SUPERSEDED_AGE"
	generationRetentionHardMaxSupersededAgeEnv              = "ESHU_GENERATION_RETENTION_HARD_MAX_SUPERSEDED_AGE"
	generationRetentionBatchGenerationLimitEnv              = "ESHU_GENERATION_RETENTION_BATCH_GENERATION_LIMIT"
	generationRetentionBatchRowLimitEnv                     = "ESHU_GENERATION_RETENTION_BATCH_ROW_LIMIT"
	generationRetentionPolicyScopeEnv                       = "ESHU_GENERATION_RETENTION_POLICY_SCOPE"
	generationRetentionPolicyRevisionEnv                    = "ESHU_GENERATION_RETENTION_POLICY_REVISION"
	generationRetentionSearchIndexSupersededSweepEnabledEnv = "ESHU_GENERATION_RETENTION_SEARCH_INDEX_SUPERSEDED_SWEEP_ENABLED"

	generationRetentionSearchIndexReindexEnabledEnv             = "ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_ENABLED"
	generationRetentionSearchIndexReindexTimeoutEnv             = "ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_TIMEOUT"
	generationRetentionSearchIndexReindexCooldownEnv            = "ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_COOLDOWN"
	generationRetentionSearchIndexReindexMinIndexBytesEnv       = "ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MIN_INDEX_BYTES"
	generationRetentionSearchIndexReindexMaxIndexBytesEnv       = "ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MAX_INDEX_BYTES"
	generationRetentionSearchIndexReindexMinIndexBytesPerRowEnv = "ESHU_GENERATION_RETENTION_SEARCH_INDEX_REINDEX_MIN_INDEX_BYTES_PER_ROW"

	defaultGenerationRetentionPollInterval = time.Hour
)

// GenerationRetentionConfig configures the superseded-generation retention runner.
type GenerationRetentionConfig struct {
	Enabled bool
	Runner  retention.Config
	// HardMaxSupersededAgeLifted reports that the hard ceiling env var gave no
	// valid value and the derived default rose above the flat 2160h because
	// the soft window is longer (#7611).
	HardMaxSupersededAgeLifted bool
}

func applySearchIndexReindexPolicy(getenv func(string) string, policy *retention.Policy) {
	enabled := false
	if raw := strings.TrimSpace(getenv(generationRetentionSearchIndexReindexEnabledEnv)); raw != "" {
		if parsed, err := strconv.ParseBool(raw); err == nil {
			enabled = parsed
		}
	}
	policy.SearchIndexReindexEnabled = enabled
	policy.SearchIndexReindexTimeout = LoadDurationOrDefault(getenv, generationRetentionSearchIndexReindexTimeoutEnv, indexretention.DefaultReindexTimeout)
	policy.SearchIndexReindexCooldown = LoadDurationOrDefault(getenv, generationRetentionSearchIndexReindexCooldownEnv, indexretention.DefaultReindexCooldown)
	policy.SearchIndexReindexMinIndexBytes = LoadPositiveInt64OrDefault(getenv, generationRetentionSearchIndexReindexMinIndexBytesEnv, indexretention.DefaultReindexMinIndexBytes)
	policy.SearchIndexReindexMaxIndexBytes = LoadPositiveInt64OrDefault(getenv, generationRetentionSearchIndexReindexMaxIndexBytesEnv, indexretention.DefaultReindexMaxIndexBytes)
	policy.SearchIndexReindexMinIndexBytesPerRow = LoadPositiveInt64OrDefault(getenv, generationRetentionSearchIndexReindexMinIndexBytesPerRowEnv, indexretention.DefaultReindexMinIndexBytesPerRow)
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

// ValidateGenerationRetentionConfig checks generation retention environment
// overrides and policy bounds, failing closed when retention is disabled
// outside an explicit local query profile.
func ValidateGenerationRetentionConfig(
	getenv func(string) string,
	cfg GenerationRetentionConfig,
) error {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	if raw := strings.TrimSpace(getenv(generationRetentionBatchCooldownEnv)); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < 0 {
			return fmt.Errorf("%s=%q: want a non-negative Go duration (e.g. 5s or 0s)", generationRetentionBatchCooldownEnv, raw)
		}
	}
	if cfg.Runner.BatchCooldown < 0 {
		return fmt.Errorf("%s (%v) must not be negative", generationRetentionBatchCooldownEnv, cfg.Runner.BatchCooldown)
	}
	if err := validateSearchIndexReindexConfig(getenv, cfg.Runner.Policy); err != nil {
		return err
	}
	// The hard history ceiling (#7585) caps the soft keep window: a hard
	// ceiling below the soft age promises retention the ceiling denies, so
	// that combination fails closed instead of silently deleting what the
	// soft window says to keep.
	if cfg.Runner.Policy.HardMaxSupersededAge < cfg.Runner.Policy.MaxSupersededAge {
		return fmt.Errorf("%s (%v) must not be below %s (%v): the hard history ceiling caps the soft keep window",
			generationRetentionHardMaxSupersededAgeEnv, cfg.Runner.Policy.HardMaxSupersededAge,
			generationRetentionMaxSupersededAgeEnv, cfg.Runner.Policy.MaxSupersededAge)
	}
	if cfg.Enabled {
		return nil
	}
	profile, err := runtimeprofile.ParseQueryProfile(getenv(QueryProfileEnv))
	if err != nil {
		return err
	}
	switch profile {
	case runtimeprofile.ProfileLocalLightweight, runtimeprofile.ProfileLocalAuthoritative, runtimeprofile.ProfileLocalFullStack:
		return nil
	default:
		return fmt.Errorf("%s=false requires an explicit local %s profile; production reducers must run generation retention", generationRetentionEnabledEnv, QueryProfileEnv)
	}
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
