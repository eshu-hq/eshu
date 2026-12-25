// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intake

import (
	"strings"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/webhook"
)

const defaultActionsDeliveryTrackerCapacity = 10000

// actionsDeliveryTracker remembers recent GitHub Actions delivery identities
// in a bounded FIFO ring so a redelivery reusing a DeliveryID with a different
// normalized trigger identity fails closed with webhook.ErrActionsDeliveryConflict
// (HTTP 409 delivery_conflict), matching the retired Postgres inbox contract.
type actionsDeliveryTracker struct {
	mu      sync.Mutex
	cap     int
	entries map[string]webhook.ActionsTrigger
	ring    []string
	next    int
}

func newActionsDeliveryTracker(capacity int) *actionsDeliveryTracker {
	return &actionsDeliveryTracker{
		cap:     capacity,
		entries: make(map[string]webhook.ActionsTrigger),
	}
}

func normalizeActionsTrigger(trigger webhook.ActionsTrigger) webhook.ActionsTrigger {
	return webhook.ActionsTrigger{
		DeliveryID:   strings.TrimSpace(trigger.DeliveryID),
		EventKind:    strings.TrimSpace(trigger.EventKind),
		Action:       strings.TrimSpace(trigger.Action),
		RepositoryID: strings.TrimSpace(trigger.RepositoryID),
		Repository:   strings.ToLower(strings.Trim(strings.TrimSpace(trigger.Repository), "/")),
		RunID:        strings.TrimSpace(trigger.RunID),
		JobID:        strings.TrimSpace(trigger.JobID),
	}
}

func (t *actionsDeliveryTracker) check(trigger webhook.ActionsTrigger) error {
	if t == nil || t.cap <= 0 || trigger.DeliveryID == "" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if existing, ok := t.entries[trigger.DeliveryID]; ok && existing != trigger {
		return webhook.ErrActionsDeliveryConflict
	}
	return nil
}

func (t *actionsDeliveryTracker) record(trigger webhook.ActionsTrigger) error {
	if t == nil || t.cap <= 0 || trigger.DeliveryID == "" {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if existing, ok := t.entries[trigger.DeliveryID]; ok {
		if existing != trigger {
			return webhook.ErrActionsDeliveryConflict
		}
		return nil
	}
	if len(t.ring) < t.cap {
		t.ring = append(t.ring, trigger.DeliveryID)
	} else {
		evicted := t.ring[t.next]
		delete(t.entries, evicted)
		t.ring[t.next] = trigger.DeliveryID
		t.next = (t.next + 1) % t.cap
	}
	t.entries[trigger.DeliveryID] = trigger
	return nil
}
