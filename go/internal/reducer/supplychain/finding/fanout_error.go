// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"errors"
	"fmt"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
)

// ErrFanOutReadTimeout marks a holder read that exceeded its bounded statement
// timeout. The pass fails with it so the queue retries; the counter reports it
// as read_timeout rather than read_error.
var ErrFanOutReadTimeout = contractsupply.ErrFanOutReadTimeout

// SupplyChainImpactFanOutFailureClass classifies a pass that failed in its holder
// fan-out. It is a counting class on purpose: the queue retries the pass up to
// its attempt budget and then dead-letters it, which is loud and replayable,
// whereas a non-counting class would retry a persistent failure forever.
const SupplyChainImpactFanOutFailureClass = contractsupply.SupplyChainImpactFanOutFailureClass

// FanOutReadFailure wraps a failed holder read as a retryable, counting fan-out
// error, except the supports-not-ready refusal (#11197). That refusal carries its
// own non-counting class (arbiter-b2c decision 3): wrapping it in fanOutError would
// make the queue count the attempt and dead-letter the intent after the third
// refusal, against a backfill that takes hours. It reaches the queue with its own
// classification, annotated with the failing read.
func FanOutReadFailure(err error, format string, args ...any) error {
	wrapped := fmt.Errorf(format+": %w", append(args, err)...)
	var notReady *SupplyChainImpactSupportsNotReadyError
	if errors.As(err, &notReady) {
		return wrapped
	}
	return FanOutError{Err: wrapped}
}

// RetryableFanOutError marks err retryable and self-classified like the
// handler's own fan-out failures. The store returns it for a lost lease inside the
// writer's transaction, where a plain error would reach the queue as terminal.
var RetryableFanOutError = contractsupply.RetryableFanOutError

// FanOutError marks a fan-out failure as retryable and self-classified. The
// queue dead-letters any error that does not report Retryable() == true, so
// without this a single transient holder-read timeout, after the writer already
// committed, would dead-letter the pass instead of retrying it.
type FanOutError = contractsupply.FanOutError

// SupplyChainImpactSupportsGate is the optional readiness check of a fan-out port
// whose holder reads answer from the supports table (#11197). The handler asks it
// once at entry, beside the producer-readiness floor and before any load, write,
// fencing token or holder read, so a table that is not ready defers the whole
// pass instead of failing it part-way after the writer committed. The port
// returns the supports-not-ready refusal, which the handler returns unwrapped so
// the queue defers without counting an attempt (arbiter-b2c decision 3).
type SupplyChainImpactSupportsGate = contractsupply.SupplyChainImpactSupportsGate
