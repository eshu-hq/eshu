// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/decode"
	workitemdecode "github.com/eshu-hq/eshu/go/internal/query/decode/workitem"
	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	incidentsql "github.com/eshu-hq/eshu/go/internal/query/incident/sql"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

func (s PostgresIncidentContextStore) readIncidentRoutingEvidence(
	ctx context.Context,
	incident model.IncidentContextIncident,
) ([]model.IncidentContextEvidenceEdge, error) {
	if strings.TrimSpace(incident.Service.ID) == "" && strings.TrimSpace(incident.Service.Summary) == "" {
		return nil, nil
	}
	declared, err := s.readIncidentDeclaredPagerDutyRouting(ctx, incident)
	if err != nil {
		return nil, err
	}
	applied, err := s.readIncidentAppliedPagerDutyRouting(ctx, incident)
	if err != nil {
		return nil, err
	}
	observed, err := s.readIncidentObservedPagerDutyRouting(ctx, incident)
	if err != nil {
		return nil, err
	}
	warnings, err := s.readIncidentRoutingCoverageWarnings(ctx, incident)
	if err != nil {
		return nil, err
	}
	return buildIncidentRoutingEvidence(incidentRoutingEvidenceInput{
		Incident: incident,
		Declared: declared,
		Applied:  applied,
		Observed: observed,
		Warnings: warnings,
	}), nil
}

func (s PostgresIncidentContextStore) readIncidentDeclaredPagerDutyRouting(
	ctx context.Context,
	incident model.IncidentContextIncident,
) ([]incidentDeclaredPagerDutyRouting, error) {
	serviceName := strings.TrimSpace(incident.Service.Summary)
	if serviceName == "" {
		return nil, nil
	}
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() {
		return nil, nil
	}
	// The grant binds in SQL before the limit (#11852): without it,
	// out-of-grant rows fill the LIMIT window and hide in-grant rows from a
	// scoped caller. declaredRoutingRowAllowed below stays as defense in depth.
	rows, err := s.queryer().QueryContext(
		ctx,
		incidentsql.ListDeclaredPagerDutyRoutingQuery,
		serviceName,
		incidentRuntimeEvidenceLimit+1,
		array.Of(access.GrantedRepositoryIDs()),
		array.Of(access.GrantedScopeIDs()),
	)
	if err != nil {
		return nil, fmt.Errorf("list incident declared pagerduty routing: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]incidentDeclaredPagerDutyRouting, 0)
	for rows.Next() {
		var item incidentDeclaredPagerDutyRouting
		var metadataBytes []byte
		var endLine int
		if err := rows.Scan(
			&item.EntityID,
			&item.RepoID,
			&item.RelativePath,
			&item.EntityName,
			&item.StartLine,
			&endLine,
			&metadataBytes,
		); err != nil {
			return nil, fmt.Errorf("scan declared pagerduty routing: %w", err)
		}
		var metadata map[string]any
		if err := json.Unmarshal(metadataBytes, &metadata); err != nil {
			return nil, fmt.Errorf("decode declared pagerduty routing metadata: %w", err)
		}
		item.DeclarationKind = querycontract.StringVal(metadata, "declaration_kind")
		item.SourceClass = querycontract.StringVal(metadata, "source_class")
		item.Outcome = querycontract.StringVal(metadata, "outcome")
		item.ServiceName = querycontract.StringVal(metadata, "service_name")
		item.ServiceNameResolution = querycontract.StringVal(metadata, "service_name_resolution")
		item.EscalationPolicy = querycontract.StringVal(metadata, "escalation_policy")
		item.Environment = querycontract.StringVal(metadata, "environment")
		item.Workspace = querycontract.StringVal(metadata, "workspace")
		item.RedactionState = querycontract.StringVal(metadata, "redaction_state")
		item.UnsupportedReason = querycontract.StringVal(metadata, "unsupported_reason")
		item.DuplicateServiceName = querycontract.BoolVal(metadata, "duplicate_service_name")
		if !declaredRoutingRowAllowed(item.RepoID, access) {
			continue
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("scan declared pagerduty routing rows: %w", err)
	}
	return out, nil
}

func (s PostgresIncidentContextStore) readIncidentAppliedPagerDutyRouting(
	ctx context.Context,
	incident model.IncidentContextIncident,
) ([]incidentAppliedPagerDutyRouting, error) {
	serviceID := strings.TrimSpace(incident.Service.ID)
	serviceFingerprint := incidentRoutingShortFingerprint(incident.Service.Summary)
	if serviceID == "" && serviceFingerprint == "" {
		return nil, nil
	}
	// Applied routing matches Terraform state facts in every state scope and
	// no grant names a state scope, so a scoped caller reads none (access.go).
	if querycontract.RepositoryAccessFilterFromContext(ctx).Scoped() {
		return nil, nil
	}
	rows, err := s.queryIncidentContextRows(
		ctx,
		incidentsql.ListAppliedPagerDutyRoutingQuery,
		serviceID,
		serviceFingerprint,
		incidentRuntimeEvidenceLimit+1,
	)
	if err != nil {
		return nil, fmt.Errorf("list incident applied pagerduty routing: %w", err)
	}
	out := make([]incidentAppliedPagerDutyRouting, 0, len(rows))
	for _, row := range rows {
		decoded, ok := buildIncidentAppliedPagerDutyRouting(row)
		if !ok {
			continue
		}
		out = append(out, decoded)
	}
	return out, nil
}

func (s PostgresIncidentContextStore) readIncidentObservedPagerDutyRouting(
	ctx context.Context,
	incident model.IncidentContextIncident,
) ([]incidentObservedPagerDutyRouting, error) {
	serviceID := strings.TrimSpace(incident.Service.ID)
	serviceFingerprint := incidentRoutingConfigFingerprint(incident.Service.Summary)
	if serviceID == "" && serviceFingerprint == "" {
		return nil, nil
	}
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() || (access.Scoped() && strings.TrimSpace(incident.ScopeID) == "") {
		return nil, nil
	}
	// Scoped callers bind the incident anchor's own scope in SQL before the
	// limit (#11852) so foreign PagerDuty scopes cannot fill the LIMIT window.
	// observedRoutingRowAllowed below stays as defense in depth.
	scopeID := ""
	if access.Scoped() {
		scopeID = strings.TrimSpace(incident.ScopeID)
	}
	rows, err := s.queryIncidentContextRows(
		ctx,
		incidentsql.ListObservedPagerDutyRoutingQuery,
		serviceID,
		serviceFingerprint,
		incidentRuntimeEvidenceLimit+1,
		scopeID,
	)
	if err != nil {
		return nil, fmt.Errorf("list incident observed pagerduty routing: %w", err)
	}
	out := make([]incidentObservedPagerDutyRouting, 0, len(rows))
	for _, row := range rows {
		if !observedRoutingRowAllowed(row, incident, access) {
			continue
		}
		decoded, ok := buildIncidentObservedPagerDutyRouting(row)
		if !ok {
			continue
		}
		out = append(out, decoded)
	}
	return out, nil
}

func (s PostgresIncidentContextStore) readIncidentRoutingCoverageWarnings(
	ctx context.Context,
	incident model.IncidentContextIncident,
) ([]incidentRoutingCoverageWarning, error) {
	if strings.TrimSpace(incident.ScopeID) == "" || querycontract.RepositoryAccessFilterFromContext(ctx).Empty() {
		return nil, nil
	}
	rows, err := s.queryIncidentContextRows(
		ctx,
		incidentsql.ListRoutingCoverageWarningsQuery,
		incident.ScopeID,
		incident.Service.ID,
		incidentRuntimeEvidenceLimit+1,
	)
	if err != nil {
		return nil, fmt.Errorf("list incident routing coverage warnings: %w", err)
	}
	out := make([]incidentRoutingCoverageWarning, 0, len(rows))
	for _, row := range rows {
		decoded, ok := buildIncidentRoutingCoverageWarning(row)
		if !ok {
			continue
		}
		out = append(out, decoded)
	}
	return out, nil
}

// buildIncidentAppliedPagerDutyRouting decodes one
// incident_routing.applied_pagerduty_resource fact row through the typed
// sdk/go/factschema/incident/v1 seam (decodeIncidentRoutingAppliedPagerDutyResource)
// and shapes it into the read model's incidentAppliedPagerDutyRouting. ok is
// false when the fact failed typed decode (a missing required routing field);
// the caller drops the row rather than emit an empty-identity routing entry.
func buildIncidentAppliedPagerDutyRouting(row incidentContextFactRow) (incidentAppliedPagerDutyRouting, bool) {
	resource, err := decodeIncidentRoutingAppliedPagerDutyResource(incidentContextDecodeInput{
		FactID: row.FactID, SchemaVersion: row.SchemaVersion, Payload: row.Payload,
	})
	if err != nil {
		logIncidentContextDecodeDrop(err)
		return incidentAppliedPagerDutyRouting{}, false
	}
	return incidentAppliedPagerDutyRouting{
		FactID:                    row.FactID,
		SourceClass:               resource.SourceClass,
		SourceKind:                resource.SourceKind,
		Outcome:                   resource.Outcome,
		ResourceClass:             resource.ResourceClass,
		ProviderObjectID:          decode.DerefString(resource.ProviderObjectID),
		NameFingerprint:           decode.DerefString(resource.NameFingerprint),
		EscalationPolicyReference: decode.DerefString(resource.EscalationPolicyReference),
		TerraformStateAddress:     resource.TerraformStateAddress,
		ProviderAddress:           resource.ProviderAddress,
		ModuleAddress:             resource.ModuleAddress,
		StateGenerationID:         resource.StateGenerationID,
		DeclaredMatchState:        resource.DeclaredMatchState,
		RedactionState:            resource.RedactionState,
		ObservedAt:                formatIncidentContextTime(row.ObservedAt),
	}, true
}

// buildIncidentObservedPagerDutyRouting decodes one
// incident_routing.observed_pagerduty_service fact row through the typed seam
// (decodeIncidentRoutingObservedPagerDutyService) and shapes it into the read
// model's incidentObservedPagerDutyRouting. ok is false when the fact failed
// typed decode; the caller drops the row.
func buildIncidentObservedPagerDutyRouting(row incidentContextFactRow) (incidentObservedPagerDutyRouting, bool) {
	service, err := decodeIncidentRoutingObservedPagerDutyService(incidentContextDecodeInput{
		FactID: row.FactID, SchemaVersion: row.SchemaVersion, Payload: row.Payload,
	})
	if err != nil {
		logIncidentContextDecodeDrop(err)
		return incidentObservedPagerDutyRouting{}, false
	}
	return incidentObservedPagerDutyRouting{
		FactID:                    row.FactID,
		SourceClass:               service.SourceClass,
		SourceKind:                service.SourceKind,
		Outcome:                   service.Outcome,
		ServiceID:                 service.ServiceID,
		ProviderObjectID:          service.ProviderObjectID,
		NameFingerprint:           decode.DerefString(service.NameFingerprint),
		Status:                    decode.DerefString(service.Status),
		EscalationPolicyReference: decode.DerefString(service.EscalationPolicyReference),
		DeclaredMatchState:        service.DeclaredMatchState,
		DriftCandidateReason:      decode.DerefString(service.DriftCandidateReason),
		RedactionState:            service.RedactionState,
		SourceURL:                 decode.DerefString(service.SourceURL),
		Disabled:                  workitemdecode.DerefBool(service.Disabled),
		Deleted:                   workitemdecode.DerefBool(service.Deleted),
		ManuallyCreated:           workitemdecode.DerefBool(service.ManuallyCreated),
		ObservedAt:                formatIncidentContextTime(row.ObservedAt),
	}, true
}

// buildIncidentRoutingCoverageWarning decodes one
// incident_routing.coverage_warning fact row through the typed seam
// (decodeIncidentRoutingCoverageWarning) and shapes it into the read model's
// incidentRoutingCoverageWarning. ok is false when the fact failed typed
// decode; the caller drops the row.
func buildIncidentRoutingCoverageWarning(row incidentContextFactRow) (incidentRoutingCoverageWarning, bool) {
	warning, err := decodeIncidentRoutingCoverageWarning(incidentContextDecodeInput{
		FactID: row.FactID, SchemaVersion: row.SchemaVersion, Payload: row.Payload,
	})
	if err != nil {
		logIncidentContextDecodeDrop(err)
		return incidentRoutingCoverageWarning{}, false
	}
	return incidentRoutingCoverageWarning{
		FactID:           row.FactID,
		SourceClass:      warning.SourceClass,
		SourceKind:       warning.SourceKind,
		Reason:           warning.Reason,
		ResourceClass:    decode.DerefString(warning.ResourceClass),
		ProviderObjectID: decode.DerefString(warning.ProviderObjectID),
		ObservedAt:       formatIncidentContextTime(row.ObservedAt),
	}, true
}
