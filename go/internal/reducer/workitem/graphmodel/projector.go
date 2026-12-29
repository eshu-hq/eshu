// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// CurrentRows reads stored winning work_items_current rows.
// *pgworkitem.Store implements it.
type CurrentRows interface {
	ListCurrent(ctx context.Context, scopeID string, keys []pgworkitem.Key) ([]pgworkitem.CurrentItem, error)
	ListByLinkFingerprints(ctx context.Context, fingerprints []string) ([]pgworkitem.CurrentItem, error)
}

// IncidentURLs lists the identity and sanitized URL of every active,
// non-tombstoned incident.record fact.
type IncidentURLs interface {
	ListActiveIncidentURLs(ctx context.Context) ([]IncidentURL, error)
}

// Projector projects work items into the graph. The work_item_read_model
// handler calls ProjectWorkItems after its fenced read-model write; the
// incident routing handler calls ReconcileIncidentTracking after a committed
// incident generation, so a TRACKED_BY edge appears whichever side commits
// last.
type Projector struct {
	Rows        CurrentRows
	Incidents   IncidentURLs
	Writer      Writer
	Instruments *telemetry.Instruments
	// Clock times each projection for the completion log. Nil uses
	// clock.System.
	Clock clock.Clock
}

var errProjectorIncomplete = errors.New("work item graph projector requires rows, incidents, and writer")

// ProjectWorkItems projects the work items one committed read-model write
// named. It reads the stored winners for the write's keys, so an item the
// fenced upsert skipped projects the row that outranked it, and it writes
// the write's tombstones under the same fence. A superseded write must not
// be passed in. After the node write it claims, reads the active incidents,
// and writes each item's TRACKED_BY set under the claim (see [Writer]).
func (p *Projector) ProjectWorkItems(ctx context.Context, write pgworkitem.Write) (WriteStats, error) {
	if p == nil || p.Rows == nil || p.Incidents == nil || p.Writer == nil {
		return WriteStats{}, errProjectorIncomplete
	}
	start := p.now()
	keys := make([]pgworkitem.Key, 0, len(write.Items))
	for _, item := range write.Items {
		keys = append(keys, item.Key)
	}
	rows, err := p.Rows.ListCurrent(ctx, write.ScopeID, keys)
	if err != nil {
		return WriteStats{}, fmt.Errorf("read winning work items: %w", err)
	}
	scoped := make([]pgworkitem.CurrentItem, 0, len(rows))
	for _, row := range rows {
		if row.ScopeID == write.ScopeID {
			scoped = append(scoped, row)
		}
	}
	// No incident index yet: the node write must not depend on an incident
	// read made before the tracking claim.
	graphWrite, _, built := BuildGraph(write.ScopeID, write.GenerationID, scoped, write.Deletions, nil)
	var written WriteStats
	if len(graphWrite.Nodes)+len(graphWrite.Deletions) > 0 {
		stats, err := p.Writer.WriteWorkItemGraph(ctx, graphWrite)
		if err != nil {
			p.Instruments.RecordGraphBridgeWrites(ctx, FamilyWorkItem, telemetry.SupplyChainGraphOutcomeFailed, 1)
			return WriteStats{}, fmt.Errorf("write work item graph: %w", err)
		}
		written = stats
	}
	p.record(ctx, FamilyWorkItem, write.ScopeID, write.GenerationID, len(graphWrite.Nodes), len(graphWrite.Deletions), built, written, trackingOutcome{}, start)
	tracked, err := p.trackIncidents(ctx, write.ScopeID, write.GenerationID, scoped, write.GenerationID, BuildStats{}, p.now())
	if err != nil {
		return WriteStats{}, err
	}
	return sum(written, tracked), nil
}

// ReconcileIncidentTracking recomputes TRACKED_BY for every stored work item
// whose links carry the fingerprint of an incident.record in records,
// tombstones included. A new incident URL gains its edges, and a tombstoned
// incident loses the edges into items that link the URL its tombstone
// carries. Only those fingerprints are re-read: an incident whose URL moved
// gains edges to the items linking the new URL, but an item that links only
// the old URL keeps its edge until its own work item write re-projects it.
// Each item's full TRACKED_BY set is rebuilt from the active incidents, under
// the item's own work-item scope and the stored row's fence.
func (p *Projector) ReconcileIncidentTracking(ctx context.Context, scopeID, generationID string, records []facts.Envelope) error {
	if p == nil || p.Rows == nil || p.Incidents == nil || p.Writer == nil {
		return errProjectorIncomplete
	}
	start := p.now()
	var fingerprints []string
	undecodable := 0
	for _, env := range records {
		if env.FactKind != factsincident.IncidentRecordFactKind {
			continue
		}
		record, err := schemadecode.DecodeIncidentRecord(env)
		if err != nil {
			// The routing handler quarantines its own malformed facts.
			undecodable++
			continue
		}
		url := strings.TrimSpace(deref(record.SanitizedHTMLURL))
		if url == "" {
			url = strings.TrimSpace(deref(record.SourceURL))
		}
		if fp := IncidentFingerprint(url); fp != "" {
			fingerprints = append(fingerprints, fp)
		}
	}
	built := BuildStats{UndecodableSkipped: undecodable}
	if len(fingerprints) == 0 {
		p.record(ctx, FamilyIncidentTracking, scopeID, generationID, 0, 0, built, WriteStats{}, trackingOutcome{}, start)
		return nil
	}
	rows, err := p.Rows.ListByLinkFingerprints(ctx, fingerprints)
	if err != nil {
		return fmt.Errorf("read work items by incident fingerprint: %w", err)
	}
	if len(rows) == 0 {
		p.record(ctx, FamilyIncidentTracking, scopeID, generationID, 0, 0, built, WriteStats{}, trackingOutcome{}, start)
		return nil
	}
	// The stored row's own fence is the claim fence: no generation default.
	_, err = p.trackIncidents(ctx, scopeID, generationID, rows, "", built, start)
	return err
}

// incidentIndex loads the active incidents only when a row carries a link
// fingerprint, so a work item generation without links reads no incident.
func (p *Projector) incidentIndex(ctx context.Context, rows []pgworkitem.CurrentItem) (IncidentIndex, error) {
	for _, row := range rows {
		for _, link := range row.ExternalLinks {
			if strings.TrimSpace(link.URLFingerprint) == "" {
				continue
			}
			incidents, err := p.Incidents.ListActiveIncidentURLs(ctx)
			if err != nil {
				return nil, fmt.Errorf("list active incident urls: %w", err)
			}
			return BuildIncidentIndex(incidents), nil
		}
	}
	return IncidentIndex{}, nil
}

func (p *Projector) now() time.Time {
	if p.Clock != nil {
		return p.Clock.Now()
	}
	return clock.System().Now()
}

func (p *Projector) record(ctx context.Context, family, scopeID, generationID string, nodes, deletions int, built BuildStats, written WriteStats, tracking trackingOutcome, start time.Time) {
	inst := p.Instruments
	inst.RecordGraphBridgeWrites(ctx, family, telemetry.SupplyChainGraphOutcomeEdgesDesired, int64(built.Edges))
	inst.RecordGraphBridgeWrites(ctx, family, telemetry.SupplyChainGraphOutcomeAmbiguousSkipped, int64(built.AmbiguousSkipped))
	inst.RecordGraphBridgeWrites(ctx, family, telemetry.SupplyChainGraphOutcomeUnresolvedSkipped, int64(built.UnmappedSkipped))
	inst.RecordGraphBridgeWrites(ctx, family, telemetry.SupplyChainGraphOutcomeUndecodableSkipped, int64(built.UndecodableSkipped))
	inst.RecordGraphBridgeWrites(ctx, family, telemetry.SupplyChainGraphOutcomeNodesCreated, int64(written.NodesCreated))
	inst.RecordGraphBridgeWrites(ctx, family, telemetry.SupplyChainGraphOutcomeNodesDeleted, int64(written.NodesDeleted))
	inst.RecordGraphBridgeWrites(ctx, family, telemetry.SupplyChainGraphOutcomeEdgesCreated, int64(written.EdgesCreated))
	inst.RecordGraphBridgeWrites(ctx, family, telemetry.SupplyChainGraphOutcomeEdgesDeleted, int64(written.EdgesDeleted))
	inst.RecordGraphBridgeWrites(ctx, family, telemetry.SupplyChainGraphOutcomeFenceRejected, int64(written.FenceRejected+tracking.NotClaimed))
	inst.RecordGraphBridgeWrites(ctx, family, trackingClaimSupersededOutcome, int64(tracking.ClaimSuperseded))
	reason, level := "none", slog.LevelInfo
	switch {
	case written.FenceRejected > 0 || tracking.NotClaimed > 0:
		reason, level = "stale_fence", slog.LevelWarn
	case tracking.ClaimSuperseded > 0:
		reason = "claim_superseded"
	}
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.Int("work_item_graph.fence_rejected", written.FenceRejected),
		attribute.Int("work_item_graph.ambiguous_skipped", built.AmbiguousSkipped),
		attribute.Int("work_item_graph.tracking_not_claimed", tracking.NotClaimed),
		attribute.Int("work_item_graph.tracking_claim_superseded", tracking.ClaimSuperseded),
	)
	slog.Log(ctx, level, "work item graph projection completed",
		log.ScopeID(scopeID),
		log.GenerationID(generationID),
		slog.String("family", family),
		slog.Int("node_count", nodes),
		slog.Int("deletion_count", deletions),
		slog.Int("edges_desired", built.Edges),
		slog.Int("ambiguous_skipped", built.AmbiguousSkipped),
		slog.Int("unresolved_skipped", built.UnmappedSkipped),
		slog.Int("undecodable_skipped", built.UndecodableSkipped),
		slog.Int("nodes_created", written.NodesCreated),
		slog.Int("nodes_deleted", written.NodesDeleted),
		slog.Int("edges_created", written.EdgesCreated),
		slog.Int("edges_deleted", written.EdgesDeleted),
		slog.Int("fence_rejected", written.FenceRejected),
		slog.Int("tracking_not_claimed", tracking.NotClaimed),
		slog.Int("tracking_claim_superseded", tracking.ClaimSuperseded),
		slog.String("fence_rejection_reason", reason),
		slog.Float64("duration_seconds", p.now().Sub(start).Seconds()),
	)
}

func sum(a, b WriteStats) WriteStats {
	return WriteStats{
		NodesCreated: a.NodesCreated + b.NodesCreated, NodesDeleted: a.NodesDeleted + b.NodesDeleted,
		EdgesCreated: a.EdgesCreated + b.EdgesCreated, EdgesDeleted: a.EdgesDeleted + b.EdgesDeleted,
		PropertiesSet: a.PropertiesSet + b.PropertiesSet, FenceRejected: a.FenceRejected + b.FenceRejected,
		TrackingReleased: a.TrackingReleased + b.TrackingReleased,
	}
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
