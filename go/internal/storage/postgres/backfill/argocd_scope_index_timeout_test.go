// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

type argocdBackfillTxRecorder struct {
	parent       *argocdIsolationDBStub
	execs        []string
	deadlines    []time.Duration
	committed    bool
	rolledBack   bool
	backfillRows int64
}

func (tx *argocdBackfillTxRecorder) ExecContext(ctx context.Context, query string, _ ...any) (sql.Result, error) {
	tx.execs = append(tx.execs, query)
	if deadline, ok := ctx.Deadline(); ok {
		tx.deadlines = append(tx.deadlines, time.Until(deadline))
	} else {
		tx.deadlines = append(tx.deadlines, 0)
	}
	if query == BackfillArgoCDManifestScopeIndexBatchQuery {
		return stubRowsAffected(tx.backfillRows), nil
	}
	return stubRowsAffected(0), nil
}

func (tx *argocdBackfillTxRecorder) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return tx.parent.QueryContext(ctx, query, args...)
}

func (tx *argocdBackfillTxRecorder) Commit() error   { tx.committed = true; return nil }
func (tx *argocdBackfillTxRecorder) Rollback() error { tx.rolledBack = true; return nil }

type argocdIsolationDBStub struct {
	allActive      []ScopeGenerationPartition
	queryHandler   func(ctx context.Context, query string, args ...any) (db.Rows, error)
	backfillRows   int64
	txs            []*argocdBackfillTxRecorder
	directQueries  int
	parityAudits   [][]ScopeGenerationPartition
	cursorCalls    [][3]any
	failAllQueries bool
}

func (s *argocdIsolationDBStub) Begin(_ context.Context) (db.Transaction, error) {
	tx := &argocdBackfillTxRecorder{parent: s, backfillRows: s.backfillRows}
	s.txs = append(s.txs, tx)
	return tx, nil
}

func (s *argocdIsolationDBStub) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	if query == BackfillArgoCDManifestScopeIndexBatchQuery {
		return stubRowsAffected(s.backfillRows), nil
	}
	return nil, fmt.Errorf("unexpected direct exec: %s", firstLine(query))
}

func (s *argocdIsolationDBStub) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	s.directQueries++
	if s.failAllQueries {
		return nil, fmt.Errorf("unexpected query on lock conn: %s", firstLine(query))
	}
	if s.queryHandler != nil {
		return s.queryHandler(ctx, query, args...)
	}
	switch query {
	case ListArgoCDManifestScopeIndexParitySampleQuery:
		cursorScope, _ := args[0].(string)
		cursorGen, _ := args[1].(string)
		limit, _ := args[2].(int)
		s.cursorCalls = append(s.cursorCalls, [3]any{cursorScope, cursorGen, limit})
		var rows [][]any
		for _, p := range s.allActive {
			if p.ScopeID > cursorScope || (p.ScopeID == cursorScope && p.GenerationID > cursorGen) {
				rows = append(rows, []any{p.ScopeID, p.GenerationID})
				if len(rows) == limit {
					break
				}
			}
		}
		return &queueFakeRows{rows: rows}, nil
	case LookupArgoCDManifestScopeIndexQuery:
		scopes, _ := args[0].(array.StringArray)
		gens, _ := args[1].(array.StringArray)
		var rows [][]any
		var batch []ScopeGenerationPartition
		for i := range scopes {
			rows = append(rows, []any{scopes[i], gens[i], true, false})
			batch = append(batch, ScopeGenerationPartition{ScopeID: scopes[i], GenerationID: gens[i]})
		}
		s.parityAudits = append(s.parityAudits, batch)
		return &queueFakeRows{rows: rows}, nil
	case ListArgoCDBearingPartitionsParityOracleQuery:
		return &queueFakeRows{}, nil
	case CountActiveUnindexedArgoCDPartitionsQuery:
		return &queueFakeRows{rows: [][]any{{int64(0)}}}, nil
	default:
		return nil, fmt.Errorf("unexpected query: %s", firstLine(query))
	}
}

func TestArgoCDManifestScopeIndexMaintainerDefaultsAndBackfillTxTimeout(t *testing.T) {
	t.Parallel()

	if DefaultArgoCDScopeIndexBackfillBatchLimit != 32 {
		t.Fatalf("DefaultArgoCDScopeIndexBackfillBatchLimit = %d, want 32", DefaultArgoCDScopeIndexBackfillBatchLimit)
	}
	if DefaultArgoCDScopeIndexParitySampleLimit != 4 {
		t.Fatalf("DefaultArgoCDScopeIndexParitySampleLimit = %d, want 4", DefaultArgoCDScopeIndexParitySampleLimit)
	}
	if DefaultArgoCDScopeIndexParityTimeout != 15*time.Second {
		t.Fatalf("DefaultArgoCDScopeIndexParityTimeout = %s, want 15s", DefaultArgoCDScopeIndexParityTimeout)
	}
	if DefaultArgoCDScopeIndexParityClientHeadroom != 5*time.Second {
		t.Fatalf("DefaultArgoCDScopeIndexParityClientHeadroom = %s, want 5s", DefaultArgoCDScopeIndexParityClientHeadroom)
	}

	stub := &argocdIsolationDBStub{}
	if _, err := BackfillArgoCDManifestScopeIndex(context.Background(), stub, 0); err != nil {
		t.Fatalf("BackfillArgoCDManifestScopeIndex: %v", err)
	}
	if len(stub.txs) != 1 || !stub.txs[0].committed {
		t.Fatalf("expected committed backfill transaction when DB implements Beginner, got %d", len(stub.txs))
	}
	wantExecs := []string{"SET LOCAL statement_timeout = '60000'", BackfillArgoCDManifestScopeIndexBatchQuery}
	if !reflect.DeepEqual(stub.txs[0].execs, wantExecs) {
		t.Fatalf("backfill tx execs = %q, want %q", stub.txs[0].execs, wantExecs)
	}
	if got := stub.txs[0].deadlines[0]; got < 63*time.Second || got > 66*time.Second {
		t.Fatalf("backfill client deadline = %s, want ~65s (60s + 5s headroom)", got)
	}
}

func TestArgoCDManifestScopeIndexMaintainerConnectionSeparationAndCursorAfterVerify(t *testing.T) {
	t.Parallel()

	partitions := []ScopeGenerationPartition{
		{ScopeID: "scope-1", GenerationID: "gen-1"},
		{ScopeID: "scope-2", GenerationID: "gen-2"},
		{ScopeID: "scope-3", GenerationID: "gen-3"},
		{ScopeID: "scope-4", GenerationID: "gen-4"},
	}

	lockConn := &argocdIsolationDBStub{failAllQueries: true}
	var oracleCalls int
	pooled := &argocdIsolationDBStub{allActive: partitions}
	pooled.queryHandler = func(ctx context.Context, query string, args ...any) (db.Rows, error) {
		if query == ListArgoCDBearingPartitionsParityOracleQuery {
			oracleCalls++
			if oracleCalls == 1 {
				return nil, errors.New("connection reset by peer")
			}
			return &queueFakeRows{}, nil
		}
		prev := pooled.queryHandler
		pooled.queryHandler = nil
		rows, err := pooled.QueryContext(ctx, query, args...)
		pooled.queryHandler = prev
		return rows, err
	}

	maintainer := &ArgoCDManifestScopeIndexMaintainer{
		DB: pooled,
		TryLeadership: func(ctx context.Context, fn func(context.Context, db.ExecQueryer) error) (bool, error) {
			return true, fn(ctx, lockConn)
		},
	}

	// First pass fails parity with non-timeout error; cursor MUST NOT advance, lockConn NEVER queried.
	_, err := maintainer.RunOnce(context.Background())
	if err == nil {
		t.Fatal("first RunOnce error = nil, want non-timeout error")
	}
	if lockConn.directQueries != 0 {
		t.Fatalf("lockConn queries = %d, want 0 (parity must run on pooled m.DB)", lockConn.directQueries)
	}
	if maintainer.parityCursorScopeID != "" || maintainer.parityCursorGenID != "" {
		t.Fatalf("cursor advanced on failed parity audit to (%q, %q), want unchanged empty cursor",
			maintainer.parityCursorScopeID, maintainer.parityCursorGenID)
	}

	// Second pass succeeds from the SAME cursor position.
	rep, err := maintainer.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("second RunOnce error = %v", err)
	}
	if rep.Audited != 4 {
		t.Fatalf("second RunOnce Audited = %d, want 4", rep.Audited)
	}
	if maintainer.parityCursorScopeID != "scope-4" || maintainer.parityCursorGenID != "gen-4" {
		t.Fatalf("cursor = (%q, %q), want (scope-4, gen-4)", maintainer.parityCursorScopeID, maintainer.parityCursorGenID)
	}
}

func TestArgoCDManifestScopeIndexMaintainerParityTimeoutBisection(t *testing.T) {
	logs := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler { return slog.NewTextHandler(w, nil) })
	inst, reader := newTestArgoCDInstruments(t)

	partitions := []ScopeGenerationPartition{
		{ScopeID: "scope-1", GenerationID: "gen-1"},
		{ScopeID: "scope-2", GenerationID: "gen-2"},
		{ScopeID: "scope-3", GenerationID: "gen-3"},
		{ScopeID: "scope-4", GenerationID: "gen-4"},
	}

	var auditedScopes [][]string
	pooled := &argocdIsolationDBStub{allActive: partitions}
	pooled.queryHandler = func(ctx context.Context, query string, args ...any) (db.Rows, error) {
		if query == ListArgoCDBearingPartitionsParityOracleQuery {
			scopes := []string(args[0].(array.StringArray))
			auditedScopes = append(auditedScopes, append([]string(nil), scopes...))
			if len(scopes) > 1 {
				return nil, &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
			}
			if len(scopes) == 1 && scopes[0] == "scope-2" {
				return nil, &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
			}
			return &queueFakeRows{}, nil
		}
		prev := pooled.queryHandler
		pooled.queryHandler = nil
		rows, err := pooled.QueryContext(ctx, query, args...)
		pooled.queryHandler = prev
		return rows, err
	}

	maintainer := &ArgoCDManifestScopeIndexMaintainer{
		DB:                pooled,
		ParitySampleLimit: 4,
		ParityTimeout:     15 * time.Second,
		Instruments:       inst,
	}

	rep, err := maintainer.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce with 1-by-1 bisection failed: %v", err)
	}
	if rep.Audited != 3 {
		t.Fatalf("Audited = %d, want 3 verified partitions (1 timed out)", rep.Audited)
	}
	wantScopes := [][]string{
		{"scope-1", "scope-2", "scope-3", "scope-4"},
		{"scope-1"},
		{"scope-2"},
		{"scope-3"},
		{"scope-4"},
	}
	if !reflect.DeepEqual(auditedScopes, wantScopes) {
		t.Fatalf("auditedScopes = %#v, want %#v", auditedScopes, wantScopes)
	}
	if maintainer.parityCursorScopeID != "scope-4" || maintainer.parityCursorGenID != "gen-4" {
		t.Fatalf("cursor after bisection = (%q, %q), want (scope-4, gen-4)", maintainer.parityCursorScopeID, maintainer.parityCursorGenID)
	}
	if timeouts := countHistogramByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_probe_duration_seconds", map[string]string{
		"operation": "parity_audit", "outcome": "timeout",
	}); timeouts != 1 {
		t.Fatalf("parity_audit timeout metric count = %d, want 1", timeouts)
	}
	if successes := countHistogramByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_probe_duration_seconds", map[string]string{
		"operation": "parity_audit", "outcome": "success",
	}); successes != 3 {
		t.Fatalf("parity_audit success metric count = %d, want 3", successes)
	}
	gotLog := logs.String()
	for _, want := range []string{"level=WARN", "argocd_manifest_scope_index_parity_partition_timeout", "scope_id=scope-2", "generation_id=gen-2"} {
		if !strings.Contains(gotLog, want) {
			t.Fatalf("WARN log missing %q:\n%s", want, gotLog)
		}
	}

	// Headroom check: txs[0] is backfill (~65s), txs[1+] are parity (~20s = 15s + 5s headroom).
	if len(pooled.txs) < 2 {
		t.Fatalf("expected backfill + parity transactions on pooled DB, got %d", len(pooled.txs))
	}
	if got := pooled.txs[1].deadlines[0]; got < 18*time.Second || got > 21*time.Second {
		t.Fatalf("parity client deadline = %s, want ~20s (15s timeout + 5s headroom)", got)
	}
}

func TestArgoCDManifestScopeIndexMaintainerBisectionNonTimeoutStopsCursorAndCoverageAuditEmits(t *testing.T) {
	t.Parallel()
	inst, reader := newTestArgoCDInstruments(t)

	if strings.Contains(strings.ToLower(CountActiveUnindexedArgoCDPartitionsQuery), "fact_records") {
		t.Fatalf("CountActiveUnindexedArgoCDPartitionsQuery must never touch fact_records:\n%s", CountActiveUnindexedArgoCDPartitionsQuery)
	}

	partitions := []ScopeGenerationPartition{
		{ScopeID: "scope-1", GenerationID: "gen-1"},
		{ScopeID: "scope-2", GenerationID: "gen-2"},
	}
	pooled := &argocdIsolationDBStub{allActive: partitions}
	pooled.queryHandler = func(ctx context.Context, query string, args ...any) (db.Rows, error) {
		switch query {
		case CountActiveUnindexedArgoCDPartitionsQuery:
			return &queueFakeRows{rows: [][]any{{int64(3)}}}, nil
		case ListArgoCDBearingPartitionsParityOracleQuery:
			scopes := []string(args[0].(array.StringArray))
			if len(scopes) > 1 {
				return nil, &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
			}
			if scopes[0] == "scope-2" {
				return nil, errors.New("db connection dropped")
			}
			return &queueFakeRows{}, nil
		}
		prev := pooled.queryHandler
		pooled.queryHandler = nil
		rows, err := pooled.QueryContext(ctx, query, args...)
		pooled.queryHandler = prev
		return rows, err
	}

	maintainer := &ArgoCDManifestScopeIndexMaintainer{
		DB:                pooled,
		ParitySampleLimit: 4,
		Instruments:       inst,
	}
	rep, err := maintainer.RunOnce(context.Background())
	if err == nil {
		t.Fatal("expected non-timeout bisection failure")
	}
	if rep.Audited != 1 {
		t.Fatalf("Audited = %d, want 1 before non-timeout error", rep.Audited)
	}
	// Cursor advanced past verified scope-1, did NOT advance past failed scope-2.
	if maintainer.parityCursorScopeID != "scope-1" || maintainer.parityCursorGenID != "gen-1" {
		t.Fatalf("cursor = (%q, %q), want (scope-1, gen-1)", maintainer.parityCursorScopeID, maintainer.parityCursorGenID)
	}
	if unindexed := sumCounterByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_index_lookups_total", map[string]string{
		"operation": "coverage_audit", "result": "conservative_unindexed",
	}); unindexed != 3 {
		t.Fatalf("coverage_audit conservative_unindexed = %d, want 3", unindexed)
	}
	if errs := countHistogramByAttrs(t, reader, "eshu_dp_argocd_manifest_scope_probe_duration_seconds", map[string]string{
		"operation": "parity_audit", "outcome": "error",
	}); errs != 1 {
		t.Fatalf("parity_audit error count = %d, want 1", errs)
	}
}
