// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retention

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/testutil"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type fakePartitionReindexer struct {
	fn    func(context.Context, SearchIndexReindexRequest) (SearchIndexReindexResult, error)
	calls []SearchIndexReindexRequest
}

func (f *fakePartitionReindexer) ReindexSearchIndexPartition(
	ctx context.Context,
	req SearchIndexReindexRequest,
) (SearchIndexReindexResult, error) {
	f.calls = append(f.calls, req)
	if f.fn != nil {
		return f.fn(ctx, req)
	}
	return SearchIndexReindexResult{
		Leaf:             req.Leaf,
		Partition:        strings.TrimPrefix(req.Leaf, "eshu_search_index_terms_"),
		IndexBytesBefore: 10 << 30,
		IndexBytesAfter:  128 << 20,
		BytesReclaimed:   (10 << 30) - (128 << 20),
		Duration:         2 * time.Second,
		Outcome:          reindexOutcomeReindexed,
	}, nil
}

func TestGenerationRetentionRunnerReindexSelectsHighestIndexBytesOncePerCycleAndIgnoresRetainedHeap(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	sizes := &fakePartitionSizesCensuser{results: []PartitionSizesResult{
		{
			Leaves: []PartitionLeafSize{
				// Retained heap after PK shrink: TotalBytes 41.3 GB >= 4 GiB, high total bytes/row,
				// but IndexBytes < 4 GiB — must NEVER trigger reindex.
				{Partition: "p29", Leaf: "eshu_search_index_terms_p29", TotalBytes: 41300000000, HeapBytes: 40800000000, IndexBytes: 500 << 20, EstimatedRows: 1000, BytesPerRow: 41300000, Suspect: "page"},
				// Dense PK: IndexBytes 8 GiB >= 4 GiB, but IndexBytes/Rows = 4 KiB < 8 KiB — must NOT trigger.
				{Partition: "p03", Leaf: "eshu_search_index_terms_p03", TotalBytes: 12 << 30, HeapBytes: 4 << 30, IndexBytes: 8 << 30, EstimatedRows: 2 << 20, BytesPerRow: 6144},
				// Two bloated PKs: p17 has larger IndexBytes than p08.
				{Partition: "p08", Leaf: "eshu_search_index_terms_p08", TotalBytes: 9 << 30, HeapBytes: 1 << 30, IndexBytes: 8 << 30, EstimatedRows: 10000, BytesPerRow: 900000, Suspect: "warn"},
				{Partition: "p17", Leaf: "eshu_search_index_terms_p17", TotalBytes: 15 << 30, HeapBytes: 1 << 30, IndexBytes: 14 << 30, EstimatedRows: 10000, BytesPerRow: 1500000, Suspect: "page"},
			},
		},
		{
			Leaves: []PartitionLeafSize{
				{Partition: "p29", Leaf: "eshu_search_index_terms_p29", TotalBytes: 41300000000, HeapBytes: 40800000000, IndexBytes: 500 << 20, EstimatedRows: 1000},
				{Partition: "p08", Leaf: "eshu_search_index_terms_p08", TotalBytes: 9 << 30, HeapBytes: 1 << 30, IndexBytes: 8 << 30, EstimatedRows: 10000},
				// Still > 4 GiB (e.g. partial shrink) but within 24h cooldown: must NOT repeat immediately.
				{Partition: "p17", Leaf: "eshu_search_index_terms_p17", TotalBytes: 15 << 30, HeapBytes: 1 << 30, IndexBytes: 14 << 30, EstimatedRows: 10000},
			},
		},
		{
			Leaves: []PartitionLeafSize{
				// Both p17 and p08 are now in 24h cooldown; only retained-heap p29 (TotalBytes=41.3GB,
				// IndexBytes=500MiB, IndexBytes/Rows=512KiB) and dense p03 remain — must trigger 0 reindexes.
				{Partition: "p29", Leaf: "eshu_search_index_terms_p29", TotalBytes: 41300000000, HeapBytes: 40800000000, IndexBytes: 500 << 20, EstimatedRows: 1000, BytesPerRow: 41300000, Suspect: "page"},
				{Partition: "p03", Leaf: "eshu_search_index_terms_p03", TotalBytes: 12 << 30, HeapBytes: 4 << 30, IndexBytes: 8 << 30, EstimatedRows: 2 << 20, BytesPerRow: 6144},
				{Partition: "p08", Leaf: "eshu_search_index_terms_p08", TotalBytes: 9 << 30, HeapBytes: 1 << 30, IndexBytes: 8 << 30, EstimatedRows: 10000},
				{Partition: "p17", Leaf: "eshu_search_index_terms_p17", TotalBytes: 15 << 30, HeapBytes: 1 << 30, IndexBytes: 14 << 30, EstimatedRows: 10000},
			},
		},
	}}
	reindexer := &fakePartitionReindexer{}
	runner := &Runner{
		Pruner:             &fakeGenerationRetentionPruner{},
		OrphanSweeper:      &fakeOrphanSweeper{},
		PartitionSizes:     sizes,
		PartitionReindexer: reindexer,
		Config: Config{
			PollInterval: time.Hour,
			Policy: Policy{
				SearchIndexReindexEnabled: true,
			},
		},
		Now: func() time.Time { return now },
	}

	_, err := runner.RunOnce(context.Background())
	require.NoError(t, err)
	require.Len(t, reindexer.calls, 1)
	require.Equal(t, "eshu_search_index_terms_p17", reindexer.calls[0].Leaf)
	require.Equal(t, 30*time.Minute, reindexer.calls[0].Timeout)

	// Within the same poll interval: skipped by cadence.
	now = now.Add(30 * time.Minute)
	_, err = runner.RunOnce(context.Background())
	require.NoError(t, err)
	require.Len(t, reindexer.calls, 1)

	// Next poll interval: p17 is on 24h cooldown so p08 is selected, and p29 (retained heap) is ignored.
	now = now.Add(31 * time.Minute)
	_, err = runner.RunOnce(context.Background())
	require.NoError(t, err)
	require.Len(t, reindexer.calls, 2)
	require.Equal(t, "eshu_search_index_terms_p08", reindexer.calls[1].Leaf)

	// Third poll interval: p17 and p08 are both in 24h cooldown; retained-heap p29 and dense p03 must NOT trigger.
	now = now.Add(61 * time.Minute)
	_, err = runner.RunOnce(context.Background())
	require.NoError(t, err)
	require.Len(t, reindexer.calls, 2)

	t.Run("isolated_retained_heap_leaf_never_triggers_reindex", func(t *testing.T) {
		isolatedReindexer := &fakePartitionReindexer{}
		isolatedRunner := &Runner{
			Pruner:        &fakeGenerationRetentionPruner{},
			OrphanSweeper: &fakeOrphanSweeper{},
			PartitionSizes: &fakePartitionSizesCensuser{results: []PartitionSizesResult{
				{
					Leaves: []PartitionLeafSize{
						// TotalBytes >= 4 GiB and IndexBytes/EstimatedRows >= 8 KiB/row,
						// but IndexBytes < 4 GiB: eligibility must check IndexBytes, never TotalBytes.
						{
							Partition:     "p29",
							Leaf:          "eshu_search_index_terms_p29",
							TotalBytes:    41300000000,
							HeapBytes:     40800000000,
							IndexBytes:    500 << 20,
							EstimatedRows: 1000,
							BytesPerRow:   41300000,
							Suspect:       "page",
						},
					},
				},
			}},
			PartitionReindexer: isolatedReindexer,
			Config: Config{
				PollInterval: time.Hour,
				Policy: Policy{
					SearchIndexReindexEnabled: true,
				},
			},
			Now: func() time.Time { return now },
		}

		_, err := isolatedRunner.RunOnce(context.Background())
		require.NoError(t, err)
		require.Empty(t, isolatedReindexer.calls)
	})
}

func TestGenerationRetentionRunnerReindexCooldownAcrossOutcomesAndStaleStatsContinue(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	outcomes := []struct {
		name    string
		outcome string
		err     error
	}{
		{name: "failed", outcome: reindexOutcomeFailed, err: errors.New("statement_timeout")},
		{name: "lock_held", outcome: reindexOutcomeSkippedLockHeld},
		{name: "advisory_busy", outcome: reindexOutcomeSkippedAdvisoryBusy},
	}

	for _, tc := range outcomes {
		t.Run(tc.name, func(t *testing.T) {
			tNow := now
			leaf := PartitionLeafSize{
				Partition:     "p29",
				Leaf:          "eshu_search_index_terms_p29",
				TotalBytes:    10 << 30,
				IndexBytes:    9 << 30,
				EstimatedRows: 1000,
			}
			sizes := &fakePartitionSizesCensuser{results: []PartitionSizesResult{
				{Leaves: []PartitionLeafSize{leaf}},
				{Leaves: []PartitionLeafSize{leaf}},
				{Leaves: []PartitionLeafSize{leaf}},
			}}
			reindexer := &fakePartitionReindexer{
				fn: func(_ context.Context, req SearchIndexReindexRequest) (SearchIndexReindexResult, error) {
					return SearchIndexReindexResult{
						Leaf:      req.Leaf,
						Partition: "p29",
						Outcome:   tc.outcome,
						Duration:  time.Second,
					}, tc.err
				},
			}
			runner := &Runner{
				Pruner:             &fakeGenerationRetentionPruner{},
				OrphanSweeper:      &fakeOrphanSweeper{},
				PartitionSizes:     sizes,
				PartitionReindexer: reindexer,
				Config: Config{
					PollInterval: time.Hour,
					Policy: Policy{
						SearchIndexReindexEnabled:  true,
						SearchIndexReindexCooldown: 24 * time.Hour,
					},
				},
				Now: func() time.Time { return tNow },
			}

			_, err := runner.RunOnce(context.Background())
			require.NoError(t, err)
			require.Len(t, reindexer.calls, 1)

			tNow = tNow.Add(12 * time.Hour)
			_, err = runner.RunOnce(context.Background())
			require.NoError(t, err)
			require.Len(t, reindexer.calls, 1, "outcome %s must enter 24h cooldown", tc.name)

			tNow = tNow.Add(13 * time.Hour)
			_, err = runner.RunOnce(context.Background())
			require.NoError(t, err)
			require.Len(t, reindexer.calls, 2, "must retry once cooldown elapses")
		})
	}

	t.Run("zero_row_stale_stats_does_not_burn_slot_or_cooldown", func(t *testing.T) {
		tNow := now
		sizes := &fakePartitionSizesCensuser{results: []PartitionSizesResult{
			{Leaves: []PartitionLeafSize{
				{Partition: "p01", Leaf: "eshu_search_index_terms_p01", TotalBytes: 12 << 30, IndexBytes: 10 << 30, EstimatedRows: 0},
				{Partition: "p02", Leaf: "eshu_search_index_terms_p02", TotalBytes: 9 << 30, IndexBytes: 8 << 30, EstimatedRows: 0},
			}},
		}}
		reindexer := &fakePartitionReindexer{
			fn: func(_ context.Context, req SearchIndexReindexRequest) (SearchIndexReindexResult, error) {
				if req.Leaf == "eshu_search_index_terms_p01" {
					return SearchIndexReindexResult{
						Leaf: req.Leaf, Partition: "p01", Outcome: reindexOutcomeSkippedStaleStats, Duration: 5 * time.Millisecond,
					}, nil
				}
				return SearchIndexReindexResult{
					Leaf: req.Leaf, Partition: "p02", IndexBytesBefore: 8 << 30, IndexBytesAfter: 8192,
					BytesReclaimed: (8 << 30) - 8192, Outcome: reindexOutcomeReindexed, Duration: time.Second,
				}, nil
			},
		}
		runner := &Runner{
			Pruner:             &fakeGenerationRetentionPruner{},
			OrphanSweeper:      &fakeOrphanSweeper{},
			PartitionSizes:     sizes,
			PartitionReindexer: reindexer,
			Config: Config{
				PollInterval: time.Hour,
				Policy:       Policy{SearchIndexReindexEnabled: true},
			},
			Now: func() time.Time { return tNow },
		}

		_, err := runner.RunOnce(context.Background())
		require.NoError(t, err)
		require.Len(t, reindexer.calls, 2)
		require.Equal(t, "eshu_search_index_terms_p01", reindexer.calls[0].Leaf)
		require.Equal(t, "eshu_search_index_terms_p02", reindexer.calls[1].Leaf)
	})
}

func TestGenerationRetentionRunnerReindexMetricsStructuredLogsAndLeaseLoss(t *testing.T) {
	reader := metric.NewManualReader()
	instruments, err := telemetry.NewInstruments(metric.NewMeterProvider(metric.WithReader(reader)).Meter("test"))
	require.NoError(t, err)
	var logs bytes.Buffer
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

	sizes := &fakePartitionSizesCensuser{results: []PartitionSizesResult{
		{Leaves: []PartitionLeafSize{{Partition: "p29", Leaf: "eshu_search_index_terms_p29", IndexBytes: 10 << 30, EstimatedRows: 100}}},
		{Leaves: []PartitionLeafSize{{Partition: "p30", Leaf: "eshu_search_index_terms_p30", IndexBytes: 8 << 30, EstimatedRows: 100}}},
	}}
	reindexer := &fakePartitionReindexer{
		fn: func(_ context.Context, req SearchIndexReindexRequest) (SearchIndexReindexResult, error) {
			if req.Leaf == "eshu_search_index_terms_p29" {
				return SearchIndexReindexResult{
					Leaf:             "public.eshu_search_index_terms_p29",
					Partition:        "p29",
					IndexBytesBefore: 10 << 30,
					IndexBytesAfter:  200 << 20,
					BytesReclaimed:   (10 << 30) - (200 << 20),
					Duration:         12 * time.Second,
					Outcome:          reindexOutcomeReindexed,
				}, nil
			}
			return SearchIndexReindexResult{
				Leaf:             "public.eshu_search_index_terms_p30",
				Partition:        "p30",
				IndexBytesBefore: 8 << 30,
				Duration:         5 * time.Second,
				Outcome:          reindexOutcomeFailed,
			}, errors.New("canceled mid-build")
		},
	}

	runner := &Runner{
		Pruner:             &fakeGenerationRetentionPruner{},
		OrphanSweeper:      &fakeOrphanSweeper{},
		PartitionSizes:     sizes,
		PartitionReindexer: reindexer,
		Config: Config{
			PollInterval: time.Hour,
			Policy:       Policy{SearchIndexReindexEnabled: true},
		},
		Instruments: instruments,
		Logger:      slog.New(slog.NewJSONHandler(&logs, nil)),
		Now:         func() time.Time { return now },
	}

	_, err = runner.RunOnce(context.Background())
	require.NoError(t, err)
	now = now.Add(time.Hour)
	_, err = runner.RunOnce(context.Background())
	require.NoError(t, err)

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	require.Equal(t, int64(1), testutil.CounterValue(t, rm, "eshu_dp_search_index_partition_reindex_total",
		map[string]string{"partition": "p29", "outcome": "reindexed"}))
	require.Equal(t, int64(1), testutil.CounterValue(t, rm, "eshu_dp_search_index_partition_reindex_total",
		map[string]string{"partition": "p30", "outcome": "failed"}))
	require.Equal(t, int64((10<<30)-(200<<20)), testutil.CounterValue(t, rm, "eshu_dp_search_index_partition_reindex_bytes_reclaimed_total",
		map[string]string{"partition": "p29"}))
	require.Equal(t, int64(1), testutil.CounterValue(t, rm, "eshu_dp_generation_retention_failures_total",
		map[string]string{"reason": "search_index_partition_reindex"}))
	phaseCount, phaseSum := retentionHistogramPoint(t, rm, "eshu_dp_generation_retention_phase_duration_seconds",
		map[string]string{"phase": "reindex_search_index_partition"})
	require.Equal(t, uint64(2), phaseCount)
	require.InDelta(t, 17.0, phaseSum, 1e-6)

	var foundCompleted bool
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var entry map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &entry))
		if entry["msg"] == "generation retention search index partition reindex completed" {
			foundCompleted = true
			for _, field := range []string{"partition", "leaf", "index_bytes_before", "index_bytes_after", "bytes_reclaimed", "duration_seconds", "outcome"} {
				_, ok := entry[field]
				require.True(t, ok, "log missing structured field %q: %v", field, entry)
			}
		}
	}
	require.True(t, foundCompleted, "missing reindex completion structured log")
}

func TestGenerationRetentionRunnerReindexAbortsOnLeaseLossBeforeSubsequentSweeps(t *testing.T) {
	t.Parallel()

	leaseMgr := &fakePartitionLeaseManager{}
	var supersededCalls, relationshipCalls atomic.Int32
	reindexer := &fakePartitionReindexer{
		fn: func(runCtx context.Context, _ SearchIndexReindexRequest) (SearchIndexReindexResult, error) {
			leaseMgr.mu.Lock()
			leaseMgr.owner = "pod-stealer"
			leaseMgr.mu.Unlock()
			<-runCtx.Done()
			return SearchIndexReindexResult{Outcome: reindexOutcomeFailed}, runCtx.Err()
		},
	}
	runner := &Runner{
		Pruner:              &fakeGenerationRetentionPruner{},
		LeaseManager:        leaseMgr,
		OrphanSweeper:       &fakeOrphanSweeper{},
		SupersededSweeper:   &countingSupersededSweeper{calls: &supersededCalls},
		RelationshipSweeper: &countingRelationshipSweeper{calls: &relationshipCalls},
		PartitionSizes: &fakePartitionSizesCensuser{results: []PartitionSizesResult{
			{Leaves: []PartitionLeafSize{{Partition: "p29", Leaf: "eshu_search_index_terms_p29", IndexBytes: 8 << 30, EstimatedRows: 100}}},
		}},
		PartitionReindexer: reindexer,
		Config: Config{
			PollInterval: time.Hour,
			LeaseOwner:   "pod-owner",
			LeaseTTL:     40 * time.Millisecond,
			Policy: Policy{
				SearchIndexReindexEnabled:         true,
				SearchIndexSupersededSweepEnabled: true,
				RelationshipRetentionSweepEnabled: true,
			},
		},
	}

	_, err := runner.RunOnce(context.Background())
	require.ErrorIs(t, err, errGenerationRetentionLeaseLost)
	require.Len(t, reindexer.calls, 1)
	require.Zero(t, supersededCalls.Load())
	require.Zero(t, relationshipCalls.Load())
}

func TestGenerationRetentionRunnerReindexSkipsAboveMaxIndexBytesWithoutBurningSlot(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	const maxBytes = int64(256) << 30
	const overMaxBytes = int64(300) << 30

	t.Run("skips_oversized_enters_cooldown_and_allows_other_leaf", func(t *testing.T) {
		tNow := now
		reader := metric.NewManualReader()
		instruments, err := telemetry.NewInstruments(metric.NewMeterProvider(metric.WithReader(reader)).Meter("test"))
		require.NoError(t, err)
		var logs bytes.Buffer

		sizes := &fakePartitionSizesCensuser{results: []PartitionSizesResult{
			{Leaves: []PartitionLeafSize{
				{Partition: "p29", Leaf: "eshu_search_index_terms_p29", TotalBytes: overMaxBytes + (1 << 30), IndexBytes: overMaxBytes, EstimatedRows: 1000},
				{Partition: "p08", Leaf: "eshu_search_index_terms_p08", TotalBytes: 9 << 30, IndexBytes: 8 << 30, EstimatedRows: 1000},
			}},
			{Leaves: []PartitionLeafSize{
				{Partition: "p29", Leaf: "eshu_search_index_terms_p29", TotalBytes: overMaxBytes + (1 << 30), IndexBytes: overMaxBytes, EstimatedRows: 1000},
			}},
			{Leaves: []PartitionLeafSize{
				{Partition: "p29", Leaf: "eshu_search_index_terms_p29", TotalBytes: overMaxBytes + (1 << 30), IndexBytes: overMaxBytes, EstimatedRows: 1000},
			}},
		}}
		reindexer := &fakePartitionReindexer{}
		runner := &Runner{
			Pruner:             &fakeGenerationRetentionPruner{},
			OrphanSweeper:      &fakeOrphanSweeper{},
			PartitionSizes:     sizes,
			PartitionReindexer: reindexer,
			Config: Config{
				PollInterval: time.Hour,
				Policy: Policy{
					SearchIndexReindexEnabled:       true,
					SearchIndexReindexCooldown:      24 * time.Hour,
					SearchIndexReindexMaxIndexBytes: maxBytes,
				},
			},
			Instruments: instruments,
			Logger:      slog.New(slog.NewJSONHandler(&logs, nil)),
			Now:         func() time.Time { return tNow },
		}

		_, err = runner.RunOnce(context.Background())
		require.NoError(t, err)
		// p29 must NOT invoke reindexer (0 SQL), and must NOT consume p08's slot.
		require.Len(t, reindexer.calls, 1)
		require.Equal(t, "eshu_search_index_terms_p08", reindexer.calls[0].Leaf)

		// Next poll (1h later): p29 is on 24h cooldown, so 0 reindex calls and no duplicate skipped metric.
		tNow = tNow.Add(time.Hour)
		_, err = runner.RunOnce(context.Background())
		require.NoError(t, err)
		require.Len(t, reindexer.calls, 1)

		var rm metricdata.ResourceMetrics
		require.NoError(t, reader.Collect(context.Background(), &rm))
		require.Equal(t, int64(1), testutil.CounterValue(t, rm, "eshu_dp_search_index_partition_reindex_total",
			map[string]string{"partition": "p29", "outcome": "skipped_max_index_bytes"}))
		require.Equal(t, int64(1), testutil.CounterValue(t, rm, "eshu_dp_search_index_partition_reindex_total",
			map[string]string{"partition": "p08", "outcome": "reindexed"}))

		// After cooldown expires (25h total), p29 is evaluated again and emits skipped_max_index_bytes once more.
		tNow = tNow.Add(24 * time.Hour)
		_, err = runner.RunOnce(context.Background())
		require.NoError(t, err)
		require.Len(t, reindexer.calls, 1)

		var rmAfter metricdata.ResourceMetrics
		require.NoError(t, reader.Collect(context.Background(), &rmAfter))
		require.Equal(t, int64(2), testutil.CounterValue(t, rmAfter, "eshu_dp_search_index_partition_reindex_total",
			map[string]string{"partition": "p29", "outcome": "skipped_max_index_bytes"}))

		var foundWarn bool
		for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
			var entry map[string]any
			require.NoError(t, json.Unmarshal([]byte(line), &entry))
			if entry["level"] == "WARN" && entry["outcome"] == "skipped_max_index_bytes" {
				foundWarn = true
				require.Equal(t, "p29", entry["partition"])
				require.Equal(t, "eshu_search_index_terms_p29", entry["leaf"])
				require.Equal(t, float64(overMaxBytes), entry["index_bytes"])
				require.Equal(t, float64(maxBytes), entry["max_index_bytes"])
			}
		}
		require.True(t, foundWarn, "missing WARN log for skipped_max_index_bytes: %s", logs.String())
	})
}

func TestGenerationRetentionRunnerReindexCleanupFailureLogsWarnAndIncrementsReason(t *testing.T) {
	reader := metric.NewManualReader()
	instruments, err := telemetry.NewInstruments(metric.NewMeterProvider(metric.WithReader(reader)).Meter("test"))
	require.NoError(t, err)
	var logs bytes.Buffer

	sizes := &fakePartitionSizesCensuser{results: []PartitionSizesResult{
		{Leaves: []PartitionLeafSize{{Partition: "p30", Leaf: "eshu_search_index_terms_p30", IndexBytes: 8 << 30, EstimatedRows: 100}}},
	}}
	reindexer := &fakePartitionReindexer{
		fn: func(_ context.Context, _ SearchIndexReindexRequest) (SearchIndexReindexResult, error) {
			return SearchIndexReindexResult{
				Leaf:             "public.eshu_search_index_terms_p30",
				Partition:        "p30",
				IndexBytesBefore: 8 << 30,
				Duration:         5 * time.Second,
				Outcome:          reindexOutcomeFailed,
				CleanupErr:       errors.New("drop invalid _ccnew failed"),
			}, errors.New("statement_timeout")
		},
	}

	runner := &Runner{
		Pruner:             &fakeGenerationRetentionPruner{},
		OrphanSweeper:      &fakeOrphanSweeper{},
		PartitionSizes:     sizes,
		PartitionReindexer: reindexer,
		Config: Config{
			PollInterval: time.Hour,
			Policy:       Policy{SearchIndexReindexEnabled: true},
		},
		Instruments: instruments,
		Logger:      slog.New(slog.NewJSONHandler(&logs, nil)),
	}

	_, err = runner.RunOnce(context.Background())
	require.NoError(t, err)

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	require.Equal(t, int64(1), testutil.CounterValue(t, rm, "eshu_dp_generation_retention_failures_total",
		map[string]string{"reason": "search_index_partition_reindex"}))
	require.Equal(t, int64(1), testutil.CounterValue(t, rm, "eshu_dp_generation_retention_failures_total",
		map[string]string{"reason": "search_index_partition_reindex_cleanup"}))
	require.Equal(t, int64(1), testutil.CounterValue(t, rm, "eshu_dp_search_index_partition_reindex_total",
		map[string]string{"partition": "p30", "outcome": "failed"}))

	var foundCleanupWarn bool
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var entry map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &entry))
		if entry["level"] == "WARN" && entry["cleanup_error"] != nil {
			foundCleanupWarn = true
			require.Equal(t, "p30", entry["partition"])
			require.Equal(t, "public.eshu_search_index_terms_p30", entry["leaf"])
			require.Contains(t, entry["cleanup_error"], "drop invalid _ccnew failed")
		}
	}
	require.True(t, foundCleanupWarn, "missing WARN log for cleanup failure: %s", logs.String())
}
