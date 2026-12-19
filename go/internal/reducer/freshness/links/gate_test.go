// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package links

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

// fakeMaintGate scripts one maintgate verdict and records release calls.
type fakeMaintGate struct {
	reason   string
	err      error
	loops    []string
	released atomic.Int32
}

func (f *fakeMaintGate) Acquire(_ context.Context, loop string) (func(), string, error) {
	f.loops = append(f.loops, loop)
	if f.err != nil {
		return nil, "probe_error", f.err
	}
	if f.reason != "" {
		return nil, f.reason, nil
	}
	return func() { f.released.Add(1) }, "", nil
}

// TestChangedSinceLinkRunGatedOnce proves a paused pass never touches the
// journal, an admitted pass runs and releases, and a probe error is a clean
// skip (#12922).
func TestChangedSinceLinkRunGatedOnce(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		gate *fakeMaintGate
	}{
		{name: "paused", gate: &fakeMaintGate{reason: "index_build"}},
		{name: "probe error", gate: &fakeMaintGate{err: errors.New("probe boom")}},
	} {
		journal := &fakeJournal{scopes: []string{"a"}}
		r := &Runner{Linker: &fakeLinker{calls: map[string]int{}}, Journal: journal, Gate: tc.gate}
		result, err := r.runGatedOnce(context.Background())
		if err != nil || journal.journalCalls != 0 || tc.gate.released.Load() != 0 || result.Linked != 0 {
			t.Fatalf("%s: err=%v journal=%d released=%d result=%+v", tc.name, err, journal.journalCalls, tc.gate.released.Load(), result)
		}
		if len(tc.gate.loops) != 1 || tc.gate.loops[0] != "changed_since_link" {
			t.Fatalf("%s: loops=%v", tc.name, tc.gate.loops)
		}
	}
	journal := &fakeJournal{scopes: []string{"a"}}
	gate := &fakeMaintGate{}
	r := &Runner{Linker: &fakeLinker{calls: map[string]int{}}, Journal: journal, Gate: gate}
	if _, err := r.runGatedOnce(context.Background()); err != nil || journal.journalCalls != 1 || gate.released.Load() != 1 {
		t.Fatalf("admitted: err=%v journal=%d released=%d", err, journal.journalCalls, gate.released.Load())
	}
	journal = &fakeJournal{}
	r = &Runner{Linker: &fakeLinker{calls: map[string]int{}}, Journal: journal}
	if _, err := r.runGatedOnce(context.Background()); err != nil || journal.journalCalls != 1 {
		t.Fatalf("nil gate: err=%v journal=%d", err, journal.journalCalls)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.Gate = &fakeMaintGate{err: errors.New("probe boom")}
	if _, err := r.runGatedOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: err=%v", err)
	}
}
