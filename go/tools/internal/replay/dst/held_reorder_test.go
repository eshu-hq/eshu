// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dst

import "testing"

// TestDSTHeldSurvivesReorder is the regression test for the worker.held
// index/id coupling: the held reference must identify the item by id, not
// by slice position, so reordering s.items (a future removal, compaction,
// or non-contiguous-id enqueue) must not redirect a holder to the wrong row.
func TestDSTHeldSurvivesReorder(t *testing.T) {
	s := newSim(1, DefaultConfig())
	w := s.workers[0]
	s.doClaim(0, w)
	if w.heldID < 0 {
		t.Fatal("claim did not hold an item")
	}
	heldID := w.heldID
	// Move the held row to a different slice position so that index != id.
	idx := -1
	for i, it := range s.items {
		if it.id == heldID {
			idx = i
		}
	}
	other := (idx + 1) % len(s.items)
	s.items[idx], s.items[other] = s.items[other], s.items[idx]
	s.doHeartbeat(1, w)
	if w.heldID < 0 {
		t.Fatalf("heartbeat on reordered items refused hold on item%d (resolved by index, not id)", heldID)
	}
	if w.heldID != heldID {
		t.Fatalf("held resolves to item%d after reorder, want item%d", w.heldID, heldID)
	}
}
