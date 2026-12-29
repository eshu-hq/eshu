// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"math"
	"strconv"
	"strings"
	"time"

	incidentv1 "github.com/eshu-hq/eshu-sdk/factschema/incident/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	pgpd "github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
)

func buildObservedService(env facts.Envelope, v incidentv1.ObservedPagerDutyService) (pgpd.Entity, []pgpd.Entity) {
	entityKind := "service"
	if strings.EqualFold(deref(v.ServiceType), "business_service") {
		entityKind = "business_service"
	}
	entityID := firstNonBlank(v.ServiceID, v.ProviderObjectID)
	name := firstNonBlank(deref(v.Name), entityID)
	teamIDs := v.TeamIDs
	if len(teamIDs) == 0 {
		teamIDs = v.TeamReferences
	}
	escID := firstNonBlank(deref(v.EscalationPolicyID), deref(v.EscalationPolicyReference))
	summary := map[string]any{}
	setIfNonEmpty(summary, "status", deref(v.Status))
	setIfNonEmpty(summary, "alert_creation", deref(v.AlertCreation))
	setIfNonEmpty(summary, "point_of_contact", deref(v.PointOfContact))
	setIfNonEmpty(summary, "declared_match_state", v.DeclaredMatchState)
	setIfNonEmpty(summary, "created_at", deref(v.CreatedAt))
	setIfNonEmpty(summary, "updated_at", deref(v.UpdatedAt))
	if v.Disabled != nil {
		summary["disabled"] = *v.Disabled
	}
	if v.ManuallyCreated != nil {
		summary["manually_created"] = *v.ManuallyCreated
	}
	entity := pgpd.Entity{
		EntityKind:           entityKind,
		EntityID:             entityID,
		FencingToken:         env.FencingToken,
		Provider:             firstNonBlank(v.Provider, "pagerduty"),
		Name:                 name,
		Description:          deref(v.Description),
		ServiceID:            entityID,
		ServiceName:          name,
		EscalationPolicyID:   escID,
		EscalationPolicyName: deref(v.EscalationPolicyName),
		ServiceType:          firstNonBlank(deref(v.ServiceType), entityKind),
		TeamIDs:              teamIDs,
		TeamNames:            v.TeamNames,
		SanitizedHTMLURL:     firstNonBlank(deref(v.SanitizedHTMLURL), deref(v.SourceURL)),
		MetadataSummary:      summary,
		ObservedAt:           env.ObservedAt,
	}
	return entity, buildTeamEntities(env, entity.Provider, teamIDs, v.TeamNames)
}

func buildObservedIntegration(env facts.Envelope, v incidentv1.ObservedPagerDutyIntegration) pgpd.Entity {
	entityID := firstNonBlank(v.IntegrationID, v.ProviderObjectID)
	name := firstNonBlank(deref(v.Name), deref(v.SanitizedSummary), entityID)
	summary := map[string]any{}
	setIfNonEmpty(summary, "integration_type", deref(v.IntegrationType))
	setIfNonEmpty(summary, "sanitized_summary", deref(v.SanitizedSummary))
	setIfNonEmpty(summary, "declared_match_state", v.DeclaredMatchState)
	setIfNonEmpty(summary, "created_at", deref(v.CreatedAt))
	setIfNonEmpty(summary, "updated_at", deref(v.UpdatedAt))
	if v.RoutingKeyRedacted != nil {
		summary["routing_key_redacted"] = *v.RoutingKeyRedacted
	}
	if v.Disabled != nil {
		summary["disabled"] = *v.Disabled
	}
	return pgpd.Entity{
		EntityKind:       "integration",
		EntityID:         entityID,
		FencingToken:     env.FencingToken,
		Provider:         firstNonBlank(v.Provider, "pagerduty"),
		Name:             name,
		ServiceID:        deref(v.ServiceReference),
		ServiceName:      deref(v.ServiceName),
		VendorID:         firstNonBlank(deref(v.VendorID), deref(v.VendorReference)),
		VendorName:       deref(v.VendorName),
		SanitizedHTMLURL: deref(v.SourceURL),
		MetadataSummary:  summary,
		ObservedAt:       env.ObservedAt,
	}
}

func buildObservedEscalationPolicy(env facts.Envelope, v incidentv1.ObservedPagerDutyEscalationPolicy) (pgpd.Entity, []pgpd.Entity) {
	name := firstNonBlank(deref(v.Name), v.PolicyID)
	summary := map[string]any{}
	if v.NumLoops != nil {
		summary["num_loops"] = *v.NumLoops
	}
	if len(v.ServiceIDs) > 0 {
		summary["service_ids"] = v.ServiceIDs
	}
	if len(v.ServiceNames) > 0 {
		summary["service_names"] = v.ServiceNames
	}
	if len(v.Rules) > 0 {
		summary["rules"] = v.Rules
	}
	serviceID := ""
	if len(v.ServiceIDs) > 0 {
		serviceID = strings.TrimSpace(v.ServiceIDs[0])
	}
	serviceName := ""
	if len(v.ServiceNames) > 0 {
		serviceName = strings.TrimSpace(v.ServiceNames[0])
	}
	entity := pgpd.Entity{
		EntityKind:           "escalation_policy",
		EntityID:             strings.TrimSpace(v.PolicyID),
		FencingToken:         env.FencingToken,
		Provider:             firstNonBlank(v.Provider, "pagerduty"),
		Name:                 name,
		Description:          deref(v.Description),
		ServiceID:            serviceID,
		ServiceName:          serviceName,
		EscalationPolicyID:   strings.TrimSpace(v.PolicyID),
		EscalationPolicyName: name,
		TeamIDs:              v.TeamIDs,
		TeamNames:            v.TeamNames,
		SanitizedHTMLURL:     deref(v.SanitizedHTMLURL),
		MetadataSummary:      summary,
		ObservedAt:           env.ObservedAt,
	}
	return entity, buildTeamEntities(env, entity.Provider, v.TeamIDs, v.TeamNames)
}

func buildObservedSchedule(env facts.Envelope, v incidentv1.ObservedPagerDutySchedule) (pgpd.Entity, []pgpd.Entity) {
	name := firstNonBlank(deref(v.Name), v.ScheduleID)
	summary := map[string]any{}
	setIfNonEmpty(summary, "time_zone", deref(v.TimeZone))
	if len(v.EscalationPolicyIDs) > 0 {
		summary["escalation_policy_ids"] = v.EscalationPolicyIDs
	}
	if filtered := normalizeCurrentOnCalls(v.CurrentOnCalls, scheduleReferenceTime(env, v)); len(filtered) > 0 {
		summary["current_on_calls"] = filtered
	}
	escID := ""
	if len(v.EscalationPolicyIDs) > 0 {
		escID = strings.TrimSpace(v.EscalationPolicyIDs[0])
	}
	entity := pgpd.Entity{
		EntityKind:         "schedule",
		EntityID:           strings.TrimSpace(v.ScheduleID),
		FencingToken:       env.FencingToken,
		Provider:           firstNonBlank(v.Provider, "pagerduty"),
		Name:               name,
		Description:        deref(v.Description),
		EscalationPolicyID: escID,
		TeamIDs:            v.TeamIDs,
		TeamNames:          v.TeamNames,
		SanitizedHTMLURL:   deref(v.SanitizedHTMLURL),
		MetadataSummary:    summary,
		ObservedAt:         env.ObservedAt,
	}
	return entity, buildTeamEntities(env, entity.Provider, v.TeamIDs, v.TeamNames)
}

// scheduleReferenceTime returns the observation time expired shifts are
// judged against: the envelope time, falling back to the schedule fact's
// own observed_at. A zero time disables expiry filtering so shifts are
// preserved honestly when no reference exists.
func scheduleReferenceTime(env facts.Envelope, v incidentv1.ObservedPagerDutySchedule) time.Time {
	if !env.ObservedAt.IsZero() {
		return env.ObservedAt
	}
	if parsed := parseRFC3339(deref(v.ObservedAt)); parsed != nil {
		return *parsed
	}
	return time.Time{}
}

// normalizeCurrentOnCalls drops shifts already expired at ref and collapses
// duplicate responder entries on (user, escalation_level, start, end) within
// the schedule, preserving first-occurrence order (#13513). EscalationPolicyID
// is deliberately excluded from the dedupe key: PagerDuty /oncalls emits one
// entry per escalation policy referencing the same schedule, so the same
// responder, level, and window would otherwise duplicate. An entry whose End is
// empty or unparseable is kept: only a parsed End strictly before ref proves
// expiry.
func normalizeCurrentOnCalls(entries []incidentv1.OnCallEntry, ref time.Time) []incidentv1.OnCallEntry {
	if len(entries) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(entries))
	out := make([]incidentv1.OnCallEntry, 0, len(entries))
	for _, e := range entries {
		if !ref.IsZero() {
			if end := parseRFC3339(deref(e.End)); end != nil && end.Before(ref) {
				continue
			}
		}
		level := ""
		if e.EscalationLevel != nil {
			level = strconv.Itoa(*e.EscalationLevel)
		}
		userKey := firstNonBlank(deref(e.UserID), deref(e.DisplayName))
		if userKey == "" {
			out = append(out, e)
			continue
		}
		key := strings.Join([]string{
			userKey, level,
			canonicalOnCallTime(deref(e.Start)),
			canonicalOnCallTime(deref(e.End)),
		}, "\x00")
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, e)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func canonicalOnCallTime(raw string) string {
	if parsed := parseRFC3339(raw); parsed != nil {
		return parsed.UTC().Format(time.RFC3339Nano)
	}
	return raw
}

func buildObservedServiceDependency(env facts.Envelope, v incidentv1.ObservedPagerDutyServiceDependency) pgpd.Entity {
	name := firstNonBlank(deref(v.DependentServiceName), v.DependentServiceID) + " -> " + firstNonBlank(deref(v.SupportingServiceName), v.SupportingServiceID)
	summary := map[string]any{
		"dependent_service_id":  strings.TrimSpace(v.DependentServiceID),
		"supporting_service_id": strings.TrimSpace(v.SupportingServiceID),
	}
	setIfNonEmpty(summary, "dependency_type", deref(v.DependencyType))
	setIfNonEmpty(summary, "dependent_service_type", deref(v.DependentServiceType))
	setIfNonEmpty(summary, "dependent_service_name", deref(v.DependentServiceName))
	setIfNonEmpty(summary, "supporting_service_type", deref(v.SupportingServiceType))
	setIfNonEmpty(summary, "supporting_service_name", deref(v.SupportingServiceName))
	return pgpd.Entity{
		EntityKind:          "service_dependency",
		EntityID:            strings.TrimSpace(v.DependencyID),
		FencingToken:        env.FencingToken,
		Provider:            firstNonBlank(v.Provider, "pagerduty"),
		Name:                name,
		ServiceID:           strings.TrimSpace(v.DependentServiceID),
		ServiceName:         deref(v.DependentServiceName),
		ServiceType:         deref(v.DependencyType),
		SupportingServiceID: strings.TrimSpace(v.SupportingServiceID),
		MetadataSummary:     summary,
		ObservedAt:          env.ObservedAt,
	}
}

func buildAppliedPagerDutyResource(env facts.Envelope, v incidentv1.AppliedPagerDutyResource) (pgpd.Entity, bool) {
	entityID := firstNonBlank(deref(v.ProviderObjectID), v.TerraformStateAddress)
	if entityID == "" {
		return pgpd.Entity{}, false
	}
	summary := map[string]any{
		"terraform_state_address": v.TerraformStateAddress,
		"resource_type":           v.ResourceType,
		"backend_kind":            v.BackendKind,
		"locator_hash":            v.LocatorHash,
		"declared_match_state":    v.DeclaredMatchState,
	}
	return pgpd.Entity{
		EntityKind:         "applied_" + firstNonBlank(v.ResourceClass, "resource"),
		EntityID:           entityID,
		FencingToken:       env.FencingToken,
		Provider:           "pagerduty",
		Name:               firstNonBlank(v.ResourceName, entityID),
		ServiceID:          deref(v.ServiceReference),
		EscalationPolicyID: deref(v.EscalationPolicyReference),
		MetadataSummary:    summary,
		ObservedAt:         env.ObservedAt,
	}, true
}

func buildIncidentRecord(env facts.Envelope, v incidentv1.IncidentRecord) pgpd.Incident {
	serviceID := deref(v.ServiceID)
	serviceName := deref(v.ServiceName)
	if v.Service != nil {
		serviceID = firstNonBlank(serviceID, deref(v.Service.ID))
		serviceName = firstNonBlank(serviceName, deref(v.Service.Summary))
	}
	escID := deref(v.EscalationPolicyID)
	escName := deref(v.EscalationPolicyName)
	if v.EscalationPolicy != nil {
		escID = firstNonBlank(escID, deref(v.EscalationPolicy.ID))
		escName = firstNonBlank(escName, deref(v.EscalationPolicy.Summary))
	}
	teamIDs := append([]string(nil), v.TeamIDs...)
	teamNames := append([]string(nil), v.TeamNames...)
	if len(teamIDs) == 0 && len(v.Teams) > 0 {
		for _, t := range v.Teams {
			if id := deref(t.ID); id != "" {
				teamIDs = append(teamIDs, id)
			}
			if name := deref(t.Summary); name != "" {
				teamNames = append(teamNames, name)
			}
		}
	}
	severity := deref(v.Urgency)
	if v.Priority != nil && deref(v.Priority.Summary) != "" {
		severity = deref(v.Priority.Summary)
	}
	number := ""
	if v.IncidentNumber != nil {
		number = strconv.FormatInt(*v.IncidentNumber, 10)
	}
	var alertCount int32
	if v.AlertCount != nil && *v.AlertCount > 0 {
		alertCount = clampInt32(int64(*v.AlertCount))
	}
	return pgpd.Incident{
		Provider:             firstNonBlank(v.Provider, "pagerduty"),
		IncidentID:           strings.TrimSpace(v.ProviderIncidentID),
		FencingToken:         env.FencingToken,
		IncidentNumber:       number,
		Title:                deref(v.Title),
		Status:               deref(v.Status),
		Severity:             severity,
		Urgency:              deref(v.Urgency),
		ServiceID:            serviceID,
		ServiceName:          serviceName,
		EscalationPolicyID:   escID,
		EscalationPolicyName: escName,
		TeamIDs:              teamIDs,
		TeamNames:            teamNames,
		AlertCount:           alertCount,
		TriggeredByRule:      deref(v.TriggeredByRule),
		SanitizedHTMLURL:     firstNonBlank(deref(v.SanitizedHTMLURL), deref(v.SourceURL)),
		CreatedAt:            parseRFC3339(deref(v.CreatedAt)),
		IncidentUpdatedAt:    parseRFC3339(deref(v.UpdatedAt)),
		ResolvedAt:           parseRFC3339(deref(v.ResolvedAt)),
		ObservedAt:           env.ObservedAt,
	}
}

func buildAlertSummary(v incidentv1.IncidentAlert) pgpd.TriggeringAlertSummary {
	return pgpd.TriggeringAlertSummary{
		AlertID:            strings.TrimSpace(v.AlertID),
		Status:             deref(v.Status),
		Severity:           deref(v.Severity),
		Summary:            deref(v.Summary),
		Source:             deref(v.Source),
		IntegrationName:    deref(v.IntegrationName),
		RuleName:           deref(v.RuleName),
		SanitizedSourceURL: deref(v.SanitizedSourceURL),
		CreatedAt:          deref(v.CreatedAt),
	}
}

func buildTeamEntities(env facts.Envelope, provider string, teamIDs, teamNames []string) []pgpd.Entity {
	if len(teamIDs) == 0 {
		return nil
	}
	out := make([]pgpd.Entity, 0, len(teamIDs))
	for i, id := range teamIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		name := trimmed
		if i < len(teamNames) && strings.TrimSpace(teamNames[i]) != "" {
			name = strings.TrimSpace(teamNames[i])
		}
		out = append(out, pgpd.Entity{
			EntityKind:   "team",
			EntityID:     trimmed,
			FencingToken: env.FencingToken,
			Provider:     provider,
			Name:         name,
			TeamIDs:      []string{trimmed},
			TeamNames:    []string{name},
			ObservedAt:   env.ObservedAt,
		})
	}
	return out
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func firstNonBlank(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func setIfNonEmpty(dst map[string]any, key, value string) {
	if strings.TrimSpace(value) != "" {
		dst[key] = strings.TrimSpace(value)
	}
}

// clampInt32 bounds v to the non-negative int32 range the incidents_current
// alert_count column carries, so an oversized provider count saturates
// instead of wrapping negative.
func clampInt32(v int64) int32 {
	if v <= 0 {
		return 0
	}
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(v)
}

func parseRFC3339(raw string) *time.Time {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			utc := parsed.UTC()
			return &utc
		}
	}
	return nil
}
