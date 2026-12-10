// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
)

// Fleet incident and PagerDuty read-model capabilities (#12237).
const (
	// CapabilityListIncidents is served by GET /api/v0/incidents.
	CapabilityListIncidents = "incident.list"
	// CapabilityListPagerDutyServices is served by GET /api/v0/incidents/services.
	CapabilityListPagerDutyServices = "incident.pagerduty.services.list"
	// CapabilityListEscalationPolicies is served by GET /api/v0/incidents/escalation-policies.
	CapabilityListEscalationPolicies = "incident.pagerduty.escalation_policies.list"
	// CapabilityGetOnCallSchedule is served by GET /api/v0/incidents/oncall.
	CapabilityGetOnCallSchedule = "incident.pagerduty.oncall.read"
)

// Fleet query bounds and validation limits.
const (
	// FleetDefaultLimit is the default page size for fleet incident and
	// PagerDuty entity browse endpoints.
	FleetDefaultLimit = 50
	// FleetMaxLimit is the maximum page size accepted by fleet browse endpoints.
	FleetMaxLimit = 200
	// fleetQueryMinRunes is the shortest q substring that selectively uses the
	// pg_trgm GIN indexes on incidents_current.title and pagerduty_entities_current.name.
	fleetQueryMinRunes = 3
	// fleetFilterMaxBytes bounds any single caller-supplied filter value.
	fleetFilterMaxBytes = 512
	// FleetBindingMaxEntities bounds graph-resolved PagerDuty entities per
	// enrichment call before flagging BindingTruncated.
	FleetBindingMaxEntities = 200
	// FleetEnrichmentMaxItems bounds each list inside FleetEnrichmentSection.
	FleetEnrichmentMaxItems = 25
)

// Allowlisted entity_kind values in pagerduty_entities_current queried by the
// fleet PagerDuty endpoints.
const (
	FleetEntityKindService          = "service"
	FleetEntityKindBusinessService  = "business_service"
	FleetEntityKindEscalationPolicy = "escalation_policy"
	FleetEntityKindSchedule         = "schedule"
)

var (
	errInvalidFleetFilter     = errors.New("invalid incident fleet filter")
	errFleetStoreUnconfigured = errors.New("incident fleet database is required")
)

// FleetCapabilitySupport returns the capability contract shared by the four
// fleet incident and PagerDuty read-model routes: unavailable on
// local_lightweight, and exact truth on profiles with the Postgres read models.
func FleetCapabilitySupport() querycontract.CapabilitySupport {
	localAuthoritativeMax := querycontract.TruthLevelExact
	localFullStackMax := querycontract.TruthLevelExact
	productionMax := querycontract.TruthLevelExact
	return querycontract.CapabilitySupport{
		LocalLightweightMax:   nil,
		LocalAuthoritativeMax: &localAuthoritativeMax,
		LocalFullStackMax:     &localFullStackMax,
		ProductionMax:         &productionMax,
		RequiredProfile:       querycontract.ProfileLocalAuthoritative,
	}
}

// FleetStore reads the indexed current-state read models (incidents_current and
// pagerduty_entities_current) for fleet browse routes and cross-domain
// enrichment. It never writes.
type FleetStore interface {
	ListIncidents(context.Context, FleetIncidentFilter) ([]FleetIncidentRow, error)
	ListPagerDutyEntities(context.Context, FleetEntityFilter) ([]FleetEntityRow, error)
}

// FleetGrant carries the fail-closed scope grant for fleet incident and
// PagerDuty reads. Rows are visible when AllScopes is true, or when scope_id is
// in AllowedRepositoryIDs or AllowedScopeIDs.
type FleetGrant struct {
	AllScopes            bool
	AllowedRepositoryIDs []string
	AllowedScopeIDs      []string
}

// FleetGrantFromAccess maps the caller's repository access filter onto a
// fail-closed FleetGrant. An empty filter maps to an empty grant.
func FleetGrantFromAccess(access querycontract.RepositoryAccessFilter) FleetGrant {
	if access.Empty() {
		return FleetGrant{}
	}
	return FleetGrant{
		AllScopes:            !access.Scoped(),
		AllowedRepositoryIDs: access.GrantedRepositoryIDs(),
		AllowedScopeIDs:      access.GrantedScopeIDs(),
	}
}

// empty reports a scoped caller with no grants; such a read returns an empty
// result without querying Postgres or Neo4j.
func (g FleetGrant) empty() bool {
	return !g.AllScopes && len(g.AllowedRepositoryIDs) == 0 && len(g.AllowedScopeIDs) == 0
}

// allowsID reports whether id is in the grant union; an all-scopes grant allows
// every non-empty id.
func (g FleetGrant) allowsID(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	if g.AllScopes {
		return true
	}
	for _, ids := range [][]string{g.AllowedRepositoryIDs, g.AllowedScopeIDs} {
		for _, granted := range ids {
			if strings.TrimSpace(granted) == id {
				return true
			}
		}
	}
	return false
}

// graphParams merges the grant parameters into params for Cypher execution.
// List parameters are never nil because `x IN null` evaluates to null in Cypher.
func (g FleetGrant) graphParams(params map[string]any) map[string]any {
	scopes := cleanFleetIDs(g.AllowedScopeIDs)
	repos := cleanFleetIDs(g.AllowedRepositoryIDs)
	union := cleanFleetIDs(append(append([]string{}, scopes...), repos...))
	params["all_scopes"] = g.AllScopes
	params["allowed_scope_ids"] = scopes
	params["allowed_repository_ids"] = repos
	params["grant_ids"] = union
	return params
}

// FleetIncidentMatch holds the caller-supplied filters for GET /api/v0/incidents
// and enricher incident lookups.
type FleetIncidentMatch struct {
	Query               string
	Provider            string
	Status              string
	Severity            string
	Urgency             string
	ServiceID           string
	ServiceIDs          []string
	ServiceName         string
	EscalationPolicyID  string
	EscalationPolicyIDs []string
	TeamID              string
	ScopeID             string
	Since               *time.Time
	Until               *time.Time
}

// FleetIncidentKeyset is the deterministic keyset position for incidents_current
// ordered by (created_at DESC NULLS LAST, incident_id ASC, provider ASC, scope_id ASC).
type FleetIncidentKeyset struct {
	CreatedAt  *time.Time
	IncidentID string
	Provider   string
	ScopeID    string
}

// FleetIncidentFilter bounds one incidents_current list query.
type FleetIncidentFilter struct {
	Match FleetIncidentMatch
	Grant FleetGrant
	After *FleetIncidentKeyset
	Limit int
}

// FleetIncidentRow is one current-state incident row from incidents_current.
type FleetIncidentRow struct {
	ScopeID              string                                     `json:"scope_id"`
	Provider             string                                     `json:"provider"`
	IncidentID           string                                     `json:"incident_id"`
	IncidentNumber       string                                     `json:"incident_number,omitempty"`
	Title                string                                     `json:"title"`
	Status               string                                     `json:"status"`
	Severity             string                                     `json:"severity,omitempty"`
	Urgency              string                                     `json:"urgency,omitempty"`
	ServiceID            string                                     `json:"service_id,omitempty"`
	ServiceName          string                                     `json:"service_name,omitempty"`
	EscalationPolicyID   string                                     `json:"escalation_policy_id,omitempty"`
	EscalationPolicyName string                                     `json:"escalation_policy_name,omitempty"`
	TeamIDs              []string                                   `json:"team_ids"`
	TeamNames            []string                                   `json:"team_names"`
	AlertCount           int32                                      `json:"alert_count"`
	TriggeredByRule      string                                     `json:"triggered_by_rule,omitempty"`
	SanitizedHTMLURL     string                                     `json:"sanitized_html_url,omitempty"`
	TriggeringAlerts     []pagerdutyentities.TriggeringAlertSummary `json:"triggering_alerts"`
	CreatedAt            *time.Time                                 `json:"created_at,omitempty"`
	IncidentUpdatedAt    *time.Time                                 `json:"incident_updated_at,omitempty"`
	ResolvedAt           *time.Time                                 `json:"resolved_at,omitempty"`
	ObservedAt           time.Time                                  `json:"observed_at"`
}

func (r FleetIncidentRow) keyset() FleetIncidentKeyset {
	var createdAt *time.Time
	if r.CreatedAt != nil {
		utc := r.CreatedAt.UTC()
		createdAt = &utc
	}
	return FleetIncidentKeyset{
		CreatedAt:  createdAt,
		IncidentID: r.IncidentID,
		Provider:   r.Provider,
		ScopeID:    r.ScopeID,
	}
}

// FleetEntityMatch holds the caller-supplied filters for pagerduty_entities_current.
type FleetEntityMatch struct {
	EntityKinds         []string
	Query               string
	EntityID            string
	EntityIDs           []string
	ServiceID           string
	ServiceIDs          []string
	EscalationPolicyID  string
	EscalationPolicyIDs []string
	TeamID              string
	ServiceType         string
	ScopeID             string
}

// FleetEntityKeyset is the browse-index keyset position for
// pagerduty_entities_current ordered by (entity_kind, name, entity_id, scope_id).
type FleetEntityKeyset struct {
	EntityKind string
	Name       string
	EntityID   string
	ScopeID    string
}

// FleetEntityFilter bounds one pagerduty_entities_current list query.
type FleetEntityFilter struct {
	Match FleetEntityMatch
	Grant FleetGrant
	After *FleetEntityKeyset
	Limit int
}

// FleetEntityRow is one current-state row scanned from pagerduty_entities_current.
type FleetEntityRow struct {
	ScopeID              string         `json:"scope_id"`
	EntityKind           string         `json:"entity_kind"`
	EntityID             string         `json:"entity_id"`
	Provider             string         `json:"provider"`
	Name                 string         `json:"name"`
	Description          string         `json:"description,omitempty"`
	ServiceID            string         `json:"service_id,omitempty"`
	ServiceName          string         `json:"service_name,omitempty"`
	EscalationPolicyID   string         `json:"escalation_policy_id,omitempty"`
	EscalationPolicyName string         `json:"escalation_policy_name,omitempty"`
	VendorID             string         `json:"vendor_id,omitempty"`
	VendorName           string         `json:"vendor_name,omitempty"`
	ServiceType          string         `json:"service_type,omitempty"`
	SupportingServiceID  string         `json:"supporting_service_id,omitempty"`
	TeamIDs              []string       `json:"team_ids"`
	TeamNames            []string       `json:"team_names"`
	SanitizedHTMLURL     string         `json:"sanitized_html_url,omitempty"`
	MetadataSummary      map[string]any `json:"metadata_summary,omitempty"`
	ObservedAt           time.Time      `json:"observed_at"`
}

func (r FleetEntityRow) keyset() FleetEntityKeyset {
	return FleetEntityKeyset{
		EntityKind: r.EntityKind,
		Name:       r.Name,
		EntityID:   r.EntityID,
		ScopeID:    r.ScopeID,
	}
}

func (m FleetIncidentMatch) validate() error {
	for name, value := range map[string]string{
		"q":                    m.Query,
		"provider":             m.Provider,
		"status":               m.Status,
		"severity":             m.Severity,
		"urgency":              m.Urgency,
		"service_id":           m.ServiceID,
		"service_name":         m.ServiceName,
		"escalation_policy_id": m.EscalationPolicyID,
		"team_id":              m.TeamID,
		"scope_id":             m.ScopeID,
	} {
		if len(value) > fleetFilterMaxBytes {
			return fmt.Errorf("%w: %s exceeds %d bytes", errInvalidFleetFilter, name, fleetFilterMaxBytes)
		}
	}
	if err := validateFleetQueryString(m.Query); err != nil {
		return err
	}
	if m.Since != nil && m.Until != nil && m.Since.After(*m.Until) {
		return fmt.Errorf("%w: since must not be after until", errInvalidFleetFilter)
	}
	return nil
}

func (m FleetEntityMatch) validate() error {
	if len(m.EntityKinds) == 0 {
		return fmt.Errorf("%w: entity_kinds is required", errInvalidFleetFilter)
	}
	for _, kind := range m.EntityKinds {
		if !isAllowedFleetEntityKind(kind) {
			return fmt.Errorf("%w: unsupported entity_kind %q", errInvalidFleetFilter, kind)
		}
	}
	for name, value := range map[string]string{
		"q":                    m.Query,
		"entity_id":            m.EntityID,
		"service_id":           m.ServiceID,
		"escalation_policy_id": m.EscalationPolicyID,
		"team_id":              m.TeamID,
		"service_type":         m.ServiceType,
		"scope_id":             m.ScopeID,
	} {
		if len(value) > fleetFilterMaxBytes {
			return fmt.Errorf("%w: %s exceeds %d bytes", errInvalidFleetFilter, name, fleetFilterMaxBytes)
		}
	}
	return validateFleetQueryString(m.Query)
}

func isAllowedFleetEntityKind(kind string) bool {
	switch kind {
	case FleetEntityKindService, FleetEntityKindBusinessService, FleetEntityKindEscalationPolicy, FleetEntityKindSchedule:
		return true
	default:
		return false
	}
}

func validateFleetQueryString(q string) error {
	if q == "" {
		return nil
	}
	if utf8.RuneCountInString(q) < fleetQueryMinRunes {
		return fmt.Errorf("%w: q must be at least %d characters", errInvalidFleetFilter, fleetQueryMinRunes)
	}
	return nil
}

func escapeFleetLikePattern(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(q)
}

func nonNilFleetStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func cleanFleetIDs(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
