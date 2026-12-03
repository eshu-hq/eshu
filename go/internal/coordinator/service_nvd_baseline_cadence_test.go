// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/coordinator/vulnerability"
)

// tickStampedTripSampler stamps each sample at the tick time the service
// passes in, mirroring how the production sampler stamps the coordinator
// now it receives (At=now in SampleNVDBaselineTrip), and always reports a
// quiet hour.
type tickStampedTripSampler struct {
	calls int
}

func (s *tickStampedTripSampler) SampleNVDBaselineTrip(_ context.Context, now time.Time) (NVDBaselineTripSample, error) {
	s.calls++
	return NVDBaselineTripSample{
		At:                    now,
		DirtyProxyRowsPerHour: 100,
		OldestDirtyAge:        time.Hour,
	}, nil
}

// TestNVDBaselineTripSampleCadenceOnThirtyMinuteTicks replays deploy-shaped
// 30-minute plan ticks with millisecond jitter through the service loader
// and proves the folded sample series stays on a ~60-minute cadence inside
// the latch's [45m, 90m) spacing window (eshu-hq/eshu#12008).
//
// The QA failure this pins: with a one-hour due threshold, the second tick
// after a sample lands at 60m±jitter. A tick a few milliseconds early reads
// as not due, the sample waits for the third tick, and the spacing becomes
// 90m±ε — past NVDBaselineTripMaxSampleGap when ε is positive, which folds
// as applied_after_gap and resets the quiet and pace streaks. The QA series
// sat on the :04:21.669-.673 phase, so its millisecond jitter straddled the
// threshold exactly this way.
//
// The invariant on the fixed cadence: every applied spacing is two ticks
// (60m±jitter), no sampler call is discarded by the fold (too_soon or a
// gap), and the soft quiet streak counts every applied sample, proving no
// gap reset occurred.
func TestNVDBaselineTripSampleCadenceOnThirtyMinuteTicks(t *testing.T) {
	t.Parallel()

	// base is the QA phase: ticks land at HH:04:21.67x and HH:34:21.67x.
	base := time.Date(2026, time.November, 20, 12, 4, 21, 673_000_000, time.UTC)
	series := []struct {
		name string
		// jitterMS is the per-tick offset from the exact 30-minute grid, in
		// milliseconds. Each series spans 13 ticks (six hours).
		jitterMS []int
	}{
		{
			// The QA shape: the tick two steps after a sample arrives a
			// few milliseconds early, the next one late.
			name:     "qa phase with early second tick",
			jitterMS: []int{0, -2, -4, 2, -1, -4, -3, 1, -2, -5, -4, 0, -1},
		},
		{
			name:     "ticks drifting earlier",
			jitterMS: []int{4, 3, 2, 1, 0, -1, -2, -3, -4, -5, 4, 3, 2},
		},
		{
			name:     "ticks always late",
			jitterMS: []int{1, 3, 2, 5, 4, 2, 3, 5, 1, 4, 2, 3, 5},
		},
		{
			name:     "exact grid",
			jitterMS: []int{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
		},
	}
	for _, tc := range series {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fx := newBaselineServiceTestFixtures(base, "")
			fx.checkpoints.checkpoints = map[int]NVDBaselineStoredCheckpoint{}
			fx.plans.plans = map[int]NVDBaselineStoredPlan{}
			sampler := &tickStampedTripSampler{}
			fx.service.NVDBaselineTripSampler = sampler
			config := baselineTestConfig("run-1", 2002)

			var applied []time.Time
			for tick, jitter := range tc.jitterMS {
				at := base.Add(time.Duration(tick)*30*time.Minute + time.Duration(jitter)*time.Millisecond)
				writesBefore := fx.latch.writes
				inputs := fx.service.loadNVDBaselinePlanInputs(context.Background(), config, "instance-1", at)
				if inputs.Trip.Outcome != vulnerability.NVDBaselineTripLatchLoaded {
					t.Fatalf("tick %d at %s: trip outcome = %q, want loaded", tick, at.Format(time.RFC3339Nano), inputs.Trip.Outcome)
				}
				if fx.latch.writes > writesBefore {
					applied = append(applied, fx.latch.latch.SampledAt)
				}
			}

			if sampler.calls != fx.latch.writes {
				t.Fatalf("sampler calls = %d, latch writes = %d, want equal: no folded sample may be discarded as too_soon", sampler.calls, fx.latch.writes)
			}
			if len(applied) < 6 {
				t.Fatalf("applied samples = %d over 13 ticks, want at least 6 on a two-tick cadence; stamps %v", len(applied), applied)
			}
			for i := 1; i < len(applied); i++ {
				spacing := applied[i].Sub(applied[i-1])
				if spacing < vulnerability.NVDBaselineTripMinSampleSpacing || spacing >= vulnerability.NVDBaselineTripMaxSampleGap {
					t.Fatalf("spacing %d = %s (%s -> %s), want inside [%s, %s)", i, spacing,
						applied[i-1].Format(time.RFC3339Nano), applied[i].Format(time.RFC3339Nano),
						vulnerability.NVDBaselineTripMinSampleSpacing, vulnerability.NVDBaselineTripMaxSampleGap)
				}
				if drift := spacing - time.Hour; drift < -15*time.Millisecond || drift > 15*time.Millisecond {
					t.Fatalf("spacing %d = %s, want two ticks (1h) within jitter; a three-tick spacing means the due threshold missed its tick", i, spacing)
				}
			}
			if got := fx.latch.latch.State.SoftQuietStreak; got != len(applied) {
				t.Fatalf("soft quiet streak = %d after %d applied quiet samples, want every sample counted: a gap fold (spacing past %s) would have reset it", got, len(applied), vulnerability.NVDBaselineTripMaxSampleGap)
			}
		})
	}
}

// TestNVDBaselineTripSampleIntervalSitsInsideTheTickQuantum pins the due
// threshold strictly between the latch's minimum spacing and the two-tick
// deadline: above NVDBaselineTripMinSampleSpacing with margin, so a faster
// tick cadence can never produce a spacing the fold discards as too_soon,
// and below one hour with margin, so the second 30-minute tick always
// crosses it (eshu-hq/eshu#12008).
func TestNVDBaselineTripSampleIntervalSitsInsideTheTickQuantum(t *testing.T) {
	t.Parallel()

	if nvdBaselineTripSampleInterval != 52*time.Minute+30*time.Second {
		t.Fatalf("nvdBaselineTripSampleInterval = %s, want 52m30s (midway between the 45m minimum spacing and the 60m two-tick deadline)", nvdBaselineTripSampleInterval)
	}
	if nvdBaselineTripSampleInterval <= vulnerability.NVDBaselineTripMinSampleSpacing {
		t.Fatalf("nvdBaselineTripSampleInterval = %s must exceed the minimum spacing %s", nvdBaselineTripSampleInterval, vulnerability.NVDBaselineTripMinSampleSpacing)
	}
	if nvdBaselineTripSampleInterval >= time.Hour {
		t.Fatalf("nvdBaselineTripSampleInterval = %s must stay under the 60m two-tick deadline", nvdBaselineTripSampleInterval)
	}
	if nvdBaselineTripSampleInterval <= 30*time.Minute {
		t.Fatalf("nvdBaselineTripSampleInterval = %s must exceed one 30m tick", nvdBaselineTripSampleInterval)
	}

	sampled := time.Date(2026, time.November, 20, 12, 4, 21, 673_000_000, time.UTC)
	load := vulnerability.NVDBaselineTripLoad{
		Outcome: vulnerability.NVDBaselineTripLatchLoaded,
		Latch:   vulnerability.NVDBaselineTripLatch{SampledAt: sampled},
	}
	if nvdBaselineTripSampleDue(load, sampled.Add(30*time.Minute)) {
		t.Fatal("sample due one tick (30m) after the last sample, want not due: that spacing would fold as too_soon")
	}
	if nvdBaselineTripSampleDue(load, sampled.Add(nvdBaselineTripSampleInterval-time.Millisecond)) {
		t.Fatal("sample due 1ms before the interval, want not due")
	}
	// The QA miss: the second tick lands 4ms short of the hour. It must
	// still be due, with the whole jitter budget to spare.
	if !nvdBaselineTripSampleDue(load, sampled.Add(time.Hour-4*time.Millisecond)) {
		t.Fatal("sample not due at the second tick 4ms short of the hour, want due: missing it defers the sample to a 90m spacing")
	}
	if !nvdBaselineTripSampleDue(load, sampled.Add(nvdBaselineTripSampleInterval)) {
		t.Fatal("sample not due exactly at the interval, want due")
	}
}
