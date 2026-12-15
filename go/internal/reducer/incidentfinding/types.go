// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"context"
	"time"
)

// Family is the eshu_dp_graph_bridge_writes_total family label for this
// bridge (#12857).
const Family = "incident_security_finding"

// EvidenceSource is the evidence_source stamped on every
// TRIGGERED_BY_FINDING edge. Retraction keys on (scope_id, evidence_source).
const EvidenceSource = "reducer/incident-security-finding"

// DerivedWindow is the bounded ±window of the derived tier: the incident
// time must fall within this distance of the finding's seen window.
const DerivedWindow = 15 * time.Minute

// Resolution methods stamped on the edge. The set is closed.
const (
	// ResolutionFindingIDExact: the incident named the exact finding_id.
	ResolutionFindingIDExact = "finding_id_exact"
	// ResolutionFindingARNExact: the incident named the exact finding_arn.
	ResolutionFindingARNExact = "finding_arn_exact"
	// ResolutionAccountTypeTimeWindow: the sole same-account, same-type
	// finding inside the bounded time window.
	ResolutionAccountTypeTimeWindow = "account_type_time_window"
)

// Source confidences stamped on the edge, following the DERIVED_OWNED_BY
// convention. The set is closed.
const (
	// ConfidenceExact: an exact key proved the link.
	ConfidenceExact = "exact"
	// ConfidenceDerived: the bounded account/type/time derivation proved it.
	ConfidenceDerived = "derived"
)

// Matched fields: which incident field carried the proof. The set is closed.
const (
	// MatchedFieldAlertKey: incident alert alert_key.
	MatchedFieldAlertKey = "alert_key"
	// MatchedFieldSummary: incident alert summary.
	MatchedFieldSummary = "summary"
	// MatchedFieldTitle: incident title.
	MatchedFieldTitle = "title"
)

// IncidentEvidence is the incident-side proof for one committed Incident:
// only the fields the matcher may read (alert_key, summary, title). No alert
// custom-details body is collected today, so the exact tier reads these only.
type IncidentEvidence struct {
	IncidentUID  string
	ScopeID      string
	GenerationID string
	Title        string
	AlertKey     string
	Summary      string
	CreatedAt    time.Time
}

// FindingCandidate is one committed :CloudSecurityFinding the matcher may
// link to. Sample findings stay candidates: operators want to see why a
// sample batch paged.
type FindingCandidate struct {
	FindingUID  string
	FindingID   string
	FindingARN  string
	AccountID   string
	FindingType string
	ScopeID     string
	FirstSeenAt time.Time
	LastSeenAt  time.Time
	IsSample    bool
}

// Edge is one desired TRIGGERED_BY_FINDING relationship
// relationship with its full property set. There is deliberately no matched_at:
// a wall-clock value would churn the MERGE on replay.
type Edge struct {
	IncidentUID      string
	FindingUID       string
	ResolutionMethod string
	SourceConfidence string
	MatchedKey       string
	MatchedField     string
	// ScopeID is the incident's PagerDuty scope, which owns the edge.
	ScopeID string
	// FindingScopeID is the finding's scope, recorded for provenance.
	FindingScopeID string
	GenerationID   string
}

// IncidentSet is the full desired TRIGGERED_BY_FINDING set for one Incident.
// Both callers write the full set, empty included, so stale edges retract.
type IncidentSet struct {
	IncidentUID  string
	ScopeID      string
	GenerationID string
	Edges        []Edge
}

// KeyRow is one side-table row: an extracted finding key of one incident,
// with the incident evidence the finding-side caller re-matches from.
type KeyRow struct {
	FindingKey string
	Incident   IncidentEvidence
}

// KeyStore is the Postgres side table of extracted incident finding keys,
// indexed on finding_key. The incident caller replaces one scope
// generation's rows; the finding caller reads incidents by finding key.
type KeyStore interface {
	ReplaceIncidentKeys(ctx context.Context, scopeID, generationID string, rows []KeyRow) error
	IncidentsForFindingKeys(ctx context.Context, keys []string) ([]IncidentEvidence, error)
}

// GraphQueryRunner executes one read-only Cypher statement and returns its rows.
type GraphQueryRunner interface {
	Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
}

// FindingIndex returns the committed finding candidates for one incident:
// exact-key hits plus the bounded derived pool (same account and type near
// the incident time). Implementations must stay anchor-indexed and bounded.
type FindingIndex interface {
	CandidatesForIncident(ctx context.Context, inc IncidentEvidence, keys []string) ([]FindingCandidate, error)
}

// ClaimResult reports how many Incident rows a claim took.
type ClaimResult struct {
	Claimed int
	Counted bool
}

// WriteStats reports what one claimed write changed.
type WriteStats struct {
	EdgesCreated int
	EdgesDeleted int
	// Released counts rows that still held the claim at release; the gap to
	// Claimed is the fence_rejected signal.
	Released int
	Counted  bool
}

// Writer persists TRIGGERED_BY_FINDING under the TRACKED_BY claim/fence
// protocol: claim the Incident, then write its full set under the claim,
// then release. It MATCHes both anchors and never creates either one.
type Writer interface {
	ClaimIncidentFinding(ctx context.Context, sets []IncidentSet, claim string) (ClaimResult, error)
	WriteIncidentFinding(ctx context.Context, sets []IncidentSet, claim string) (WriteStats, error)
	ReleaseIncidentFinding(ctx context.Context, sets []IncidentSet, claim string) error
}
