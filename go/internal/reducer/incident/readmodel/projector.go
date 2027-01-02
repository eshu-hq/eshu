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

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	pgpd "github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Writer persists one committed scope generation of PagerDuty entities and
// incidents. *pgpd.Store implements it.
type Writer interface {
	ReplaceScopeGeneration(ctx context.Context, write pgpd.GenerationWrite) (pgpd.WriteResult, error)
	// ProbeScope answers the #12436 zero-refresh probe for one scope
	// generation: whether the scope owns any pagerduty_entities_current or incidents_current row, and whether a different
	// generation is active.
	ProbeScope(ctx context.Context, scopeID, generationID string) (pgpd.ScopeProbe, error)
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
	Quarantined      []decode.QuarantinedFact
}

// Projector decodes PagerDuty incident_routing.* and incident.* facts and
// persists pagerduty_entities_current and incidents_current.
type Projector struct {
	Writer      Writer
	Instruments *telemetry.Instruments
	// Clock measures projection duration for telemetry. Nil falls back to
	// clock.System() so replay and tests can inject a deterministic clock.
	Clock clock.Clock
}

func (p *Projector) now() time.Time {
	if p.Clock != nil {
		return p.Clock.Now()
	}
	return clock.System().Now()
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

// ScopeProbe is the #12436 zero-refresh probe answer; see
// [pgpd.ScopeProbe].
type ScopeProbe = pgpd.ScopeProbe

// ProbeScope answers the #12436 zero-refresh probe for one scope generation.
// The reducer's zero-refresh path calls it under the scope's conflict lease:
// a superseded generation is acked without touching the graph or the read
// model, a scope with no prior rows is acked as a no-op, and only a scope
// with prior rows on its active generation is pruned.
func (p *Projector) ProbeScope(ctx context.Context, scopeID, generationID string) (ScopeProbe, error) {
	if p == nil || p.Writer == nil {
		return ScopeProbe{}, fmt.Errorf("incident read model projector writer is required")
	}
	probe, err := p.Writer.ProbeScope(ctx, scopeID, generationID)
	if err != nil {
		return ScopeProbe{}, fmt.Errorf("probe incident read model rows: %w", err)
	}
	return probe, nil
}

// Project decodes the generation's PagerDuty and incident facts, quarantines
// malformed payloads, correlates incident.alert summaries onto their parent
// incidents, and persists both read-model tables atomically.
func (p *Projector) Project(ctx context.Context, req Request) (Result, error) {
	if p == nil || p.Writer == nil {
		return Result{}, fmt.Errorf("incident read model projector writer is required")
	}
	start := p.now()
	acc := newAccumulation()
	for _, env := range req.Envelopes {
		if err := acc.add(env); err != nil {
			return Result{}, err
		}
	}

	incidents := mergeIncidentsAndAlerts(acc.incidentsByKey, acc.alertsByIncident, acc.tombstonedAlerts)
	complete := req.ReconcileComplete && acc.blocking == 0 && len(acc.quarantined) == 0
	written, err := p.Writer.ReplaceScopeGeneration(ctx, pgpd.GenerationWrite{
		ScopeID:           req.ScopeID,
		GenerationID:      req.GenerationID,
		Entities:          acc.entities,
		EntityDeletions:   acc.entityDeletions,
		Incidents:         incidents,
		IncidentDeletions: acc.incidentDeletions,
		Complete:          complete,
		FencingToken:      acc.maxToken,
		HasFencingToken:   acc.hasToken,
		PruneWatermark:    acc.minObserved,
	})
	if err != nil {
		return Result{}, fmt.Errorf("write pagerduty_entities_current and incidents_current: %w", err)
	}
	res := Result{
		WriteResult:      written,
		EntitiesBuilt:    len(acc.entities),
		IncidentsBuilt:   len(incidents),
		Complete:         complete,
		BlockingWarnings: acc.blocking,
		Quarantined:      acc.quarantined,
	}
	p.record(ctx, req, res, p.now().Sub(start))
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
		factsincident.IncidentRoutingObservedServiceFactKind,
		factsincident.IncidentRoutingObservedIntegrationFactKind,
		factsincident.IncidentRoutingObservedEscalationPolicyFactKind,
		factsincident.IncidentRoutingObservedScheduleFactKind,
		factsincident.IncidentRoutingObservedServiceDependencyFactKind,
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
func quarantineCountsByFamily(quarantined []decode.QuarantinedFact) (entities int64, incidents int64) {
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

func mergeIncidentsAndAlerts(incidents map[incidentKey]pgpd.Incident, alerts map[incidentKey]*alertBundle, tombstoned map[incidentKey]map[string]struct{}) []pgpd.Incident {
	for key, bundle := range alerts {
		if deleted := tombstoned[key]; len(deleted) > 0 {
			live := bundle.alerts[:0]
			for _, alert := range bundle.alerts {
				if _, gone := deleted[alert.AlertID]; !gone {
					live = append(live, alert)
				}
			}
			bundle.alerts = live
		}
		inc, exists := incidents[key]
		if len(bundle.alerts) == 0 && !exists {
			// Every alert for this incident was tombstoned and no
			// incident record carries it: nothing truthful remains to
			// synthesize an incident row from.
			continue
		}
		sort.Slice(bundle.alerts, func(i, j int) bool {
			return bundle.alerts[i].AlertID < bundle.alerts[j].AlertID
		})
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
		if n := clampInt32(int64(len(bundle.alerts))); n > inc.AlertCount {
			inc.AlertCount = n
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
