// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	statuscollector "github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const workflowTerminalFailureIndexName = "workflow_work_items_failed_terminal_instance_updated_idx"

var statusSemanticsAsOf = time.Date(2026, time.June, 1, 12, 0, 0, 0, time.UTC)

type result struct{}

func (result) LastInsertId() (int64, error) { return 0, nil }
func (result) RowsAffected() (int64, error) { return 0, nil }

type connExecQueryer struct{ conn *sql.Conn }

func (c connExecQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return c.conn.QueryContext(ctx, query, args...)
}

func (c connExecQueryer) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.conn.ExecContext(ctx, query, args...)
}

func openStatusSemanticsSchema(ctx context.Context, t *testing.T, dsn string) *sql.Conn {
	t.Helper()
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open postgres connection: %v", err)
	}
	schema := fmt.Sprintf("status_semantics_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		_ = conn.Close()
	})
	for _, stmt := range []string{"CREATE SCHEMA " + schema, "SET search_path TO " + schema + ", public"} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	for _, def := range migrations.BootstrapDefinitions() {
		if def.PublicOnly {
			continue
		}
		if _, err := conn.ExecContext(ctx, def.SQL); err != nil {
			t.Fatalf("apply migration %s: %v", def.Name, err)
		}
	}
	return conn
}

func openIsolatedLiveDB(t *testing.T, prefix, skipMessage string) (*sql.DB, context.Context) {
	t.Helper()
	_ = prefix
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip(skipMessage)
	}
	optIn := os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	admin := postgresproof.DisposableAdminDSN(t, dsn)
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, admin, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		exec := pgshared.SQLDB{DB: database}
		for _, def := range migrations.BootstrapDefinitions() {
			if _, err := exec.ExecContext(ctx, def.SQL); err != nil {
				return fmt.Errorf("apply bootstrap schema %s: %w", def.Name, err)
			}
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return database, ctx
}

type fakeExecCall struct {
	query string
	args  []any
}

type fakeQueryCall struct {
	query string
	args  []any
}

type queueFakeRows struct {
	rows   [][]any
	err    error
	rowErr error
	index  int
}

func (r *queueFakeRows) Next() bool {
	return r.index < len(r.rows)
}

func (r *queueFakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return fmt.Errorf("scan called without row")
	}
	row := r.rows[r.index]
	if len(dest) != len(row) {
		return fmt.Errorf("fake rows scan: got %d dests for %d cols", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			if v, ok := row[i].(string); ok {
				*target = v
			}
		default:
			return fmt.Errorf("fake rows scan: unsupported dest %T", dest[i])
		}
	}
	r.index++
	return nil
}

func (r *queueFakeRows) Err() error   { return r.rowErr }
func (r *queueFakeRows) Close() error { return nil }

type fakeExecQueryer struct {
	execs          []fakeExecCall
	queries        []fakeQueryCall
	queryResponses []queueFakeRows
}

func (f *fakeExecQueryer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.execs = append(f.execs, fakeExecCall{query: query, args: args})
	return result{}, nil
}

func (f *fakeExecQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.queries = append(f.queries, fakeQueryCall{query: query, args: args})
	if len(f.queryResponses) == 0 {
		return &queueFakeRows{}, nil
	}
	next := f.queryResponses[0]
	f.queryResponses = f.queryResponses[1:]
	if next.err != nil {
		return nil, next.err
	}
	return &next, nil
}

type fakeRows struct {
	rows   [][]any
	err    error
	rowErr error
	index  int
}

func (r *fakeRows) Next() bool {
	return r.index < len(r.rows)
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return fmt.Errorf("scan called without row")
	}
	row := r.rows[r.index]
	if len(dest) != len(row) {
		return fmt.Errorf("fakeRows scan: got %d dests for %d cols", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			if v, ok := row[i].(string); ok {
				*target = v
			}
		case *bool:
			if v, ok := row[i].(bool); ok {
				*target = v
			}
		case *time.Time:
			if v, ok := row[i].(time.Time); ok {
				*target = v
			}
		case **time.Time:
			if v, ok := row[i].(time.Time); ok {
				*target = &v
			}
		case *sql.NullTime:
			if v, ok := row[i].(time.Time); ok {
				*target = sql.NullTime{Time: v, Valid: true}
			} else {
				*target = sql.NullTime{}
			}
		case *sql.NullString:
			if v, ok := row[i].(string); ok {
				*target = sql.NullString{String: v, Valid: true}
			} else {
				*target = sql.NullString{}
			}
		default:
			return fmt.Errorf("fakeRows scan: unsupported dest %T", dest[i])
		}
	}
	r.index++
	return nil
}

func (r *fakeRows) Err() error   { return r.rowErr }
func (r *fakeRows) Close() error { return nil }

type fakeQueryer struct {
	queries   []string
	args      [][]any
	responses []fakeRows
}

func (q *fakeQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	if len(q.responses) == 0 {
		return &fakeRows{}, nil
	}
	next := q.responses[0]
	q.responses = q.responses[1:]
	if next.err != nil {
		return nil, next.err
	}
	return &next, nil
}

const terminalFailureLiveSkip = "set ESHU_POSTGRES_DSN to run the #8803 collector terminal-failure live proofs"

type terminalFailureLiveFixture struct {
	t        *testing.T
	ctx      context.Context
	database *sql.DB
	asOf     time.Time
	items    int
}

func newTerminalFailureLiveFixture(t *testing.T, prefix string) *terminalFailureLiveFixture {
	t.Helper()
	database, ctx := openIsolatedLiveDB(t, prefix, terminalFailureLiveSkip)
	f := &terminalFailureLiveFixture{t: t, ctx: ctx, database: database, asOf: time.Now().UTC().Truncate(time.Second)}
	f.exec(`INSERT INTO workflow_runs (run_id, trigger_kind, status, created_at, updated_at)
VALUES ('run-8803', 'schedule', 'running', $1, $1)`, f.asOf)
	return f
}

func (f *terminalFailureLiveFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.database.ExecContext(f.ctx, query, args...); err != nil {
		f.t.Fatalf("exec %q: %v", strings.Fields(query)[0], err)
	}
}

func (f *terminalFailureLiveFixture) instance(kind, id string, enabled bool, deactivated bool, configuration string) {
	f.t.Helper()
	var deactivatedAt any
	if deactivated {
		deactivatedAt = f.asOf.Add(-time.Hour)
	}
	f.exec(`INSERT INTO collector_instances (instance_id, collector_kind, mode, enabled, configuration,
    last_observed_at, deactivated_at, created_at, updated_at)
VALUES ($1, $2, 'continuous', $3, $4::jsonb, $5, $6, $5, $5)`, id, kind, enabled, configuration, f.asOf, deactivatedAt)
}

func (f *terminalFailureLiveFixture) item(id, kind, instance, scope, status, class string, terminal bool, age time.Duration) {
	f.t.Helper()
	f.items++
	var lastClass, lastOperation, lastTerminal any
	if class != "" {
		lastClass, lastOperation, lastTerminal = class, "list_org_alerts", terminal
	}
	updatedAt := f.asOf.Add(-age)
	f.exec(`INSERT INTO workflow_work_items (work_item_id, run_id, collector_kind, collector_instance_id, scope_id,
    generation_id, status, last_failure_class, last_failure_operation, last_failure_terminal,
    last_failure_message, created_at, updated_at)
VALUES ($1, 'run-8803', $2, $3, $4, $1, $5, $6, $7, $8, 'provider text that must never be read', $9, $9)`,
		id, kind, instance, scope, status, lastClass, lastOperation, lastTerminal, updatedAt)
}

func (f *terminalFailureLiveFixture) ack(kind, instance, scope, class, workItemID string, failureAge time.Duration) {
	f.t.Helper()
	failureAt := f.asOf.Add(-failureAge)
	f.exec(`INSERT INTO collector_terminal_failure_acknowledgements (collector_kind, collector_instance_id,
    scope_id, failure_class, failure_at, work_item_id, reason, actor_class, actor_id_hash, acknowledged_at)
VALUES ($1, $2, $3, $4, $5, $6, 'target removed upstream', 'admin_token', 'hash-1', $7)`,
		kind, instance, scope, class, failureAt, workItemID, failureAt.Add(5*time.Minute))
}

func (f *terminalFailureLiveFixture) readAll() map[string][]statuscollector.TerminalFailure {
	f.t.Helper()
	snapshot, err := statusstore.ReadCoordinatorSnapshot(f.ctx, pgshared.SQLDB{DB: f.database}, f.asOf, workflow.SourceBackpressureConfig{})
	if err != nil {
		f.t.Fatalf("ReadCoordinatorSnapshot() error = %v", err)
	}
	if snapshot == nil {
		f.t.Fatal("ReadCoordinatorSnapshot() = nil, want a snapshot")
	}
	got := make(map[string][]statuscollector.TerminalFailure, len(snapshot.CollectorTerminalFailures))
	for _, failure := range snapshot.CollectorTerminalFailures {
		got[failure.InstanceID] = append(got[failure.InstanceID], failure)
	}
	return got
}

func split(t *testing.T, failures []statuscollector.TerminalFailure) (open, acked *statuscollector.TerminalFailure) {
	t.Helper()
	for i := range failures {
		failure := &failures[i]
		switch {
		case failure.Acknowledged && acked == nil:
			acked = failure
		case !failure.Acknowledged && open == nil:
			open = failure
		default:
			t.Fatalf("reader supplied more than one %v row for one instance: %+v", failure.Acknowledged, failures)
		}
	}
	return open, acked
}

func seedTerminalFailureIndexBacklog(f *terminalFailureLiveFixture) {
	f.t.Helper()
	f.instance("security_alert", "hot", true, false, `{"scan_interval": "15m"}`)
	f.instance("security_alert", "recovered", true, false, `{"scan_interval": "15m"}`)
	f.exec(`INSERT INTO workflow_work_items (work_item_id, run_id, collector_kind, collector_instance_id, scope_id,
    generation_id, status, last_failure_class, last_failure_operation, last_failure_terminal, created_at, updated_at)
SELECT 'hot-' || c || '-' || t, 'run-8803', 'security_alert', 'hot', 'scope-hot-' || t, md5(c || '-' || t),
    'failed_terminal', 'auth_denied', 'list_org_alerts', TRUE,
    $1::timestamptz - make_interval(mins => 15 * c), $1::timestamptz - make_interval(mins => 15 * c)
FROM generate_series(0, 599) AS c, generate_series(0, 39) AS t`, f.asOf)
	f.exec(`INSERT INTO workflow_work_items (work_item_id, run_id, collector_kind, collector_instance_id, scope_id,
    generation_id, status, last_failure_class, last_failure_operation, last_failure_terminal, created_at, updated_at)
SELECT 'rec-' || s || '-' || c || '-' || t, 'run-8803', 'security_alert', 'recovered', 'scope-rec-' || t,
    md5(s || c || '-' || t), s, CASE WHEN s = 'failed_terminal' THEN 'rate_limited' END,
    CASE WHEN s = 'failed_terminal' THEN 'list_org_alerts' END, CASE WHEN s = 'failed_terminal' THEN TRUE END,
    $1::timestamptz - make_interval(mins => 15 * c + CASE WHEN s = 'failed_terminal' THEN 6 ELSE 1 END),
    $1::timestamptz - make_interval(mins => 15 * c + CASE WHEN s = 'failed_terminal' THEN 6 ELSE 1 END)
FROM unnest(ARRAY['failed_terminal', 'completed']) AS s, generate_series(0, 299) AS c, generate_series(0, 39) AS t`, f.asOf)
	f.exec(`ANALYZE workflow_work_items`)
}

type collectorInstanceProjectionGoldenRow struct {
	name           string
	configuration  string
	scanInterval   sql.NullString
	wantHosted     bool
	wantIntervalNS sql.NullInt64
	wantMalformed  bool
}

func collectorInstanceProjectionMigration(t *testing.T) migrations.Definition {
	t.Helper()
	return migrations.Definition{
		Name: "collector_instances_projection",
		Path: "test/367_collector_instances_projection.sql",
		SQL:  pgshared.CollectorInstanceProjectionSchemaSQL,
	}
}

func nullText(value string) sql.NullString { return sql.NullString{String: value, Valid: true} }

func nanos(d time.Duration) sql.NullInt64 { return sql.NullInt64{Int64: int64(d), Valid: true} }

var collectorInstanceProjectionGolden = []collectorInstanceProjectionGoldenRow{
	{name: "host string", configuration: `{"host": "https://x"}`, wantHosted: true},
	{name: "runtime string", configuration: `{"runtime": "x"}`, wantHosted: true},
	{name: "publisher number", configuration: `{"publisher": 7}`, wantHosted: true},
	{name: "schema_version number", configuration: `{"schema_version": 7}`, wantHosted: true},
	{
		name:          "full activation document",
		configuration: `{"runtime": {"adapter": "process", "sdk_protocol": "collector-sdk/v1alpha1"}, "publisher": "eshu", "component_id": "dev.eshu.example", "config_handle": "example", "schema_version": "eshu.component.instance.v1", "manifest_digest": "sha256:0000000000000000000000000000000000000000000000000000000000000000", "component_version": "1.0.0"}`,
		wantHosted:    true,
	},
	{name: "blank", configuration: ``, wantHosted: false},
	{name: "empty object", configuration: `{}`, wantHosted: false},
	{name: "array", configuration: `[]`, wantHosted: true},
	{name: "string", configuration: `"x"`, wantHosted: true},
	{name: "null", configuration: `null`, wantHosted: false},
	{name: "number", configuration: `7`, wantHosted: true},
	{name: "in-tree target", configuration: `{"targets": [{"org": "eshu-hq"}]}`, wantHosted: false},
	{name: "interval 15m", configuration: `{"scan_interval": "15m"}`, scanInterval: nullText(`"15m"`), wantIntervalNS: nanos(15 * time.Minute)},
	{name: "interval 0s", configuration: `{"scan_interval": "0s"}`, scanInterval: nullText(`"0s"`), wantIntervalNS: nanos(0)},
	{name: "interval -5m", configuration: `{"scan_interval": "-5m"}`, scanInterval: nullText(`"-5m"`), wantIntervalNS: nanos(-5 * time.Minute)},
	{name: "interval number", configuration: `{"scan_interval": 12}`, scanInterval: nullText(`12`), wantMalformed: true},
	{name: "interval null", configuration: `{"scan_interval": null}`, scanInterval: nullText(`null`), wantMalformed: true},
	{name: "interval empty string", configuration: `{"scan_interval": ""}`, scanInterval: nullText(`""`)},
	{name: "interval bogus", configuration: `{"scan_interval": "bogus"}`, scanInterval: nullText(`"bogus"`), wantMalformed: true},
	{name: "interval max hours", configuration: `{"scan_interval": "2562047h"}`, scanInterval: nullText(`"2562047h"`), wantIntervalNS: nanos(2562047 * time.Hour)},
	{name: "interval overflow", configuration: `{"scan_interval": "2562048h"}`, scanInterval: nullText(`"2562048h"`), wantMalformed: true},
	{name: "interval absent", configuration: `{"provider": "github"}`},
	{
		name:           "activation with scan_interval",
		configuration:  `{"host": {"scope": {"id": "aws:123456789012:us-east-1:core", "kind": "aws"}, "source_system": "aws"}, "runtime": {"adapter": "process", "sdk_protocol": "collector-sdk/v1alpha1"}, "publisher": "eshu", "component_id": "dev.eshu.collector.aws", "config_handle": "aws-core", "scan_interval": "24h", "schema_version": "eshu.component.instance.v1", "manifest_digest": "sha256:0000000000000000000000000000000000000000000000000000000000000000", "component_version": "1.0.0"}`,
		scanInterval:   nullText(`"24h"`),
		wantHosted:     true,
		wantIntervalNS: nanos(24 * time.Hour),
	},
}
