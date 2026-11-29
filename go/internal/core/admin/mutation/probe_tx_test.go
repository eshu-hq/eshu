// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// errTxRefused ends the probe at its first statement boundary: the test only
// needs the options the probe asked the driver to begin with.
var errTxRefused = errors.New("fake driver refuses the transaction")

// txRecorder is a database/sql driver that records the options of every
// BeginTx and then refuses it, so no SQL ever runs.
type txRecorder struct {
	mu    sync.Mutex
	begun []driver.TxOptions
}

func (r *txRecorder) Open(string) (driver.Conn, error) { return &txRecorderConn{rec: r}, nil }

type txRecorderConn struct{ rec *txRecorder }

func (c *txRecorderConn) Prepare(string) (driver.Stmt, error) { return nil, errTxRefused }
func (c *txRecorderConn) Close() error                        { return nil }
func (c *txRecorderConn) Begin() (driver.Tx, error)           { return nil, errTxRefused }

// BeginTx is the only path database/sql takes for a non-default TxOptions on
// a driver that implements driver.ConnBeginTx.
func (c *txRecorderConn) BeginTx(_ context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.rec.mu.Lock()
	defer c.rec.mu.Unlock()
	c.rec.begun = append(c.rec.begun, opts)
	return nil, errTxRefused
}

// TestProbeSchemaBeginsReadOnlyRepeatableReadTransaction fails if the probe
// drops ReadOnly or weakens its isolation. The probe's statements are SELECTs
// either way, so no result-based test can tell.
func TestProbeSchemaBeginsReadOnlyRepeatableReadTransaction(t *testing.T) {
	rec := &txRecorder{}
	const name = "mutation_probe_tx_recorder"
	sql.Register(name, rec)
	db, err := sql.Open(name, "")
	if err != nil {
		t.Fatalf("open recorder pool: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	_, err = mutation.ProbeSchema(context.Background(), db, mutation.AuditAppendGrants())
	if !errors.Is(err, errTxRefused) {
		t.Fatalf("ProbeSchema error = %v, want the recorder's refusal", err)
	}

	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.begun) != 1 {
		t.Fatalf("probe began %d transactions, want exactly 1", len(rec.begun))
	}
	got := rec.begun[0]
	if !got.ReadOnly {
		t.Errorf("probe transaction ReadOnly = false, want true")
	}
	if want := driver.IsolationLevel(sql.LevelRepeatableRead); got.Isolation != want {
		t.Errorf("probe transaction isolation = %d, want repeatable read (%d)", got.Isolation, want)
	}
}
