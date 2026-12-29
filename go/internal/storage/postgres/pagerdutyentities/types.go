// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerdutyentities

import "time"

// PruneStatus constants describe why a generation write pruned or skipped
// pruning absent rows.
const (
	PruneStatusApplied     = "applied"
	PruneStatusNotComplete = "not_complete"
	PruneStatusSuperseded  = "superseded"
	PruneStatusNoWatermark = "no_watermark"
	PruneStatusNotActive   = "not_active"
)

// PruneFenceSource constants record which fencing bound governed an applied
// prune.
const (
	PruneFenceSourceWrite         = "write"
	PruneFenceSourceCommitFence   = "commit_fence"
	PruneFenceSourceWatermarkOnly = "watermark_only"
)

// Entity is one allowlisted current-state row in pagerduty_entities_current.
type Entity struct {
	EntityKind string
	EntityID   string
	// GenerationID is the generation that produced this row's fact;
	// empty means the write's generation.
	GenerationID         string
	FencingToken         int64
	Provider             string
	Name                 string
	Description          string
	ServiceID            string
	ServiceName          string
	EscalationPolicyID   string
	EscalationPolicyName string
	VendorID             string
	VendorName           string
	ServiceType          string
	SupportingServiceID  string
	TeamIDs              []string
	TeamNames            []string
	SanitizedHTMLURL     string
	MetadataSummary      map[string]any
	ObservedAt           time.Time
}

// EntityDeletion removes one tombstoned PagerDuty entity under the fence.
type EntityDeletion struct {
	EntityKind string
	EntityID   string
	// GenerationID is the generation that produced this row's fact;
	// empty means the write's generation.
	GenerationID string
	FencingToken int64
	ObservedAt   time.Time
}

// TriggeringAlertSummary is one credential-redacted alert summary embedded in
// incidents_current.triggering_alerts.
type TriggeringAlertSummary struct {
	AlertID            string `json:"alert_id"`
	Status             string `json:"status,omitempty"`
	Severity           string `json:"severity,omitempty"`
	Summary            string `json:"summary,omitempty"`
	Source             string `json:"source,omitempty"`
	IntegrationName    string `json:"integration_name,omitempty"`
	RuleName           string `json:"rule_name,omitempty"`
	SanitizedSourceURL string `json:"sanitized_source_url,omitempty"`
	CreatedAt          string `json:"created_at,omitempty"`
}

// Incident is one allowlisted current-state row in incidents_current.
type Incident struct {
	Provider   string
	IncidentID string
	// GenerationID is the generation that produced this row's fact;
	// empty means the write's generation.
	GenerationID         string
	FencingToken         int64
	IncidentNumber       string
	Title                string
	Status               string
	Severity             string
	Urgency              string
	ServiceID            string
	ServiceName          string
	EscalationPolicyID   string
	EscalationPolicyName string
	TeamIDs              []string
	TeamNames            []string
	AlertCount           int32
	TriggeredByRule      string
	SanitizedHTMLURL     string
	TriggeringAlerts     []TriggeringAlertSummary
	MetadataSummary      map[string]any
	CreatedAt            *time.Time
	IncidentUpdatedAt    *time.Time
	ResolvedAt           *time.Time
	ObservedAt           time.Time
}

// IncidentDeletion removes one tombstoned incident under the fence.
type IncidentDeletion struct {
	Provider   string
	IncidentID string
	// GenerationID is the generation that produced this row's fact;
	// empty means the write's generation.
	GenerationID string
	FencingToken int64
	ObservedAt   time.Time
}

// GenerationWrite describes one committed scope generation to apply atomically
// across pagerduty_entities_current and incidents_current.
type GenerationWrite struct {
	ScopeID           string
	GenerationID      string
	Entities          []Entity
	EntityDeletions   []EntityDeletion
	Incidents         []Incident
	IncidentDeletions []IncidentDeletion
	Complete          bool
	FencingToken      int64
	HasFencingToken   bool
	PruneWatermark    time.Time
}

// WriteResult summarizes rows affected across both tables.
type WriteResult struct {
	EntitiesUpserted      int64
	EntitiesStaleSkipped  int64
	EntitiesDeleted       int64
	EntitiesPruned        int64
	IncidentsUpserted     int64
	IncidentsStaleSkipped int64
	IncidentsDeleted      int64
	IncidentsPruned       int64
	Superseded            bool
	PruneStatus           string
	PruneFenceSource      string
}

// ScopeProbe is the #12436 zero-refresh probe answer for one scope
// generation.
type ScopeProbe struct {
	// HasRows reports whether the scope owns any pagerduty_entities_current or incidents_current row.
	HasRows bool
	// ActiveGenerationID is ingestion_scopes.active_generation_id for the
	// scope; empty when the column is NULL or the scope row is absent.
	ActiveGenerationID string
	// Superseded is true when ActiveGenerationID is set and differs from the
	// probed generation: the same rule ReplaceScopeGeneration applies, so a
	// superseded zero-refresh intent touches neither the graph nor the read
	// model.
	Superseded bool
}
