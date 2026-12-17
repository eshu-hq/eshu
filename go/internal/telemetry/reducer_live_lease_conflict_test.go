// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

// TestLiveLeaseConflictInstrumentsRegistered pins the #11081 live-lease
// conflict counter registration.
func TestLiveLeaseConflictInstrumentsRegistered(t *testing.T) {
	t.Parallel()

	inst, err := NewInstruments(sdkmetric.NewMeterProvider().Meter("live-lease-conflict-test"))
	require.NoError(t, err)
	assert.NotNil(t, inst.ReducerClaimLiveLeaseConflicts, "ReducerClaimLiveLeaseConflicts counter should be registered")
}

// TestLiveLeaseConflictClaimModesClosed pins the closed claim_mode label
// set. Recording a mode outside this set must fail loudly.
func TestLiveLeaseConflictClaimModesClosed(t *testing.T) {
	t.Parallel()

	want := []string{"batch", "single"}
	if got := LiveLeaseConflictClaimModes(); !slices.Equal(got, want) {
		t.Fatalf("LiveLeaseConflictClaimModes() = %v, want %v", got, want)
	}
}

// TestLiveLeaseConflictConstraintsClosed pins the closed constraint label
// set. Recording a constraint outside this set must fail loudly.
func TestLiveLeaseConflictConstraintsClosed(t *testing.T) {
	t.Parallel()

	want := []string{"main", "mirror"}
	if got := LiveLeaseConflictConstraints(); !slices.Equal(got, want) {
		t.Fatalf("LiveLeaseConflictConstraints() = %v, want %v", got, want)
	}
}
