// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"fmt"
	"strings"
	"testing"
)

// fatalRecorder is a testing.TB whose Fatalf records the message and stops
// the helper by panicking, so a seeded test can observe a Fatalf.
type fatalRecorder struct {
	testing.TB
	message string
}

type fatalStop struct{}

func (r *fatalRecorder) Helper() {}

func (r *fatalRecorder) Fatalf(format string, args ...any) {
	r.message = fmt.Sprintf(format, args...)
	panic(fatalStop{})
}

// fatalOf runs f against a fatalRecorder and returns the Fatalf message, or
// "" when f returned without one.
func fatalOf(t *testing.T, f func(testing.TB)) (message string) {
	r := &fatalRecorder{TB: t}
	defer func() {
		if v := recover(); v != nil {
			if _, ok := v.(fatalStop); !ok {
				panic(v)
			}
			message = r.message
		}
	}()
	f(r)
	return ""
}

// TestRegisteredRunsForMatchesTheRegisteredRun is the seeded pair for
// registeredRunsFor. GREEN: each probe of a registered family maps to the run
// registered under its capability and variant, in order. RED: a planted probe
// that is not registered, and one whose variant is renamed, each fail instead
// of being read from another run or driven live.
func TestRegisteredRunsForMatchesTheRegisteredRun(t *testing.T) {
	probes := withScopedGrants(changedSinceHandlerProbes())
	var runs []probeRun
	if msg := fatalOf(t, func(tb testing.TB) { runs = registeredRunsFor(tb, probes) }); msg != "" {
		t.Fatalf("GREEN: the registered changed-since family failed: %s", msg)
	}
	if len(runs) != len(probes) {
		t.Fatalf("GREEN: %d runs for %d probes", len(runs), len(probes))
	}
	for i, r := range runs {
		if r.probe.capability != probes[i].capability || r.probe.variant != probes[i].variant {
			t.Errorf("GREEN: run %d is %s / %s, want %s / %s", i, r.probe.capability, r.probe.variant,
				probes[i].capability, probes[i].variant)
		}
	}
	planted := probes[0]
	planted.capability = "seed.unregistered"
	renamed := probes[0]
	renamed.variant += " (renamed)"
	for name, p := range map[string]handlerProbe{"unregistered capability": planted, "renamed variant": renamed} {
		msg := fatalOf(t, func(tb testing.TB) { registeredRunsFor(tb, []handlerProbe{probes[1], p}) })
		if !strings.Contains(msg, "is registered 0 times, want once") {
			t.Errorf("RED %s: want a not-registered failure, got %q", name, msg)
		}
	}
}
