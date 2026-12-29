// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Projector writes one documentation generation's DocumentationDocument
// nodes and their AlertRule DOCUMENTED_IN bridge. The documentation
// materialization handler calls Project after it writes the generation's
// DOCUMENTS edges.
type Projector struct {
	Writer      Writer
	Instruments *telemetry.Instruments
	// Clock times each projection for the completion log. Nil uses
	// clock.System.
	Clock clock.Clock
}

var errProjectorIncomplete = errors.New("documentation document graph projector requires a writer")

// Project builds and writes the document graph for one scope generation. A
// generation with no document fact and nothing to delete writes nothing.
func (p *Projector) Project(
	ctx context.Context,
	envelopes []facts.Envelope,
	scopeID, generationID string,
	delta DeltaDocuments,
) (WriteStats, error) {
	if p == nil || p.Writer == nil {
		return WriteStats{}, errProjectorIncomplete
	}
	start := p.now()
	write, built := BuildWrite(envelopes, scopeID, generationID, delta)
	var written WriteStats
	if len(write.Documents)+len(write.Deletions) > 0 || write.Sweep != nil {
		stats, err := p.Writer.WriteDocumentGraph(ctx, write)
		if err != nil {
			p.Instruments.RecordGraphBridgeWrites(ctx, FamilyDocument, telemetry.SupplyChainGraphOutcomeFailed, 1)
			return WriteStats{}, fmt.Errorf("write documentation document graph: %w", err)
		}
		written = stats
	}
	p.record(ctx, write, built, written, start)
	return written, nil
}

func (p *Projector) now() time.Time {
	if p.Clock != nil {
		return p.Clock.Now()
	}
	return clock.System().Now()
}

func (p *Projector) record(ctx context.Context, write Write, built BuildStats, written WriteStats, start time.Time) {
	inst := p.Instruments
	inst.RecordGraphBridgeWrites(ctx, FamilyDocument, telemetry.SupplyChainGraphOutcomeUndecodableSkipped, int64(built.UndecodableSkipped))
	inst.RecordGraphBridgeWrites(ctx, FamilyDocument, telemetry.SupplyChainGraphOutcomeNodesCreated, int64(written.NodesCreated))
	inst.RecordGraphBridgeWrites(ctx, FamilyDocument, telemetry.SupplyChainGraphOutcomeNodesDeleted, int64(written.NodesDeleted))
	inst.RecordGraphBridgeWrites(ctx, FamilyDocument, telemetry.SupplyChainGraphOutcomeEdgesCreated, int64(written.EdgesCreated))
	inst.RecordGraphBridgeWrites(ctx, FamilyDocument, telemetry.SupplyChainGraphOutcomeEdgesDeleted, int64(written.EdgesDeleted))
	inst.RecordGraphBridgeWrites(ctx, FamilyDocument, telemetry.SupplyChainGraphOutcomeFenceRejected, int64(written.FenceRejected))
	reason, level := "none", slog.LevelInfo
	if written.FenceRejected > 0 {
		reason, level = "stale_fence", slog.LevelWarn
	}
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.Int("documentation_document_graph.fence_rejected", written.FenceRejected),
		attribute.Int("documentation_document_graph.undecodable_skipped", built.UndecodableSkipped),
	)
	slog.Log(ctx, level, "documentation document graph projection completed",
		log.ScopeID(write.ScopeID),
		log.GenerationID(write.GenerationID),
		slog.String("family", FamilyDocument),
		slog.Int("document_count", len(write.Documents)),
		slog.Int("deletion_count", len(write.Deletions)),
		slog.Bool("swept", write.Sweep != nil),
		slog.Int("undecodable_skipped", built.UndecodableSkipped),
		slog.Int("nodes_created", written.NodesCreated),
		slog.Int("nodes_deleted", written.NodesDeleted),
		slog.Int("edges_created", written.EdgesCreated),
		slog.Int("edges_deleted", written.EdgesDeleted),
		slog.Int("fence_rejected", written.FenceRejected),
		slog.String("fence_rejection_reason", reason),
		slog.Float64("duration_seconds", p.now().Sub(start).Seconds()),
	)
}
