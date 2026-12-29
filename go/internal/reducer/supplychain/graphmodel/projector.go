// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Projector builds and writes one family per call. It is the hook the
// sbom_attestation_attachment, ci_cd_run_correlation, and
// security_alert_reconciliation handlers call after their own writes.
type Projector struct {
	Writer      Writer
	Instruments *telemetry.Instruments
	// Clock times each projection for the completion log. Nil uses
	// clock.System.
	Clock clock.Clock
}

// NewProjector builds a Projector over writer.
func NewProjector(writer Writer, instruments *telemetry.Instruments) *Projector {
	return &Projector{Writer: writer, Instruments: instruments, Clock: clock.System()}
}

// ProjectSBOMAttestation builds and writes the SBOM and attestation family.
func (p *Projector) ProjectSBOMAttestation(ctx context.Context, in SBOMInput) (WriteStats, error) {
	write, stats := BuildSBOMAttestationGraph(in)
	return p.project(ctx, write, stats, func(w Writer) (WriteStats, error) { return w.WriteSBOMAttestationGraph(ctx, write) })
}

// ProjectCICD builds and writes the CI/CD family.
func (p *Projector) ProjectCICD(ctx context.Context, in CICDInput) (WriteStats, error) {
	write, stats := BuildCICDGraph(in)
	return p.project(ctx, write, stats, func(w Writer) (WriteStats, error) { return w.WriteCICDGraph(ctx, write) })
}

// ProjectSecurityAlerts builds and writes the security alert family.
func (p *Projector) ProjectSecurityAlerts(ctx context.Context, in SecurityAlertInput) (WriteStats, error) {
	write, stats := BuildSecurityAlertGraph(in)
	return p.project(ctx, write, stats, func(w Writer) (WriteStats, error) { return w.WriteSecurityAlertGraph(ctx, write) })
}

func (p *Projector) now() time.Time {
	if p.Clock != nil {
		return p.Clock.Now()
	}
	return clock.System().Now()
}

// project writes a non-empty build and records the outcome counter and the
// completion log. An empty build makes no graph call.
func (p *Projector) project(ctx context.Context, write Write, built BuildStats, call func(Writer) (WriteStats, error)) (WriteStats, error) {
	if p == nil || p.Writer == nil {
		return WriteStats{}, fmt.Errorf("supply-chain %s graph writer is required", write.Family)
	}
	start := p.now()
	inst := p.Instruments
	inst.RecordSupplyChainGraphWrites(ctx, write.Family, telemetry.SupplyChainGraphOutcomeEdgesDesired, int64(built.Edges))
	inst.RecordSupplyChainGraphWrites(ctx, write.Family, telemetry.SupplyChainGraphOutcomeAmbiguousSkipped, int64(built.AmbiguousSkipped))
	inst.RecordSupplyChainGraphWrites(ctx, write.Family, telemetry.SupplyChainGraphOutcomeUndecodableSkipped, int64(built.UndecodableSkipped))
	inst.RecordSupplyChainGraphWrites(ctx, write.Family, telemetry.SupplyChainGraphOutcomeUnresolvedSkipped, int64(built.UnresolvedSkipped))
	var written WriteStats
	if len(write.Nodes)+len(write.Deletions) > 0 {
		var err error
		written, err = call(p.Writer)
		if err != nil {
			inst.RecordSupplyChainGraphWrites(ctx, write.Family, telemetry.SupplyChainGraphOutcomeFailed, 1)
			return WriteStats{}, fmt.Errorf("write supply-chain %s graph: %w", write.Family, err)
		}
	}
	inst.RecordSupplyChainGraphWrites(ctx, write.Family, telemetry.SupplyChainGraphOutcomeNodesCreated, int64(written.NodesCreated))
	inst.RecordSupplyChainGraphWrites(ctx, write.Family, telemetry.SupplyChainGraphOutcomeNodesDeleted, int64(written.NodesDeleted))
	inst.RecordSupplyChainGraphWrites(ctx, write.Family, telemetry.SupplyChainGraphOutcomeEdgesCreated, int64(written.EdgesCreated))
	inst.RecordSupplyChainGraphWrites(ctx, write.Family, telemetry.SupplyChainGraphOutcomeEdgesDeleted, int64(written.EdgesDeleted))
	inst.RecordSupplyChainGraphWrites(ctx, write.Family, telemetry.SupplyChainGraphOutcomeFenceRejected, int64(written.FenceRejected))
	reason, level := fenceRejectionReason(written.FenceRejected)
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.Int("supply_chain.fence_rejected", written.FenceRejected),
		attribute.String("supply_chain.fence_rejection_reason", reason),
	)
	slog.Log(ctx, level, "supply chain graph projection completed",
		log.ScopeID(write.ScopeID),
		log.GenerationID(write.GenerationID),
		slog.String("family", write.Family),
		slog.Int("node_count", len(write.Nodes)),
		slog.Int("deletion_count", len(write.Deletions)),
		slog.Int("edges_desired", built.Edges),
		slog.Int("ambiguous_skipped", built.AmbiguousSkipped),
		slog.Int("undecodable_skipped", built.UndecodableSkipped),
		slog.Int("unresolved_skipped", built.UnresolvedSkipped),
		slog.Int("nodes_created", written.NodesCreated),
		slog.Int("nodes_deleted", written.NodesDeleted),
		slog.Int("edges_created", written.EdgesCreated),
		slog.Int("edges_deleted", written.EdgesDeleted),
		slog.Int("properties_set", written.PropertiesSet),
		slog.Int("fence_rejected", written.FenceRejected),
		slog.String("fence_rejection_reason", reason),
		slog.Float64("duration_seconds", p.now().Sub(start).Seconds()),
	)
	return written, nil
}

// fenceRejectionReason names why the write left nodes unchanged (#12769)
// and the completion log level: stale_fence at WARN when a stored node's
// fence outranked a node update or deletion, none at INFO otherwise.
func fenceRejectionReason(rejected int) (string, slog.Level) {
	if rejected > 0 {
		return "stale_fence", slog.LevelWarn
	}
	return "none", slog.LevelInfo
}
