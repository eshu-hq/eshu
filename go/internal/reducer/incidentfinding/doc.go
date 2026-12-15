// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package incidentfinding owns the
// (:Incident)-[:TRIGGERED_BY_FINDING]->(:CloudSecurityFinding) bridge
// (#12857): the deterministic matcher, the extracted-key side-table
// contract, and the two-caller projector.
//
// The incident owns the edge because the matching evidence lives on the
// incident side: an incident alert's alert_key and summary and the incident
// title. Matching is exact-first. An exact finding_arn or finding_id named
// in those fields links at "exact" confidence. Otherwise the bounded
// derived tier links only when exactly one finding shares the incident's
// AWS account and finding type within ±15 minutes of the incident time;
// more than one candidate writes zero edges and counts ambiguous_skipped.
// Sample findings link like any other candidate. Neither anchor is ever
// created here.
//
// Both arrival orders converge. The incident routing handler calls
// [Projector.ReconcileIncidents] after its graph phase, which also replaces
// the scope generation's rows in the Postgres finding-key side table. The
// cloud security finding materialization calls
// [Projector.ReconcileFindings] after its node write, which reads candidate
// incidents back from that table. Both callers write each incident's full
// edge set, empty included, under the TRACKED_BY claim/fence protocol (see
// [Writer]), so stale edges retract on replay and concurrent callers cannot
// lose or resurrect an edge. Edge properties carry no wall-clock timestamp,
// so replays are idempotent. Outcomes land on
// eshu_dp_graph_bridge_writes_total{family="incident_security_finding"}.
package incidentfinding
