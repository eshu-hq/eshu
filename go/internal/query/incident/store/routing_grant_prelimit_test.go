// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
)

// TestIncidentRoutingGrantAppliesBeforeLimit is the #11852 regression for the
// declared and observed PagerDuty routing reads: both previously filtered by
// the caller's grant or anchor scope AFTER the SQL LIMIT, so 26 out-of-grant
// rows sorting ahead of an in-grant row hid it from a scoped caller (a false
// "missing" routing slot). The grant/scope predicates must apply BEFORE the
// limit so a scoped caller still reads the in-grant row while unscoped reads
// keep their bounded window unchanged.
func TestIncidentRoutingGrantAppliesBeforeLimit(t *testing.T) {
	t.Parallel()

	declaredColumns := []string{
		"entity_id", "repo_id", "relative_path", "entity_name", "start_line", "end_line", "metadata",
	}
	declaredMeta := []byte(`{"declaration_kind":"pagerduty_service","source_class":"declared","outcome":"exact",` +
		`"service_name":"Checkout API","service_name_resolution":"literal"}`)
	declaredRows := make([][]driver.Value, 0, 29)
	declaredRows = append(declaredRows, []driver.Value{
		"decl-empty-repo", "", "infra/pd.tf", "checkout_api", int64(1), int64(10), declaredMeta,
	})
	for i := range 26 {
		id := fmt.Sprintf("decl-%02d", i)
		declaredRows = append(declaredRows, []driver.Value{
			id, fmt.Sprintf("repo-other-%02d", i), "infra/pd.tf", "checkout_api", int64(1), int64(10), declaredMeta,
		})
	}
	declaredRows = append(declaredRows,
		[]driver.Value{"decl-granted", "repo-zz-granted", "infra/pd.tf", "checkout_api", int64(1), int64(10), declaredMeta},
		[]driver.Value{"decl-scope-granted", "repo-zz-scope-granted", "infra/pd.tf", "checkout_api", int64(1), int64(10), declaredMeta},
	)

	observedAt := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	observedRows := make([][]driver.Value, 0, 27)
	for i := range 26 {
		factID := fmt.Sprintf("obs-%02d", i)
		scopeID := fmt.Sprintf("pagerduty:other-%02d", i)
		observedRows = append(observedRows, []driver.Value{
			factID, scopeID, "gen-1", "observed", "https://pd.example/services/PSVC1", factID, observedAt, "1.0.0",
			[]byte(fmt.Sprintf(
				`{"provider":"pagerduty","source_class":"observed","source_kind":"pagerduty_api","outcome":"exact",`+
					`"resource_class":"service","provider_object_id":"PSVC1","scope_id":%q,"declared_match_state":"matched",`+
					`"redaction_state":"none","service_id":"PSVC1","status":"active"}`,
				scopeID,
			)),
		})
	}
	observedRows = append(observedRows, []driver.Value{
		"obs-own", "pagerduty:zz-own", "gen-1", "observed", "https://pd.example/services/PSVC1", "obs-own", observedAt, "1.0.0",
		[]byte(`{"provider":"pagerduty","source_class":"observed","source_kind":"pagerduty_api","outcome":"exact",` +
			`"resource_class":"service","provider_object_id":"PSVC1","scope_id":"pagerduty:zz-own",` +
			`"declared_match_state":"matched","redaction_state":"none","service_id":"PSVC1","status":"active"}`),
	})

	t.Run("declared routing", func(t *testing.T) {
		t.Parallel()

		db := openRoutingGrantPrelimitTestDB(t, "PagerDutyDeclaration", declaredColumns, declaredRows)
		incident := model.IncidentContextIncident{}
		incident.Service.Summary = "Checkout API"

		gotRepo, err := NewStore(db).readIncidentDeclaredPagerDutyRouting(
			scopedRuntimeContext([]string{"repo-zz-granted"}, nil),
			incident,
		)
		if err != nil {
			t.Fatalf("scoped repo readIncidentDeclaredPagerDutyRouting() error = %v", err)
		}
		if len(gotRepo) != 1 || gotRepo[0].EntityID != "decl-granted" {
			t.Fatalf("scoped repo declared routing = %+v, want exactly [decl-granted]: grant must filter before LIMIT 26", gotRepo)
		}

		gotScope, err := NewStore(db).readIncidentDeclaredPagerDutyRouting(
			scopedRuntimeContext(nil, []string{"repo-zz-scope-granted"}),
			incident,
		)
		if err != nil {
			t.Fatalf("scoped scope readIncidentDeclaredPagerDutyRouting() error = %v", err)
		}
		if len(gotScope) != 1 || gotScope[0].EntityID != "decl-scope-granted" {
			t.Fatalf("scoped scope declared routing = %+v, want exactly [decl-scope-granted]: scope grant must filter before LIMIT 26", gotScope)
		}

		gotEmptyRepo, err := NewStore(db).readIncidentDeclaredPagerDutyRouting(
			scopedRuntimeContext([]string{"repo-unmatched"}, nil),
			incident,
		)
		if err != nil {
			t.Fatalf("unmatched scoped readIncidentDeclaredPagerDutyRouting() error = %v", err)
		}
		if len(gotEmptyRepo) != 0 {
			t.Fatalf("unmatched scoped declared routing = %+v, want 0 rows (empty repo_id never admitted)", gotEmptyRepo)
		}

		unscoped, err := NewStore(db).readIncidentDeclaredPagerDutyRouting(
			context.Background(),
			incident,
		)
		if err != nil {
			t.Fatalf("unscoped readIncidentDeclaredPagerDutyRouting() error = %v", err)
		}
		if len(unscoped) != incidentRuntimeEvidenceLimit+1 {
			t.Fatalf("unscoped declared routing = %d rows, want %d (LIMIT window unchanged)", len(unscoped), incidentRuntimeEvidenceLimit+1)
		}
	})

	t.Run("observed routing", func(t *testing.T) {
		t.Parallel()

		db := openRoutingGrantPrelimitTestDB(t, "incident_routing.observed_pagerduty_service", incidentContextFactColumns(), observedRows)
		incident := model.IncidentContextIncident{ScopeID: "pagerduty:zz-own"}
		incident.Service.ID = "PSVC1"

		gotScoped, err := NewStore(db).readIncidentObservedPagerDutyRouting(
			scopedRuntimeContext([]string{"repo-a"}, nil),
			incident,
		)
		if err != nil {
			t.Fatalf("scoped readIncidentObservedPagerDutyRouting() error = %v", err)
		}
		if len(gotScoped) != 1 || gotScoped[0].FactID != "obs-own" {
			t.Fatalf("scoped observed routing = %+v, want exactly [obs-own]: scope filter must apply before LIMIT 26", gotScoped)
		}

		unscoped, err := NewStore(db).readIncidentObservedPagerDutyRouting(
			context.Background(),
			incident,
		)
		if err != nil {
			t.Fatalf("unscoped readIncidentObservedPagerDutyRouting() error = %v", err)
		}
		if len(unscoped) != incidentRuntimeEvidenceLimit+1 {
			t.Fatalf("unscoped observed routing = %d rows, want %d (LIMIT window unchanged)", len(unscoped), incidentRuntimeEvidenceLimit+1)
		}
	})
}

func TestDeclaredRoutingPrelimitRowAllowedRejectsBlankRepoID(t *testing.T) {
	t.Parallel()

	blankRow := []driver.Value{"decl-empty", ""}
	if declaredRoutingPrelimitRowAllowed(blankRow, []map[string]struct{}{{"": {}}, {"repo-a": {}}}) {
		t.Fatal("declared routing pre-limit filter admitted a row with empty repo_id")
	}
	validRow := []driver.Value{"decl-valid", "repo-a"}
	if !declaredRoutingPrelimitRowAllowed(validRow, []map[string]struct{}{{"repo-a": {}}, {}}) {
		t.Fatal("declared routing pre-limit filter rejected a row matching $3 repo grant")
	}
	if !declaredRoutingPrelimitRowAllowed(validRow, []map[string]struct{}{{}, {"repo-a": {}}}) {
		t.Fatal("declared routing pre-limit filter rejected a row matching $4 scope grant")
	}
}

type routingGrantPrelimitDriver struct {
	match   string
	columns []string
	rows    [][]driver.Value
}

var routingGrantPrelimitDriverSeq uint64

func openRoutingGrantPrelimitTestDB(t *testing.T, match string, columns []string, rows [][]driver.Value) *sql.DB {
	t.Helper()

	name := fmt.Sprintf("incident-routing-grant-prelimit-test-%d", atomic.AddUint64(&routingGrantPrelimitDriverSeq, 1))
	sql.Register(name, &routingGrantPrelimitDriver{match: match, columns: columns, rows: rows})
	db, err := sql.Open(name, "")
	if err != nil {
		t.Fatalf("sql.Open() error = %v, want nil", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func (d *routingGrantPrelimitDriver) Open(string) (driver.Conn, error) {
	return &routingGrantPrelimitConn{match: d.match, columns: d.columns, rows: d.rows}, nil
}

type routingGrantPrelimitConn struct {
	match   string
	columns []string
	rows    [][]driver.Value
}

func (c *routingGrantPrelimitConn) Prepare(string) (driver.Stmt, error) {
	return nil, fmt.Errorf("Prepare not implemented")
}

func (c *routingGrantPrelimitConn) Close() error { return nil }

func (c *routingGrantPrelimitConn) Begin() (driver.Tx, error) {
	return nil, fmt.Errorf("Begin not implemented")
}

func (c *routingGrantPrelimitConn) QueryContext(
	_ context.Context,
	query string,
	args []driver.NamedValue,
) (driver.Rows, error) {
	if !strings.Contains(query, c.match) {
		return nil, fmt.Errorf("unexpected routing grant-prelimit query for %s: %s", c.match, query)
	}
	switch c.match {
	case "PagerDutyDeclaration":
		return c.queryDeclared(args)
	case "incident_routing.observed_pagerduty_service":
		return c.queryObserved(args)
	default:
		return nil, fmt.Errorf("unknown routing match %q", c.match)
	}
}

func (c *routingGrantPrelimitConn) queryDeclared(args []driver.NamedValue) (driver.Rows, error) {
	if len(args) < 2 {
		return nil, fmt.Errorf("declared routing query expected at least 2 args, got %d", len(args))
	}
	limit := int(args[1].Value.(int64))
	var grantSets []map[string]struct{}
	if len(args) >= 4 {
		for _, arg := range args[2:4] {
			set, ok := resolveGrantPrelimitSet(arg.Value)
			if !ok {
				return nil, fmt.Errorf("declared routing grant arg %#v is not a Postgres text array", arg.Value)
			}
			grantSets = append(grantSets, set)
		}
	}
	matched := make([][]driver.Value, 0, len(c.rows))
	for _, row := range c.rows {
		if len(grantSets) == 2 && !declaredRoutingPrelimitRowAllowed(row, grantSets) {
			continue
		}
		matched = append(matched, row)
	}
	if limit > 0 && len(matched) > limit {
		matched = matched[:limit]
	}
	return &incidentContextStoreRows{columns: c.columns, rows: matched}, nil
}

func (c *routingGrantPrelimitConn) queryObserved(args []driver.NamedValue) (driver.Rows, error) {
	if len(args) < 3 {
		return nil, fmt.Errorf("observed routing query expected at least 3 args, got %d", len(args))
	}
	limit := int(args[2].Value.(int64))
	scopeFilter := ""
	if len(args) >= 4 {
		if scope, ok := args[3].Value.(string); ok {
			scopeFilter = scope
		} else {
			return nil, fmt.Errorf("observed routing scope arg %T is not string", args[3].Value)
		}
	}
	matched := make([][]driver.Value, 0, len(c.rows))
	for _, row := range c.rows {
		rowScope, _ := row[1].(string)
		if scopeFilter != "" && rowScope != scopeFilter {
			continue
		}
		matched = append(matched, row)
	}
	if limit > 0 && len(matched) > limit {
		matched = matched[:limit]
	}
	return &incidentContextStoreRows{columns: c.columns, rows: matched}, nil
}

func declaredRoutingPrelimitRowAllowed(row []driver.Value, grantSets []map[string]struct{}) bool {
	if len(grantSets[0]) == 0 && len(grantSets[1]) == 0 {
		return true
	}
	repoID, _ := row[1].(string)
	if repoID == "" {
		return false
	}
	if _, ok := grantSets[0][repoID]; ok {
		return true
	}
	_, ok := grantSets[1][repoID]
	return ok
}
