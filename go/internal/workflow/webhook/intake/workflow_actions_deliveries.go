// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intake

import (
	"strings"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/workflow/webhook"
)

const defaultActionsDeliveryTrackerCapacity = 10000

type actionsDeliveryEntry struct {
	trigger   webhook.ActionsTrigger
	inFlight  int
	committed bool
}

// actionsDeliveryTracker remembers recent GitHub Actions delivery identities
// in a process-local, bounded FIFO ring (default 10,000 entries) so an
// in-process redelivery reusing a DeliveryID with a different normalized
// trigger identity fails closed with webhook.ErrActionsDeliveryConflict
// (HTTP 409 delivery_conflict). Because the tracker is process-local and
// capacity-bounded rather than backed by a durable table, restarts, FIFO
// eviction past capacity, and cross-replica redeliveries admit through
// workflow.v1 instead of returning 409.
//
// Callers reserve the DeliveryID atomically before any claim-plane I/O and
// release the reservation via the returned finish callback: commit=true
// promotes the identity into the bounded FIFO ring, whereas commit=false
// (for example after a 503 claim-plane failure) rolls back an uncommitted
// reservation once no identical in-flight delivery remains.
type actionsDeliveryTracker struct {
	mu      sync.Mutex
	cap     int
	entries map[string]*actionsDeliveryEntry
	ring    []string
	next    int
}

func newActionsDeliveryTracker(capacity int) *actionsDeliveryTracker {
	return &actionsDeliveryTracker{
		cap:     capacity,
		entries: make(map[string]*actionsDeliveryEntry),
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

func (t *actionsDeliveryTracker) reserve(trigger webhook.ActionsTrigger) (func(commit bool), error) {
	if t == nil || t.cap <= 0 || trigger.DeliveryID == "" {
		return func(bool) {}, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	entry, ok := t.entries[trigger.DeliveryID]
	if ok {
		if entry.trigger != trigger {
			return nil, webhook.ErrActionsDeliveryConflict
		}
		entry.inFlight++
	} else {
		entry = &actionsDeliveryEntry{
			trigger:  trigger,
			inFlight: 1,
		}
		t.entries[trigger.DeliveryID] = entry
	}
	released := false
	return func(commit bool) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if released {
			return
		}
		released = true
		current, exists := t.entries[trigger.DeliveryID]
		if !exists || current != entry {
			return
		}
		entry.inFlight--
		if commit {
			if !entry.committed {
				entry.committed = true
				t.appendCommittedLocked(trigger.DeliveryID)
			}
			return
		}
		if !entry.committed && entry.inFlight == 0 {
			delete(t.entries, trigger.DeliveryID)
		}
	}, nil
}

func (t *actionsDeliveryTracker) appendCommittedLocked(deliveryID string) {
	if len(t.ring) < t.cap {
		t.ring = append(t.ring, deliveryID)
		return
	}
	evicted := t.ring[t.next]
	if evictedEntry, ok := t.entries[evicted]; ok && evictedEntry.inFlight == 0 {
		delete(t.entries, evicted)
	}
	t.ring[t.next] = deliveryID
	t.next = (t.next + 1) % t.cap
}
