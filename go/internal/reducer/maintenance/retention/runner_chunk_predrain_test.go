// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retention

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestGenerationRetentionRunnerBoundsChunkPredeleteByPollInterval pins the
// #10020 deadline: an unset chunk pre-delete deadline becomes a quarter of
// the poll interval, and an explicit one is passed through unchanged.
func TestGenerationRetentionRunnerBoundsChunkPredeleteByPollInterval(t *testing.T) {
	pruner := &fakeGenerationRetentionPruner{}
	runner := &Runner{Pruner: pruner, Config: Config{PollInterval: 20 * time.Minute}}
	_, err := runner.RunOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, 5*time.Minute, pruner.policies[0].ChunkPredeleteDeadline)
	require.Zero(t, runner.Config.Policy.ChunkPredeleteDeadline, "RunOnce must not rewrite the configured policy")

	runner.Config.Policy.ChunkPredeleteDeadline = time.Minute
	_, err = runner.RunOnce(context.Background())
	require.NoError(t, err)
	require.Equal(t, time.Minute, pruner.policies[1].ChunkPredeleteDeadline)
}

// TestGenerationRetentionRunnerRecordsChunkPredeleteBatches pins the #10020
// batches-per-pass histogram, the predrain phase, and the cycle log field an
// operator reads to see the chunk pre-delete's share of a pass. It also pins
// the predrained-over-limit count Gate-3 reads to tell a predrained-normal
// cycle (batches > 0, over-limit count 0) from a chunk-shaped one, and the
// #10677 predrained-skipped rows that name the pre-Begin output for
// generations the pass did not prune.
func TestGenerationRetentionRunnerRecordsChunkPredeleteBatches(t *testing.T) {
	reader := metric.NewManualReader()
	instruments, err := telemetry.NewInstruments(metric.NewMeterProvider(metric.WithReader(reader)).Meter("test"))
	require.NoError(t, err)
	var logs bytes.Buffer
	runner := &Runner{
		Pruner: &fakeGenerationRetentionPruner{results: []Result{{
			GenerationsPruned: 1,
			RowsPruned:        map[string]int64{"fact_records": 250000, "scope_generations": 1},
			Skipped:           map[string]int{"row_limit_chunked": 1},
			PhaseDurations: map[string]time.Duration{
				"predrain_chunk": 2 * time.Second,
			},
			ChunkPredeleteBatches:          4,
			PredrainedOverLimitGenerations: 2,
			PredrainedSkippedRows:          150,
		}}},
		Config:      Config{PollInterval: time.Hour},
		Instruments: instruments,
		Logger:      slog.New(slog.NewJSONHandler(&logs, nil)),
	}
	_, err = runner.RunOnce(context.Background())
	require.NoError(t, err)

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	var batches *metricdata.HistogramDataPoint[int64]
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == "eshu_dp_generation_retention_chunk_predelete_batches" {
				histogram := m.Data.(metricdata.Histogram[int64])
				batches = &histogram.DataPoints[0]
			}
		}
	}
	require.NotNil(t, batches, "chunk pre-delete batches histogram not recorded")
	require.Equal(t, uint64(1), batches.Count)
	require.Equal(t, int64(4), batches.Sum)
	var overLimit *metricdata.HistogramDataPoint[int64]
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == "eshu_dp_generation_retention_predrained_over_limit_generations" {
				histogram := m.Data.(metricdata.Histogram[int64])
				overLimit = &histogram.DataPoints[0]
			}
		}
	}
	require.NotNil(t, overLimit, "predrained over-limit generations histogram not recorded")
	require.Equal(t, uint64(1), overLimit.Count)
	require.Equal(t, int64(2), overLimit.Sum)
	var skipped *metricdata.HistogramDataPoint[int64]
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name == "eshu_dp_generation_retention_predrained_skipped_rows" {
				histogram := m.Data.(metricdata.Histogram[int64])
				skipped = &histogram.DataPoints[0]
			}
		}
	}
	require.NotNil(t, skipped, "predrained skipped rows histogram not recorded")
	require.Equal(t, uint64(1), skipped.Count)
	require.Equal(t, int64(150), skipped.Sum)
	count, sum := retentionHistogramPoint(t, rm, "eshu_dp_generation_retention_phase_duration_seconds", map[string]string{"phase": "predrain_chunk"})
	require.Equal(t, uint64(1), count)
	require.InDelta(t, 2.0, sum, 1e-9)
	require.Contains(t, logs.String(), `"chunk_predelete_batches":4`)
	require.Contains(t, logs.String(), `"predrained_over_limit_generations":2`)
	require.Contains(t, logs.String(), `"predrained_skipped_rows":150`)
}

// TestGenerationRetentionRunnerRecordsPerClassAndSupportsPredrainTelemetry pins
// the #11936 per-class pruned counter, supports predrain rows counter, supports
// predrain batch duration histogram, and cycle structured log fields.
func TestGenerationRetentionRunnerRecordsPerClassAndSupportsPredrainTelemetry(t *testing.T) {
	reader := metric.NewManualReader()
	instruments, err := telemetry.NewInstruments(metric.NewMeterProvider(metric.WithReader(reader)).Meter("test"))
	require.NoError(t, err)
	var logs bytes.Buffer
	runner := &Runner{
		Pruner: &fakeGenerationRetentionPruner{results: []Result{{
			GenerationsPruned: 6,
			GenerationsPrunedByClass: map[string]int{
				"deactivated": 2,
				"vuln_intel":  2,
				"failed":      1,
				"general":     1,
			},
			RowsPruned: map[string]int64{
				"supply_chain_impact_finding_supports": 5000,
				"scope_generations":                    6,
			},
			SupportsPredrainRows:           5000,
			SupportsPredrainBatches:        3,
			SupportsPredrainDuration:       600 * time.Millisecond,
			SupportsPredrainBatchDurations: []time.Duration{150 * time.Millisecond, 200 * time.Millisecond, 250 * time.Millisecond},
		}}},
		Config:      Config{PollInterval: time.Hour},
		Instruments: instruments,
		Logger:      slog.New(slog.NewJSONHandler(&logs, nil)),
	}
	_, err = runner.RunOnce(context.Background())
	require.NoError(t, err)

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))

	classCounts := map[string]int64{}
	var supportsRows int64
	var supportsBatchCount uint64
	var supportsBatchSum float64
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch m.Name {
			case "eshu_dp_generation_retention_generations_pruned_by_class_total":
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					if val, ok := dp.Attributes.Value("class"); ok {
						classCounts[val.AsString()] = dp.Value
					}
				}
			case "eshu_dp_generation_retention_supports_predrain_rows_total":
				for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
					supportsRows += dp.Value
				}
			case "eshu_dp_generation_retention_supports_predrain_batch_duration_seconds":
				for _, dp := range m.Data.(metricdata.Histogram[float64]).DataPoints {
					supportsBatchCount += dp.Count
					supportsBatchSum += dp.Sum
				}
			}
		}
	}
	require.Equal(t, map[string]int64{"deactivated": 2, "vuln_intel": 2, "failed": 1, "general": 1}, classCounts)
	require.Equal(t, int64(5000), supportsRows)
	require.Equal(t, uint64(3), supportsBatchCount)
	require.InDelta(t, 0.6, supportsBatchSum, 1e-6)
	require.Contains(t, logs.String(), `"generations_pruned_by_class"`)
	require.Contains(t, logs.String(), `"supports_predrain_rows":5000`)
	require.Contains(t, logs.String(), `"supports_predrain_batches":3`)
	require.Contains(t, logs.String(), `"supports_predrain_duration_seconds":0.6`)
}
