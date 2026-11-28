// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// projectionRepairStore is a fakeStore that also repairs the #11715
// collector_instances projection.
type projectionRepairStore struct {
	fakeStore
	calls        int
	reconciledAt int
	result       workflow.CollectorInstanceProjectionRepair
	err          error
}

func (s *projectionRepairStore) RepairCollectorInstanceProjections(context.Context) (workflow.CollectorInstanceProjectionRepair, error) {
	s.calls++
	s.reconciledAt = len(s.observed)
	return s.result, s.err
}

func projectionRepairService(store Store, logs *bytes.Buffer) Service {
	return Service{
		Store:  store,
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
	}
}

func TestRunReconcileRepairsProjectionAfterReconcile(t *testing.T) {
	t.Parallel()

	store := &projectionRepairStore{result: workflow.CollectorInstanceProjectionRepair{Repaired: 2}}
	var logs bytes.Buffer
	if err := projectionRepairService(store, &logs).runReconcile(context.Background()); err != nil {
		t.Fatalf("runReconcile() error = %v", err)
	}
	if store.calls != 1 || store.reconciledAt != 1 {
		t.Fatalf("repair calls = %d after %d reconciles, want one repair after the reconcile", store.calls, store.reconciledAt)
	}
	if strings.Contains(logs.String(), "not current") {
		t.Fatalf("logs = %q, want no warning when every row is current", logs.String())
	}
}

func TestRunReconcileWarnsWhenProjectionRowsStayNotCurrent(t *testing.T) {
	t.Parallel()

	store := &projectionRepairStore{result: workflow.CollectorInstanceProjectionRepair{Raced: 1, NotCurrent: 1}}
	var logs bytes.Buffer
	if err := projectionRepairService(store, &logs).runReconcile(context.Background()); err != nil {
		t.Fatalf("runReconcile() error = %v", err)
	}
	if !strings.Contains(logs.String(), "collector instance projection rows still not current") ||
		!strings.Contains(logs.String(), "not_current_rows=1") {
		t.Fatalf("logs = %q, want the not-current warning with its count", logs.String())
	}
}

func TestRunReconcileRepairErrorDoesNotFailTheTick(t *testing.T) {
	t.Parallel()

	store := &projectionRepairStore{err: errors.New("connection reset")}
	var logs bytes.Buffer
	if err := projectionRepairService(store, &logs).runReconcile(context.Background()); err != nil {
		t.Fatalf("runReconcile() error = %v, want a repair failure to leave the tick running", err)
	}
	if !strings.Contains(logs.String(), "collector instance projection repair failed") {
		t.Fatalf("logs = %q, want the repair failure logged", logs.String())
	}
}

func TestRunReconcileSkipsRepairWhenReconcileFails(t *testing.T) {
	t.Parallel()

	store := &projectionRepairStore{fakeStore: fakeStore{reconcileErr: errors.New("boom")}}
	var logs bytes.Buffer
	if err := projectionRepairService(store, &logs).runReconcile(context.Background()); err == nil {
		t.Fatal("runReconcile() error = nil, want the reconcile error")
	}
	if store.calls != 0 {
		t.Fatalf("repair calls = %d, want none after a failed reconcile", store.calls)
	}
}

func TestRunReconcileWithoutRepairerStillReconciles(t *testing.T) {
	t.Parallel()

	store := &fakeStore{}
	var logs bytes.Buffer
	if err := projectionRepairService(store, &logs).runReconcile(context.Background()); err != nil {
		t.Fatalf("runReconcile() error = %v", err)
	}
	if len(store.observed) != 1 {
		t.Fatalf("reconcile calls = %d, want 1", len(store.observed))
	}
}
