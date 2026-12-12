// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// lockedWriteBatchWireScript configures one hermetic PostgreSQL wire server
// response plan for locked write batch tests.
type lockedWriteBatchWireScript struct {
	mu sync.Mutex

	beginErr             *pgproto3.ErrorResponse
	writeErr             *pgproto3.ErrorResponse
	closeErr             *pgproto3.ErrorResponse
	rollbackErr          *pgproto3.ErrorResponse
	postRollbackTxStatus byte
	writeTag             string
	lockWaitText         string

	dials      atomic.Int32
	statements []string
	bindArgs   [][]string
}

func (s *lockedWriteBatchWireScript) recordStatement(sqlText string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statements = append(s.statements, sqlText)
}

func (s *lockedWriteBatchWireScript) recordBindArgs(params [][]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := make([]string, len(params))
	for i, p := range params {
		copied[i] = string(p)
	}
	s.bindArgs = append(s.bindArgs, copied)
}

func (s *lockedWriteBatchWireScript) snapshotStatements() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.statements)
}

func (s *lockedWriteBatchWireScript) snapshotBindArgs() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([][]string, len(s.bindArgs))
	for i, args := range s.bindArgs {
		out[i] = slices.Clone(args)
	}
	return out
}

func (s *lockedWriteBatchWireScript) takeErr(slot **pgproto3.ErrorResponse) *pgproto3.ErrorResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := *slot
	*slot = nil
	return err
}

func startLockedWriteBatchWireServer(t *testing.T, script *lockedWriteBatchWireScript, mode pgx.QueryExecMode) *pgx.ConnConfig {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			raw, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			script.dials.Add(1)
			go serveLockedWriteBatchWire(raw, script)
		}
	}()

	cfg, err := pgx.ParseConfig("postgres://u@" + listener.Addr().String() + "/d?sslmode=disable&connect_timeout=5")
	if err != nil {
		t.Fatalf("ParseConfig() error = %v", err)
	}
	cfg.DefaultQueryExecMode = mode
	return cfg
}

func serveLockedWriteBatchRollback(backend *pgproto3.Backend, script *lockedWriteBatchWireScript) (byte, bool) {
	nextStatus := script.postRollbackTxStatus
	if nextStatus == 0 {
		nextStatus = 'I'
	}
	if errResp := script.takeErr(&script.rollbackErr); errResp != nil {
		backend.Send(errResp)
		return nextStatus, true
	}
	backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("ROLLBACK")})
	return nextStatus, false
}

func serveLockedWriteBatchWire(raw net.Conn, script *lockedWriteBatchWireScript) {
	defer func() { _ = raw.Close() }()
	backend := pgproto3.NewBackend(raw, raw)
	if _, err := backend.ReceiveStartupMessage(); err != nil {
		return
	}
	backend.Send(&pgproto3.AuthenticationOk{})
	backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	if err := backend.Flush(); err != nil {
		return
	}

	writeTag := script.writeTag
	if writeTag == "" {
		writeTag = "UPDATE 3"
	}
	lockWaitText := script.lockWaitText
	if lockWaitText == "" {
		lockWaitText = "0.125"
	}

	var (
		currentSQL string
		failed     bool
		txStatus   byte = 'I'
	)
	for {
		msg, err := backend.Receive()
		if err != nil {
			return
		}
		switch m := msg.(type) {
		case *pgproto3.Query:
			script.recordStatement(m.String)
			if m.String == "ROLLBACK" {
				txStatus, _ = serveLockedWriteBatchRollback(backend, script)
			} else {
				backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("OK")})
			}
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: txStatus})
			if err := backend.Flush(); err != nil {
				return
			}
		case *pgproto3.Parse:
			if failed {
				continue
			}
			currentSQL = m.Query
			script.recordStatement(m.Query)
			backend.Send(&pgproto3.ParseComplete{})
		case *pgproto3.Bind:
			if failed {
				continue
			}
			script.recordBindArgs(m.Parameters)
			backend.Send(&pgproto3.BindComplete{})
		case *pgproto3.Describe:
			if failed {
				continue
			}
			if currentSQL == "SELECT lock($1)" {
				backend.Send(&pgproto3.RowDescription{
					Fields: []pgproto3.FieldDescription{{
						Name:         []byte("wait"),
						DataTypeOID:  pgtype.Float8OID,
						DataTypeSize: 8,
						TypeModifier: -1,
						Format:       0,
					}},
				})
				continue
			}
			backend.Send(&pgproto3.NoData{})
		case *pgproto3.Execute:
			if failed {
				continue
			}
			switch currentSQL {
			case beginLockedWriteBatchSQL:
				if errResp := script.takeErr(&script.beginErr); errResp != nil {
					failed = true
					txStatus = 'I'
					backend.Send(errResp)
					continue
				}
				txStatus = 'T'
				backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("BEGIN")})
			case "SELECT lock($1)":
				backend.Send(&pgproto3.DataRow{Values: [][]byte{[]byte(lockWaitText)}})
				backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
			case commitLockedWriteBatchSQL:
				txStatus = 'I'
				backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("COMMIT")})
				if errResp := script.takeErr(&script.closeErr); errResp != nil {
					backend.Send(errResp)
				}
			case "ROLLBACK":
				txStatus, failed = serveLockedWriteBatchRollback(backend, script)
			default:
				if errResp := script.takeErr(&script.writeErr); errResp != nil {
					failed = true
					txStatus = 'E'
					backend.Send(errResp)
					continue
				}
				backend.Send(&pgproto3.CommandComplete{CommandTag: []byte(writeTag)})
			}
		case *pgproto3.Close:
			if !failed {
				backend.Send(&pgproto3.CloseComplete{})
			}
		case *pgproto3.Sync:
			failed = false
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: txStatus})
			if err := backend.Flush(); err != nil {
				return
			}
		case *pgproto3.Terminate:
			return
		}
	}
}

func openLockedWriteBatchWirePool(t *testing.T, script *lockedWriteBatchWireScript, mode pgx.QueryExecMode) *sql.DB {
	t.Helper()

	cfg := startLockedWriteBatchWireServer(t, script, mode)
	pool := sql.OpenDB(stdlib.GetConnector(*cfg))
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	return pool
}

func sampleLockedWriteBatch() db.LockedWriteBatch {
	return db.LockedWriteBatch{
		Summary:   "test_batch",
		LockSQL:   "SELECT lock($1)",
		LockArgs:  []any{"domain-a"},
		WriteSQL:  "UPDATE leases SET owner = $1",
		WriteArgs: []any{"worker-1"},
	}
}

func TestSQLDBExecLockedWriteBatchRejectsSimpleProtocol(t *testing.T) {
	t.Parallel()

	script := &lockedWriteBatchWireScript{}
	pool := openLockedWriteBatchWirePool(t, script, pgx.QueryExecModeSimpleProtocol)

	_, err := (SQLDB{DB: pool}).ExecLockedWriteBatch(context.Background(), sampleLockedWriteBatch())
	if !errors.Is(err, db.ErrLockedWriteBatchUnsupported) {
		t.Fatalf("ExecLockedWriteBatch() error = %v, want db.ErrLockedWriteBatchUnsupported", err)
	}
	if got := script.snapshotStatements(); len(got) != 0 {
		t.Fatalf("simple_protocol sent statements %q, want none", got)
	}
}

func TestSQLDBExecLockedWriteBatchWireSuccess(t *testing.T) {
	t.Parallel()

	script := &lockedWriteBatchWireScript{writeTag: "UPDATE 3", lockWaitText: "0.125"}
	pool := openLockedWriteBatchWirePool(t, script, pgx.QueryExecModeExec)

	got, err := (SQLDB{DB: pool}).ExecLockedWriteBatch(context.Background(), sampleLockedWriteBatch())
	if err != nil {
		t.Fatalf("ExecLockedWriteBatch() error = %v, want nil", err)
	}
	want := db.LockedWriteResult{
		LockGranted:     true,
		LockWaitSeconds: 0.125,
		RowsAffected:    3,
	}
	if got != want {
		t.Fatalf("ExecLockedWriteBatch() result = %+v, want %+v", got, want)
	}
	wantStmts := []string{
		beginLockedWriteBatchSQL,
		"SELECT lock($1)",
		"UPDATE leases SET owner = $1",
		commitLockedWriteBatchSQL,
	}
	if stmts := script.snapshotStatements(); !slices.Equal(stmts, wantStmts) {
		t.Fatalf("wire statements = %q, want %q", stmts, wantStmts)
	}
	wantArgs := [][]string{{}, {"domain-a"}, {"worker-1"}, {}}
	if args := script.snapshotBindArgs(); !slices.EqualFunc(args, wantArgs, slices.Equal) {
		t.Fatalf("wire bind args = %q, want %q", args, wantArgs)
	}
}

func TestSQLDBExecLockedWriteBatchCloseErrorWrapsCause(t *testing.T) {
	t.Parallel()

	script := &lockedWriteBatchWireScript{
		closeErr: &pgproto3.ErrorResponse{Severity: "ERROR", Code: "57P01", Message: "post-commit close error"},
	}
	pool := openLockedWriteBatchWirePool(t, script, pgx.QueryExecModeExec)

	_, err := (SQLDB{DB: pool}).ExecLockedWriteBatch(context.Background(), sampleLockedWriteBatch())
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "57P01" {
		t.Fatalf("ExecLockedWriteBatch() error = %v, want wrapped *pgconn.PgError code 57P01", err)
	}
}

func TestSQLDBExecLockedWriteBatchSettlesFailedBatch(t *testing.T) {
	t.Parallel()

	t.Run("aborted_tx_rolls_back_and_reuses_conn", func(t *testing.T) {
		t.Parallel()

		script := &lockedWriteBatchWireScript{
			writeErr: &pgproto3.ErrorResponse{Severity: "ERROR", Code: "40P01", Message: "deadlock detected"},
		}
		pool := openLockedWriteBatchWirePool(t, script, pgx.QueryExecModeExec)

		got, err := (SQLDB{DB: pool}).ExecLockedWriteBatch(context.Background(), sampleLockedWriteBatch())
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "40P01" {
			t.Fatalf("ExecLockedWriteBatch() error = %v, want wrapped *pgconn.PgError code 40P01", err)
		}
		if !got.LockGranted || got.LockWaitSeconds != 0.125 {
			t.Fatalf("ExecLockedWriteBatch() result = %+v, want LockGranted=true LockWaitSeconds=0.125", got)
		}
		if !slices.Contains(script.snapshotStatements(), "ROLLBACK") {
			t.Fatalf("wire statements = %q, want ROLLBACK after aborted transaction", script.snapshotStatements())
		}
		if _, err := (SQLDB{DB: pool}).ExecLockedWriteBatch(context.Background(), sampleLockedWriteBatch()); err != nil {
			t.Fatalf("follow-up ExecLockedWriteBatch() error = %v, want nil", err)
		}
		if dials := script.dials.Load(); dials != 1 {
			t.Fatalf("wire dial count = %d, want 1 (settled connection reused)", dials)
		}
	})

	t.Run("idle_after_begin_failure_skips_rollback", func(t *testing.T) {
		t.Parallel()

		script := &lockedWriteBatchWireScript{
			beginErr: &pgproto3.ErrorResponse{Severity: "ERROR", Code: "25001", Message: "begin rejected"},
		}
		pool := openLockedWriteBatchWirePool(t, script, pgx.QueryExecModeExec)

		_, err := (SQLDB{DB: pool}).ExecLockedWriteBatch(context.Background(), sampleLockedWriteBatch())
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "25001" {
			t.Fatalf("ExecLockedWriteBatch() error = %v, want wrapped *pgconn.PgError code 25001", err)
		}
		if slices.Contains(script.snapshotStatements(), "ROLLBACK") {
			t.Fatalf("wire statements = %q, want no ROLLBACK when already idle", script.snapshotStatements())
		}
	})

	t.Run("failed_rollback_discards_conn_and_returns_batch_cause", func(t *testing.T) {
		t.Parallel()

		script := &lockedWriteBatchWireScript{
			writeErr:             &pgproto3.ErrorResponse{Severity: "ERROR", Code: "40P01", Message: "deadlock detected"},
			rollbackErr:          &pgproto3.ErrorResponse{Severity: "ERROR", Code: "XX000", Message: "rollback failed"},
			postRollbackTxStatus: 'I',
		}
		pool := openLockedWriteBatchWirePool(t, script, pgx.QueryExecModeExec)

		_, err := (SQLDB{DB: pool}).ExecLockedWriteBatch(context.Background(), sampleLockedWriteBatch())
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "40P01" {
			t.Fatalf("ExecLockedWriteBatch() error = %v, want original batch *pgconn.PgError 40P01", err)
		}
		if _, err := (SQLDB{DB: pool}).ExecLockedWriteBatch(context.Background(), sampleLockedWriteBatch()); err != nil {
			t.Fatalf("follow-up ExecLockedWriteBatch() error = %v, want nil", err)
		}
		if dials := script.dials.Load(); dials != 2 {
			t.Fatalf("wire dial count = %d, want 2 (unsettled connection discarded)", dials)
		}
	})
}

func TestSettleFailedLockedWriteBatch(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name                 string
		closeBeforeSettle    bool
		enterAbortedTx       bool
		rollbackErr          *pgproto3.ErrorResponse
		postRollbackTxStatus byte
		wantErr              error
		wantRollback         bool
	}{
		{
			name:              "closed_conn_discards",
			closeBeforeSettle: true,
			wantErr:           driver.ErrBadConn,
		},
		{
			name:         "idle_conn_skips_rollback",
			wantErr:      nil,
			wantRollback: false,
		},
		{
			name:                 "aborted_tx_rolls_back_to_idle",
			enterAbortedTx:       true,
			postRollbackTxStatus: 'I',
			wantErr:              nil,
			wantRollback:         true,
		},
		{
			name:                 "rollback_error_discards_even_if_idle",
			enterAbortedTx:       true,
			rollbackErr:          &pgproto3.ErrorResponse{Severity: "ERROR", Code: "XX000", Message: "rollback error"},
			postRollbackTxStatus: 'I',
			wantErr:              driver.ErrBadConn,
			wantRollback:         true,
		},
		{
			name:                 "rollback_ok_but_non_idle_discards",
			enterAbortedTx:       true,
			postRollbackTxStatus: 'E',
			wantErr:              driver.ErrBadConn,
			wantRollback:         true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			script := &lockedWriteBatchWireScript{
				rollbackErr:          tc.rollbackErr,
				postRollbackTxStatus: tc.postRollbackTxStatus,
			}
			if tc.enterAbortedTx {
				script.writeErr = &pgproto3.ErrorResponse{Severity: "ERROR", Code: "40P01", Message: "abort tx"}
			}
			cfg := startLockedWriteBatchWireServer(t, script, pgx.QueryExecModeExec)
			ctx := context.Background()
			conn, err := pgx.ConnectConfig(ctx, cfg)
			if err != nil {
				t.Fatalf("ConnectConfig() error = %v", err)
			}
			t.Cleanup(func() { _ = conn.Close(ctx) })

			if tc.enterAbortedTx {
				if _, err := sendLockedWriteBatch(ctx, conn, sampleLockedWriteBatch()); err == nil {
					t.Fatal("control: sendLockedWriteBatch() error = nil, want aborted tx error")
				}
				if got := conn.PgConn().TxStatus(); got != 'E' {
					t.Fatalf("control: TxStatus() = %q, want 'E'", got)
				}
			}
			if tc.closeBeforeSettle {
				if err := conn.Close(ctx); err != nil {
					t.Fatalf("Close() error = %v", err)
				}
			}

			gotErr := settleFailedLockedWriteBatch(ctx, conn)
			if !errors.Is(gotErr, tc.wantErr) {
				t.Fatalf("settleFailedLockedWriteBatch() error = %v, want %v", gotErr, tc.wantErr)
			}
			gotRollback := slices.Contains(script.snapshotStatements(), "ROLLBACK")
			if gotRollback != tc.wantRollback {
				t.Fatalf("ROLLBACK sent = %t, want %t (statements=%q)", gotRollback, tc.wantRollback, script.snapshotStatements())
			}
		})
	}
}
