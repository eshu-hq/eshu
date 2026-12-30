// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestActiveWorkSummaryCalibratedBoundary exercises both sides of the revised
// gate on analyzed PostgreSQL rows, including the band the old gate missed.
func TestActiveWorkSummaryCalibratedBoundary(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		if os.Getenv("ESHU_REQUIRE_ACTIVE_WORK_PROJECTION_PROOF") == "1" {
			t.Fatal("ESHU_POSTGRES_DSN is required for the calibrated boundary proof")
		}
		t.Skip("set ESHU_POSTGRES_DSN to run the calibrated boundary proof")
	}
	ctx := context.Background()
	conn := openStatusSemanticsSchema(ctx, t, dsn)
	for _, tc := range []struct {
		name, wantMode string
		perMille       int
		minEstimate    float64
	}{
		{"upper_grouped_band", activeWorkModeGrouped, 440, 0.4},
		{"detail_above_boundary", activeWorkModeDetail, 460, 0.45},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetHistoryCase(ctx, t, conn)
			historyExec(ctx, t, conn, historyLiveShareSQL(t, tc.perMille))
			mode, estimate := readSummaryMode(ctx, t, conn, activeWorkSummaryQuery, historyEdgeAsOf)
			if estimate < tc.minEstimate || estimate >= tc.minEstimate+0.05 {
				t.Fatalf("analyzed estimate = %v, want [%v, %v)", estimate, tc.minEstimate, tc.minEstimate+0.05)
			}
			if mode != tc.wantMode {
				t.Fatalf("mode = %s at estimate %v, want %s", mode, estimate, tc.wantMode)
			}
			if diff := diffAgainstOracle(ctx, t, conn, activeWorkSummaryQuery, historyEdgeAsOf); !diff.equal() || diff.oracleRows == 0 {
				t.Fatalf("shipped query differs from oracle: %+v", diff)
			}
		})
	}
}

// historyBusyLiveShare is the busy shape's live-row predicate: 20% of rows
// (n % 10 IN (0, 1)) take one of the six detail statuses.
const historyBusyLiveShare = "CASE WHEN n % 10 IN (0, 1)\n"

// historyLiveShareSQL is historyBusyWorkSQL with perMille of every 1,000 work
// rows in a detail status instead of 20%; it ends with ANALYZE, so the gate
// reads statistics of this state.
func historyLiveShareSQL(t *testing.T, perMille int) string {
	t.Helper()
	seed, err := replaceOnce(historyBusyWorkSQL, historyBusyLiveShare, "CASE WHEN n % 1000 < "+strconv.Itoa(perMille)+"\n")
	if err != nil {
		t.Fatalf("live share seed: %v", err)
	}
	return seed
}
