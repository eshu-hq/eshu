// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exposure

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
)

// Local copies of the reducer-root test helpers this family's tests used
// before the move (issue #6061). Go test files cannot share unexported
// symbols across a package boundary, so they are duplicated here verbatim
// rather than exported from the root for test-only use. This family needs no
// phase-publisher fake: unlike the EC2 instance node domain, neither
// exposure handler publishes a readiness phase.

// stubFactLoader replays a fixed envelope batch and counts loads.
type stubFactLoader struct {
	envelopes []facts.Envelope
	calls     int
}

func (f *stubFactLoader) ListFacts(_ context.Context, _, _ string) ([]facts.Envelope, error) {
	f.calls++
	return f.envelopes, nil
}

// readyLookup returns a ReadinessLookup that always answers (ready, found).
func readyLookup(ready, found bool) readiness.ReadinessLookup {
	return func(_ readiness.PhaseKey, _ readiness.Phase) (bool, bool) {
		return ready, found
	}
}
