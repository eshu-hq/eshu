// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package linksfreshnessstore_test

import "testing"

// TestRekeyREDMeasurementToleratesOneSlowFreshOutlier deterministically proves
// the #12510 one-outlier tolerance claim using the failing job 149627061784
// sample (absent 5.93s, fresh 7.13s, single-round ratio 0.83) alongside normal
// CI samples (absent ~6.19-6.69s, fresh ~2.42-2.51s): the old 1-round check
// falls under 2.0 while the 3-round per-arm median stays above 2.0 regardless
// of which round holds the outlier, yet two slow fresh samples or a fast
// statement still fall at or below 2.0.
func TestRekeyREDMeasurementToleratesOneSlowFreshOutlier(t *testing.T) {
	// Old 1-round RED check reproduces the #12510 false red (ratio 0.83 <= 2.0).
	single := summarizeRekeyRounds([]float64{5.93}, []float64{7.13})
	if single.armMedianRatio > 2.0 || single.pairedMedian > 2.0 {
		t.Fatalf("single-round #12510 sample ratios = (arm %.2f, paired %.2f), want <= 2.0", single.armMedianRatio, single.pairedMedian)
	}

	// One slow fresh sample in any of the three rounds stays above 2.0, even
	// when another round has a lower absent sample (e.g. 4.28s fresh-first).
	for name, tc := range map[string]struct {
		absents []float64
		freshes []float64
	}{
		"outlier_round_0":                 {absents: []float64{5.93, 6.19, 6.69}, freshes: []float64{7.13, 2.42, 2.51}},
		"outlier_round_1":                 {absents: []float64{6.19, 5.93, 6.69}, freshes: []float64{2.42, 7.13, 2.51}},
		"outlier_round_2":                 {absents: []float64{6.19, 6.69, 5.93}, freshes: []float64{2.42, 2.51, 7.13}},
		"outlier_plus_warm_absent_round1": {absents: []float64{5.93, 4.28, 6.35}, freshes: []float64{7.13, 2.22, 2.33}},
	} {
		t.Run(name, func(t *testing.T) {
			got := summarizeRekeyRounds(tc.absents, tc.freshes)
			if got.armMedianRatio <= 2.0 {
				t.Fatalf("%s: armMedianRatio = %.2f, want > 2.0", name, got.armMedianRatio)
			}
		})
	}

	// Gate sensitivity stays unrelaxed: two slow fresh samples or a fast
	// statement (ratio ~1.0) must still stay <= 2.0 so the RED arm catches them.
	twoOutliers := summarizeRekeyRounds([]float64{5.93, 6.19, 6.69}, []float64{7.13, 7.13, 2.42})
	if twoOutliers.armMedianRatio > 2.0 {
		t.Fatalf("two slow fresh samples armMedianRatio = %.2f, want <= 2.0", twoOutliers.armMedianRatio)
	}
	fastStmt := summarizeRekeyRounds([]float64{1.10, 1.15, 1.12}, []float64{1.12, 1.14, 1.10})
	if fastStmt.armMedianRatio > 2.0 {
		t.Fatalf("fast statement armMedianRatio = %.2f, want <= 2.0", fastStmt.armMedianRatio)
	}
}
