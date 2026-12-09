// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	incidentv1 "github.com/eshu-hq/eshu-sdk/factschema/incident/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	pgpd "github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Writer persists one committed scope generation of PagerDuty entities and
// incidents. *pgpd.Store implements it.
type Writer interface {
	ReplaceScopeGeneration(ctx context.Context, write pgpd.GenerationWrite) (pgpd.WriteResult, error)
}

// Request describes one scope generation to project into
// pagerduty_entities_current and incidents_current.
type Request struct {
	ScopeID           string
	GenerationID      string
	ReconcileComplete bool
	Envelopes         []facts.Envelope
}

// Result reports one PagerDuty entity and incident read-model projection run.
type Result struct {
	pgpd.WriteResult
	EntitiesBuilt    int
	IncidentsBuilt   int
	Complete         bool
	BlockingWarnings int
	Quarantined      []factdecode.QuarantinedFact
}

// Projector decodes PagerDuty incident_routing.* and incident.* facts and
// persists pagerduty_entities_current and incidents_current.
type Projector struct {
	Writer      Writer
	Instruments *telemetry.Instruments
}

// NewProjector builds a Projector over writer.
func NewProjector(writer Writer, instruments *telemetry.Instruments) *Projector {
	return &Projector{Writer: writer, Instruments: instruments}
}

type incidentKey struct {
	provider   string
	incidentID string
}

type alertBundle struct {
	provider    string
	incidentID  string
	serviceID   string
	serviceName string
	status      string
	severity    string
	summary     string
	ruleName    string
	createdAt   *time.Time
	token       int64
	observedAt  time.Time
	alerts      []pgpd.TriggeringAlertSummary
}

// Project decodes the generation's PagerDuty and incident facts, quarantines
// malformed payloads, correlates incident.alert summaries onto their parent
// incidents, and persists both read-model tables atomically.
func (p *Projector) Project(ctx context.Context, req Request) (Result, error) {
	if p == nil || p.Writer == nil {
		return Result{}, fmt.Errorf("incident read model projector writer is required")
	}
	start := time.Now()
	var (
		entities          []pgpd.Entity
		entityDeletions   []pgpd.EntityDeletion
		incidentsByKey    = map[incidentKey]pgpd.Incident{}
		alertsByIncident  = map[incidentKey]*alertBundle{}
		incidentDeletions []pgpd.IncidentDeletion
		quarantined       []factdecode.QuarantinedFact
		blocking          int
		maxToken          int64
		hasToken          bool
		minObserved       time.Time
	)

	recordQuarantine := func(env facts.Envelope, err error) error {
		q, isQuarantined, fatal := factdecode.PartitionDecodeFailures(env, err)
		if fatal != nil {
			return fatal
		}
		if isQuarantined {
			quarantined = append(quarantined, q)
		}
		return nil
	}

	// quarantineBlankID reports whether id is blank after trimming, and if so
	// quarantines the fact as input_invalid naming field. Schema decode
	// proves presence, not non-blankness: a whitespace-only identity would
	// otherwise reach the current-state store, which rejects a blank key
	// for the whole batch and aborts the generation for every valid fact.
	quarantineBlankID := func(env facts.Envelope, id string, field string) (bool, error) {
		if strings.TrimSpace(id) != "" {
			return false, nil
		}
		return true, recordQuarantine(env, factdecode.BlankIdentityError(env.FactKind, field))
	}

	for _, env := range req.Envelopes {
		if !isSupportedKind(env.FactKind) {
			continue
		}
		if env.ObservedAt.IsZero() {
			// The store rejects a zero observed_at for the whole batch;
			// quarantine the one fact instead of aborting the generation.
			if fatal := recordQuarantine(env, factdecode.BlankIdentityError(env.FactKind, "observed_at")); fatal != nil {
				return Result{}, fatal
			}
			continue
		}
		if !hasToken || env.FencingToken > maxToken {
			maxToken = env.FencingToken
		}
		hasToken = true
		if !env.ObservedAt.IsZero() && (minObserved.IsZero() || env.ObservedAt.Before(minObserved)) {
			minObserved = env.ObservedAt
		}

		switch env.FactKind {
		case factsincident.IncidentRoutingCoverageWarningFactKind:
			w, err := schemadecode.DecodeIncidentRoutingCoverageWarning(env)
			if err != nil {
				if fatal := recordQuarantine(env, err); fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			if strings.EqualFold(strings.TrimSpace(w.Outcome), "partial") {
				blocking++
			}
		case factsincident.IncidentRoutingObservedPagerDutyServiceFactKind:
			v, err := schemadecode.DecodeIncidentRoutingObservedPagerDutyService(env)
			if err != nil {
				if fatal := recordQuarantine(env, err); fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			entity, teams := buildObservedService(env, v)
			if blank, fatal := quarantineBlankID(env, entity.EntityID, "service_id"); blank {
				if fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			if env.IsTombstone {
				entityDeletions = append(entityDeletions, pgpd.EntityDeletion{EntityKind: entity.EntityKind, EntityID: entity.EntityID, FencingToken: env.FencingToken, ObservedAt: env.ObservedAt})
				continue
			}
			entities = append(entities, entity)
			entities = append(entities, teams...)
		case factsincident.IncidentRoutingObservedPagerDutyIntegrationFactKind:
			v, err := schemadecode.DecodeIncidentRoutingObservedPagerDutyIntegration(env)
			if err != nil {
				if fatal := recordQuarantine(env, err); fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			entity := buildObservedIntegration(env, v)
			if blank, fatal := quarantineBlankID(env, entity.EntityID, "integration_id"); blank {
				if fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			if env.IsTombstone {
				entityDeletions = append(entityDeletions, pgpd.EntityDeletion{EntityKind: entity.EntityKind, EntityID: entity.EntityID, FencingToken: env.FencingToken, ObservedAt: env.ObservedAt})
				continue
			}
			entities = append(entities, entity)
		case factsincident.IncidentRoutingObservedPagerDutyEscalationPolicyFactKind:
			v, err := schemadecode.DecodeIncidentRoutingObservedPagerDutyEscalationPolicy(env)
			if err != nil {
				if fatal := recordQuarantine(env, err); fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			entity, teams := buildObservedEscalationPolicy(env, v)
			if blank, fatal := quarantineBlankID(env, entity.EntityID, "policy_id"); blank {
				if fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			if env.IsTombstone {
				entityDeletions = append(entityDeletions, pgpd.EntityDeletion{EntityKind: entity.EntityKind, EntityID: entity.EntityID, FencingToken: env.FencingToken, ObservedAt: env.ObservedAt})
				continue
			}
			entities = append(entities, entity)
			entities = append(entities, teams...)
		case factsincident.IncidentRoutingObservedPagerDutyScheduleFactKind:
			v, err := schemadecode.DecodeIncidentRoutingObservedPagerDutySchedule(env)
			if err != nil {
				if fatal := recordQuarantine(env, err); fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			entity, teams := buildObservedSchedule(env, v)
			if blank, fatal := quarantineBlankID(env, entity.EntityID, "schedule_id"); blank {
				if fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			if env.IsTombstone {
				entityDeletions = append(entityDeletions, pgpd.EntityDeletion{EntityKind: entity.EntityKind, EntityID: entity.EntityID, FencingToken: env.FencingToken, ObservedAt: env.ObservedAt})
				continue
			}
			entities = append(entities, entity)
			entities = append(entities, teams...)
		case factsincident.IncidentRoutingObservedPagerDutyServiceDependencyFactKind:
			v, err := schemadecode.DecodeIncidentRoutingObservedPagerDutyServiceDependency(env)
			if err != nil {
				if fatal := recordQuarantine(env, err); fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			entity := buildObservedServiceDependency(env, v)
			if blank, fatal := quarantineBlankID(env, entity.EntityID, "dependency_id"); blank {
				if fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			if env.IsTombstone {
				entityDeletions = append(entityDeletions, pgpd.EntityDeletion{EntityKind: entity.EntityKind, EntityID: entity.EntityID, FencingToken: env.FencingToken, ObservedAt: env.ObservedAt})
				continue
			}
			entities = append(entities, entity)
		case factsincident.IncidentRoutingAppliedPagerDutyResourceFactKind:
			v, err := schemadecode.DecodeIncidentRoutingAppliedPagerDutyResource(env)
			if err != nil {
				if fatal := recordQuarantine(env, err); fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			entity, ok := buildAppliedPagerDutyResource(env, v)
			if !ok {
				if fatal := recordQuarantine(env, factdecode.BlankIdentityError(env.FactKind, "provider_object_id")); fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			if env.IsTombstone {
				entityDeletions = append(entityDeletions, pgpd.EntityDeletion{EntityKind: entity.EntityKind, EntityID: entity.EntityID, FencingToken: env.FencingToken, ObservedAt: env.ObservedAt})
				continue
			}
			entities = append(entities, entity)
		case factsincident.IncidentRecordFactKind:
			v, err := schemadecode.DecodeIncidentRecord(env)
			if err != nil {
				if fatal := recordQuarantine(env, err); fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			inc := buildIncidentRecord(env, v)
			if blank, fatal := quarantineBlankID(env, inc.IncidentID, "provider_incident_id"); blank {
				if fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			if env.IsTombstone {
				incidentDeletions = append(incidentDeletions, pgpd.IncidentDeletion{Provider: inc.Provider, IncidentID: inc.IncidentID, FencingToken: env.FencingToken, ObservedAt: env.ObservedAt})
				continue
			}
			incidentsByKey[incidentKey{provider: inc.Provider, incidentID: inc.IncidentID}] = inc
		case factsincident.IncidentAlertFactKind:
			v, err := schemadecode.DecodeIncidentAlert(env)
			if err != nil {
				if fatal := recordQuarantine(env, err); fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			if env.IsTombstone {
				continue
			}
			if blank, fatal := quarantineBlankID(env, v.AlertID, "alert_id"); blank {
				if fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			if blank, fatal := quarantineBlankID(env, v.IncidentID, "incident_id"); blank {
				if fatal != nil {
					return Result{}, fatal
				}
				continue
			}
			accumulateAlert(alertsByIncident, env, v)
		}
	}

	incidents := mergeIncidentsAndAlerts(incidentsByKey, alertsByIncident)
	complete := req.ReconcileComplete && blocking == 0 && len(quarantined) == 0
	written, err := p.Writer.ReplaceScopeGeneration(ctx, pgpd.GenerationWrite{
		ScopeID:           req.ScopeID,
		GenerationID:      req.GenerationID,
		Entities:          entities,
		EntityDeletions:   entityDeletions,
		Incidents:         incidents,
		IncidentDeletions: incidentDeletions,
		Complete:          complete,
		FencingToken:      maxToken,
		HasFencingToken:   hasToken,
		PruneWatermark:    minObserved,
	})
	if err != nil {
		return Result{}, fmt.Errorf("write pagerduty_entities_current and incidents_current: %w", err)
	}
	res := Result{
		WriteResult:      written,
		EntitiesBuilt:    len(entities),
		IncidentsBuilt:   len(incidents),
		Complete:         complete,
		BlockingWarnings: blocking,
		Quarantined:      quarantined,
	}
	p.record(ctx, req, res, time.Since(start))
	return res, nil
}

// isSupportedKind enumerates exactly the kinds Project projects — the same
// set fact_bindings.go declares. It must not widen to the whole
// IncidentRoutingSchemaVersion registry: kinds with a registered schema
// but no projection case here (for example
// incident_routing.applied_alert_route) would still move the generation
// fencing token and, on a zero observed_at, quarantine and block
// complete-generation pruning for a table they never write to.
func isSupportedKind(kind string) bool {
	switch kind {
	case factsincident.IncidentRoutingCoverageWarningFactKind,
		factsincident.IncidentRoutingObservedPagerDutyServiceFactKind,
		factsincident.IncidentRoutingObservedPagerDutyIntegrationFactKind,
		factsincident.IncidentRoutingObservedPagerDutyEscalationPolicyFactKind,
		factsincident.IncidentRoutingObservedPagerDutyScheduleFactKind,
		factsincident.IncidentRoutingObservedPagerDutyServiceDependencyFactKind,
		factsincident.IncidentRoutingAppliedPagerDutyResourceFactKind,
		factsincident.IncidentRecordFactKind,
		factsincident.IncidentAlertFactKind:
		return true
	default:
		return false
	}
}

// quarantineCountsByFamily splits quarantined facts between the two
// read-model tables so each row counter's quarantined outcome counts only
// facts bound for its own table: incident.record and incident.alert feed
// incidents_current; every incident_routing.* kind (including the coverage
// warning) feeds pagerduty_entities_current.
func quarantineCountsByFamily(quarantined []factdecode.QuarantinedFact) (entities int64, incidents int64) {
	for _, q := range quarantined {
		switch q.FactKind {
		case factsincident.IncidentRecordFactKind, factsincident.IncidentAlertFactKind:
			incidents++
		default:
			entities++
		}
	}
	return entities, incidents
}

func accumulateAlert(dst map[incidentKey]*alertBundle, env facts.Envelope, v incidentv1.IncidentAlert) {
	key := incidentKey{provider: firstNonBlank(v.Provider, "pagerduty"), incidentID: strings.TrimSpace(v.IncidentID)}
	b := dst[key]
	if b == nil {
		b = &alertBundle{
			provider:    key.provider,
			incidentID:  key.incidentID,
			serviceID:   deref(v.ServiceID),
			serviceName: deref(v.ServiceName),
			status:      deref(v.Status),
			severity:    deref(v.Severity),
			summary:     deref(v.Summary),
			ruleName:    deref(v.RuleName),
			createdAt:   parseRFC3339(deref(v.CreatedAt)),
			token:       env.FencingToken,
			observedAt:  env.ObservedAt,
		}
		dst[key] = b
	}
	if env.FencingToken > b.token {
		b.token = env.FencingToken
	}
	if env.ObservedAt.After(b.observedAt) {
		b.observedAt = env.ObservedAt
	}
	b.alerts = append(b.alerts, buildAlertSummary(v))
}

func mergeIncidentsAndAlerts(incidents map[incidentKey]pgpd.Incident, alerts map[incidentKey]*alertBundle) []pgpd.Incident {
	for key, bundle := range alerts {
		sort.Slice(bundle.alerts, func(i, j int) bool {
			return bundle.alerts[i].AlertID < bundle.alerts[j].AlertID
		})
		inc, exists := incidents[key]
		if !exists {
			inc = pgpd.Incident{
				Provider:        bundle.provider,
				IncidentID:      bundle.incidentID,
				FencingToken:    bundle.token,
				Title:           bundle.summary,
				Status:          bundle.status,
				Severity:        bundle.severity,
				ServiceID:       bundle.serviceID,
				ServiceName:     bundle.serviceName,
				TriggeredByRule: bundle.ruleName,
				CreatedAt:       bundle.createdAt,
				ObservedAt:      bundle.observedAt,
			}
		}
		inc.TriggeringAlerts = bundle.alerts
		if int32(len(bundle.alerts)) > inc.AlertCount {
			inc.AlertCount = int32(len(bundle.alerts))
		}
		if inc.TriggeredByRule == "" && bundle.ruleName != "" {
			inc.TriggeredByRule = bundle.ruleName
		}
		incidents[key] = inc
	}
	out := make([]pgpd.Incident, 0, len(incidents))
	for _, inc := range incidents {
		out = append(out, inc)
	}
	return out
}

func (p *Projector) record(ctx context.Context, req Request, res Result, elapsed time.Duration) {
	if p.Instruments != nil {
		p.Instruments.RecordPagerDutyEntityRows(ctx, "projected", res.EntitiesUpserted)
		p.Instruments.RecordPagerDutyEntityRows(ctx, "stale_skipped", res.EntitiesStaleSkipped)
		p.Instruments.RecordPagerDutyEntityRows(ctx, "deleted", res.EntitiesDeleted)
		p.Instruments.RecordPagerDutyEntityRows(ctx, "pruned", res.EntitiesPruned)
		entityQuarantined, incidentQuarantined := quarantineCountsByFamily(res.Quarantined)
		p.Instruments.RecordPagerDutyEntityRows(ctx, "quarantined", entityQuarantined)
		p.Instruments.RecordIncidentsCurrentRows(ctx, "projected", res.IncidentsUpserted)
		p.Instruments.RecordIncidentsCurrentRows(ctx, "stale_skipped", res.IncidentsStaleSkipped)
		p.Instruments.RecordIncidentsCurrentRows(ctx, "deleted", res.IncidentsDeleted)
		p.Instruments.RecordIncidentsCurrentRows(ctx, "pruned", res.IncidentsPruned)
		p.Instruments.RecordIncidentsCurrentRows(ctx, "quarantined", incidentQuarantined)
	}
	slog.InfoContext(ctx, "incident read model projection completed",
		slog.String("scope_id", req.ScopeID),
		slog.String("generation_id", req.GenerationID),
		slog.Int("entities_built", res.EntitiesBuilt),
		slog.Int64("entities_upserted", res.EntitiesUpserted),
		slog.Int64("entities_pruned", res.EntitiesPruned),
		slog.Int("incidents_built", res.IncidentsBuilt),
		slog.Int64("incidents_upserted", res.IncidentsUpserted),
		slog.Int64("incidents_pruned", res.IncidentsPruned),
		slog.Int("quarantined_count", len(res.Quarantined)),
		slog.Int("blocking_warning_count", res.BlockingWarnings),
		slog.Bool("complete", res.Complete),
		slog.Bool("superseded", res.Superseded),
		slog.String("prune_status", res.PruneStatus),
		slog.Float64("duration_seconds", elapsed.Seconds()),
	)
}
