// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/schema"
	bridge "github.com/eshu-hq/eshu/go/internal/reducer/incident/finding"
)

// FindingCorrelation re-resolves
// (:Incident)-[:TRIGGERED_BY_FINDING]->(:CloudSecurityFinding) for the
// incidents of a committed generation (#12857).
// *bridge.Projector (reducer/incidentfinding) implements it.
type FindingCorrelation interface {
	ReconcileIncidents(ctx context.Context, scopeID, generationID string, incidents []bridge.IncidentEvidence) error
}

// factKindIncidentAlert is the alert fact kind carrying alert_key and
// summary, the exact-tier proof fields.
const factKindIncidentAlert = "incident.alert"

// factKindIncidentRecord is the incident record fact kind carrying the
// title.
const factKindIncidentRecord = "incident.record"

// incidentFindingEvidence builds the bridge evidence of one generation from
// its raw facts: title from the incident record, alert_key and summary from
// its alerts, and the earliest alert time as the incident time (the record
// carries no created time; the envelope observation time is the fallback).
// Malformed packets are skipped because the typed decode seam already
// quarantined them upstream; an incident without a record has no Incident
// node to claim, so alert-only evidence is dropped too.
func incidentFindingEvidence(scopeID, generationID string, rawFacts []facts.Envelope) []bridge.IncidentEvidence {
	byID := map[string]*bridge.IncidentEvidence{}
	var order []string
	get := func(providerIncidentID string) *bridge.IncidentEvidence {
		ev, ok := byID[providerIncidentID]
		if !ok {
			ev = &bridge.IncidentEvidence{
				IncidentUID:  pagerdutyNodeUID(topologyLabelIncident, "pagerduty", providerIncidentID),
				ScopeID:      scopeID,
				GenerationID: generationID,
			}
			byID[providerIncidentID] = ev
			order = append(order, providerIncidentID)
		}
		return ev
	}
	hasRecord := map[string]bool{}
	alertTimes := map[string]time.Time{}
	observedFallback := map[string]time.Time{}
	for _, env := range rawFacts {
		if env.IsTombstone {
			continue
		}
		switch env.FactKind {
		case factKindIncidentRecord:
			v, err := schema.DecodeIncidentRecord(env)
			if err != nil || !strings.EqualFold(strings.TrimSpace(v.Provider), "pagerduty") {
				continue
			}
			id := strings.TrimSpace(v.ProviderIncidentID)
			if id == "" {
				continue
			}
			ev := get(id)
			ev.Title = derefIncident(v.Title)
			if !env.ObservedAt.IsZero() && (observedFallback[id].IsZero() || env.ObservedAt.Before(observedFallback[id])) {
				observedFallback[id] = env.ObservedAt
			}
			hasRecord[id] = true
		case factKindIncidentAlert:
			v, err := schema.DecodeIncidentAlert(env)
			if err != nil || !strings.EqualFold(strings.TrimSpace(v.Provider), "pagerduty") {
				continue
			}
			id := strings.TrimSpace(v.IncidentID)
			if id == "" {
				continue
			}
			ev := get(id)
			// Several alerts may group under one incident; keep every
			// proof text so an exact key in any alert can match.
			ev.AlertKey = joinProof(ev.AlertKey, derefIncident(v.AlertKey))
			ev.Summary = joinProof(ev.Summary, derefIncident(v.Summary))
			if at := parseIncidentTime(derefIncident(v.CreatedAt)); !at.IsZero() && (alertTimes[id].IsZero() || at.Before(alertTimes[id])) {
				alertTimes[id] = at
			}
		}
	}
	out := make([]bridge.IncidentEvidence, 0, len(order))
	for _, id := range order {
		if !hasRecord[id] {
			continue
		}
		ev := *byID[id]
		if !alertTimes[id].IsZero() {
			ev.CreatedAt = alertTimes[id]
		} else {
			ev.CreatedAt = observedFallback[id]
		}
		out = append(out, ev)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].IncidentUID < out[j].IncidentUID })
	return out
}

// joinProof appends one alert's proof text to the accumulated field.
func joinProof(existing, next string) string {
	if strings.TrimSpace(next) == "" {
		return existing
	}
	if existing == "" {
		return next
	}
	return existing + "\n" + next
}

// parseIncidentTime parses an RFC3339 alert time; anything else stays zero.
func parseIncidentTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}
	return t
}
