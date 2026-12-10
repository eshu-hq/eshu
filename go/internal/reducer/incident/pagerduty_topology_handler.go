// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
)

// PagerDutyTopologyWriter persists one generation of #12236 PagerDuty
// topology nodes and bridges. The production IncidentRoutingEvidenceWriter
// implements it, so the routing handler type-asserts its existing Writer
// and production wiring needs no new constructor.
type PagerDutyTopologyWriter interface {
	WritePagerDutyTopology(ctx context.Context, nodes, edges []map[string]any, scopeID, generationID, evidenceSource string, complete bool) error
}

// projectPagerDutyTopology extracts and writes the topology batch for one
// incident-routing generation. A delta generation upserts what is present
// and retracts nothing stale, mirroring the read-model completeness rule.
func projectPagerDutyTopology(
	ctx context.Context,
	writer PagerDutyTopologyWriter,
	scopeID, generationID string,
	inputs []IncidentRoutingEvidenceInput,
	rawFacts []facts.Envelope,
) ([]factdecode.QuarantinedFact, error) {
	nodes, edges, tally, quarantined, err := ExtractPagerDutyTopologyRows(inputs, rawFacts)
	if err != nil {
		return nil, fmt.Errorf("extract pagerduty topology rows: %w", err)
	}
	complete := !incidentDeltaGeneration(rawFacts)
	if err := writer.WritePagerDutyTopology(ctx, nodes, edges, scopeID, generationID, topologyEvidenceSourcePagerDty, complete); err != nil {
		return quarantined, fmt.Errorf("write pagerduty topology: %w", err)
	}
	slog.InfoContext(ctx, "pagerduty topology materialization completed",
		"scope_id", scopeID,
		"generation_id", generationID,
		"node_count", len(nodes),
		"edge_count", len(edges),
		"nodes_by_label", tally.nodes,
		"edges_by_type", tally.edges,
		"ambiguous_dropped", tally.ambiguous,
		"skipped", tally.skipped,
		"complete_generation", complete,
	)
	return quarantined, nil
}
