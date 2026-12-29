// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	pgiam "github.com/eshu-hq/eshu/go/internal/storage/postgres/gcp/iam/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Writer persists one scope generation into gcp_iam_bindings_current.
// *pgiam.Store implements it.
type Writer interface {
	Replace(ctx context.Context, write pgiam.Write) (pgiam.Result, error)
}

// Handler executes gcp_iam_binding_read_model intents.
type Handler struct {
	FactLoader  factload.FactLoader
	Writer      Writer
	Instruments *telemetry.Instruments
	// Clock times each projection for the completion log. Nil falls back to
	// clock.System().
	Clock clock.Clock
}

var (
	errFactLoaderRequired = errors.New("gcp iam binding read model fact loader is required")
	errWriterRequired     = errors.New("gcp iam binding read model writer is required")
)

// Handle loads the intent's scope generation IAM observations, projects them
// into gcp_iam_bindings_current, and reports the outcome. A malformed fact is
// quarantined as input_invalid; a load or write error fails the intent so the
// queue retries or dead-letters it.
func (h Handler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	if intent.Domain != reducercontract.DomainGCPIAMBindingReadModel {
		return reducercontract.Result{}, fmt.Errorf("gcp_iam_binding_read_model handler does not accept domain %q", intent.Domain)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, errFactLoaderRequired
	}
	if h.Writer == nil {
		return reducercontract.Result{}, errWriterRequired
	}
	start := h.now()
	envelopes, err := factload.LoadFactsForKinds(ctx, h.FactLoader, intent.ScopeID, intent.GenerationID, factKinds)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load gcp iam binding facts: %w", err)
	}
	b, err := buildWrite(envelopes, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return reducercontract.Result{}, err
	}
	inputInvalid := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainGCPIAMBindingReadModel,
		intent.ScopeID, intent.GenerationID, b.quarantined)
	result, err := h.Writer.Replace(ctx, b.write)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("write %s: %w", pgiam.Table, err)
	}
	h.record(ctx, intent, b, inputInvalid, result, h.now().Sub(start))
	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainGCPIAMBindingReadModel,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf("gcp iam bindings built=%d deletions=%d upserted=%d stale_skipped=%d deleted=%d pruned=%d skipped=%d principals_filtered=%d input_invalid=%d superseded=%t",
			len(b.write.Bindings), len(b.write.Deletions), result.Upserted, result.StaleSkipped, result.Deleted, result.Pruned,
			b.skipped, b.principalsFiltered, inputInvalid, result.Superseded),
		CanonicalWrites: int(result.Upserted + result.Deleted + result.Pruned),
		SubSignals:      factdecode.InputInvalidSubSignals(inputInvalid),
	}, nil
}

func (h Handler) now() time.Time {
	if h.Clock != nil {
		return h.Clock.Now()
	}
	return clock.System().Now()
}

// record emits the row metric, span attributes, and completion log. The log
// carries counts only: no resource name, project id, role, or principal.
func (h Handler) record(ctx context.Context, intent reducercontract.Intent, b built, inputInvalid int, result pgiam.Result, duration time.Duration) {
	inst := h.Instruments
	table := pgiam.Table
	if result.Superseded {
		inst.RecordCurrentStateReadModelRows(ctx, table, "superseded", result.StaleSkipped)
	} else {
		inst.RecordCurrentStateReadModelRows(ctx, table, "projected", result.Upserted)
		inst.RecordCurrentStateReadModelRows(ctx, table, "stale_skipped", result.StaleSkipped)
	}
	inst.RecordCurrentStateReadModelRows(ctx, table, "deleted", result.Deleted)
	inst.RecordCurrentStateReadModelRows(ctx, table, "pruned", result.Pruned)
	inst.RecordCurrentStateReadModelRows(ctx, table, "quarantined", int64(inputInvalid))
	inst.RecordCurrentStateReadModelRows(ctx, table, "skipped", int64(b.skipped))
	inst.RecordCurrentStateReadModelRows(ctx, table, "principal_filtered", int64(b.principalsFiltered))
	reason, level := fenceRejectionReason(result.Superseded, result.StaleSkipped)
	if b.principalsFiltered > 0 {
		level = slog.LevelWarn
	}
	snapshot := "complete"
	if b.write.Snapshot == nil {
		snapshot = "partial"
	}
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.Int64("gcp_iam.stale_skipped", result.StaleSkipped),
		attribute.Int64("gcp_iam.pruned", result.Pruned),
		attribute.Int("gcp_iam.skipped", b.skipped),
		attribute.Int("gcp_iam.principals_filtered", b.principalsFiltered),
		attribute.String("gcp_iam.snapshot", snapshot),
		attribute.String("gcp_iam.fence_rejection_reason", reason),
	)
	slog.Log(ctx, level, "gcp iam binding read model projection completed",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		slog.String("read_model", table),
		slog.String("snapshot", snapshot),
		slog.Int("built_count", len(b.write.Bindings)+len(b.write.Deletions)),
		slog.Int64("upserted_count", result.Upserted),
		slog.Int64("stale_skipped_count", result.StaleSkipped),
		slog.Int64("deleted_count", result.Deleted),
		slog.Int64("pruned_count", result.Pruned),
		slog.Int("skipped_count", b.skipped),
		slog.Int("principal_filtered_count", b.principalsFiltered),
		slog.Int("collection_warning_count", b.warnings),
		slog.Int("quarantined_count", inputInvalid),
		slog.Bool("superseded", result.Superseded),
		slog.String("fence_rejection_reason", reason),
		slog.Float64("duration_seconds", duration.Seconds()),
	)
}

// fenceRejectionReason names why rows were skipped (#12769) and the
// completion log level: superseded_generation (INFO, a late retry),
// stale_fence (WARN, stored rows outranked part of this write), or none.
func fenceRejectionReason(superseded bool, stale int64) (string, slog.Level) {
	switch {
	case superseded:
		return "superseded_generation", slog.LevelInfo
	case stale > 0:
		return "stale_fence", slog.LevelWarn
	default:
		return "none", slog.LevelInfo
	}
}
