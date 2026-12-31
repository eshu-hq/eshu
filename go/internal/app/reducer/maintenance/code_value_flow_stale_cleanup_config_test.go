// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/valueflow"
	"github.com/stretchr/testify/require"
)

func TestLoadCodeValueFlowStaleCleanupConfigDefaults(t *testing.T) {
	cfg := LoadCodeValueFlowStaleCleanupConfig(func(string) string { return "" })

	require.True(t, cfg.Enabled)
	require.Equal(t, time.Hour, cfg.Runner.PollInterval)
	require.True(t, strings.HasPrefix(cfg.Runner.LeaseOwner, "code-value-flow-stale-cleanup-runner:"), cfg.Runner.LeaseOwner)
	require.Equal(t, 10*time.Minute, cfg.Runner.LeaseTTL)
	require.Equal(t, 100, cfg.Runner.ScopeBatchLimit)
	require.Equal(t, 500, cfg.Runner.DeleteBatchLimit)
}

func TestLoadCodeValueFlowStaleCleanupConfigOverrides(t *testing.T) {
	env := map[string]string{
		codeValueFlowStaleCleanupEnabledEnv:          "true",
		codeValueFlowStaleCleanupPollIntervalEnv:     "15m",
		codeValueFlowStaleCleanupScopeBatchLimitEnv:  "25",
		codeValueFlowStaleCleanupDeleteBatchLimitEnv: "75",
		codeValueFlowStaleCleanupLeaseOwnerEnv:       "value-flow-owner-a",
		codeValueFlowStaleCleanupLeaseTTLEnv:         "90s",
	}

	cfg := LoadCodeValueFlowStaleCleanupConfig(func(key string) string { return env[key] })

	require.True(t, cfg.Enabled)
	require.Equal(t, 15*time.Minute, cfg.Runner.PollInterval)
	require.Equal(t, "value-flow-owner-a", cfg.Runner.LeaseOwner)
	require.Equal(t, 90*time.Second, cfg.Runner.LeaseTTL)
	require.Equal(t, 25, cfg.Runner.ScopeBatchLimit)
	require.Equal(t, 75, cfg.Runner.DeleteBatchLimit)
}

func TestLoadCodeValueFlowStaleCleanupConfigCanDisableRunner(t *testing.T) {
	cfg := LoadCodeValueFlowStaleCleanupConfig(func(key string) string {
		if key == codeValueFlowStaleCleanupEnabledEnv {
			return "false"
		}
		return ""
	})

	require.False(t, cfg.Enabled)
}

func TestCodeValueFlowStaleCleanupRunnerForConfig(t *testing.T) {
	disabled := CodeValueFlowStaleCleanupRunnerFor(
		&fakeReducerDB{},
		stubCodeValueFlowStaleCleanupWriter{},
		stubCodeValueFlowStaleCleanupWriter{},
		stubCodeValueFlowStaleCleanupWriter{},
		stubCodeValueFlowStaleCleanupWriter{},
		stubCodeValueFlowStaleCleanupLeaseManager{},
		CodeValueFlowStaleCleanupConfig{},
	)
	require.Nil(t, disabled)

	enabled := CodeValueFlowStaleCleanupRunnerFor(
		&fakeReducerDB{},
		stubCodeValueFlowStaleCleanupWriter{},
		stubCodeValueFlowStaleCleanupWriter{},
		stubCodeValueFlowStaleCleanupWriter{},
		stubCodeValueFlowStaleCleanupWriter{},
		stubCodeValueFlowStaleCleanupLeaseManager{},
		CodeValueFlowStaleCleanupConfig{
			Enabled: true,
			Runner:  LoadCodeValueFlowStaleCleanupConfig(func(string) string { return "" }).Runner,
		},
	)
	require.NotNil(t, enabled)
	require.Equal(t, time.Hour, enabled.Config.PollInterval)
	require.NotNil(t, enabled.LeaseManager)
	require.IsType(t, valueflow.CodeValueFlowCurrentGenerationStore{}, enabled.CurrentGenerations)
}

type stubCodeValueFlowStaleCleanupWriter struct{}

func (stubCodeValueFlowStaleCleanupWriter) RetractStaleCodeTaintEvidence(
	context.Context,
	string,
	string,
	string,
	int,
) error {
	return nil
}

func (stubCodeValueFlowStaleCleanupWriter) RetractStaleCodeInterprocEvidence(
	context.Context,
	string,
	string,
	string,
	int,
) error {
	return nil
}

func (stubCodeValueFlowStaleCleanupWriter) WriteCodeInterprocEvidence(context.Context, []map[string]any, string, string, string) error {
	return nil
}

func (stubCodeValueFlowStaleCleanupWriter) RetractCodeInterprocEvidence(context.Context, []string, string, string) error {
	return nil
}

func (stubCodeValueFlowStaleCleanupWriter) RetractCodeInterprocEvidenceSource(context.Context, string) error {
	return nil
}

func (stubCodeValueFlowStaleCleanupWriter) RetractCodeInterprocEvidenceByUIDs(context.Context, []string, []string, string) error {
	return nil
}

func (stubCodeValueFlowStaleCleanupWriter) RetractCodeInterprocEvidenceSourceByUIDs(context.Context, []string, string) error {
	return nil
}

func (stubCodeValueFlowStaleCleanupWriter) RetractStaleCodeInterprocEvidenceByUIDs(context.Context, []string, string, string, string) error {
	return nil
}

func (stubCodeValueFlowStaleCleanupWriter) WriteCodeTaintEvidence(context.Context, []map[string]any, string, string, string) error {
	return nil
}

func (stubCodeValueFlowStaleCleanupWriter) RetractCodeTaintEvidence(context.Context, []string, string, string) error {
	return nil
}

func (stubCodeValueFlowStaleCleanupWriter) RetractCodeTaintEvidenceByUIDs(context.Context, []string, []string, string) error {
	return nil
}

func (stubCodeValueFlowStaleCleanupWriter) RetractStaleCodeTaintEvidenceByUIDs(context.Context, []string, string, string, string) error {
	return nil
}

type stubCodeValueFlowStaleCleanupLeaseManager struct{}

func (stubCodeValueFlowStaleCleanupLeaseManager) ClaimPartitionLease(
	_ context.Context,
	_ string,
	_, _ int,
	_ string,
	_ time.Duration,
) (bool, error) {
	return true, nil
}

func (stubCodeValueFlowStaleCleanupLeaseManager) ReleasePartitionLease(
	_ context.Context,
	_ string,
	_, _ int,
	_ string,
) error {
	return nil
}
