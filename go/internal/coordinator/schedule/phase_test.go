// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schedule

import (
	"fmt"
	"testing"
	"time"
)

func TestInstancePhaseOffsetGoldenAndDeterminism(t *testing.T) {
	t.Parallel()

	// Independent golden vector:
	// sha256("oci-ecr-prod-000100000003")[:8] masked to 63-bit big-endian = 2010859529399773432
	// 2010859529399773432 % 60 = 52 -> 52 * 30s = 26m0s.
	const (
		id                = "oci-ecr-prod-000100000003"
		interval          = 30 * time.Minute
		reconcileInterval = 30 * time.Second
		wantGolden        = 26 * time.Minute
	)
	got := InstancePhaseOffset(id, interval, reconcileInterval)
	if got != wantGolden {
		t.Fatalf("InstancePhaseOffset(%q, %s, %s) = %s, want %s", id, interval, reconcileInterval, got, wantGolden)
	}
	// Deterministic across repeated calls and surrounding whitespace.
	if repeat := InstancePhaseOffset("  "+id+"\t", interval, reconcileInterval); repeat != wantGolden {
		t.Fatalf("trimmed InstancePhaseOffset = %s, want %s", repeat, wantGolden)
	}
	// Non-positive reconcileInterval defaults to DefaultReconcileInterval (30s).
	if defaulted := InstancePhaseOffset(id, interval, 0); defaulted != wantGolden {
		t.Fatalf("zero reconcileInterval InstancePhaseOffset = %s, want %s", defaulted, wantGolden)
	}
	if neg := InstancePhaseOffset(id, interval, -5*time.Second); neg != wantGolden {
		t.Fatalf("negative reconcileInterval InstancePhaseOffset = %s, want %s", neg, wantGolden)
	}
}

func TestInstancePhaseOffsetEdgeGuards(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name              string
		instanceID        string
		interval          time.Duration
		reconcileInterval time.Duration
	}{
		{name: "empty instance id", instanceID: "", interval: 30 * time.Minute, reconcileInterval: 30 * time.Second},
		{name: "blank instance id", instanceID: "   \t\n ", interval: 30 * time.Minute, reconcileInterval: 30 * time.Second},
		{name: "interval equals reconcile", instanceID: "oci-ecr-1", interval: 30 * time.Second, reconcileInterval: 30 * time.Second},
		{name: "interval shorter than reconcile", instanceID: "oci-ecr-1", interval: 15 * time.Second, reconcileInterval: 30 * time.Second},
		{name: "both zero", instanceID: "oci-ecr-1", interval: 0, reconcileInterval: 0},
		{name: "interval zero with default reconcile", instanceID: "oci-ecr-1", interval: 0, reconcileInterval: DefaultReconcileInterval},
		{name: "interval negative", instanceID: "oci-ecr-1", interval: -time.Minute, reconcileInterval: 30 * time.Second},
		{name: "single quantized slot", instanceID: "oci-ecr-1", interval: 45 * time.Second, reconcileInterval: 30 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := InstancePhaseOffset(tc.instanceID, tc.interval, tc.reconcileInterval); got != 0 {
				t.Fatalf("InstancePhaseOffset(%q, %s, %s) = %s, want 0", tc.instanceID, tc.interval, tc.reconcileInterval, got)
			}
		})
	}
}

func TestInstancePhaseOffsetSpreadsMultiAccountFleet(t *testing.T) {
	t.Parallel()

	const (
		accountCount      = 36
		interval          = 30 * time.Minute
		reconcileInterval = 30 * time.Second
	)
	slots := make(map[time.Duration]int)
	for i := range accountCount {
		id := fmt.Sprintf("oci-ecr-prod-%012d", 100000000001+i)
		phase := InstancePhaseOffset(id, interval, reconcileInterval)
		if phase < 0 || phase >= interval {
			t.Fatalf("account %q phase = %s, want in [0, %s)", id, phase, interval)
		}
		if phase%reconcileInterval != 0 {
			t.Fatalf("account %q phase = %s, want multiple of %s", id, phase, reconcileInterval)
		}
		slots[phase]++
	}
	// 36 distinct accounts across 60 slots must populate many distinct slots and
	// never pile up in one synchronized wave.
	if len(slots) < 20 {
		t.Fatalf("distinct occupied slots = %d, want at least 20 across %d accounts", len(slots), accountCount)
	}
	maxPerSlot := 0
	for _, count := range slots {
		if count > maxPerSlot {
			maxPerSlot = count
		}
	}
	if maxPerSlot > 5 {
		t.Fatalf("peak accounts in one 30s slot = %d, want <= 5 (synchronized wave was 36)", maxPerSlot)
	}
}

// TestDerivedTargetWithPhaseNonEpochAlignedLockstep proves that for a
// non-epoch-aligned interval (5h) and a non-zero phase offset, all four
// *WithPhase functions stay constant throughout [base+phase, base+interval+phase)
// and flip simultaneously at base+phase, with bucket incrementing by +1 (#12028).
func TestDerivedTargetWithPhaseNonEpochAlignedLockstep(t *testing.T) {
	t.Parallel()

	const (
		interval = 5 * time.Hour
		phase    = 17*time.Minute + 30*time.Second
		limit    = 10
	)
	base := time.Date(2026, time.September, 17, 0, 0, 0, 0, time.UTC)
	if !base.Truncate(interval).Equal(base) {
		t.Fatalf("test premise: %s is not a %s truncate boundary", base, interval)
	}
	if base.UnixNano()%int64(interval) == 0 {
		t.Fatalf("test premise: %s is epoch-aligned for %s", base, interval)
	}

	windowStart := base.Add(phase)
	nextWindowStart := base.Add(interval).Add(phase)
	beforeStart := windowStart.Add(-time.Nanosecond)
	lastInside := nextWindowStart.Add(-time.Nanosecond)
	// Also sample across the interior epoch-aligned 5h boundary inside the window.
	epochInside := time.Unix(0, (windowStart.UnixNano()/int64(interval)+1)*int64(interval)).UTC()
	if !epochInside.After(windowStart) || !epochInside.Before(nextWindowStart) {
		t.Fatalf("test premise: epoch boundary %s not inside [%s, %s)", epochInside, windowStart, nextWindowStart)
	}

	type snap struct {
		key    string
		win    int64
		bucket int64
		offset int64
	}
	capture := func(at time.Time) snap {
		return snap{
			key:    DerivedTargetPlanKeyWithPhase("continuous", at, interval, phase, PlanningModeRotating),
			win:    DerivedTargetWindowStartUnixWithPhase(at, interval, phase),
			bucket: DerivedTargetRotationBucketWithPhase(at, interval, phase),
			offset: DerivedTargetRotationOffsetForModeWithPhase(PlanningModeRotating, at, interval, phase, limit),
		}
	}

	prev := capture(beforeStart)
	atStart := capture(windowStart)
	atMid := capture(epochInside.Add(time.Minute))
	atEnd := capture(lastInside)
	atNext := capture(nextWindowStart)

	if atStart.key != "continuous-"+windowStart.Format("20060102T150405Z") {
		t.Fatalf("windowStart plan key = %q, want %q", atStart.key, "continuous-"+windowStart.Format("20060102T150405Z"))
	}
	if atStart.win != windowStart.Unix() {
		t.Fatalf("windowStart unix = %d, want %d", atStart.win, windowStart.Unix())
	}
	if atStart.offset != atStart.bucket*limit {
		t.Fatalf("offset = %d, want bucket*limit %d", atStart.offset, atStart.bucket*limit)
	}
	// Crossing beforeStart -> windowStart flips all four simultaneously and advances bucket by +1.
	if prev.key == atStart.key || prev.win == atStart.win || atStart.bucket != prev.bucket+1 || atStart.offset != prev.offset+limit {
		t.Fatalf("boundary flip before=%+v atStart=%+v did not advance in lockstep", prev, atStart)
	}
	// Throughout [windowStart, nextWindowStart), including across the epoch boundary, all four stay identical.
	if atMid != atStart || atEnd != atStart {
		t.Fatalf("drifted inside staggered window: start=%+v mid=%+v end=%+v", atStart, atMid, atEnd)
	}
	// Crossing lastInside -> nextWindowStart flips all four simultaneously and advances bucket by +1.
	if atNext.key == atStart.key || atNext.win != nextWindowStart.Unix() || atNext.bucket != atStart.bucket+1 || atNext.offset != atStart.offset+limit {
		t.Fatalf("next boundary flip start=%+v next=%+v did not advance in lockstep", atStart, atNext)
	}
}

func TestDerivedTargetWithPhaseGuardsAndModes(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, time.October, 28, 17, 15, 0, 0, time.UTC)
	interval := time.Hour
	phase := 10 * time.Minute

	// Single-pass mode ignores phase for plan key, bucket, and offset.
	if got := DerivedTargetPlanKeyWithPhase("continuous", at, interval, phase, PlanningModeSinglePass); got != "continuous-single-pass" {
		t.Fatalf("single_pass plan key = %q, want continuous-single-pass", got)
	}
	if got := DerivedTargetRotationBucketForModeWithPhase(PlanningModeSinglePass, at, interval, phase); got != 0 {
		t.Fatalf("single_pass bucket = %d, want 0", got)
	}
	if got := DerivedTargetRotationOffsetForModeWithPhase(PlanningModeSinglePass, at, interval, phase, 100); got != 0 {
		t.Fatalf("single_pass offset = %d, want 0", got)
	}

	// Zero clock and pre-epoch clock clamp cleanly.
	if got := DerivedTargetWindowStartUnixWithPhase(time.Time{}, interval, phase); got != 0 {
		t.Fatalf("zero time window start = %d, want 0", got)
	}
	if got := DerivedTargetRotationBucketWithPhase(time.Time{}, interval, phase); got != 0 {
		t.Fatalf("zero time bucket = %d, want 0", got)
	}
	if got := DerivedTargetRotationOffsetWithPhase(time.Time{}, interval, phase, 10); got != 0 {
		t.Fatalf("zero time offset = %d, want 0", got)
	}
	preEpoch := time.Date(1960, 1, 1, 0, 0, 0, 0, time.UTC)
	if got := DerivedTargetWindowStartUnixWithPhase(preEpoch, interval, phase); got != 0 {
		t.Fatalf("pre-epoch window start = %d, want 0", got)
	}
	if got := DerivedTargetRotationBucketWithPhase(preEpoch, interval, phase); got != 0 {
		t.Fatalf("pre-epoch bucket = %d, want 0", got)
	}

	// Out-of-range phase (<= 0 or >= interval) clamps to 0.
	for _, badPhase := range []time.Duration{-time.Minute, 0, interval, interval + time.Second} {
		if got, want := DerivedTargetPlanKeyWithPhase("continuous", at, interval, badPhase, PlanningModeRotating),
			DerivedTargetPlanKey("continuous", at, interval, PlanningModeRotating); got != want {
			t.Fatalf("phase %s plan key = %q, want unshifted %q", badPhase, got, want)
		}
		if got, want := DerivedTargetRotationBucketWithPhase(at, interval, badPhase),
			DerivedTargetRotationBucket(at, interval); got != want {
			t.Fatalf("phase %s bucket = %d, want unshifted %d", badPhase, got, want)
		}
		if got, want := DerivedTargetWindowStartUnixWithPhase(at, interval, badPhase),
			DerivedTargetWindowStartUnix(at, interval); got != want {
			t.Fatalf("phase %s window start = %d, want unshifted %d", badPhase, got, want)
		}
	}
}
