// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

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
	"github.com/eshu-hq/eshu/go/internal/reducer/workitem/graphmodel"
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Writer persists one scope generation into work_items_current.
// *pgworkitem.Store implements it.
type Writer interface {
	Upsert(ctx context.Context, write pgworkitem.Write) (pgworkitem.Result, error)
}

// GraphProjector projects a committed read-model write into the work item
// graph (#12263). *graphmodel.Projector implements it.
type GraphProjector interface {
	ProjectWorkItems(ctx context.Context, write pgworkitem.Write) (graphmodel.WriteStats, error)
}

// Handler executes work_item_read_model intents.
type Handler struct {
	FactLoader factload.FactLoader
	Writer     Writer
	// GraphProjector, when set, projects every committed, non-superseded
	// write into the graph after the read-model upsert. Its error fails the
	// intent, so the queue retries the whole idempotent projection.
	GraphProjector GraphProjector
	Instruments    *telemetry.Instruments
	// Clock times each projection for the completion log. Nil falls back to
	// clock.System().
	Clock clock.Clock
}

var (
	errFactLoaderRequired = errors.New("work item read model fact loader is required")
	errWriterRequired     = errors.New("work item read model writer is required")
)

// Handle loads the intent's scope generation work item facts, projects them
// into work_items_current, and reports the outcome. A malformed fact is
// quarantined as input_invalid; a load or write error fails the intent so the
// queue retries or dead-letters it.
func (h Handler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	if intent.Domain != reducercontract.DomainWorkItemReadModel {
		return reducercontract.Result{}, fmt.Errorf("work_item_read_model handler does not accept domain %q", intent.Domain)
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
		return reducercontract.Result{}, fmt.Errorf("load work item facts: %w", err)
	}
	b, err := buildWrite(envelopes, intent.ScopeID, intent.GenerationID)
	if err != nil {
		return reducercontract.Result{}, err
	}
	inputInvalid := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainWorkItemReadModel,
		intent.ScopeID, intent.GenerationID, b.quarantined)
	result, err := h.Writer.Upsert(ctx, b.write)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("write %s: %w", pgworkitem.Table, err)
	}
	if h.GraphProjector != nil && !result.Superseded && len(b.write.Items)+len(b.write.Deletions) > 0 {
		if _, err := h.GraphProjector.ProjectWorkItems(ctx, b.write); err != nil {
			return reducercontract.Result{}, fmt.Errorf("project work item graph: %w", err)
		}
	}
	h.record(ctx, intent, b, inputInvalid, result, h.now().Sub(start))
	return reducercontract.Result{
		IntentID: intent.IntentID,
		Domain:   reducercontract.DomainWorkItemReadModel,
		Status:   reducercontract.ResultStatusSucceeded,
		EvidenceSummary: fmt.Sprintf("work items built=%d deletions=%d upserted=%d stale_skipped=%d deleted=%d orphan_links=%d input_invalid=%d superseded=%t",
			len(b.write.Items), len(b.write.Deletions), result.Upserted, result.StaleSkipped, result.Deleted, b.orphanLinks, inputInvalid, result.Superseded),
		CanonicalWrites: int(result.Upserted + result.Deleted),
		SubSignals:      factdecode.InputInvalidSubSignals(inputInvalid),
	}, nil
}

func (h Handler) now() time.Time {
	if h.Clock != nil {
		return h.Clock.Now()
	}
	return clock.System().Now()
}

// record emits the row metric, span attributes, and completion log.
func (h Handler) record(ctx context.Context, intent reducercontract.Intent, b built, inputInvalid int, result pgworkitem.Result, duration time.Duration) {
	inst := h.Instruments
	table := pgworkitem.Table
	if result.Superseded {
		inst.RecordCurrentStateReadModelRows(ctx, table, "superseded", result.StaleSkipped)
	} else {
		inst.RecordCurrentStateReadModelRows(ctx, table, "projected", result.Upserted)
		inst.RecordCurrentStateReadModelRows(ctx, table, "stale_skipped", result.StaleSkipped)
	}
	inst.RecordCurrentStateReadModelRows(ctx, table, "deleted", result.Deleted)
	inst.RecordCurrentStateReadModelRows(ctx, table, "quarantined", int64(inputInvalid))
	reason, level := fenceRejectionReason(result.Superseded, result.StaleSkipped)
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.Int64("read_model.stale_skipped", result.StaleSkipped),
		attribute.String("read_model.fence_rejection_reason", reason),
		attribute.Int("read_model.orphan_links", b.orphanLinks),
	)
	slog.Log(ctx, level, "work item read model projection completed",
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		slog.String("read_model", table),
		slog.Int("built_count", len(b.write.Items)+len(b.write.Deletions)),
		slog.Int64("upserted_count", result.Upserted),
		slog.Int64("stale_skipped_count", result.StaleSkipped),
		slog.Int64("deleted_count", result.Deleted),
		slog.Int("orphan_link_count", b.orphanLinks),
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
