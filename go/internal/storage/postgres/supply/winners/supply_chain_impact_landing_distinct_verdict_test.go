// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"math"
	"slices"
	"testing"
	"time"
)

// landingDistinctRound captures one paired staging-vs-direct measurement round
// for the #10901 distinct-key total-cost gate.
type landingDistinctRound struct {
	stagingTotal time.Duration
	directTotal  time.Duration
}

// landingDistinctVerdict summarizes the multi-round #10901 distinct-key
// total-cost verdict. kill is true when the median staging/direct ratio across
// paired rounds exceeds the pre-registered bound or when inputs are invalid
// (fail closed).
type landingDistinctVerdict struct {
	ratios      []float64
	medianRatio float64
	kill        bool
	reason      string
}

// judgeLandingDistinctRounds computes per-round staging/direct ratios and
// judges the median ratio against maxRatio without mutating rounds. Invalid
// inputs fail closed with kill=true and a non-empty reason.
func judgeLandingDistinctRounds(rounds []landingDistinctRound, maxRatio float64) landingDistinctVerdict {
	if len(rounds) == 0 {
		return landingDistinctVerdict{
			kill:   true,
			reason: "no rounds recorded",
		}
	}
	if maxRatio <= 0 || math.IsNaN(maxRatio) || math.IsInf(maxRatio, 0) {
		return landingDistinctVerdict{
			kill:   true,
			reason: "invalid maxRatio bound",
		}
	}

	ratios := make([]float64, len(rounds))
	for i, r := range rounds {
		if r.stagingTotal < 0 {
			return landingDistinctVerdict{
				kill:   true,
				reason: "negative stagingTotal duration",
			}
		}
		if r.directTotal <= 0 {
			return landingDistinctVerdict{
				kill:   true,
				reason: "non-positive directTotal duration",
			}
		}
		ratios[i] = float64(r.stagingTotal) / float64(r.directTotal)
	}

	sorted := slices.Clone(ratios)
	slices.Sort(sorted)
	mid := len(sorted) / 2
	var median float64
	if len(sorted)%2 == 1 {
		median = sorted[mid]
	} else {
		median = (sorted[mid-1] + sorted[mid]) / 2
	}

	return landingDistinctVerdict{
		ratios:      ratios,
		medianRatio: median,
		kill:        median > maxRatio,
	}
}

func TestJudgeLandingDistinctRounds(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		rounds         []landingDistinctRound
		maxRatio       float64
		wantKill       bool
		wantMedian     float64
		wantRatios     []float64
		wantInvalidMsg bool
	}{
		{
			name: "one noisy outlier round among two healthy rounds passes",
			rounds: []landingDistinctRound{
				{stagingTotal: 225 * time.Millisecond, directTotal: 100 * time.Millisecond}, // 2.25
				{stagingTotal: 178 * time.Millisecond, directTotal: 100 * time.Millisecond}, // 1.78
				{stagingTotal: 181 * time.Millisecond, directTotal: 100 * time.Millisecond}, // 1.81
			},
			maxRatio:   landingDistinctMaxStagingToDirectRatio,
			wantKill:   false,
			wantMedian: 1.81,
			wantRatios: []float64{2.25, 1.78, 1.81},
		},
		{
			name: "sustained regression across two of three rounds kills",
			rounds: []landingDistinctRound{
				{stagingTotal: 205 * time.Millisecond, directTotal: 100 * time.Millisecond}, // 2.05
				{stagingTotal: 212 * time.Millisecond, directTotal: 100 * time.Millisecond}, // 2.12
				{stagingTotal: 195 * time.Millisecond, directTotal: 100 * time.Millisecond}, // 1.95
			},
			maxRatio:   landingDistinctMaxStagingToDirectRatio,
			wantKill:   true,
			wantMedian: 2.05,
			wantRatios: []float64{2.05, 2.12, 1.95},
		},
		{
			name: "all three rounds above bound kills",
			rounds: []landingDistinctRound{
				{stagingTotal: 210 * time.Millisecond, directTotal: 100 * time.Millisecond},
				{stagingTotal: 220 * time.Millisecond, directTotal: 100 * time.Millisecond},
				{stagingTotal: 230 * time.Millisecond, directTotal: 100 * time.Millisecond},
			},
			maxRatio:   landingDistinctMaxStagingToDirectRatio,
			wantKill:   true,
			wantMedian: 2.20,
			wantRatios: []float64{2.10, 2.20, 2.30},
		},
		{
			name: "exact boundary 2.00 passes",
			rounds: []landingDistinctRound{
				{stagingTotal: 190 * time.Millisecond, directTotal: 100 * time.Millisecond},
				{stagingTotal: 200 * time.Millisecond, directTotal: 100 * time.Millisecond},
				{stagingTotal: 210 * time.Millisecond, directTotal: 100 * time.Millisecond},
			},
			maxRatio:   landingDistinctMaxStagingToDirectRatio,
			wantKill:   false,
			wantMedian: 2.00,
			wantRatios: []float64{1.90, 2.00, 2.10},
		},
		{
			name: "boundary 2.001 kills",
			rounds: []landingDistinctRound{
				{stagingTotal: 190 * time.Millisecond, directTotal: 100 * time.Millisecond},
				{stagingTotal: 200100 * time.Microsecond, directTotal: 100 * time.Millisecond},
				{stagingTotal: 210 * time.Millisecond, directTotal: 100 * time.Millisecond},
			},
			maxRatio:   landingDistinctMaxStagingToDirectRatio,
			wantKill:   true,
			wantMedian: 2.001,
			wantRatios: []float64{1.90, 2.001, 2.10},
		},
		{
			name: "even round count averages middle two ratios",
			rounds: []landingDistinctRound{
				{stagingTotal: 240 * time.Millisecond, directTotal: 100 * time.Millisecond}, // 2.40
				{stagingTotal: 170 * time.Millisecond, directTotal: 100 * time.Millisecond}, // 1.70
				{stagingTotal: 210 * time.Millisecond, directTotal: 100 * time.Millisecond}, // 2.10
				{stagingTotal: 190 * time.Millisecond, directTotal: 100 * time.Millisecond}, // 1.90
			},
			maxRatio:   landingDistinctMaxStagingToDirectRatio,
			wantKill:   false,
			wantMedian: 2.00,
			wantRatios: []float64{2.40, 1.70, 2.10, 1.90},
		},
		{
			name: "even round count kills when middle average exceeds bound",
			rounds: []landingDistinctRound{
				{stagingTotal: 170 * time.Millisecond, directTotal: 100 * time.Millisecond},
				{stagingTotal: 190 * time.Millisecond, directTotal: 100 * time.Millisecond},
				{stagingTotal: 212 * time.Millisecond, directTotal: 100 * time.Millisecond},
				{stagingTotal: 240 * time.Millisecond, directTotal: 100 * time.Millisecond},
			},
			maxRatio:   landingDistinctMaxStagingToDirectRatio,
			wantKill:   true,
			wantMedian: 2.01,
			wantRatios: []float64{1.70, 1.90, 2.12, 2.40},
		},
		{
			name:           "empty rounds fails closed",
			rounds:         nil,
			maxRatio:       landingDistinctMaxStagingToDirectRatio,
			wantKill:       true,
			wantInvalidMsg: true,
		},
		{
			name: "zero directTotal fails closed",
			rounds: []landingDistinctRound{
				{stagingTotal: 100 * time.Millisecond, directTotal: 0},
			},
			maxRatio:       landingDistinctMaxStagingToDirectRatio,
			wantKill:       true,
			wantInvalidMsg: true,
		},
		{
			name: "negative directTotal fails closed",
			rounds: []landingDistinctRound{
				{stagingTotal: 100 * time.Millisecond, directTotal: -1 * time.Millisecond},
			},
			maxRatio:       landingDistinctMaxStagingToDirectRatio,
			wantKill:       true,
			wantInvalidMsg: true,
		},
		{
			name: "negative stagingTotal fails closed",
			rounds: []landingDistinctRound{
				{stagingTotal: -1 * time.Millisecond, directTotal: 100 * time.Millisecond},
			},
			maxRatio:       landingDistinctMaxStagingToDirectRatio,
			wantKill:       true,
			wantInvalidMsg: true,
		},
		{
			name: "zero maxRatio fails closed",
			rounds: []landingDistinctRound{
				{stagingTotal: 100 * time.Millisecond, directTotal: 100 * time.Millisecond},
			},
			maxRatio:       0,
			wantKill:       true,
			wantInvalidMsg: true,
		},
		{
			name: "negative maxRatio fails closed",
			rounds: []landingDistinctRound{
				{stagingTotal: 100 * time.Millisecond, directTotal: 100 * time.Millisecond},
			},
			maxRatio:       -2.0,
			wantKill:       true,
			wantInvalidMsg: true,
		},
		{
			name: "NaN maxRatio fails closed",
			rounds: []landingDistinctRound{
				{stagingTotal: 100 * time.Millisecond, directTotal: 100 * time.Millisecond},
			},
			maxRatio:       math.NaN(),
			wantKill:       true,
			wantInvalidMsg: true,
		},
		{
			name: "Inf maxRatio fails closed",
			rounds: []landingDistinctRound{
				{stagingTotal: 100 * time.Millisecond, directTotal: 100 * time.Millisecond},
			},
			maxRatio:       math.Inf(1),
			wantKill:       true,
			wantInvalidMsg: true,
		},
		{
			name: "zero stagingTotal with positive directTotal passes",
			rounds: []landingDistinctRound{
				{stagingTotal: 0, directTotal: 100 * time.Millisecond},
			},
			maxRatio:   landingDistinctMaxStagingToDirectRatio,
			wantKill:   false,
			wantMedian: 0,
			wantRatios: []float64{0},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			before := slices.Clone(tc.rounds)
			got := judgeLandingDistinctRounds(tc.rounds, tc.maxRatio)
			if !slices.Equal(tc.rounds, before) {
				t.Fatalf("judgeLandingDistinctRounds mutated caller slice: got %v, want %v", tc.rounds, before)
			}
			if got.kill != tc.wantKill {
				t.Errorf("kill = %t, want %t (median=%.6f, reason=%q)", got.kill, tc.wantKill, got.medianRatio, got.reason)
			}
			if tc.wantInvalidMsg {
				if got.reason == "" {
					t.Errorf("expected non-empty invalid reason, got empty string")
				}
				return
			}
			if got.reason != "" {
				t.Errorf("unexpected invalid reason %q", got.reason)
			}
			if math.Abs(got.medianRatio-tc.wantMedian) > 1e-9 {
				t.Errorf("medianRatio = %.9f, want %.9f", got.medianRatio, tc.wantMedian)
			}
			if len(got.ratios) != len(tc.wantRatios) {
				t.Fatalf("len(ratios) = %d, want %d (%v)", len(got.ratios), len(tc.wantRatios), got.ratios)
			}
			for i := range tc.wantRatios {
				if math.Abs(got.ratios[i]-tc.wantRatios[i]) > 1e-9 {
					t.Errorf("ratios[%d] = %.9f, want %.9f", i, got.ratios[i], tc.wantRatios[i])
				}
			}
		})
	}
}
