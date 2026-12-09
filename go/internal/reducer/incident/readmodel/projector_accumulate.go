// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	pgpd "github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
)

// accumulation collects one generation's decoded read-model rows. It is
// the per-Project-call mutable state, extracted from Project so each
// fact-kind handler stays a small method (funlen cap; pure code motion,
// behavior unchanged).
type accumulation struct {
	entities         []pgpd.Entity
	entityDeletions  []pgpd.EntityDeletion
	incidentsByKey   map[incidentKey]pgpd.Incident
	alertsByIncident map[incidentKey]*alertBundle
	// tombstonedAlerts holds, per incident, the alert IDs an
	// incident.alert tombstone deleted in this generation. Merge filters
	// them out of the bundle in either envelope order; the store upsert
	// then replaces the stored triggering_alerts without them.
	tombstonedAlerts  map[incidentKey]map[string]struct{}
	incidentDeletions []pgpd.IncidentDeletion
	quarantined       []factdecode.QuarantinedFact
	blocking          int
	maxToken          int64
	hasToken          bool
	minObserved       time.Time
}

func newAccumulation() *accumulation {
	return &accumulation{
		incidentsByKey:   map[incidentKey]pgpd.Incident{},
		alertsByIncident: map[incidentKey]*alertBundle{},
		tombstonedAlerts: map[incidentKey]map[string]struct{}{},
	}
}

func (a *accumulation) recordQuarantine(env facts.Envelope, err error) error {
	q, isQuarantined, fatal := factdecode.PartitionDecodeFailures(env, err)
	if fatal != nil {
		return fatal
	}
	if isQuarantined {
		a.quarantined = append(a.quarantined, q)
	}
	return nil
}

// quarantineBlankID reports whether id is blank after trimming, and if so
// quarantines the fact as input_invalid naming field. Schema decode
// proves presence, not non-blankness: a whitespace-only identity would
// otherwise reach the current-state store, which rejects a blank key
// for the whole batch and aborts the generation for every valid fact.
func (a *accumulation) quarantineBlankID(env facts.Envelope, id string, field string) (bool, error) {
	if strings.TrimSpace(id) != "" {
		return false, nil
	}
	return true, a.recordQuarantine(env, factdecode.BlankIdentityError(env.FactKind, field))
}

// add folds one envelope into the accumulation. A returned error is a
// fatal decode failure that aborts the projection.
func (a *accumulation) add(env facts.Envelope) error {
	if !isSupportedKind(env.FactKind) {
		return nil
	}
	if env.ObservedAt.IsZero() {
		// The store rejects a zero observed_at for the whole batch;
		// quarantine the one fact instead of aborting the generation.
		return a.recordQuarantine(env, factdecode.BlankIdentityError(env.FactKind, "observed_at"))
	}
	if !a.hasToken || env.FencingToken > a.maxToken {
		a.maxToken = env.FencingToken
	}
	a.hasToken = true
	if a.minObserved.IsZero() || env.ObservedAt.Before(a.minObserved) {
		a.minObserved = env.ObservedAt
	}

	switch env.FactKind {
	case factsincident.IncidentRoutingCoverageWarningFactKind:
		return a.addCoverageWarning(env)
	case factsincident.IncidentRoutingObservedPagerDutyServiceFactKind:
		return a.addObservedService(env)
	case factsincident.IncidentRoutingObservedPagerDutyIntegrationFactKind:
		return a.addObservedIntegration(env)
	case factsincident.IncidentRoutingObservedPagerDutyEscalationPolicyFactKind:
		return a.addObservedEscalationPolicy(env)
	case factsincident.IncidentRoutingObservedPagerDutyScheduleFactKind:
		return a.addObservedSchedule(env)
	case factsincident.IncidentRoutingObservedPagerDutyServiceDependencyFactKind:
		return a.addObservedServiceDependency(env)
	case factsincident.IncidentRoutingAppliedPagerDutyResourceFactKind:
		return a.addAppliedResource(env)
	case factsincident.IncidentRecordFactKind:
		return a.addIncidentRecord(env)
	case factsincident.IncidentAlertFactKind:
		return a.addIncidentAlert(env)
	default:
		return nil
	}
}

func (a *accumulation) addCoverageWarning(env facts.Envelope) error {
	w, err := schemadecode.DecodeIncidentRoutingCoverageWarning(env)
	if err != nil {
		return a.recordQuarantine(env, err)
	}
	if strings.EqualFold(strings.TrimSpace(w.Outcome), "partial") {
		a.blocking++
	}
	return nil
}

// finishEntity appends a built entity (plus derived team entities), or its
// deletion when the envelope is a tombstone.
func (a *accumulation) finishEntity(env facts.Envelope, entity pgpd.Entity, extra ...pgpd.Entity) {
	if env.IsTombstone {
		a.entityDeletions = append(a.entityDeletions, pgpd.EntityDeletion{EntityKind: entity.EntityKind, EntityID: entity.EntityID, FencingToken: env.FencingToken, ObservedAt: env.ObservedAt})
		return
	}
	a.entities = append(a.entities, entity)
	a.entities = append(a.entities, extra...)
}

func (a *accumulation) addObservedService(env facts.Envelope) error {
	v, err := schemadecode.DecodeIncidentRoutingObservedPagerDutyService(env)
	if err != nil {
		return a.recordQuarantine(env, err)
	}
	entity, teams := buildObservedService(env, v)
	if blank, fatal := a.quarantineBlankID(env, entity.EntityID, "service_id"); blank {
		return fatal
	}
	a.finishEntity(env, entity, teams...)
	return nil
}

func (a *accumulation) addObservedIntegration(env facts.Envelope) error {
	v, err := schemadecode.DecodeIncidentRoutingObservedPagerDutyIntegration(env)
	if err != nil {
		return a.recordQuarantine(env, err)
	}
	entity := buildObservedIntegration(env, v)
	if blank, fatal := a.quarantineBlankID(env, entity.EntityID, "integration_id"); blank {
		return fatal
	}
	a.finishEntity(env, entity)
	return nil
}

func (a *accumulation) addObservedEscalationPolicy(env facts.Envelope) error {
	v, err := schemadecode.DecodeIncidentRoutingObservedPagerDutyEscalationPolicy(env)
	if err != nil {
		return a.recordQuarantine(env, err)
	}
	entity, teams := buildObservedEscalationPolicy(env, v)
	if blank, fatal := a.quarantineBlankID(env, entity.EntityID, "policy_id"); blank {
		return fatal
	}
	a.finishEntity(env, entity, teams...)
	return nil
}

func (a *accumulation) addObservedSchedule(env facts.Envelope) error {
	v, err := schemadecode.DecodeIncidentRoutingObservedPagerDutySchedule(env)
	if err != nil {
		return a.recordQuarantine(env, err)
	}
	entity, teams := buildObservedSchedule(env, v)
	if blank, fatal := a.quarantineBlankID(env, entity.EntityID, "schedule_id"); blank {
		return fatal
	}
	a.finishEntity(env, entity, teams...)
	return nil
}

func (a *accumulation) addObservedServiceDependency(env facts.Envelope) error {
	v, err := schemadecode.DecodeIncidentRoutingObservedPagerDutyServiceDependency(env)
	if err != nil {
		return a.recordQuarantine(env, err)
	}
	entity := buildObservedServiceDependency(env, v)
	if blank, fatal := a.quarantineBlankID(env, entity.EntityID, "dependency_id"); blank {
		return fatal
	}
	a.finishEntity(env, entity)
	return nil
}

func (a *accumulation) addAppliedResource(env facts.Envelope) error {
	v, err := schemadecode.DecodeIncidentRoutingAppliedPagerDutyResource(env)
	if err != nil {
		return a.recordQuarantine(env, err)
	}
	entity, ok := buildAppliedPagerDutyResource(env, v)
	if !ok {
		return a.recordQuarantine(env, factdecode.BlankIdentityError(env.FactKind, "provider_object_id"))
	}
	a.finishEntity(env, entity)
	return nil
}

func (a *accumulation) addIncidentRecord(env facts.Envelope) error {
	v, err := schemadecode.DecodeIncidentRecord(env)
	if err != nil {
		return a.recordQuarantine(env, err)
	}
	inc := buildIncidentRecord(env, v)
	if blank, fatal := a.quarantineBlankID(env, inc.IncidentID, "provider_incident_id"); blank {
		return fatal
	}
	if env.IsTombstone {
		a.incidentDeletions = append(a.incidentDeletions, pgpd.IncidentDeletion{Provider: inc.Provider, IncidentID: inc.IncidentID, FencingToken: env.FencingToken, ObservedAt: env.ObservedAt})
		return nil
	}
	a.incidentsByKey[incidentKey{provider: inc.Provider, incidentID: inc.IncidentID}] = inc
	return nil
}

func (a *accumulation) addIncidentAlert(env facts.Envelope) error {
	v, err := schemadecode.DecodeIncidentAlert(env)
	if err != nil {
		return a.recordQuarantine(env, err)
	}
	if env.IsTombstone {
		incidentID := strings.TrimSpace(v.IncidentID)
		alertID := strings.TrimSpace(v.AlertID)
		if incidentID != "" && alertID != "" {
			key := incidentKey{provider: firstNonBlank(v.Provider, "pagerduty"), incidentID: incidentID}
			deleted := a.tombstonedAlerts[key]
			if deleted == nil {
				deleted = map[string]struct{}{}
				a.tombstonedAlerts[key] = deleted
			}
			deleted[alertID] = struct{}{}
		}
		return nil
	}
	if blank, fatal := a.quarantineBlankID(env, v.AlertID, "alert_id"); blank {
		return fatal
	}
	if blank, fatal := a.quarantineBlankID(env, v.IncidentID, "incident_id"); blank {
		return fatal
	}
	accumulateAlert(a.alertsByIncident, env, v)
	return nil
}
