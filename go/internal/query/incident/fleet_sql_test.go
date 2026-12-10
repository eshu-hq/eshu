// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestFleetBuildListIncidentsQueryBindsAllFilters(t *testing.T) {
	t.Parallel()

	hostile := "x'; DROP TABLE incidents_current; --"
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	until := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	afterTS := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	query, args, err := BuildListIncidentsQuery(FleetIncidentFilter{
		Match: FleetIncidentMatch{
			Query:              hostile,
			Provider:           hostile,
			Status:             hostile,
			Severity:           hostile,
			Urgency:            hostile,
			ServiceID:          hostile,
			ServiceName:        hostile,
			EscalationPolicyID: hostile,
			TeamID:             hostile,
			ScopeID:            hostile,
			Since:              &since,
			Until:              &until,
		},
		Grant: FleetGrant{AllowedRepositoryIDs: []string{"repo-1"}, AllowedScopeIDs: []string{"pd:prod"}},
		After: &FleetIncidentKeyset{
			CreatedAt:  &afterTS,
			IncidentID: "PINC-5",
			Provider:   "pagerduty",
			ScopeID:    "pd:prod",
		},
		Limit: 51,
	})
	if err != nil {
		t.Fatalf("BuildListIncidentsQuery: %v", err)
	}
	if strings.Contains(query, "DROP TABLE") {
		t.Fatalf("caller input leaked into SQL text:\n%s", query)
	}
	for _, want := range []string{
		"provider = $1",
		"status = $2",
		"severity = $3",
		"urgency = $4",
		"service_id = $5 AND service_id <> ''",
		"service_name = $6 AND service_name <> ''",
		"escalation_policy_id = $7 AND escalation_policy_id <> ''",
		"team_ids @> ARRAY[$8]::text[]",
		"scope_id = $9",
		"title ILIKE $10",
		"created_at >= $11",
		"created_at <= $12",
		"(scope_id = ANY($13) OR scope_id = ANY($14))",
		"created_at <= $15",
		"(created_at < $15 OR (created_at = $15 AND (incident_id, provider, scope_id) > ($16, $17, $18)))",
		"UNION ALL",
		"AND created_at IS NULL",
		"ORDER BY created_at DESC NULLS LAST, incident_id ASC, provider ASC, scope_id ASC\nLIMIT $19",
	} {
		if !strings.Contains(query, want) {
			t.Errorf("query missing %q:\n%s", want, query)
		}
	}
	if got, want := len(args), 19; got != want {
		t.Fatalf("len(args) = %d, want %d", got, want)
	}
	if got, want := args[9], `%x'; DROP TABLE incidents\_current; --%`; got != want {
		t.Fatalf("escaped title pattern = %q, want %q", got, want)
	}
}

func TestFleetBuildListIncidentsQueryNullCreatedAtKeyset(t *testing.T) {
	t.Parallel()

	query, args, err := BuildListIncidentsQuery(FleetIncidentFilter{
		Grant: FleetGrant{AllScopes: true},
		After: &FleetIncidentKeyset{
			CreatedAt:  nil,
			IncidentID: "PINC-NULL-1",
			Provider:   "pagerduty",
			ScopeID:    "pd:prod",
		},
		Limit: 11,
	})
	if err != nil {
		t.Fatalf("BuildListIncidentsQuery(null keyset): %v", err)
	}
	wantPred := "(created_at IS NULL AND (incident_id, provider, scope_id) > ($1, $2, $3))"
	if !strings.Contains(query, wantPred) {
		t.Fatalf("query missing NULL keyset predicate %q:\n%s", wantPred, query)
	}
	if strings.Contains(query, "created_at <") {
		t.Fatalf("NULL keyset query must not include created_at <:\n%s", query)
	}
	if len(args) != 4 {
		t.Fatalf("len(args) = %d, want 4", len(args))
	}
}

func TestFleetBuildListIncidentsQueryValidatesBounds(t *testing.T) {
	t.Parallel()

	since := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	until := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, f := range []FleetIncidentFilter{
		{Limit: 0, Grant: FleetGrant{AllScopes: true}},
		{Limit: FleetMaxLimit + 2, Grant: FleetGrant{AllScopes: true}},
		{Limit: 10, Grant: FleetGrant{AllScopes: true}, Match: FleetIncidentMatch{Query: "ab"}},
		{Limit: 10, Grant: FleetGrant{AllScopes: true}, Match: FleetIncidentMatch{Provider: strings.Repeat("x", fleetFilterMaxBytes+1)}},
		{Limit: 10, Grant: FleetGrant{AllScopes: true}, Match: FleetIncidentMatch{Since: &since, Until: &until}},
	} {
		if _, _, err := BuildListIncidentsQuery(f); !errors.Is(err, errInvalidFleetFilter) {
			t.Errorf("filter %+v: err = %v, want errInvalidFleetFilter", f, err)
		}
	}
}

func TestFleetBuildListPagerDutyEntitiesQueryAllKinds(t *testing.T) {
	t.Parallel()

	hostile := "x'; DROP TABLE pagerduty_entities_current; --"

	// 1. Services + Business Services (multi-kind).
	svcSQL, svcArgs, err := BuildListPagerDutyEntitiesQuery(FleetEntityFilter{
		Match: FleetEntityMatch{
			EntityKinds:        []string{FleetEntityKindService, FleetEntityKindBusinessService},
			Query:              hostile,
			ServiceID:          "PSVC1",
			EscalationPolicyID: "PEP1",
			TeamID:             "PTEAM1",
			ServiceType:        "service",
			ScopeID:            "pd:prod",
		},
		Grant: FleetGrant{AllowedScopeIDs: []string{"pd:prod"}},
		After: &FleetEntityKeyset{EntityKind: "service", Name: "api", EntityID: "PSVC0", ScopeID: "pd:prod"},
		Limit: 26,
	})
	if err != nil {
		t.Fatalf("services query: %v", err)
	}
	if strings.Contains(svcSQL, "DROP TABLE") {
		t.Fatalf("hostile input leaked into services SQL:\n%s", svcSQL)
	}
	for _, want := range []string{
		"entity_kind = ANY($1)",
		"name ILIKE $2",
		"service_id = $3 AND service_id <> ''",
		"escalation_policy_id = $4 AND escalation_policy_id <> ''",
		"team_ids @> ARRAY[$5]::text[]",
		"service_type = $6",
		"scope_id = $7",
		"(scope_id = ANY($8) OR scope_id = ANY($9))",
		"(entity_kind, name, entity_id, scope_id) > ($10, $11, $12, $13)",
		"ORDER BY entity_kind ASC, name ASC, entity_id ASC, scope_id ASC\nLIMIT $14",
	} {
		if !strings.Contains(svcSQL, want) {
			t.Errorf("services SQL missing %q:\n%s", want, svcSQL)
		}
	}
	if len(svcArgs) != 14 {
		t.Fatalf("services len(args) = %d, want 14", len(svcArgs))
	}

	// 2. Escalation Policies filtered by service_id includes JSONB service_ids and service link EXISTS.
	epSQL, _, err := BuildListPagerDutyEntitiesQuery(FleetEntityFilter{
		Match: FleetEntityMatch{
			EntityKinds: []string{FleetEntityKindEscalationPolicy},
			ServiceID:   "PSVC1",
		},
		Grant: FleetGrant{AllScopes: true},
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("escalation policy query: %v", err)
	}
	for _, want := range []string{
		"entity_kind = $1",
		"metadata_summary->'service_ids'",
		"svc.escalation_policy_id = pagerduty_entities_current.entity_id",
	} {
		if !strings.Contains(epSQL, want) {
			t.Errorf("escalation policy SQL missing %q:\n%s", want, epSQL)
		}
	}

	// 3. On-Call Schedules filtered by schedule_id, escalation_policy_id, and service_id.
	scSQL, _, err := BuildListPagerDutyEntitiesQuery(FleetEntityFilter{
		Match: FleetEntityMatch{
			EntityKinds:        []string{FleetEntityKindSchedule},
			EntityID:           "PSCH1",
			ServiceID:          "PSVC1",
			EscalationPolicyID: "PEP1",
		},
		Grant: FleetGrant{AllScopes: true},
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("schedule query: %v", err)
	}
	for _, want := range []string{
		"entity_kind = $1",
		"entity_id = $2",
		"metadata_summary->'escalation_policy_ids'",
		"EXISTS (",
	} {
		if !strings.Contains(scSQL, want) {
			t.Errorf("schedule SQL missing %q:\n%s", want, scSQL)
		}
	}

	// 4. Rejects unsupported entity_kind.
	if _, _, err := BuildListPagerDutyEntitiesQuery(FleetEntityFilter{
		Match: FleetEntityMatch{EntityKinds: []string{"bogus"}},
		Grant: FleetGrant{AllScopes: true},
		Limit: 10,
	}); !errors.Is(err, errInvalidFleetFilter) {
		t.Fatalf("unsupported entity_kind err = %v, want errInvalidFleetFilter", err)
	}
}

type fakeFleetQueryer struct {
	queries []string
	args    [][]any
	rows    db.Rows
	err     error
}

func (f *fakeFleetQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.queries = append(f.queries, query)
	f.args = append(f.args, args)
	if f.err != nil {
		return nil, f.err
	}
	return f.rows, nil
}

type fakeFleetRows struct {
	data   [][]any
	idx    int
	err    error
	closed bool
}

func (r *fakeFleetRows) Next() bool {
	if r.idx >= len(r.data) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeFleetRows) Scan(dest ...any) error {
	row := r.data[r.idx-1]
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = row[i].(string)
		case *int32:
			*d = row[i].(int32)
		case *time.Time:
			*d = row[i].(time.Time)
		case *sql.NullTime:
			*d = row[i].(sql.NullTime)
		case sql.Scanner:
			if err := d.Scan(row[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *fakeFleetRows) Err() error   { return r.err }
func (r *fakeFleetRows) Close() error { r.closed = true; return nil }

func TestFleetPostgresStoreFailClosedAndScan(t *testing.T) {
	t.Parallel()

	// Nil reader fails with errFleetStoreUnconfigured.
	if _, err := (PostgresFleetStore{}).ListIncidents(context.Background(), FleetIncidentFilter{
		Grant: FleetGrant{AllScopes: true},
		Limit: 10,
	}); !errors.Is(err, errFleetStoreUnconfigured) {
		t.Fatalf("nil reader ListIncidents err = %v, want errFleetStoreUnconfigured", err)
	}
	if _, err := (PostgresFleetStore{}).ListPagerDutyEntities(context.Background(), FleetEntityFilter{
		Match: FleetEntityMatch{EntityKinds: []string{FleetEntityKindService}},
		Grant: FleetGrant{AllScopes: true},
		Limit: 10,
	}); !errors.Is(err, errFleetStoreUnconfigured) {
		t.Fatalf("nil reader ListPagerDutyEntities err = %v, want errFleetStoreUnconfigured", err)
	}

	// Empty grant skips Postgres completely and returns non-nil empty slice.
	q := &fakeFleetQueryer{}
	store := NewPostgresFleetStoreWithReadStore(q)
	incRows, err := store.ListIncidents(context.Background(), FleetIncidentFilter{Grant: FleetGrant{}, Limit: 10})
	if err != nil || incRows == nil || len(incRows) != 0 || len(q.queries) != 0 {
		t.Fatalf("empty grant ListIncidents = (%#v, %v) queries=%d", incRows, err, len(q.queries))
	}
	entRows, err := store.ListPagerDutyEntities(context.Background(), FleetEntityFilter{
		Match: FleetEntityMatch{EntityKinds: []string{FleetEntityKindService}},
		Grant: FleetGrant{},
		Limit: 10,
	})
	if err != nil || entRows == nil || len(entRows) != 0 || len(q.queries) != 0 {
		t.Fatalf("empty grant ListPagerDutyEntities = (%#v, %v) queries=%d", entRows, err, len(q.queries))
	}

	// Uses pgx.QueryExecModeCacheDescribe and decodes incident rows cleanly.
	obs := time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC)
	q.rows = &fakeFleetRows{
		data: [][]any{{
			"pd:prod", "pagerduty", "PINC-1", "42", "checkout latency", "triggered", "P1", "high",
			"PSVC1", "checkout-api", "PEP1", "Checkout Primary",
			"{PTEAM1}", "{Checkout}", int32(2), "HighLatency", "https://example.pagerduty.com/incidents/PINC-1",
			`[{"alert_id":"A1","severity":"critical","rule_name":"HighLatency"}]`,
			sql.NullTime{Valid: false},
			sql.NullTime{Valid: false},
			sql.NullTime{Valid: false},
			obs,
		}},
	}
	gotInc, err := store.ListIncidents(context.Background(), FleetIncidentFilter{
		Grant: FleetGrant{AllScopes: true},
		Limit: 10,
	})
	if err != nil {
		t.Fatalf("ListIncidents scan: %v", err)
	}
	if len(q.args) != 1 || q.args[0][0] != pgx.QueryExecModeCacheDescribe {
		t.Fatalf("exec mode = %#v, want pgx.QueryExecModeCacheDescribe", q.args)
	}
	if len(gotInc) != 1 || gotInc[0].IncidentID != "PINC-1" || gotInc[0].CreatedAt != nil || len(gotInc[0].TriggeringAlerts) != 1 {
		t.Fatalf("scanned incident = %+v", gotInc)
	}

	// Wrapped backend error preserves cause via errors.Is.
	dbErr := errors.New("connection refused")
	qErr := &fakeFleetQueryer{err: dbErr}
	_, err = NewPostgresFleetStoreWithReadStore(qErr).ListIncidents(context.Background(), FleetIncidentFilter{
		Grant: FleetGrant{AllScopes: true},
		Limit: 10,
	})
	if !errors.Is(err, dbErr) {
		t.Fatalf("err = %v, want wrapped %v", err, dbErr)
	}
}
