// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/pagerdutyentities"
)

// fleetQueryExecMode plans every fleet read with its bound values so dynamic
// filter combinations (trigram ILIKE, GIN team_ids @>, JSONB containment,
// partial indexes) retain custom plans instead of switching to a generic plan
// on the sixth execution (#9586).
const fleetQueryExecMode = pgx.QueryExecModeCacheDescribe

// PostgresFleetStore reads incidents_current and pagerduty_entities_current
// through a guarded query-only Postgres connection.
type PostgresFleetStore struct {
	reader db.Queryer
}

// NewPostgresFleetStoreWithReadStore constructs a PostgresFleetStore over a
// guarded query-only reader.
func NewPostgresFleetStoreWithReadStore(reader db.Queryer) PostgresFleetStore {
	return PostgresFleetStore{reader: reader}
}

// ListIncidents returns one bounded keyset-ordered page from incidents_current.
// A scoped caller with an empty grant receives an empty slice without querying
// Postgres.
func (s PostgresFleetStore) ListIncidents(ctx context.Context, f FleetIncidentFilter) ([]FleetIncidentRow, error) {
	if s.reader == nil {
		return nil, errFleetStoreUnconfigured
	}
	if f.Limit <= 0 || f.Limit > FleetMaxLimit+1 {
		return nil, fmt.Errorf("%w: limit must be between 1 and %d", errInvalidFleetFilter, FleetMaxLimit)
	}
	if f.Grant.empty() {
		return []FleetIncidentRow{}, nil
	}
	query, args, err := BuildListIncidentsQuery(f)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, query, withFleetExecMode(args)...)
	if err != nil {
		return nil, fmt.Errorf("list fleet incidents: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]FleetIncidentRow, 0, f.Limit)
	for rows.Next() {
		row, err := scanFleetIncidentRow(rows)
		if err != nil {
			return nil, fmt.Errorf("list fleet incidents: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list fleet incidents: %w", err)
	}
	return out, nil
}

// ListPagerDutyEntities returns one bounded keyset-ordered page from
// pagerduty_entities_current. A scoped caller with an empty grant receives an
// empty slice without querying Postgres.
func (s PostgresFleetStore) ListPagerDutyEntities(ctx context.Context, f FleetEntityFilter) ([]FleetEntityRow, error) {
	if s.reader == nil {
		return nil, errFleetStoreUnconfigured
	}
	if f.Limit <= 0 || f.Limit > FleetMaxLimit+1 {
		return nil, fmt.Errorf("%w: limit must be between 1 and %d", errInvalidFleetFilter, FleetMaxLimit)
	}
	if f.Grant.empty() {
		return []FleetEntityRow{}, nil
	}
	query, args, err := BuildListPagerDutyEntitiesQuery(f)
	if err != nil {
		return nil, err
	}
	rows, err := s.reader.QueryContext(ctx, query, withFleetExecMode(args)...)
	if err != nil {
		return nil, fmt.Errorf("list pagerduty entities: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]FleetEntityRow, 0, f.Limit)
	for rows.Next() {
		row, err := scanFleetEntityRow(rows)
		if err != nil {
			return nil, fmt.Errorf("list pagerduty entities: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list pagerduty entities: %w", err)
	}
	return out, nil
}

func scanFleetIncidentRow(rows db.Rows) (FleetIncidentRow, error) {
	var r FleetIncidentRow
	var teamIDs, teamNames []string
	var alertsText string
	var createdAt, updatedAt, resolvedAt sql.NullTime
	if err := rows.Scan(
		&r.ScopeID, &r.Provider, &r.IncidentID, &r.IncidentNumber, &r.Title,
		&r.Status, &r.Severity, &r.Urgency,
		&r.ServiceID, &r.ServiceName, &r.EscalationPolicyID, &r.EscalationPolicyName,
		array.Of(&teamIDs), array.Of(&teamNames),
		&r.AlertCount, &r.TriggeredByRule, &r.SanitizedHTMLURL,
		&alertsText, &createdAt, &updatedAt, &resolvedAt, &r.ObservedAt,
	); err != nil {
		return FleetIncidentRow{}, err
	}
	r.TeamIDs = nonNilFleetStrings(teamIDs)
	r.TeamNames = nonNilFleetStrings(teamNames)
	r.TriggeringAlerts = []pagerdutyentities.TriggeringAlertSummary{}
	if alertsText != "" {
		if err := json.Unmarshal([]byte(alertsText), &r.TriggeringAlerts); err != nil {
			return FleetIncidentRow{}, fmt.Errorf("decode triggering_alerts for %s/%s: %w", r.ScopeID, r.IncidentID, err)
		}
		if r.TriggeringAlerts == nil {
			r.TriggeringAlerts = []pagerdutyentities.TriggeringAlertSummary{}
		}
	}
	r.CreatedAt = nullTimePtr(createdAt)
	r.IncidentUpdatedAt = nullTimePtr(updatedAt)
	r.ResolvedAt = nullTimePtr(resolvedAt)
	r.ObservedAt = r.ObservedAt.UTC()
	return r, nil
}

func scanFleetEntityRow(rows db.Rows) (FleetEntityRow, error) {
	var r FleetEntityRow
	var teamIDs, teamNames []string
	var metadataText string
	if err := rows.Scan(
		&r.ScopeID, &r.EntityKind, &r.EntityID, &r.Provider, &r.Name, &r.Description,
		&r.ServiceID, &r.ServiceName, &r.EscalationPolicyID, &r.EscalationPolicyName,
		&r.VendorID, &r.VendorName, &r.ServiceType, &r.SupportingServiceID,
		array.Of(&teamIDs), array.Of(&teamNames), &r.SanitizedHTMLURL, &metadataText, &r.ObservedAt,
	); err != nil {
		return FleetEntityRow{}, err
	}
	r.TeamIDs = nonNilFleetStrings(teamIDs)
	r.TeamNames = nonNilFleetStrings(teamNames)
	r.MetadataSummary = map[string]any{}
	if metadataText != "" {
		if err := json.Unmarshal([]byte(metadataText), &r.MetadataSummary); err != nil {
			return FleetEntityRow{}, fmt.Errorf("decode metadata_summary for %s/%s/%s: %w", r.ScopeID, r.EntityKind, r.EntityID, err)
		}
		if r.MetadataSummary == nil {
			r.MetadataSummary = map[string]any{}
		}
	}
	r.ObservedAt = r.ObservedAt.UTC()
	return r, nil
}

func nullTimePtr(nt sql.NullTime) *time.Time {
	if !nt.Valid {
		return nil
	}
	utc := nt.Time.UTC()
	return &utc
}

func withFleetExecMode(args []any) []any {
	out := make([]any, 0, len(args)+1)
	out = append(out, fleetQueryExecMode)
	return append(out, args...)
}
