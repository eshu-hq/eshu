// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fake

import (
	"context"
	"errors"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

var (
	_ db.Beginner    = (*Beginner)(nil)
	_ db.Transaction = (*Tx)(nil)
)

// Tx is a db.Transaction with its own call log and its own staged responses.
// It embeds an ExecQueryer, so Execs, Queries, ExecErrors, Routes, and
// QueryResponses behave exactly as they do on the outer fake. Use it when a
// test must tell the calls made inside a transaction from the calls made on
// the outer handle; Transaction (returned by
// ExecQueryer.BeginReadOnlyRepeatableRead) instead delegates every call back
// to its parent.
//
// Commit and Rollback record that they ran and return CommitErr and
// RollbackErr. A Tx is meant to be used by pointer.
type Tx struct {
	ExecQueryer

	// CommitErr, when non-nil, is returned by Commit.
	CommitErr error
	// RollbackErr, when non-nil, is returned by Rollback.
	RollbackErr error

	mu sync.Mutex
	// Committed reports that Commit was called, whether or not it errored.
	Committed bool
	// RolledBack reports that Rollback was called, whether or not it errored.
	RolledBack bool
}

// Commit records the call and returns CommitErr.
func (tx *Tx) Commit() error {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	tx.Committed = true
	return tx.CommitErr
}

// Rollback records the call and returns RollbackErr.
func (tx *Tx) Rollback() error {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	tx.RolledBack = true
	return tx.RollbackErr
}

// Beginner is a db.Beginner that hands out staged Tx values in order. A
// caller stages one Tx per expected Begin call.
type Beginner struct {
	mu sync.Mutex

	// Txs is consumed FIFO: each Begin pops and returns the first Tx.
	Txs []*Tx
	// BeginErr, when non-nil, is returned by every Begin call before any Tx is
	// consumed.
	BeginErr error
	// BeginCalls counts every Begin call, including failed ones.
	BeginCalls int
}

// Begin counts the call, then returns BeginErr, or the next staged Tx. With
// no Tx left it fails with an error so a fixture gap surfaces at once.
func (b *Beginner) Begin(context.Context) (db.Transaction, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.BeginCalls++
	if b.BeginErr != nil {
		return nil, b.BeginErr
	}
	if len(b.Txs) == 0 {
		return nil, errors.New("fake: unexpected Begin: no staged Tx left")
	}
	tx := b.Txs[0]
	b.Txs = b.Txs[1:]
	return tx, nil
}
