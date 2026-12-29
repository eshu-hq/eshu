// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

import (
	"context"
	"log/slog"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// FanOutDeadLetterReopened defines a supply-chain domain constant in the fanout package.
const

// FanOutDeadLetterReopened means a dead letter at the holder's active
// generation went back to pending as a full genuine pass: attempts zeroed,
// no origin stamp, owed and remaining holders kept.
FanOutDeadLetterReopened = contractsupply.FanOutDeadLetterReopened

// FanOutDeadLetterSkipped defines a supply-chain domain constant in the fanout package.
const

// FanOutDeadLetterSkipped means the active generation's item is a dead
// letter in an unsafe-replay class, so it stays dead and its copies stay
// pinned until an operator addresses the cause and replays it.
FanOutDeadLetterSkipped = contractsupply.FanOutDeadLetterSkipped

// FanOutNoActiveGeneration defines a supply-chain domain constant in the fanout package.
const

// FanOutNoActiveGeneration means the holder scope has no active
// generation, so there is nothing to reopen or enqueue.
FanOutNoActiveGeneration = contractsupply.FanOutNoActiveGeneration

// FanOutReopen is what reopening one holder did. PriorFailureClass is the
// dead letter's failure class for FanOutDeadLetterReopened and
// FanOutDeadLetterSkipped, and empty for every other outcome.
type FanOutReopen = contractsupply.FanOutReopen

// RecordHolderReopen adds one holder's reopen to the pass result and writes
// its operator signals. A dead-letter outcome is counted here, per holder,
// because its counter series carries the prior failure class, and it writes
// one info line, because a reopened or skipped dead letter is rare and an
// operator needs each one. Every other outcome is a debug line and is counted
// with the pass in emitFanOut, so a 256-holder claim does not write 256 info
// lines.
func (h FanoutRunner) RecordHolderReopen(
	ctx context.Context,
	intent reducercontract.Intent,
	result *FanOutResult,
	holder string,
	reopen FanOutReopen,
) {
	result.Record(reopen.Outcome)
	switch reopen.Outcome {
	case FanOutDeadLetterReopened, FanOutDeadLetterSkipped:
		h.CountFanOutDeadLetter(ctx, result.Cause, reopen)
		h.LogFanOutDeadLetter(ctx, intent, holder, reopen)
	default:
		h.LogFanOutHolder(ctx, intent, holder, reopen.Outcome)
	}
}

// CountFanOutDeadLetter handles this operation in the fanout package.
func (h FanoutRunner) CountFanOutDeadLetter(ctx context.Context, cause string, reopen FanOutReopen) {
	if h.Instruments == nil || h.Instruments.SupplyChainImpactFanOut == nil {
		return
	}
	if cause == "" {
		cause = FanOutCauseOther
	}
	h.Instruments.SupplyChainImpactFanOut.Add(ctx, 1, metric.WithAttributes(
		telemetry.AttrDomain(string(reducercontract.DomainSupplyChainImpact)),
		attribute.String("outcome", string(reopen.Outcome)),
		attribute.String("cause", cause),
		telemetry.AttrFailureClass(reopen.PriorFailureClass),
	))
}

// LogFanOutDeadLetter handles this operation in the fanout package.
func (h FanoutRunner) LogFanOutDeadLetter(ctx context.Context, intent reducercontract.Intent, holder string, reopen FanOutReopen) {
	if h.Logger == nil {
		return
	}
	message := "supply chain impact dead-lettered holder reopened"
	if reopen.Outcome == FanOutDeadLetterSkipped {
		message = "supply chain impact dead-lettered holder left dead: unsafe-replay failure class"
	}
	h.Logger.InfoContext(ctx, message,
		slog.String("domain", string(reducercontract.DomainSupplyChainImpact)),
		slog.String("source_scope_id", intent.ScopeID),
		slog.String("source_generation_id", intent.GenerationID),
		slog.String("holder_scope_id", holder),
		slog.String("outcome", string(reopen.Outcome)),
		slog.String("prior_failure_class", reopen.PriorFailureClass),
	)
}
