// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package webhook

import (
	"errors"
	"time"
)

// ErrActionsDeliveryConflict marks a verified retry whose delivery ID already
// belongs to a different immutable Actions identity.
var ErrActionsDeliveryConflict = errors.New("conflicting delivery identity")

// ActionsTrigger is a verified GitHub workflow delivery used only to wake
// authoritative, bounded CI/CD run collection. It is not graph evidence.
type ActionsTrigger struct {
	DeliveryID   string
	EventKind    string
	Action       string
	RepositoryID string
	Repository   string
	RunID        string
	JobID        string
}

// StoredActionsTrigger is one durable delivery with its fenced handoff lease.
type StoredActionsTrigger struct {
	ActionsTrigger
	// HandoffKey is assigned once by the first successful claim and stays stable
	// across release, lease expiry, and reclaim.
	HandoffKey        string
	Status            TriggerStatus
	ReceivedAt        time.Time
	UpdatedAt         time.Time
	ClaimExpiresAt    time.Time
	ClaimFencingToken int64
	ClaimAttempts     int
}

// ActionsReapResult counts expired delivery leases returned to the queue or
// failed after exhausting their claim budget. The counts reflect rows returned
// by a successful reap query without exposing delivery identities.
type ActionsReapResult struct {
	Requeued  int
	Exhausted int
}
