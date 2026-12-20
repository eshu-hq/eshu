// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package completionstore

import (
	"strings"
	"testing"
)

// TestFanoutResetsReplayBaselineWithAttemptCount is the #11184 census arm for
// the completion fanout: reopening a succeeded consumer resets attempt_count
// to 0, so it must reset replay_attempt_baseline to 0 in the same statement,
// or the row would inherit a stale baseline.
func TestFanoutResetsReplayBaselineWithAttemptCount(t *testing.T) {
	t.Parallel()

	if !strings.Contains(FanoutCrossScopeCompletionQuery, "attempt_count") {
		t.Fatal("FanoutCrossScopeCompletionQuery does not touch attempt_count, census is stale")
	}
	if !strings.Contains(FanoutCrossScopeCompletionQuery, "replay_attempt_baseline") {
		t.Fatal("FanoutCrossScopeCompletionQuery resets attempt_count without resetting replay_attempt_baseline")
	}
}
