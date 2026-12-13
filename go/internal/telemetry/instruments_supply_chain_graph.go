// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/metric"
)

// Supply-chain graph write outcomes (#12258), recorded on the outcome
// dimension of eshu_dp_supply_chain_graph_writes_total. The value set is
// closed; the family dimension is the closed graph family set
// (sbom_attestation_graph, cicd_graph, security_alert_graph,
// advisory_group_impact).
const (
	// SupplyChainGraphOutcomeEdgesDesired counts edges the builder decided
	// from exact evidence, before any write.
	SupplyChainGraphOutcomeEdgesDesired = "edges_desired"
	// SupplyChainGraphOutcomeAmbiguousSkipped counts edges withheld because
	// the evidence disagreed (two digests, repositories, environments, or
	// advisory sets for one node).
	SupplyChainGraphOutcomeAmbiguousSkipped = "ambiguous_skipped"
	// SupplyChainGraphOutcomeUndecodableSkipped counts own facts that failed
	// decode; the hosting handler's read-model projector quarantines them.
	SupplyChainGraphOutcomeUndecodableSkipped = "undecodable_skipped"
	// SupplyChainGraphOutcomeNodesCreated counts nodes the write created.
	SupplyChainGraphOutcomeNodesCreated = "nodes_created"
	// SupplyChainGraphOutcomeNodesDeleted counts nodes tombstones deleted.
	SupplyChainGraphOutcomeNodesDeleted = "nodes_deleted"
	// SupplyChainGraphOutcomeEdgesCreated counts edges the write created. A
	// desired edge whose anchor node is absent creates nothing.
	SupplyChainGraphOutcomeEdgesCreated = "edges_created"
	// SupplyChainGraphOutcomeEdgesDeleted counts stale edges retracted.
	SupplyChainGraphOutcomeEdgesDeleted = "edges_deleted"
	// SupplyChainGraphOutcomeFailed counts writes that returned an error.
	SupplyChainGraphOutcomeFailed = "failed"
)

// SupplyChainGraphOutcomes returns the closed outcome set in documented
// order.
func SupplyChainGraphOutcomes() []string {
	return []string{
		SupplyChainGraphOutcomeEdgesDesired, SupplyChainGraphOutcomeAmbiguousSkipped,
		SupplyChainGraphOutcomeUndecodableSkipped, SupplyChainGraphOutcomeNodesCreated,
		SupplyChainGraphOutcomeNodesDeleted, SupplyChainGraphOutcomeEdgesCreated,
		SupplyChainGraphOutcomeEdgesDeleted, SupplyChainGraphOutcomeFailed,
	}
}

// registerSupplyChainGraphInstruments registers the #12258 graph write
// counter on inst, labeled only by the closed family and outcome sets.
func registerSupplyChainGraphInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainGraphWrites, err = meter.Int64Counter(
		"eshu_dp_supply_chain_graph_writes_total",
		metric.WithDescription("Supply-chain graph projection outcomes by family (sbom_attestation_graph, cicd_graph, security_alert_graph, advisory_group_impact) and outcome (edges_desired, ambiguous_skipped, undecodable_skipped, nodes_created, nodes_deleted, edges_created, edges_deleted, failed) (#12258)"),
	); err != nil {
		return fmt.Errorf("register SupplyChainGraphWrites counter: %w", err)
	}
	return nil
}

// RecordSupplyChainGraphWrites adds count to SupplyChainGraphWrites for a
// closed family and outcome. A non-positive count records nothing.
func (i *Instruments) RecordSupplyChainGraphWrites(ctx context.Context, family, outcome string, count int64) {
	if i == nil || i.SupplyChainGraphWrites == nil || count <= 0 {
		return
	}
	i.SupplyChainGraphWrites.Add(ctx, count, metric.WithAttributes(AttrOwnershipFamily(family), AttrOutcome(outcome)))
}
