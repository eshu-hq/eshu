// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const (
	// EnrichmentMaxAssets bounds the observability assets (dashboards + alert
	// rules) attached to one cross-domain enrichment section. Full lists stay
	// reachable through GET /api/v0/observability/{dashboards,rules,signals}.
	EnrichmentMaxAssets = 25
	// EnrichmentMaxObservedCalls bounds the OBSERVED_CALLS edges attached to
	// one cross-domain enrichment section.
	EnrichmentMaxObservedCalls = 25
	// EnrichmentSectionSource names the read model an observability enrichment
	// section comes from.
	EnrichmentSectionSource = "observability_assets_current"
)

// enrichmentAssetKinds is the asset_kind set fetched when enriching a
// repository, workload, graph target, or incident with dashboards and alert
// rules (matching the #12236 topology node types that the graph binder emits).
var enrichmentAssetKinds = []string{
	AssetKindDashboard,
	AssetKindAlertRule,
}

// EnrichmentSectionStatus reports why an observability enrichment section
// carries its attached items.
type EnrichmentSectionStatus string

// Observability enrichment section states.
const (
	// EnrichmentStatusAttached means at least one graph binding or observed
	// call resolved and the caller-visible items are attached.
	EnrichmentStatusAttached EnrichmentSectionStatus = "attached"
	// EnrichmentStatusNoBinding means no #12236 observability edges link to the
	// requested entity.
	EnrichmentStatusNoBinding EnrichmentSectionStatus = "no_binding"
	// EnrichmentStatusNotGranted means a scoped caller has no grants, or its
	// grant excludes the requested repository; nothing was read.
	EnrichmentStatusNotGranted EnrichmentSectionStatus = "not_granted"
	// EnrichmentStatusUnavailable means the asset store or graph binder is not
	// wired in this runtime.
	EnrichmentStatusUnavailable EnrichmentSectionStatus = "unavailable"
	// EnrichmentStatusReadFailed means the graph binding or Postgres lookup
	// failed; the caller records the error and keeps serving its own answer.
	EnrichmentStatusReadFailed EnrichmentSectionStatus = "read_failed"
)

// EnrichmentSection is the bounded observability context block attached to
// repository, workload, entity, and incident answers. All slices are non-nil.
type EnrichmentSection struct {
	Status           EnrichmentSectionStatus `json:"status"`
	Source           string                  `json:"source"`
	Dashboards       []AssetRow              `json:"dashboards"`
	AlertRules       []AssetRow              `json:"alert_rules"`
	FiringAlertCount int                     `json:"firing_alert_count"`
	ObservedCalls    []ObservedCall          `json:"observed_calls"`
	Count            int                     `json:"count"`
	Limit            int                     `json:"limit"`
	Truncated        bool                    `json:"truncated"`
	BindingTruncated bool                    `json:"binding_truncated"`
}

// Map returns the section as a JSON-ready map for map-shaped payloads.
func (s EnrichmentSection) Map() map[string]any {
	return map[string]any{
		"status":             string(s.Status),
		"source":             s.Source,
		"dashboards":         nonNilAssetRows(s.Dashboards),
		"alert_rules":        nonNilAssetRows(s.AlertRules),
		"firing_alert_count": s.FiringAlertCount,
		"observed_calls":     nonNilObservedCalls(s.ObservedCalls),
		"count":              s.Count,
		"limit":              s.Limit,
		"truncated":          s.Truncated,
		"binding_truncated":  s.BindingTruncated,
	}
}

func newEnrichmentSection(status EnrichmentSectionStatus) EnrichmentSection {
	return EnrichmentSection{
		Status:        status,
		Source:        EnrichmentSectionSource,
		Dashboards:    []AssetRow{},
		AlertRules:    []AssetRow{},
		ObservedCalls: []ObservedCall{},
		Limit:         EnrichmentMaxAssets,
	}
}

// ObservabilityEnricher attaches bounded observability dashboards, alert
// rules, firing alert counts, and OBSERVED_CALLS edges to cross-domain query
// responses. The zero value reports EnrichmentStatusUnavailable.
type ObservabilityEnricher struct {
	Store  ObservabilityAssetStore
	Binder AssetBinder
}

// NewObservabilityEnricher builds the enricher over a guarded query-only
// Postgres reader and the canonical Neo4j graph. A nil reader or nil graph
// leaves the corresponding field nil so callers receive
// EnrichmentStatusUnavailable instead of failing their primary response.
func NewObservabilityEnricher(reader db.Queryer, graph querycontract.GraphQuery) ObservabilityEnricher {
	var enricher ObservabilityEnricher
	if reader != nil {
		enricher.Store = NewPostgresAssetStoreWithReadStore(reader)
	}
	if graph != nil {
		enricher.Binder = GraphAssetBinder{Graph: graph}
	}
	return enricher
}

// ForRepository returns the bounded observability context bound to repoID via
// DOCUMENTED_IN, OWNED_BY_REPO + PAGES_SERVICE, and repository workloads.
func (e ObservabilityEnricher) ForRepository(ctx context.Context, repoID string, grant AssetGrant) (EnrichmentSection, error) {
	if e.Store == nil || e.Binder == nil {
		return newEnrichmentSection(EnrichmentStatusUnavailable), nil
	}
	repoID = strings.TrimSpace(repoID)
	if repoID == "" {
		return newEnrichmentSection(EnrichmentStatusNoBinding), nil
	}
	if grant.Empty() || !grant.allowsID(repoID) {
		return newEnrichmentSection(EnrichmentStatusNotGranted), nil
	}
	binding, err := e.Binder.BindRepoAssets(ctx, repoID, grant, enrichmentAssetKinds, GraphBindingMaxAssets)
	if err != nil {
		return newEnrichmentSection(EnrichmentStatusReadFailed), fmt.Errorf("bind observability assets for repository: %w", err)
	}
	if binding.NotGranted {
		return newEnrichmentSection(EnrichmentStatusNotGranted), nil
	}
	calls, err := e.Binder.ListRepoObservedCalls(ctx, repoID, grant, EnrichmentMaxObservedCalls)
	if err != nil {
		section := newEnrichmentSection(EnrichmentStatusReadFailed)
		section.BindingTruncated = binding.Truncated
		return section, fmt.Errorf("list observed calls for repository: %w", err)
	}
	return e.assemble(ctx, binding, calls, grant)
}

// ForWorkload returns the bounded observability context bound to workloadID
// via OBSERVES_WORKLOAD, MONITORS_WORKLOAD, TRACES_WORKLOAD, and
// OBSERVED_CALLS.
func (e ObservabilityEnricher) ForWorkload(ctx context.Context, workloadID string, grant AssetGrant) (EnrichmentSection, error) {
	if e.Store == nil || e.Binder == nil {
		return newEnrichmentSection(EnrichmentStatusUnavailable), nil
	}
	workloadID = strings.TrimSpace(workloadID)
	if workloadID == "" {
		return newEnrichmentSection(EnrichmentStatusNoBinding), nil
	}
	if grant.Empty() {
		return newEnrichmentSection(EnrichmentStatusNotGranted), nil
	}
	binding, err := e.Binder.BindWorkloadAssets(ctx, workloadID, grant, enrichmentAssetKinds, GraphBindingMaxAssets)
	if err != nil {
		return newEnrichmentSection(EnrichmentStatusReadFailed), fmt.Errorf("bind observability assets for workload: %w", err)
	}
	if binding.NotGranted {
		return newEnrichmentSection(EnrichmentStatusNotGranted), nil
	}
	calls, err := e.Binder.ListWorkloadObservedCalls(ctx, workloadID, grant, EnrichmentMaxObservedCalls)
	if err != nil {
		section := newEnrichmentSection(EnrichmentStatusReadFailed)
		section.BindingTruncated = binding.Truncated
		return section, fmt.Errorf("list observed calls for workload: %w", err)
	}
	return e.assemble(ctx, binding, calls, grant)
}

// ForGraphTarget returns the bounded observability context for a resolved
// graph node identified by targetLabel and targetUID, falling back to repoID
// when the label has no direct #12236 observability edges.
func (e ObservabilityEnricher) ForGraphTarget(ctx context.Context, targetLabel, targetUID, repoID string, grant AssetGrant) (EnrichmentSection, error) {
	if e.Store == nil || e.Binder == nil {
		return newEnrichmentSection(EnrichmentStatusUnavailable), nil
	}
	if grant.Empty() {
		return newEnrichmentSection(EnrichmentStatusNotGranted), nil
	}
	targetLabel = strings.TrimSpace(targetLabel)
	targetUID = strings.TrimSpace(targetUID)
	repoID = strings.TrimSpace(repoID)

	switch targetLabel {
	case "Workload", "KubernetesWorkload":
		if targetUID != "" {
			return e.ForWorkload(ctx, targetUID, grant)
		}
	case "Repository":
		if targetUID != "" {
			return e.ForRepository(ctx, targetUID, grant)
		}
	case "KubernetesNamespace":
		if targetUID != "" {
			binding, err := e.Binder.BindNamespaceAssets(ctx, targetUID, grant, enrichmentAssetKinds, GraphBindingMaxAssets)
			if err != nil {
				return newEnrichmentSection(EnrichmentStatusReadFailed), fmt.Errorf("bind observability assets for namespace: %w", err)
			}
			return e.assemble(ctx, binding, ObservedCallResult{Calls: []ObservedCall{}}, grant)
		}
	case "PagerDutyService":
		if targetUID != "" {
			return e.ForIncident(ctx, targetUID, "", grant)
		}
	case "Incident":
		if targetUID != "" {
			binding, err := e.Binder.BindIncidentUIDAssets(ctx, targetUID, grant, GraphBindingMaxAssets)
			if err != nil {
				return newEnrichmentSection(EnrichmentStatusReadFailed), fmt.Errorf("bind observability assets for incident: %w", err)
			}
			return e.assemble(ctx, binding, ObservedCallResult{Calls: []ObservedCall{}}, grant)
		}
	case "TempoService":
		if targetUID != "" {
			calls, err := e.Binder.ListTempoServiceObservedCalls(ctx, targetUID, grant, EnrichmentMaxObservedCalls)
			if err != nil {
				return newEnrichmentSection(EnrichmentStatusReadFailed), fmt.Errorf("list observed calls for tempo service: %w", err)
			}
			return e.assemble(ctx, AssetBinding{Keys: []AssetKey{}}, calls, grant)
		}
	}

	if repoID != "" {
		return e.ForRepository(ctx, repoID, grant)
	}
	return newEnrichmentSection(EnrichmentStatusNoBinding), nil
}

// ForIncident returns the bounded observability context for an incident anchored
// by pagerdutyServiceID (PAGES_SERVICE and supported-workload dashboards/rules)
// and/or incidentID (Incident.uid -> TRIGGERED_BY_RULE).
func (e ObservabilityEnricher) ForIncident(ctx context.Context, pagerdutyServiceID, incidentID string, grant AssetGrant) (EnrichmentSection, error) {
	if e.Store == nil || e.Binder == nil {
		return newEnrichmentSection(EnrichmentStatusUnavailable), nil
	}
	pagerdutyServiceID = strings.TrimSpace(pagerdutyServiceID)
	incidentID = strings.TrimSpace(incidentID)
	if pagerdutyServiceID == "" && incidentID == "" {
		return newEnrichmentSection(EnrichmentStatusNoBinding), nil
	}
	if grant.Empty() {
		return newEnrichmentSection(EnrichmentStatusNotGranted), nil
	}
	binding, err := e.Binder.BindIncidentAssets(ctx, pagerdutyServiceID, incidentID, grant, GraphBindingMaxAssets)
	if err != nil {
		return newEnrichmentSection(EnrichmentStatusReadFailed), fmt.Errorf("bind observability assets for incident: %w", err)
	}
	if binding.NotGranted {
		return newEnrichmentSection(EnrichmentStatusNotGranted), nil
	}
	calls := ObservedCallResult{Calls: []ObservedCall{}}
	if pagerdutyServiceID != "" {
		calls, err = e.Binder.ListPagerDutyServiceObservedCalls(ctx, pagerdutyServiceID, grant, EnrichmentMaxObservedCalls)
		if err != nil {
			section := newEnrichmentSection(EnrichmentStatusReadFailed)
			section.BindingTruncated = binding.Truncated
			return section, fmt.Errorf("list observed calls for incident service: %w", err)
		}
	}
	return e.assemble(ctx, binding, calls, grant)
}

func (e ObservabilityEnricher) assemble(
	ctx context.Context,
	binding AssetBinding,
	calls ObservedCallResult,
	grant AssetGrant,
) (EnrichmentSection, error) {
	if binding.NotGranted || calls.NotGranted {
		return newEnrichmentSection(EnrichmentStatusNotGranted), nil
	}
	if len(binding.Keys) == 0 && len(calls.Calls) == 0 {
		return newEnrichmentSection(EnrichmentStatusNoBinding), nil
	}

	section := newEnrichmentSection(EnrichmentStatusAttached)
	section.BindingTruncated = binding.Truncated
	section.ObservedCalls = nonNilObservedCalls(calls.Calls)
	if calls.Truncated {
		section.Truncated = true
	}

	if len(binding.Keys) > 0 {
		rows, err := e.Store.LookupAssets(ctx, AssetLookup{
			Keys:       binding.Keys,
			AssetKinds: enrichmentAssetKinds,
			Grant:      grant,
			Limit:      EnrichmentMaxAssets + 1,
		})
		if err != nil {
			failed := newEnrichmentSection(EnrichmentStatusReadFailed)
			failed.BindingTruncated = binding.Truncated
			return failed, fmt.Errorf("lookup bound observability assets: %w", err)
		}
		if len(rows) > EnrichmentMaxAssets {
			rows = rows[:EnrichmentMaxAssets]
			section.Truncated = true
		}
		for _, r := range rows {
			r.MetadataSummary = SanitizeMetadataSummary(r.MetadataSummary)
			switch r.AssetKind {
			case AssetKindDashboard:
				section.Dashboards = append(section.Dashboards, r)
			case AssetKindAlertRule, AssetKindRecordingRule, AssetKindActiveAlert:
				section.AlertRules = append(section.AlertRules, r)
			}
		}
		section.FiringAlertCount = countFiringAlerts(rows)
	}

	section.Count = len(section.Dashboards) + len(section.AlertRules) + len(section.ObservedCalls)
	return section, nil
}

func countFiringAlerts(rows []AssetRow) int {
	total := 0
	for _, r := range rows {
		switch r.AssetKind {
		case AssetKindActiveAlert:
			state := strings.ToLower(strings.TrimSpace(r.State))
			if state == "" || state == "firing" || state == "active" || state == "alerting" {
				total++
			}
		case AssetKindAlertRule:
			if n := activeAlertCountFromSummary(r.MetadataSummary); n > 0 {
				total += n
				continue
			}
			state := strings.ToLower(strings.TrimSpace(r.State))
			if state == "firing" || state == "alerting" {
				total++
			}
		}
	}
	return total
}

func activeAlertCountFromSummary(summary map[string]any) int {
	if len(summary) == 0 {
		return 0
	}
	switch v := summary["active_alert_count"].(type) {
	case int:
		if v > 0 {
			return v
		}
	case int64:
		if v > 0 {
			return int(v)
		}
	case float64:
		if v > 0 {
			return int(v)
		}
	}
	return 0
}

func nonNilAssetRows(in []AssetRow) []AssetRow {
	if in == nil {
		return []AssetRow{}
	}
	return in
}

func nonNilObservedCalls(in []ObservedCall) []ObservedCall {
	if in == nil {
		return []ObservedCall{}
	}
	return in
}
