// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package incidentfinding persists the
// (:Incident)-[:TRIGGERED_BY_FINDING]->(:CloudSecurityFinding) bridge
// (#12857). [Writer] implements the bridge's Writer port and [Index] its
// FindingIndex port; see go/internal/reducer/incidentfinding for the
// matching contract.
//
// TRIGGERED_BY_FINDING is written under an optimistic per-node claim on the
// :Incident, mirroring the TRACKED_BY protocol: claim the incident under
// its exact (scope_id, generation_id) fence, then merge and retract its
// full edge set under the claim, then release. Both anchors are MATCHed by
// their uid constraints and never created. Edge identity is the endpoint
// pair plus (scope_id, evidence_source); no wall-clock property is
// written, so replays converge and a superseded write changes nothing.
package incidentfinding
