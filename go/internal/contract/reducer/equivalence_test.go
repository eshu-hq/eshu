// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"errors"
	"testing"
	"time"
)

func TestBatchAckSupersededErrorAndConstants(t *testing.T) {
	if ECSBindingCensusCap() <= 0 {
		t.Fatal("ECSBindingCensusCap must be positive")
	}
	sentinel := errors.New("test claim rejected")
	RegisterExecutionClaimRejected(sentinel)
	type fakeIntent struct {
		id    string
		epoch int64
		at    *time.Time
	}
	RegisterIntentClaimInspector(IntentClaimInspector[fakeIntent]{
		IntentID:   func(i fakeIntent) string { return i.id },
		ClaimEpoch: func(i fakeIntent) int64 { return i.epoch },
		ClaimedAt:  func(i fakeIntent) *time.Time { return i.at },
	})
	now := time.Now().UTC()
	dropped := fakeIntent{id: "w1", epoch: 2, at: &now}
	err := &BatchAckSupersededError[fakeIntent]{Superseded: []fakeIntent{dropped}, KeptCommitted: true}
	if !errors.Is(err, sentinel) {
		t.Fatalf("Unwrap did not match sentinel: %v", err)
	}
	if !err.Supersedes(dropped) {
		t.Fatal("Supersedes must match dropped claim")
	}
	if err.Supersedes(fakeIntent{id: "w2", epoch: 2, at: &now}) {
		t.Fatal("Supersedes must not match unrelated intent")
	}
}
