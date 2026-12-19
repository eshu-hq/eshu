// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestStableKeyFillPauseReasons pins each pause condition of ruling 1.6 and that an
// unreadable condition is never clear.
func TestStableKeyFillPauseReasons(t *testing.T) {
	t.Parallel()

	limits := StableKeyFillLimits{MaxReplayLag: 60 * time.Second, MinFreeDiskBytes: 100e9}
	clear := StableKeyFillPauseState{ReplayLag: 5 * time.Second, FreeDiskBytes: 500e9, DiskKnown: true}
	for name, tc := range map[string]struct {
		limits StableKeyFillLimits
		state  StableKeyFillPauseState
		want   string
	}{
		"clear":                        {limits, clear, ""},
		"replay lag at the limit":      {limits, StableKeyFillPauseState{ReplayLag: 60 * time.Second, FreeDiskBytes: 500e9, DiskKnown: true}, ""},
		"replay lag over":              {limits, StableKeyFillPauseState{ReplayLag: 61 * time.Second, FreeDiskBytes: 500e9, DiskKnown: true}, telemetry.SupplyChainImpactStableKeyFillPauseReplayLag},
		"free disk under":              {limits, StableKeyFillPauseState{FreeDiskBytes: 99e9, DiskKnown: true}, telemetry.SupplyChainImpactStableKeyFillPauseFreeDisk},
		"free disk at the limit":       {limits, StableKeyFillPauseState{FreeDiskBytes: 100e9, DiskKnown: true}, ""},
		"disk unreadable":              {limits, StableKeyFillPauseState{}, telemetry.SupplyChainImpactStableKeyFillPauseDiskUnreadable},
		"index build":                  {limits, StableKeyFillPauseState{FreeDiskBytes: 500e9, DiskKnown: true, IndexBuilding: true}, telemetry.SupplyChainImpactStableKeyFillPauseIndexBuild},
		"disk limit off":               {StableKeyFillLimits{MaxReplayLag: 60 * time.Second}, StableKeyFillPauseState{}, ""},
		"lag limit off":                {StableKeyFillLimits{MinFreeDiskBytes: 100e9}, StableKeyFillPauseState{ReplayLag: time.Hour, FreeDiskBytes: 500e9, DiskKnown: true}, ""},
		"index build beats limits off": {StableKeyFillLimits{}, StableKeyFillPauseState{IndexBuilding: true}, telemetry.SupplyChainImpactStableKeyFillPauseIndexBuild},
	} {
		if got := tc.limits.PauseReason(tc.state); got != tc.want {
			t.Errorf("%s: PauseReason = %q, want %q", name, got, tc.want)
		}
	}
}

func TestStableKeyFillProbeReadsLagIndexBuildAndDisk(t *testing.T) {
	t.Parallel()

	q := &fakeQueryer{responses: []fakeRows{
		{rows: [][]any{{float64(12.5)}}},
		{rows: [][]any{{true}}},
	}}
	probe := StableKeyFillProbe{DB: q, FreeDisk: func(context.Context) (int64, bool, error) { return 250e9, true, nil }}
	state, err := probe.Read(context.Background())
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if state.ReplayLag != 12500*time.Millisecond || !state.IndexBuilding || state.FreeDiskBytes != 250e9 || !state.DiskKnown {
		t.Fatalf("state = %+v", state)
	}
	if len(q.queries) != 2 ||
		!strings.Contains(q.queries[0], "pg_stat_replication") || !strings.Contains(q.queries[0], "replay_lag") ||
		!strings.Contains(q.queries[1], "pg_stat_progress_create_index") {
		t.Fatalf("probe statements = %v", q.queries)
	}
	for _, query := range q.queries {
		if strings.Contains(query, "pg_current_wal_lsn") {
			t.Fatalf("the probe reads the log position, which every writer moves: %s", query)
		}
	}

	// A condition that cannot be read is an error, never a clear reading.
	failing := StableKeyFillProbe{DB: &fakeQueryer{responses: []fakeRows{{err: errors.New("permission denied")}}}}
	if _, err := failing.Read(context.Background()); err == nil {
		t.Fatal("an unreadable replay lag was taken as clear")
	}
	noDisk := StableKeyFillProbe{DB: &fakeQueryer{responses: []fakeRows{{rows: [][]any{{float64(0)}}}, {rows: [][]any{{false}}}}}}
	state, err = noDisk.Read(context.Background())
	if err != nil || state.DiskKnown {
		t.Fatalf("no disk reading wired: state=%+v err=%v, want DiskKnown false", state, err)
	}
}
