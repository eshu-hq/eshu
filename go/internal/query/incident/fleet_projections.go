// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"strings"
	"time"
)

// FleetPagerDutyServiceRow is the projected service response returned by
// GET /api/v0/incidents/services and FleetEnrichmentSection.
type FleetPagerDutyServiceRow struct {
	ServiceID            string    `json:"service_id"`
	ScopeID              string    `json:"scope_id"`
	EntityKind           string    `json:"entity_kind"`
	Provider             string    `json:"provider"`
	Name                 string    `json:"name"`
	Description          string    `json:"description,omitempty"`
	ServiceType          string    `json:"service_type,omitempty"`
	Status               string    `json:"status,omitempty"`
	AlertCreation        string    `json:"alert_creation,omitempty"`
	DeclaredMatchState   string    `json:"declared_match_state,omitempty"`
	EscalationPolicyID   string    `json:"escalation_policy_id,omitempty"`
	EscalationPolicyName string    `json:"escalation_policy_name,omitempty"`
	TeamIDs              []string  `json:"team_ids"`
	TeamNames            []string  `json:"team_names"`
	SanitizedHTMLURL     string    `json:"sanitized_html_url,omitempty"`
	ObservedAt           time.Time `json:"observed_at"`
}

// FleetEscalationPolicyRow is the projected escalation policy response returned
// by GET /api/v0/incidents/escalation-policies and FleetEnrichmentSection.
type FleetEscalationPolicyRow struct {
	EscalationPolicyID string    `json:"escalation_policy_id"`
	ScopeID            string    `json:"scope_id"`
	Provider           string    `json:"provider"`
	Name               string    `json:"name"`
	Description        string    `json:"description,omitempty"`
	NumLoops           *int      `json:"num_loops,omitempty"`
	ServiceIDs         []string  `json:"service_ids"`
	ServiceNames       []string  `json:"service_names"`
	TeamIDs            []string  `json:"team_ids"`
	TeamNames          []string  `json:"team_names"`
	SanitizedHTMLURL   string    `json:"sanitized_html_url,omitempty"`
	ObservedAt         time.Time `json:"observed_at"`
}

// FleetOnCallResponder is one sanitized active responder shift projected from a
// schedule's metadata_summary. Redaction by construction: only display names,
// user IDs, escalation metadata, and shift timestamps are projected — never
// phone numbers, SMS endpoints, or private email addresses.
type FleetOnCallResponder struct {
	UserID             string `json:"user_id,omitempty"`
	DisplayName        string `json:"display_name,omitempty"`
	EscalationLevel    *int   `json:"escalation_level,omitempty"`
	EscalationPolicyID string `json:"escalation_policy_id,omitempty"`
	Start              string `json:"start,omitempty"`
	End                string `json:"end,omitempty"`
}

// FleetOnCallScheduleRow is the sanitized on-call schedule projection returned
// by GET /api/v0/incidents/oncall and FleetEnrichmentSection.
type FleetOnCallScheduleRow struct {
	ScheduleID          string                 `json:"schedule_id"`
	ScopeID             string                 `json:"scope_id"`
	Provider            string                 `json:"provider"`
	Name                string                 `json:"name"`
	Description         string                 `json:"description,omitempty"`
	TimeZone            string                 `json:"time_zone,omitempty"`
	EscalationPolicyIDs []string               `json:"escalation_policy_ids"`
	CurrentOnCalls      []FleetOnCallResponder `json:"current_on_calls"`
	TeamIDs             []string               `json:"team_ids"`
	TeamNames           []string               `json:"team_names"`
	SanitizedHTMLURL    string                 `json:"sanitized_html_url,omitempty"`
	ObservedAt          time.Time              `json:"observed_at"`
}

// projectPagerDutyServiceRow projects one service/business_service row into its
// sanitized response shape.
func projectPagerDutyServiceRow(r FleetEntityRow) FleetPagerDutyServiceRow {
	serviceID := r.ServiceID
	if serviceID == "" {
		serviceID = r.EntityID
	}
	return FleetPagerDutyServiceRow{
		ServiceID:            serviceID,
		ScopeID:              r.ScopeID,
		EntityKind:           r.EntityKind,
		Provider:             r.Provider,
		Name:                 r.Name,
		Description:          r.Description,
		ServiceType:          r.ServiceType,
		Status:               metadataString(r.MetadataSummary, "status"),
		AlertCreation:        metadataString(r.MetadataSummary, "alert_creation"),
		DeclaredMatchState:   metadataString(r.MetadataSummary, "declared_match_state"),
		EscalationPolicyID:   r.EscalationPolicyID,
		EscalationPolicyName: r.EscalationPolicyName,
		TeamIDs:              nonNilFleetStrings(r.TeamIDs),
		TeamNames:            nonNilFleetStrings(r.TeamNames),
		SanitizedHTMLURL:     r.SanitizedHTMLURL,
		ObservedAt:           r.ObservedAt.UTC(),
	}
}

// projectEscalationPolicyRow projects one escalation_policy row into its
// sanitized response shape.
func projectEscalationPolicyRow(r FleetEntityRow) FleetEscalationPolicyRow {
	policyID := r.EscalationPolicyID
	if policyID == "" {
		policyID = r.EntityID
	}
	serviceIDs := metadataStringSlice(r.MetadataSummary, "service_ids")
	if len(serviceIDs) == 0 && r.ServiceID != "" {
		serviceIDs = []string{r.ServiceID}
	}
	serviceNames := metadataStringSlice(r.MetadataSummary, "service_names")
	if len(serviceNames) == 0 && r.ServiceName != "" {
		serviceNames = []string{r.ServiceName}
	}
	return FleetEscalationPolicyRow{
		EscalationPolicyID: policyID,
		ScopeID:            r.ScopeID,
		Provider:           r.Provider,
		Name:               r.Name,
		Description:        r.Description,
		NumLoops:           metadataIntPtr(r.MetadataSummary, "num_loops"),
		ServiceIDs:         serviceIDs,
		ServiceNames:       serviceNames,
		TeamIDs:            nonNilFleetStrings(r.TeamIDs),
		TeamNames:          nonNilFleetStrings(r.TeamNames),
		SanitizedHTMLURL:   r.SanitizedHTMLURL,
		ObservedAt:         r.ObservedAt.UTC(),
	}
}

// projectOnCallScheduleRow projects one schedule row into its sanitized
// response shape, extracting only allowlisted fields from metadata_summary.
func projectOnCallScheduleRow(r FleetEntityRow) FleetOnCallScheduleRow {
	policyIDs := metadataStringSlice(r.MetadataSummary, "escalation_policy_ids")
	if len(policyIDs) == 0 && r.EscalationPolicyID != "" {
		policyIDs = []string{r.EscalationPolicyID}
	}
	return FleetOnCallScheduleRow{
		ScheduleID:          r.EntityID,
		ScopeID:             r.ScopeID,
		Provider:            r.Provider,
		Name:                r.Name,
		Description:         r.Description,
		TimeZone:            metadataString(r.MetadataSummary, "time_zone"),
		EscalationPolicyIDs: policyIDs,
		CurrentOnCalls:      projectOnCallResponders(r.MetadataSummary),
		TeamIDs:             nonNilFleetStrings(r.TeamIDs),
		TeamNames:           nonNilFleetStrings(r.TeamNames),
		SanitizedHTMLURL:    r.SanitizedHTMLURL,
		ObservedAt:          r.ObservedAt.UTC(),
	}
}

// projectOnCallResponders extracts only allowlisted display/shift fields from
// metadata_summary["current_on_calls"], dropping any extraneous contact keys.
func projectOnCallResponders(summary map[string]any) []FleetOnCallResponder {
	raw, ok := summary["current_on_calls"]
	if !ok || raw == nil {
		return []FleetOnCallResponder{}
	}
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return []FleetOnCallResponder{}
	}
	out := make([]FleetOnCallResponder, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		entry := FleetOnCallResponder{
			UserID:             metadataString(m, "user_id"),
			DisplayName:        metadataString(m, "display_name"),
			EscalationLevel:    metadataIntPtr(m, "escalation_level"),
			EscalationPolicyID: metadataString(m, "escalation_policy_id"),
			Start:              metadataString(m, "start"),
			End:                metadataString(m, "end"),
		}
		if entry.UserID == "" && entry.DisplayName == "" && entry.EscalationLevel == nil && entry.EscalationPolicyID == "" && entry.Start == "" && entry.End == "" {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func metadataString(m map[string]any, key string) string {
	if len(m) == 0 {
		return ""
	}
	s, ok := m[key].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func metadataIntPtr(m map[string]any, key string) *int {
	if len(m) == 0 {
		return nil
	}
	switch v := m[key].(type) {
	case int:
		n := v
		return &n
	case int64:
		n := int(v)
		return &n
	case float64:
		n := int(v)
		return &n
	default:
		return nil
	}
}

func metadataStringSlice(m map[string]any, key string) []string {
	if len(m) == 0 {
		return []string{}
	}
	switch v := m[key].(type) {
	case []string:
		return cleanFleetIDs(v)
	case []any:
		raw := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				raw = append(raw, s)
			}
		}
		return cleanFleetIDs(raw)
	default:
		return []string{}
	}
}
