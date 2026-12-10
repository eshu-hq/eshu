// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// ObservabilityTopologyWriter persists one generation of #12236
// observability topology nodes and exact cross-domain bridges.
// Implementations MUST be idempotent under retry (MERGE on stable identity),
// MUST NOT fabricate foreign endpoint nodes, and MUST scope every retract
// to the given evidence source. complete is true only for a complete
// (non-delta) generation and gates stale-edge and stale-node retraction.
type ObservabilityTopologyWriter interface {
	WriteObservabilityTopology(ctx context.Context, nodes, edges []map[string]any, scopeID, generationID, evidenceSource string, complete bool) error
}

// projectObservabilityTopology extracts and writes the topology batch for
// one scope generation. It is shared by the correlation handler (the
// primary path: its intent already triggers on observability.* facts and
// carries no canonical-nodes claim gate) and the materialization handler
// (which type-asserts its edge writer, so mixed AWS+observability scopes
// converge on the same idempotent batch). A delta generation upserts what
// is present and retracts nothing stale, mirroring the #12235 read-model
// completeness rule.
func projectObservabilityTopology(
	ctx context.Context,
	writer ObservabilityTopologyWriter,
	scopeID, generationID string,
	envelopes []facts.Envelope,
) (int, int, []factdecode.QuarantinedFact, error) {
	nodes, edges, tally, quarantined, err := ExtractObservabilityTopologyRows(envelopes)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("extract observability topology rows: %w", err)
	}
	complete := !observabilityDeltaGeneration(envelopes)
	if err := writer.WriteObservabilityTopology(ctx, nodes, edges, scopeID, generationID, topologyEvidenceSourceObs, complete); err != nil {
		return 0, 0, quarantined, fmt.Errorf("write observability topology: %w", err)
	}
	slog.InfoContext(ctx, "observability topology materialization completed",
		log.ScopeID(scopeID),
		log.GenerationID(generationID),
		slog.Int("node_count", len(nodes)),
		slog.Int("edge_count", len(edges)),
		slog.String("nodes_by_label", formatCoverageTally(tally.nodes)),
		slog.String("edges_by_type", formatCoverageTally(tally.edges)),
		slog.Int("ambiguous_dropped", tally.ambiguous),
		slog.Int("skipped", tally.skipped),
		slog.Bool("complete_generation", complete),
	)
	return len(nodes), len(edges), quarantined, nil
}
