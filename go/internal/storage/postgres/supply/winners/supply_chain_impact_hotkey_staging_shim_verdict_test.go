// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"testing"
	"time"
)

// hotkeyShimVerdict is the pre-registered #10837 shim verdict split per
// #12127. kill is the same-run relative arm: the staging 4-writer p95 must
// stay at or under hotkeyShimMaxStagingToUpsertRatio of the contended-upsert
// p95 measured in the same run on the same host. envelopeBreach is the
// absolute 3.41ms reference with amortized collapse included; it is bound to
// the host that set it, so it is reported and never fails the shim.
type hotkeyShimVerdict struct {
	ratio          float64
	kill           bool
	envelopeBreach bool
}

// judgeHotkeyShim derives the shim verdict from the 4-writer upsert and
// staging p95s and the effective (staging plus amortized collapse) cost.
func judgeHotkeyShim(upsert4, staging4, effective time.Duration) hotkeyShimVerdict {
	return hotkeyShimVerdict{
		ratio:          float64(staging4) / float64(upsert4),
		kill:           staging4 > time.Duration(hotkeyShimMaxStagingToUpsertRatio*float64(upsert4)),
		envelopeBreach: effective > hotkeyShimStagingEnvelope,
	}
}

// TestHotkeyShimVerdictSeparatesKillFromReference pins the #12127 verdict
// split: the same-run ratio arm is the only kill, and the absolute 3.41ms
// envelope is a host-bound reference that never kills on its own.
func TestHotkeyShimVerdictSeparatesKillFromReference(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		upsert4    time.Duration
		staging4   time.Duration
		effective  time.Duration
		wantKill   bool
		wantBreach bool
	}{
		{
			name:       "ratio 0.81 kills",
			upsert4:    10 * time.Millisecond,
			staging4:   8100 * time.Microsecond,
			effective:  8200 * time.Microsecond,
			wantKill:   true,
			wantBreach: true,
		},
		{
			name:       "ratio 0.81 kills even inside the envelope",
			upsert4:    3 * time.Millisecond,
			staging4:   2430 * time.Microsecond,
			effective:  2500 * time.Microsecond,
			wantKill:   true,
			wantBreach: false,
		},
		{
			name:       "ratio 0.036 over the envelope is a reference breach only",
			upsert4:    100 * time.Millisecond,
			staging4:   3600 * time.Microsecond,
			effective:  3900 * time.Microsecond,
			wantKill:   false,
			wantBreach: true,
		},
		{
			name:       "ratio 0.036 inside the envelope is neither",
			upsert4:    80 * time.Millisecond,
			staging4:   2880 * time.Microsecond,
			effective:  3 * time.Millisecond,
			wantKill:   false,
			wantBreach: false,
		},
		{
			name:       "one microsecond over the envelope is already a reference breach",
			upsert4:    100 * time.Millisecond,
			staging4:   3300 * time.Microsecond,
			effective:  3411 * time.Microsecond,
			wantKill:   false,
			wantBreach: true,
		},
		{
			name:       "ratio exactly 0.80 and effective exactly 3.41ms are inside",
			upsert4:    10 * time.Millisecond,
			staging4:   8 * time.Millisecond,
			effective:  3410 * time.Microsecond,
			wantKill:   false,
			wantBreach: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := judgeHotkeyShim(tc.upsert4, tc.staging4, tc.effective)
			if got.kill != tc.wantKill {
				t.Errorf("kill = %t, want %t (ratio %.3f)", got.kill, tc.wantKill, got.ratio)
			}
			if got.envelopeBreach != tc.wantBreach {
				t.Errorf("envelopeBreach = %t, want %t (effective %s, envelope %s)",
					got.envelopeBreach, tc.wantBreach, tc.effective, hotkeyShimStagingEnvelope)
			}
		})
	}
}
