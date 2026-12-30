// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// scannedVolumeEscapeCount returns the recorded value of
// eshu_dp_supply_chain_impact_winners_scanned_volume_escapes_total and fails
// if any datapoint carries metric attributes.
func scannedVolumeEscapeCount(t *testing.T, reader *sdkmetric.ManualReader) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_supply_chain_impact_winners_scanned_volume_escapes_total" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				if dp.Attributes.Len() != 0 {
					t.Errorf("scanned_volume_escapes_total datapoint has %d attrs, want 0", dp.Attributes.Len())
				}
				total += dp.Value
			}
		}
	}
	return total
}

// TestResweepWinnersKeyedOverCapStartsTheSweep pins round-3 ruling decision
// 2 rule B: a tick over the keyed cap deletes no admitted row, runs no
// rebuild and lifts no statement guard. In its own transaction it starts the
// bounded full sweep (reason keyed_cap, S_start the tick stamp), records the
// scope-mark set, and commits; then the sweep continues in the driver.
func TestResweepWinnersKeyedOverCapStartsTheSweep(t *testing.T) {
	t.Parallel()

	tx := &phaseFakeTx{claimed: true, consumed: 3, identifier: defaultWinnersKeyedMaxIdentifiers + 1, stored: 1000000}
	store, _ := newPhaseStore(t, tx)
	if _, err := store.ResweepWinnersKeyed(context.Background()); err != nil {
		t.Fatalf("ResweepWinnersKeyed() error = %v", err)
	}
	for _, forbidden := range []string{
		deleteWinnersKeyedAllDirtySQL, deleteWinnersKeyedAppliedDirtySQL,
		selectWinnersFullChunkPageSQL, applyWinnersFullChunkSQL, stampWinnersFullWatermarkSQL,
		stampWinnersWatermarkSQL, applyWinnersKeyedSQL, stampSupplyChainImpactWinnersContractSQL,
	} {
		if slices.Contains(tx.queries, forbidden) {
			t.Fatalf("over-cap tick ran %.70s; want no drain, rebuild or stamp", strings.TrimSpace(forbidden))
		}
	}
	for _, q := range tx.queries {
		if strings.Contains(strings.ToUpper(q), "RESET STATEMENT_TIMEOUT") {
			t.Fatalf("over-cap tick lifted the statement guard: %q", q)
		}
	}
	start := slices.Index(tx.queries, startWinnersFullSweepSQL)
	record := slices.Index(tx.queries, recordWinnersFullSweepScopeMarksSQL)
	if start < 0 || record < start {
		t.Fatalf("start at %d, scope record at %d; want the start then its scope-mark record", start, record)
	}
	// start args: full_id, target, S_start, prev watermark, ready, reason.
	if len(tx.startArgs) != 6 || tx.startArgs[5] != "keyed_cap" {
		t.Fatalf("start args = %v, want reason keyed_cap", tx.startArgs)
	}
	if got, ok := tx.startArgs[2].(time.Time); !ok || !got.Equal(phaseFakeNow) {
		t.Fatalf("start S_start = %v, want the tick stamp %v", tx.startArgs[2], phaseFakeNow)
	}
	admit := slices.Index(tx.queries, admitWinnersKeyedWindowSQL)
	if admit < 0 || admit > start {
		t.Fatalf("admission at %d, start at %d; the start follows the cap check in the tick", admit, start)
	}
}

// TestResweepWinnersKeyedScannedVolumeStartsTheSweep pins #11442: a tick
// whose first identifier alone holds more copies than twice the
// scanned-copies budget admits nothing, probes nothing, deletes no dirty
// row, and starts the bounded full sweep with reason scanned_volume in the
// same transaction. The count-first probe runs before any narrow probe.
func TestResweepWinnersKeyedScannedVolumeStartsTheSweep(t *testing.T) {
	t.Parallel()

	tx := &phaseFakeTx{
		claimed: true, consumed: 3, identifier: 3, stored: 1000000,
		hotCopies: 2*defaultWinnersChunkMaxScannedCopies + 1,
	}
	store, reader := newPhaseStore(t, tx)
	if _, err := store.ResweepWinnersKeyed(context.Background()); err != nil {
		t.Fatalf("ResweepWinnersKeyed() error = %v", err)
	}
	for _, forbidden := range []string{
		deleteWinnersKeyedAllDirtySQL, deleteWinnersKeyedAppliedDirtySQL,
		applyWinnersKeyedSQL, stampWinnersWatermarkSQL,
		insertWinnersKeyedNarrowBatchSQL, insertWinnersKeyedTop1NarrowBatchSQL,
	} {
		if slices.Contains(tx.queries, forbidden) {
			t.Fatalf("scanned-volume tick ran %.70s; want no probe, drain, rebuild or stamp", strings.TrimSpace(forbidden))
		}
	}
	count := slices.Index(tx.queries, countWinnersFirstIdentCopiesSQL)
	start := slices.Index(tx.queries, startWinnersFullSweepSQL)
	if count < 0 || start < count {
		t.Fatalf("count at %d, start at %d; want the count-first probe before the sweep start", count, start)
	}
	if len(tx.startArgs) != 6 || tx.startArgs[5] != "scanned_volume" {
		t.Fatalf("start args = %v, want reason scanned_volume", tx.startArgs)
	}
	if got := scannedVolumeEscapeCount(t, reader); got != 1 {
		t.Fatalf("scanned_volume_escapes_total = %d, want 1", got)
	}
}

// TestResweepWinnersKeyedScannedVolumeAtThresholdStaysKeyed pins the
// escape boundary: a first identifier at exactly twice the budget is still
// admitted on the keyed path (the escape is strictly past the threshold).
func TestResweepWinnersKeyedScannedVolumeAtThresholdStaysKeyed(t *testing.T) {
	t.Parallel()

	tx := &phaseFakeTx{
		claimed: true, consumed: 3, identifier: 3, stored: 1000000,
		hotCopies: 2 * defaultWinnersChunkMaxScannedCopies,
	}
	store, reader := newPhaseStore(t, tx)
	got, err := store.ResweepWinnersKeyed(context.Background())
	if err != nil {
		t.Fatalf("ResweepWinnersKeyed() error = %v", err)
	}
	if slices.Contains(tx.queries, startWinnersFullSweepSQL) {
		t.Fatalf("at-threshold tick started a sweep: %+v", got)
	}
	if !slices.Contains(tx.queries, applyWinnersKeyedSQL) {
		t.Fatalf("at-threshold tick never applied keyed: %+v", got)
	}
	if escapes := scannedVolumeEscapeCount(t, reader); escapes != 0 {
		t.Fatalf("scanned_volume_escapes_total = %d, want 0 at threshold", escapes)
	}
}

// TestResweepWinnersKeyedScannedVolumePrefoldKeepsTruncatedBy pins F7: when
// staging collapse is budget-truncated on a scanned-volume escape (both K=1
// prefold and K=16 exclusive prefold), the returned result keeps
// ChunkTruncatedBy == WinnersChunkTruncatedByScannedVolume.
func TestResweepWinnersKeyedScannedVolumePrefoldKeepsTruncatedBy(t *testing.T) {
	t.Parallel()

	t.Run("k1 prefold", func(t *testing.T) {
		t.Parallel()
		tx := &phaseFakeTx{
			claimed: true, consumed: 3, identifier: 3, stored: 1000000,
			hotCopies: 2*defaultWinnersChunkMaxScannedCopies + 1,
		}
		store, reader := newPhaseStore(t, tx)
		// phaseFakeTx scripts 2 staged rows, so maxRows=1 truncates the collapse.
		store.StagingCollapseMaxRows = 1
		got, err := store.ResweepWinnersKeyed(context.Background())
		if err != nil {
			t.Fatalf("ResweepWinnersKeyed() error = %v", err)
		}
		if !got.Bounded || got.ChunkTruncatedBy != supplychaincore.WinnersChunkTruncatedByScannedVolume {
			t.Fatalf("k1 prefold result = %+v, want Bounded with ChunkTruncatedBy=%q",
				got, supplychaincore.WinnersChunkTruncatedByScannedVolume)
		}
		if escapes := scannedVolumeEscapeCount(t, reader); escapes != 1 {
			t.Fatalf("scanned_volume_escapes_total = %d, want 1", escapes)
		}
	})

	t.Run("k16 exclusive prefold", func(t *testing.T) {
		t.Parallel()
		tx := &phaseFakeTx{claimed: true}
		store, _ := newPhaseStore(t, tx)
		store.StagingCollapseMaxRows = 1
		got, err := store.startKeyedCapSweepExclusiveReason(
			context.Background(), phaseFakeDB{tx: tx}, 3, SupplyChainImpactWinnersShardCount,
			telemetry.SupplyChainImpactWinnersFullReasonScannedVolume,
		)
		if err != nil {
			t.Fatalf("startKeyedCapSweepExclusiveReason() error = %v", err)
		}
		if !got.Bounded || got.ChunkTruncatedBy != supplychaincore.WinnersChunkTruncatedByScannedVolume {
			t.Fatalf("k16 exclusive prefold = %+v, want Bounded with ChunkTruncatedBy=%q",
				got, supplychaincore.WinnersChunkTruncatedByScannedVolume)
		}
		if got.ShardID != 3 || got.ShardCount != SupplyChainImpactWinnersShardCount {
			t.Fatalf("k16 exclusive prefold shard = (%d, %d), want (3, %d)",
				got.ShardID, got.ShardCount, SupplyChainImpactWinnersShardCount)
		}
	})
}

// TestBatchWinnersFullSweepStepTop1OversizeDispatch pins F1 and #12921: an
// oversize full-sweep batch runs the TOP-1 covering-index apply (never
// insertWinnersFullChunkActiveFactsSQL / applyWinnersFullChunkSQL) when ONLY
// supply_chain_impact_known_exploited_fill_v1 is complete (fresh install where
// the retired supply_chain_impact_key_presence_fill_v1 marker is absent), falls
// back to applyWinnersFullSweepBatch when known_exploited_fill_v1 is absent,
// incomplete (even if key_presence_fill_v1 is complete), or fails to query, and
// keeps non-oversize batches on the shipped chunk path.
func TestBatchWinnersFullSweepStepTop1OversizeDispatch(t *testing.T) {
	t.Parallel()

	// Shape pin on the TOP-1 full-sweep apply statement.
	if !strings.Contains(applyWinnersFullSweepTop1SQL, applyWinnersKeyedTop1BodySQL) {
		t.Fatal("applyWinnersFullSweepTop1SQL does not embed applyWinnersKeyedTop1BodySQL")
	}
	if strings.Contains(applyWinnersFullSweepTop1SQL, "fact_records") ||
		strings.Contains(applyWinnersFullSweepTop1SQL, "supply_chain_impact_winners_materialization") {
		t.Fatal("applyWinnersFullSweepTop1SQL must read no fact_records and write no watermark")
	}
	if !strings.Contains(applyWinnersFullSweepTop1SQL, "owner_scope_id") {
		t.Fatal("applyWinnersFullSweepTop1SQL missing owner_scope_id projection")
	}

	prev := time.Unix(1000, 0).UTC()
	sweep := winnersFullSweep{
		FullID: 11, Running: true, TargetContract: SupplyChainImpactWinnersContractVersion,
		SupportsReady: true, SStart: prev.Add(time.Minute), PrevWatermark: prev, StartedAt: prev,
		Reason: telemetry.SupplyChainImpactWinnersFullReasonScannedVolume,
	}
	hi := func(s string) *string { return &s }
	for name, tc := range map[string]struct {
		oversize     bool
		markerStates map[string]bool
		markerErr    error
		wantTop1     bool
		wantLegacy   bool
	}{
		"oversize with only known_exploited complete runs TOP-1": {
			oversize:     true,
			markerStates: map[string]bool{pgshared.SupplyChainImpactKnownExploitedFillMarker: true},
			wantTop1:     true,
		},
		"oversize with known_exploited absent even when key_presence complete uses fallback": {
			oversize:     true,
			markerStates: map[string]bool{evidence.SupplyChainImpactKeyPresenceFillMarker: true},
			wantLegacy:   true,
		},
		"oversize with known_exploited incomplete even when key_presence complete uses fallback": {
			oversize: true,
			markerStates: map[string]bool{
				evidence.SupplyChainImpactKeyPresenceFillMarker:    true,
				pgshared.SupplyChainImpactKnownExploitedFillMarker: false,
			},
			wantLegacy: true,
		},
		"oversize without markers uses fallback": {
			oversize:     true,
			markerStates: map[string]bool{},
			wantLegacy:   true,
		},
		"oversize with marker query error uses fallback": {
			oversize:   true,
			markerErr:  errors.New("simulated marker read failure"),
			wantLegacy: true,
		},
		"non-oversize with known_exploited complete uses standard": {
			oversize:     false,
			markerStates: map[string]bool{pgshared.SupplyChainImpactKnownExploitedFillMarker: true},
			wantLegacy:   true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tx := sweepStepScript(sweep, prev)
			tx.rows[selectWinnersStagingCollapseBoundSQL] = []any{int64(0), int64(0), int64(0)}
			tx.rows[winnersFullSweepFirstRangeSQL] = []any{
				int64(2500), false, tc.oversize,
				hi("pkg:npm/hot"), hi("repo-1"), hi(""), hi("CVE-2026-1"), hi(""),
				int64(80240), int64(1), int64(1), `{"fact_upsert":1}`,
			}
			tx.markerStates = tc.markerStates
			if tc.markerErr != nil {
				tx.errs[selectWinnersKeyPresenceFillReadySQL] = tc.markerErr
			}
			tx.rows[countWinnersKeyedTop1KeptFactsSQL] = []any{int64(80240)}
			tx.rows[countWinnersKeyedTop1ScannedCopiesSQL] = []any{int64(80240)}
			tx.rows[applyWinnersFullSweepTop1SQL] = []any{int64(1), int64(0), int64(0), int64(0)}
			tx.rows[applyWinnersFullChunkSQL] = []any{int64(1), int64(0), int64(0), int64(0)}
			advanced := sweep
			advanced.BatchesDone = 1
			advanced.Cursor = &winnersFullSweepIdent{"pkg:npm/hot", "repo-1", "", "CVE-2026-1", ""}
			tx.rows[advanceWinnersFullSweepSQL] = fullSweepRowValues(advanced)

			store := SupplyChainImpactWinnersStore{DB: sweepScriptDB{tx: tx}}
			out, err := store.stepWinnersFullSweep(context.Background(), winnersFullSweepRequest{Guard: winnersFullUnlessCurrent}, 2500)
			if err != nil {
				t.Fatalf("stepWinnersFullSweep() error = %v", err)
			}
			if out.Step != winnersFullSweepStepBatch || !tx.committed {
				t.Fatalf("step = %d committed = %v, want committed batch", out.Step, tx.committed)
			}
			if slices.Contains(tx.markerArgs, evidence.SupplyChainImpactKeyPresenceFillMarker) {
				t.Fatalf("retired key_presence marker queried: markerArgs = %v", tx.markerArgs)
			}
			if tc.oversize {
				if !slices.Equal(tx.markerArgs, []string{pgshared.SupplyChainImpactKnownExploitedFillMarker}) {
					t.Fatalf("oversize markerArgs = %v, want [%s]", tx.markerArgs, pgshared.SupplyChainImpactKnownExploitedFillMarker)
				}
			} else if len(tx.markerArgs) != 0 {
				t.Fatalf("non-oversize markerArgs = %v, want none", tx.markerArgs)
			}
			ranTop1Probe := slices.Contains(tx.execs, insertWinnersFullSweepTop1NarrowSQL)
			ranTop1Apply := slices.Contains(tx.queries, applyWinnersFullSweepTop1SQL)
			ranLegacyActive := slices.Contains(tx.execs, insertWinnersFullChunkActiveFactsSQL)
			ranLegacyApply := slices.Contains(tx.queries, applyWinnersFullChunkSQL)
			if ranTop1Probe != tc.wantTop1 || ranTop1Apply != tc.wantTop1 {
				t.Fatalf("TOP-1 ran (probe=%v, apply=%v), want %v", ranTop1Probe, ranTop1Apply, tc.wantTop1)
			}
			if ranLegacyActive != tc.wantLegacy || ranLegacyApply != tc.wantLegacy {
				t.Fatalf("legacy ran (active=%v, apply=%v), want %v", ranLegacyActive, ranLegacyApply, tc.wantLegacy)
			}
		})
	}
}

// TestResweepWinnersKeyedContinuesARunningSweep pins rule A: under the lock
// a running sweep of this binary's target makes the tick roll back before
// admission and continue the sweep (continue-only); a newer target stands
// the tick down; an older target leaves the tick to run keyed.
func TestResweepWinnersKeyedContinuesARunningSweep(t *testing.T) {
	t.Parallel()

	binary := SupplyChainImpactWinnersContractVersion
	for name, tc := range map[string]struct {
		target                   int64
		wantAdmit, wantStoodDown bool
		wantContinued            bool
	}{
		"this binary's sweep is continued": {target: binary, wantContinued: true},
		"a newer sweep stands down":        {target: binary + 1, wantStoodDown: true},
		"an older sweep does not block":    {target: binary - 1, wantAdmit: true},
	} {
		tx := &phaseFakeTx{claimed: true, consumed: 3, identifier: 3, stored: 100, sweepPeek: []any{true, tc.target}}
		store, _ := newPhaseStore(t, tx)
		got, err := store.ResweepWinnersKeyed(context.Background())
		if err != nil {
			t.Fatalf("%s: error %v", name, err)
		}
		if admitted := slices.Contains(tx.queries, admitWinnersKeyedWindowSQL); admitted != tc.wantAdmit {
			t.Fatalf("%s: admitted = %v, want %v", name, admitted, tc.wantAdmit)
		}
		if got.StoodDown != tc.wantStoodDown {
			t.Fatalf("%s: StoodDown = %v, want %v", name, got.StoodDown, tc.wantStoodDown)
		}
		// The continued sweep's step re-claims the lock in its own
		// transaction (the fake hands back the same one), so the claim runs
		// twice; the sweep never starts.
		claims := 0
		for _, q := range tx.queries {
			if q == tryClaimSupplyChainImpactWinnersResweepSQL {
				claims++
			}
		}
		if continued := claims == 2; continued != tc.wantContinued {
			t.Fatalf("%s: claims = %d, want continued %v", name, claims, tc.wantContinued)
		}
		if slices.Contains(tx.queries, startWinnersFullSweepSQL) {
			t.Fatalf("%s: a keyed tick started a sweep without the cap", name)
		}
	}
}
