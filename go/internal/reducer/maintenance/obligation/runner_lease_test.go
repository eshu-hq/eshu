// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obligation

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestDefaultActivationLeaseIsTwoMinutes pins the Option 2A lease bound: one
// claim holds an obligation for 2 minutes now that targeted maintenance runs
// partition-scoped without blocking on corpus catalog stability (#11942 Stage 2B).
func TestDefaultActivationLeaseIsTwoMinutes(t *testing.T) {
	t.Parallel()
	require.Equal(t, 2*time.Minute, DefaultActivationLease)
	require.Equal(t, 2*time.Minute, Config{Owner: "owner"}.withDefaults().Lease)
}

// TestMaintenanceDeadlineStaysLeaseMinusAFifth pins the unchanged deadline
// rule: the maintenance callback is cancelled a fifth of the lease before
// the lease ends, whatever the default lease is.
func TestMaintenanceDeadlineStaysLeaseMinusAFifth(t *testing.T) {
	t.Parallel()
	leaseUntil := time.Now().Add(2 * time.Minute)
	ctx, cancel := maintenanceContext(t.Context(), leaseUntil, 2*time.Minute)
	defer cancel()
	deadline, ok := ctx.Deadline()
	require.True(t, ok, "maintenance context must carry a deadline")
	require.WithinDuration(t, leaseUntil.Add(-(2*time.Minute)/5), deadline, time.Second)
}
