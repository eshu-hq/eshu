// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schedule

import (
	"crypto/sha256"
	"strings"
	"time"
)

// InstancePhaseOffset returns a deterministic phase offset in [0, interval)
// quantized to multiples of reconcileInterval for one collector instance
// (#12028). Spreading periodic instances that share a wider scan_interval
// across the reconcile ticks inside their window prevents synchronized
// multi-account ingestion waves from churning shared downstream caches
// simultaneously.
//
// A blank instanceID, or an interval that is not wider than reconcileInterval
// (at most one slot), returns 0. Non-positive intervals normalize to
// [DefaultReconcileInterval].
func InstancePhaseOffset(instanceID string, interval, reconcileInterval time.Duration) time.Duration {
	id := strings.TrimSpace(instanceID)
	if id == "" {
		return 0
	}
	if reconcileInterval <= 0 {
		reconcileInterval = DefaultReconcileInterval
	}
	if interval <= 0 {
		interval = DefaultReconcileInterval
	}
	if interval <= reconcileInterval {
		return 0
	}
	slots := int64(interval / reconcileInterval)
	sum := sha256.Sum256([]byte(id))
	hash := int64(sum[0] & 0x7f)
	for i := 1; i < 8; i++ {
		hash = (hash << 8) | int64(sum[i])
	}
	slot := hash % slots
	return time.Duration(slot) * reconcileInterval
}
