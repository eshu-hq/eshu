// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

// projectedRows replays fixed rows, then reports err from Err. Scan supports
// the targets the projected reads and the core reads they feed use.
type projectedRows struct {
	rows   [][]any
	err    error
	i      int
	open   *int
	closed bool
}

func (r *projectedRows) Next() bool { return r.i < len(r.rows) }

func (r *projectedRows) Err() error { return r.err }

func (r *projectedRows) Close() error {
	if !r.closed {
		r.closed = true
		*r.open--
	}
	return nil
}

func (r *projectedRows) Scan(dest ...any) error {
	row := r.rows[r.i]
	r.i++
	if len(dest) != len(row) {
		return fmt.Errorf("scan destination count = %d, want %d", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			*target = row[i].(string)
		case *bool:
			*target = row[i].(bool)
		case *time.Time:
			*target = row[i].(time.Time)
		case *sql.NullTime:
			value, ok := row[i].(time.Time)
			*target = sql.NullTime{Time: value, Valid: ok}
		case *sql.NullBool:
			value, ok := row[i].(bool)
			*target = sql.NullBool{Bool: value, Valid: ok}
		case *sql.NullInt64:
			value, ok := row[i].(int64)
			*target = sql.NullInt64{Int64: value, Valid: ok}
		default:
			return fmt.Errorf("unsupported scan target %T", dest[i])
		}
	}
	return nil
}

// projectedQueryer answers each read by its SQL text and records every
// statement and its arguments. It fails a read issued while an earlier read's
// rows are still open, because one connection cannot serve it.
type projectedQueryer struct {
	instance    [][]any
	instanceErr error
	acks        [][]any
	ackIDs      [][]any
	ackIDsErr   error
	target      [][]any
	queries     []string
	args        [][]any
	open        int
}

func (q *projectedQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("projectedQueryer does not execute writes")
}

func (q *projectedQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	if q.open > 0 {
		return nil, fmt.Errorf("query issued while %d earlier read(s) still hold open rows", q.open)
	}
	q.queries = append(q.queries, query)
	q.args = append(q.args, args)
	rows := func(data [][]any, err error) (db.Rows, error) {
		q.open++
		return &projectedRows{rows: data, err: err, open: &q.open}, nil
	}
	switch query {
	case projectedTerminalFailureInstanceQuery:
		return rows(q.instance, q.instanceErr)
	case projectedTerminalFailureAckInstancesQuery:
		return rows(q.ackIDs, q.ackIDsErr)
	case terminalFailureAckListQuery:
		return rows(q.acks, nil)
	case terminalFailureAckTargetQuery:
		return rows(q.target, nil)
	case terminalFailureListQuery:
		return rows(nil, nil)
	}
	return nil, fmt.Errorf("unexpected query %q", firstSQLLine(query))
}

func firstSQLLine(query string) string {
	return strings.SplitN(strings.TrimSpace(query), "\n", 2)[0]
}

// argsOf returns the arguments of every recorded run of query.
func (q *projectedQueryer) argsOf(query string) [][]any {
	var out [][]any
	for i, got := range q.queries {
		if got == query {
			out = append(out, q.args[i])
		}
	}
	return out
}

var projectedTestNow = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func projectedTestStore(q *projectedQueryer) *TerminalFailureAckStore {
	store := NewProjectedTerminalFailureAckStore(q, nil)
	store.now = func() time.Time { return projectedTestNow }
	return store
}

// instanceProjection is one row of the single-instance read: enabled,
// deactivated_at, extension_hosted, scan_interval_ns, projection_current. A
// nil value is SQL NULL.
func instanceProjection(enabled bool, deactivatedAt, hosted, intervalNS, current any) [][]any {
	return [][]any{{enabled, deactivatedAt, hosted, intervalNS, current}}
}

func TestProjectedInstanceReadRules(t *testing.T) {
	t.Parallel()
	errDriver := errors.New("driver: connection reset")
	fifteen := int64(15 * time.Minute)
	for name, tc := range map[string]struct {
		instance    [][]any
		instanceErr error
		// want is the outcome: "found", "not found", "not current", or "error".
		want     string
		interval time.Duration
		hosted   bool
	}{
		"no row":                          {want: "not found"},
		"no row with a failed read":       {instanceErr: errDriver, want: "error"},
		"disabled":                        {instance: instanceProjection(false, nil, false, fifteen, true), want: "not found"},
		"disabled and not current":        {instance: instanceProjection(false, nil, nil, nil, false), want: "not found"},
		"deactivated":                     {instance: instanceProjection(true, projectedTestNow, false, fifteen, true), want: "not found"},
		"deactivated and not current":     {instance: instanceProjection(true, projectedTestNow, nil, nil, false), want: "not found"},
		"current":                         {instance: instanceProjection(true, nil, false, fifteen, true), want: "found", interval: 15 * time.Minute},
		"current and hosted":              {instance: instanceProjection(true, nil, true, fifteen, true), want: "found", interval: 15 * time.Minute, hosted: true},
		"current with no interval":        {instance: instanceProjection(true, nil, false, nil, true), want: "found"},
		"not current":                     {instance: instanceProjection(true, nil, false, fifteen, false), want: "not current"},
		"current flag NULL":               {instance: instanceProjection(true, nil, false, fifteen, nil), want: "not current"},
		"hosted flag NULL":                {instance: instanceProjection(true, nil, nil, fifteen, true), want: "not current"},
		"row then a failed read":          {instance: instanceProjection(true, nil, false, fifteen, true), instanceErr: errDriver, want: "error"},
		"not current then a failed read":  {instance: instanceProjection(true, nil, false, fifteen, false), instanceErr: errDriver, want: "error"},
		"disabled row then a failed read": {instance: instanceProjection(false, nil, false, fifteen, true), instanceErr: errDriver, want: "error"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			target := [][]any{{"wi-1", "vendor_quota_exceeded", "list_org_alerts", projectedTestNow.Add(-time.Minute)}}
			q := &projectedQueryer{instance: tc.instance, instanceErr: tc.instanceErr, target: target}
			got, err := projectedTestStore(q).ResolveTarget(context.Background(), TerminalFailureAckRequest{
				CollectorKind: "security_alert", InstanceID: "inst-1", ScopeID: "scope-1",
			})
			if args := q.argsOf(projectedTerminalFailureInstanceQuery); len(args) != 1 || !slices.Equal(args[0], []any{"inst-1", "security_alert"}) {
				t.Fatalf("instance read args = %v, want one read bound to (instance id, kind)", args)
			}
			switch tc.want {
			case "not found":
				if !errors.Is(err, ErrTerminalFailureAckInstanceNotFound) {
					t.Fatalf("ResolveTarget() error = %v, want ErrTerminalFailureAckInstanceNotFound", err)
				}
			case "error":
				if err == nil || !errors.Is(err, errDriver) || errors.Is(err, ErrTerminalFailureAckInstanceNotFound) ||
					errors.Is(err, ErrCollectorInstanceProjectionNotCurrent) {
					t.Fatalf("ResolveTarget() error = %v, want the driver error, never not-found or not-current", err)
				}
			case "not current":
				var typed *CollectorInstanceProjectionNotCurrentError
				if !errors.Is(err, ErrCollectorInstanceProjectionNotCurrent) || !errors.As(err, &typed) ||
					typed.CollectorKind != "security_alert" || typed.InstanceID != "inst-1" {
					t.Fatalf("ResolveTarget() error = %v, want the typed not-current refusal naming the instance", err)
				}
				if err.Error() != ErrCollectorInstanceProjectionNotCurrent.Error() {
					t.Fatalf("refusal text %q quotes a row value; want the fixed text", err.Error())
				}
			case "found":
				if err != nil {
					t.Fatalf("ResolveTarget() error = %v", err)
				}
				targetArgs := q.argsOf(terminalFailureAckTargetQuery)
				if len(targetArgs) != 1 || targetArgs[0][3] != statusstore.TerminalFailureCutoff(projectedTestNow, tc.interval) {
					t.Fatalf("target read args = %v, want the cutoff of a %s interval", targetArgs, tc.interval)
				}
				if want := collector.BoundedFailureClassForInstance("security_alert", "vendor_quota_exceeded", tc.hosted); got.FailureClass != want {
					t.Fatalf("FailureClass = %q, want %q (hosted %t)", got.FailureClass, want, tc.hosted)
				}
			}
			if tc.want != "found" && len(q.argsOf(terminalFailureAckTargetQuery)) != 0 {
				t.Fatal("the failure read ran after the instance read refused")
			}
		})
	}
}

func TestProjectedListTerminalFailuresInstanceRules(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		instance [][]any
		wantErr  error
		listed   bool
	}{
		"no row":      {},
		"disabled":    {instance: instanceProjection(false, nil, nil, nil, false)},
		"not current": {instance: instanceProjection(true, nil, false, nil, false), wantErr: ErrCollectorInstanceProjectionNotCurrent},
		"current":     {instance: instanceProjection(true, nil, false, nil, true), listed: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := &projectedQueryer{instance: tc.instance}
			page, err := projectedTestStore(q).ListTerminalFailures(context.Background(),
				TerminalFailureListFilter{CollectorKind: "security_alert", InstanceID: "inst-1"})
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("ListTerminalFailures() error = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil || len(page.Items) != 0 {
				t.Fatalf("ListTerminalFailures() = %+v, %v; want an empty page", page, err)
			}
			if ran := len(q.argsOf(terminalFailureListQuery)) == 1; ran != tc.listed {
				t.Fatalf("list statement ran = %t, want %t", ran, tc.listed)
			}
		})
	}
}

// ackRecordRow is one row of terminalFailureAckListQuery.
func ackRecordRow(kind, instance, scope, rawClass string) []any {
	at := projectedTestNow.Add(-time.Hour)
	return []any{kind, instance, scope, rawClass, at, "wi-" + scope, "reason", "admin_token", "", at}
}

// ackInstanceRow is one row of the acks instance read: instance_id,
// collector_kind, extension_hosted, projection_current (nil is NULL).
func ackInstanceRow(id, kind string, hosted, current any) []any {
	return []any{id, kind, hosted, current}
}

func TestProjectedAckHostedRules(t *testing.T) {
	t.Parallel()
	const sa = "security_alert"
	const sensitiveClass = "vendor_quota_exceeded"
	plain := collector.BoundedFailureClassForInstance(sa, sensitiveClass, false)
	hosted := collector.BoundedFailureClassForInstance(sa, sensitiveClass, true)
	if plain == hosted {
		t.Fatalf("fixture class %q bounds the same for both flags; it cannot test the hosted rule", sensitiveClass)
	}
	insensitive := collector.BoundedFailureClassForInstance(sa, "collect_failure", false)
	if insensitive != collector.BoundedFailureClassForInstance(sa, "collect_failure", true) {
		t.Fatal("collect_failure must bound the same for both flags")
	}
	errDriver := errors.New("driver: connection reset")
	for name, tc := range map[string]struct {
		instances [][]any
		readErr   error
		// want is the bounded class of the sensitive records, or "not
		// current" or "error" for a refused read.
		want string
	}{
		"missing row bounds plain":            {want: plain},
		"row of another kind bounds plain":    {instances: [][]any{ackInstanceRow("inst-1", "git", true, true)}, want: plain},
		"current hosted row":                  {instances: [][]any{ackInstanceRow("inst-1", sa, true, true)}, want: hosted},
		"current plain row":                   {instances: [][]any{ackInstanceRow("inst-1", sa, false, true)}, want: plain},
		"not current row fails":               {instances: [][]any{ackInstanceRow("inst-1", sa, true, false)}, want: "not current"},
		"current row with NULL flag fails":    {instances: [][]any{ackInstanceRow("inst-1", sa, nil, true)}, want: "not current"},
		"NULL current flag fails":             {instances: [][]any{ackInstanceRow("inst-1", sa, true, nil)}, want: "not current"},
		"failed read is an error":             {readErr: errDriver, want: "error"},
		"failed read after a row is an error": {instances: [][]any{ackInstanceRow("inst-1", sa, true, true)}, readErr: errDriver, want: "error"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := &projectedQueryer{
				acks: [][]any{
					ackRecordRow(sa, "inst-1", "scope-a", sensitiveClass),
					ackRecordRow(sa, "inst-2", "scope-b", "collect_failure"),
					ackRecordRow(sa, "inst-1", "scope-c", sensitiveClass),
				},
				ackIDs: tc.instances, ackIDsErr: tc.readErr,
			}
			records, err := projectedTestStore(q).ListTerminalFailureAcks(context.Background(), TerminalFailureAckListFilter{})
			if args := q.argsOf(projectedTerminalFailureAckInstancesQuery); len(args) != 1 || !slices.Equal(args[0][0].([]string), []string{"inst-1"}) {
				t.Fatalf("acks instance read args = %v, want one read of the sorted distinct sensitive ids [inst-1]", args)
			}
			switch tc.want {
			case "not current":
				var typed *CollectorInstanceProjectionNotCurrentError
				if records != nil || !errors.As(err, &typed) || typed.CollectorKind != sa || typed.InstanceID != "inst-1" ||
					!errors.Is(err, ErrCollectorInstanceProjectionNotCurrent) {
					t.Fatalf("ListTerminalFailureAcks() = %+v, %v; want no records and the typed refusal naming %s/inst-1", records, err, sa)
				}
			case "error":
				if records != nil || !errors.Is(err, errDriver) || errors.Is(err, ErrCollectorInstanceProjectionNotCurrent) {
					t.Fatalf("ListTerminalFailureAcks() = %+v, %v; want no records and the driver error", records, err)
				}
			default:
				if err != nil {
					t.Fatalf("ListTerminalFailureAcks() error = %v", err)
				}
				got := []string{records[0].FailureClass, records[1].FailureClass, records[2].FailureClass}
				if want := []string{tc.want, insensitive, tc.want}; !slices.Equal(got, want) {
					t.Fatalf("classes = %v, want %v", got, want)
				}
			}
		})
	}
}

func TestProjectedAckReadSkipsInstancesWhenNoRecordIsHostedSensitive(t *testing.T) {
	t.Parallel()
	for name, acks := range map[string][][]any{
		"no records":          nil,
		"insensitive records": {ackRecordRow("security_alert", "gone", "scope-a", "collect_failure")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := &projectedQueryer{acks: acks}
			if _, err := projectedTestStore(q).ListTerminalFailureAcks(context.Background(), TerminalFailureAckListFilter{}); err != nil {
				t.Fatalf("ListTerminalFailureAcks() error = %v", err)
			}
			if !slices.Equal(q.queries, []string{terminalFailureAckListQuery}) {
				t.Fatalf("statements = %d, want only the acknowledgement list", len(q.queries))
			}
		})
	}
}

// TestProjectedStoreNeverReadsConfiguration pins that no statement the
// projected store issues names the configuration column, which can hold
// secret material and is never granted to its role.
func TestProjectedStoreNeverReadsConfiguration(t *testing.T) {
	t.Parallel()
	q := &projectedQueryer{
		instance: instanceProjection(true, nil, true, nil, true),
		target:   [][]any{{"wi-1", "collect_failure", "list_org_alerts", projectedTestNow}},
		acks:     [][]any{ackRecordRow("security_alert", "inst-1", "scope-a", "vendor_quota_exceeded")},
		ackIDs:   [][]any{ackInstanceRow("inst-1", "security_alert", true, true)},
	}
	store := projectedTestStore(q)
	ctx := context.Background()
	req := TerminalFailureAckRequest{CollectorKind: "security_alert", InstanceID: "inst-1", ScopeID: "scope-a"}
	if _, err := store.ResolveTarget(ctx, req); err != nil {
		t.Fatalf("ResolveTarget() error = %v", err)
	}
	if _, err := store.ListTerminalFailures(ctx, TerminalFailureListFilter{CollectorKind: "security_alert", InstanceID: "inst-1"}); err != nil {
		t.Fatalf("ListTerminalFailures() error = %v", err)
	}
	if _, err := store.ListTerminalFailureAcks(ctx, TerminalFailureAckListFilter{}); err != nil {
		t.Fatalf("ListTerminalFailureAcks() error = %v", err)
	}
	if len(q.queries) != 6 {
		t.Fatalf("statements = %d, want 6: two per read", len(q.queries))
	}
	for _, query := range append(q.queries, projectedTerminalFailureInstanceQuery, projectedTerminalFailureAckInstancesQuery) {
		if strings.Contains(strings.ToLower(query), "configuration") {
			t.Fatalf("statement %q names configuration", firstSQLLine(query))
		}
	}
}

// TestProjectedInstanceQueryMatchesTheDocumentedReference pins the
// single-instance statement to the reference read in
// terminal-failure-acknowledgement.md, byte for byte.
func TestProjectedInstanceQueryMatchesTheDocumentedReference(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile("terminal-failure-acknowledgement.md")
	if err != nil {
		t.Fatalf("read the design note: %v", err)
	}
	for _, query := range []string{projectedTerminalFailureInstanceQuery, projectedTerminalFailureAckInstancesQuery} {
		if !strings.Contains(string(doc), "```sql\n"+query+"\n```") {
			t.Fatalf("terminal-failure-acknowledgement.md does not carry the statement byte for byte:\n%s", query)
		}
	}
}

// TestProjectedAcknowledgeWithoutBeginnerRefuses pins that a read-only store
// (no beginner) never writes.
func TestProjectedAcknowledgeWithoutBeginnerRefuses(t *testing.T) {
	t.Parallel()
	q := &projectedQueryer{}
	if _, err := projectedTestStore(q).Acknowledge(context.Background(), ackRequest("inst-1", "scope-a")); err == nil {
		t.Fatal("Acknowledge() on a store with no beginner succeeded, want the not-configured refusal")
	}
	if len(q.queries) != 0 {
		t.Fatalf("Acknowledge() with no beginner ran %d statements, want 0", len(q.queries))
	}
}
