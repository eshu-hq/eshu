// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation_test

import (
	"context"
	"testing"
	"time"
)

// TestRecordedActivationFluxSourceFixture hermetically verifies that the
// checked-in eshu-collector-git-satellite Flux GitRepository fixture matches
// activationFluxSourceYAML, the current content-policy digest, and its
// canonical payload digest even without a live database.
func TestRecordedActivationFluxSourceFixture(t *testing.T) {
	t.Parallel()
	observedAt := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	envelopes := loadActivationFluxSourceEnvelopes(t, context.Background(), "git:fixture-scope", "repo-fixture", "gen-fixture", observedAt)
	if len(envelopes) != 1 || envelopes[0].FactKind != "file" {
		t.Fatalf("envelopes = %+v, want one file fact", envelopes)
	}
	if envelopes[0].StableFactKey != "file:repo-fixture:clusters/prod/git-repository.yaml" {
		t.Fatalf("stable_fact_key = %q, want rehydrated repo id", envelopes[0].StableFactKey)
	}
}
