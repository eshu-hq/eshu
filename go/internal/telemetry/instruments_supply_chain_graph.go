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
	// SupplyChainGraphOutcomeUnresolvedSkipped counts decoded evidence that
	// names no exact anchor identity, so no edge is guessed: an SBOM
	// component with no package_id and no parseable purl, or a security
	// alert whose provider repository resolves to no canonical repository.
	// An ambiguous repository counts as ambiguous_skipped.
	SupplyChainGraphOutcomeUnresolvedSkipped = "unresolved_skipped"
	// SupplyChainGraphOutcomeNodesCreated counts nodes the write created.
	SupplyChainGraphOutcomeNodesCreated = "nodes_created"
	// SupplyChainGraphOutcomeNodesDeleted counts nodes tombstones deleted.
	SupplyChainGraphOutcomeNodesDeleted = "nodes_deleted"
	// SupplyChainGraphOutcomeEdgesCreated counts edges the write created. A
	// desired edge whose anchor node is absent creates nothing.
	SupplyChainGraphOutcomeEdgesCreated = "edges_created"
	// SupplyChainGraphOutcomeEdgesDeleted counts stale edges retracted.
	SupplyChainGraphOutcomeEdgesDeleted = "edges_deleted"
	// SupplyChainGraphOutcomeFenceRejected counts node updates and node
	// deletions the stored node's generation-aware fence outranked, so the
	// write left the node unchanged (#12769). A steady non-zero rate for a
	// family whose generations keep advancing means stale leases or late
	// retries are arriving; a frozen projection shows here, not as an error.
	SupplyChainGraphOutcomeFenceRejected = "fence_rejected"
	// SupplyChainGraphOutcomeFailed counts writes that returned an error.
	SupplyChainGraphOutcomeFailed = "failed"
	// GraphBridgeOutcomeExact counts incident-security-finding edges an
	// exact finding key proved (#12857), on the bridge counter.
	GraphBridgeOutcomeExact = "exact"
	// GraphBridgeOutcomeDerived counts incident-security-finding edges the
	// bounded account/type/time derivation proved (#12857).
	GraphBridgeOutcomeDerived = "derived"
	// GraphBridgeOutcomeUnlinked counts incidents no tier linked (#12857):
	// the honest negative, distinct from ambiguous_skipped.
	GraphBridgeOutcomeUnlinked = "unlinked"
)

// registerSupplyChainGraphInstruments registers the #12258 graph write
// counter and the #12263 graph bridge counter on inst, labeled only by the
// closed family and outcome sets.
func registerSupplyChainGraphInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainGraphWrites, err = meter.Int64Counter(
		"eshu_dp_supply_chain_graph_writes_total",
		metric.WithDescription("Supply-chain graph projection outcomes by family (sbom_attestation_graph, cicd_graph, security_alert_graph, advisory_group_impact) and outcome (edges_desired, ambiguous_skipped, undecodable_skipped, unresolved_skipped, nodes_created, nodes_deleted, edges_created, edges_deleted, fence_rejected, failed) (#12258, #12769)"),
	); err != nil {
		return fmt.Errorf("register SupplyChainGraphWrites counter: %w", err)
	}
	if inst.GraphBridgeWrites, err = meter.Int64Counter(
		"eshu_dp_graph_bridge_writes_total",
		metric.WithDescription("#12263/#12857 graph bridge projection outcomes by family (work_item_graph, incident_work_item_tracking, documentation_document_graph, incident_security_finding) and outcome (edges_desired, ambiguous_skipped, undecodable_skipped, unresolved_skipped, nodes_created, nodes_deleted, edges_created, edges_deleted, fence_rejected, failed, exact, derived, unlinked)"),
	); err != nil {
		return fmt.Errorf("register GraphBridgeWrites counter: %w", err)
	}
	if inst.ServiceStorySectionWithheld, err = meter.Int64Counter(
		"eshu_dp_service_story_section_withheld_total",
		metric.WithDescription("Bounded service-story sections withheld for scoped callers by family (cloud_resources, vault_access_paths) and reason (uncorrelated_cloud_resources_withheld_for_scoped_token, vault_access_paths_require_unscoped_or_scope_grant) (#12264)"),
	); err != nil {
		return fmt.Errorf("register ServiceStorySectionWithheld counter: %w", err)
	}
	return nil
}

// RecordServiceStorySectionWithheld increments ServiceStorySectionWithheld for
// a closed family (cloud_resources, vault_access_paths) and closed reason.
func (i *Instruments) RecordServiceStorySectionWithheld(ctx context.Context, section, reason string) {
	if i == nil || i.ServiceStorySectionWithheld == nil {
		return
	}
	i.ServiceStorySectionWithheld.Add(ctx, 1, metric.WithAttributes(
		AttrOwnershipFamily(section),
		AttrReason(reason),
	))
}

// RecordGraphBridgeWrites adds count to GraphBridgeWrites (#12263, #12857) for
// a closed family (work_item_graph, incident_work_item_tracking,
// documentation_document_graph, incident_security_finding) and a
// SupplyChainGraphOutcome* or GraphBridgeOutcome* outcome (including exact,
// derived, unlinked). A non-positive count records nothing.
func (i *Instruments) RecordGraphBridgeWrites(ctx context.Context, family, outcome string, count int64) {
	if i == nil || i.GraphBridgeWrites == nil || count <= 0 {
		return
	}
	i.GraphBridgeWrites.Add(ctx, count, metric.WithAttributes(AttrOwnershipFamily(family), AttrOutcome(outcome)))
}

// RecordSupplyChainGraphWrites adds count to SupplyChainGraphWrites for a
// closed family and outcome. A non-positive count records nothing.
func (i *Instruments) RecordSupplyChainGraphWrites(ctx context.Context, family, outcome string, count int64) {
	if i == nil || i.SupplyChainGraphWrites == nil || count <= 0 {
		return
	}
	i.SupplyChainGraphWrites.Add(ctx, count, metric.WithAttributes(AttrOwnershipFamily(family), AttrOutcome(outcome)))
}
