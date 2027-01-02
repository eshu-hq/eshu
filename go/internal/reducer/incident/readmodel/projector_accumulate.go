// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"strings"
	"time"

	incidentv1 "github.com/eshu-hq/eshu-sdk/factschema/incident/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/schema"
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
	quarantined       []decode.QuarantinedFact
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
	q, isQuarantined, fatal := decode.PartitionDecodeFailures(env, err)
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
	return true, a.recordQuarantine(env, decode.BlankIdentityError(env.FactKind, field))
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
		return a.recordQuarantine(env, decode.BlankIdentityError(env.FactKind, "observed_at"))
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
	case factsincident.IncidentRoutingObservedPagerDutyServiceFactKind,
		factsincident.IncidentRoutingObservedServiceFactKind:
		return a.addObservedService(env)
	case factsincident.IncidentRoutingObservedPagerDutyIntegrationFactKind,
		factsincident.IncidentRoutingObservedIntegrationFactKind:
		return a.addObservedIntegration(env)
	case factsincident.IncidentRoutingObservedPagerDutyEscalationPolicyFactKind,
		factsincident.IncidentRoutingObservedEscalationPolicyFactKind:
		return a.addObservedEscalationPolicy(env)
	case factsincident.IncidentRoutingObservedPagerDutyScheduleFactKind,
		factsincident.IncidentRoutingObservedScheduleFactKind:
		return a.addObservedSchedule(env)
	case factsincident.IncidentRoutingObservedPagerDutyServiceDependencyFactKind,
		factsincident.IncidentRoutingObservedServiceDependencyFactKind:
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
	w, err := schema.DecodeIncidentRoutingCoverageWarning(env)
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
	var (
		v   incidentv1.ObservedPagerDutyService
		err error
	)
	if env.FactKind == factsincident.IncidentRoutingObservedServiceFactKind {
		canonical, decErr := schema.DecodeIncidentRoutingObservedService(env)
		v, err = incidentv1.ObservedPagerDutyService(canonical), decErr
	} else {
		v, err = schema.DecodeIncidentRoutingObservedPagerDutyService(env)
	}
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
	var (
		v   incidentv1.ObservedPagerDutyIntegration
		err error
	)
	if env.FactKind == factsincident.IncidentRoutingObservedIntegrationFactKind {
		canonical, decErr := schema.DecodeIncidentRoutingObservedIntegration(env)
		v, err = incidentv1.ObservedPagerDutyIntegration(canonical), decErr
	} else {
		v, err = schema.DecodeIncidentRoutingObservedPagerDutyIntegration(env)
	}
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
	var (
		v   incidentv1.ObservedPagerDutyEscalationPolicy
		err error
	)
	if env.FactKind == factsincident.IncidentRoutingObservedEscalationPolicyFactKind {
		canonical, decErr := schema.DecodeIncidentRoutingObservedEscalationPolicy(env)
		v, err = incidentv1.ObservedPagerDutyEscalationPolicy(canonical), decErr
	} else {
		v, err = schema.DecodeIncidentRoutingObservedPagerDutyEscalationPolicy(env)
	}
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
	var (
		v   incidentv1.ObservedPagerDutySchedule
		err error
	)
	if env.FactKind == factsincident.IncidentRoutingObservedScheduleFactKind {
		canonical, decErr := schema.DecodeIncidentRoutingObservedSchedule(env)
		v, err = incidentv1.ObservedPagerDutySchedule(canonical), decErr
	} else {
		v, err = schema.DecodeIncidentRoutingObservedPagerDutySchedule(env)
	}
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
	var (
		v   incidentv1.ObservedPagerDutyServiceDependency
		err error
	)
	if env.FactKind == factsincident.IncidentRoutingObservedServiceDependencyFactKind {
		canonical, decErr := schema.DecodeIncidentRoutingObservedServiceDependency(env)
		v, err = incidentv1.ObservedPagerDutyServiceDependency(canonical), decErr
	} else {
		v, err = schema.DecodeIncidentRoutingObservedPagerDutyServiceDependency(env)
	}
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
	v, err := schema.DecodeIncidentRoutingAppliedPagerDutyResource(env)
	if err != nil {
		return a.recordQuarantine(env, err)
	}
	entity, ok := buildAppliedPagerDutyResource(env, v)
	if !ok {
		return a.recordQuarantine(env, decode.BlankIdentityError(env.FactKind, "provider_object_id"))
	}
	a.finishEntity(env, entity)
	return nil
}

func (a *accumulation) addIncidentRecord(env facts.Envelope) error {
	v, err := schema.DecodeIncidentRecord(env)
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
	v, err := schema.DecodeIncidentAlert(env)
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
