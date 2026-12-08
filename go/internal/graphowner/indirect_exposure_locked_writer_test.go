// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphowner

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestIndirectExposureLockedWriterNilGateWritesThrough(t *testing.T) {
	t.Parallel()

	var gotEdges, gotNodes []map[string]any
	writeEdges := func(_ context.Context, rows []map[string]any, _, _, _ string) error {
		gotEdges = rows
		return nil
	}
	writeNodes := func(_ context.Context, rows []map[string]any, _, _, _ string) error {
		gotNodes = rows
		return nil
	}
	var retractEdgeCalls, retractScopeEdgeCalls, retractNodeCalls, retractScopeNodeCalls int
	retractEdges := func(context.Context, []string, string, string) error {
		retractEdgeCalls++
		return nil
	}
	retractScopeEdges := func(context.Context, []string, string, string) error {
		retractScopeEdgeCalls++
		return nil
	}
	retractNodes := func(context.Context, []string, string, string) error {
		retractNodeCalls++
		return nil
	}
	retractScopeNodes := func(context.Context, []string, string, string) error {
		retractScopeNodeCalls++
		return nil
	}

	rows := []map[string]any{{"uid": "a"}, {"uid": "b"}}
	w := NewIndirectExposureLockedWriter(nil, writeEdges, retractEdges, retractScopeEdges, writeNodes, retractNodes, retractScopeNodes)
	if err := w.WriteIndirectExposureEdges(context.Background(), rows, "scope-1", "gen-1", "reducer/indirect-exposure"); err != nil {
		t.Fatalf("WriteIndirectExposureEdges error = %v", err)
	}
	if err := w.WriteIndirectExposureNodes(context.Background(), rows, "scope-1", "gen-1", "reducer/indirect-exposure"); err != nil {
		t.Fatalf("WriteIndirectExposureNodes error = %v", err)
	}
	if !reflect.DeepEqual(gotEdges, rows) || !reflect.DeepEqual(gotNodes, rows) {
		t.Fatalf("nil gate altered forwarded rows: edges=%v nodes=%v", gotEdges, gotNodes)
	}
	if err := w.RetractIndirectExposureEdges(context.Background(), []string{"scope-1"}, "gen-1", "reducer/indirect-exposure"); err != nil {
		t.Fatalf("RetractIndirectExposureEdges error = %v", err)
	}
	if err := w.RetractScopeIndirectExposureEdges(context.Background(), []string{"scope-1"}, "gen-1", "reducer/indirect-exposure"); err != nil {
		t.Fatalf("RetractScopeIndirectExposureEdges error = %v", err)
	}
	if err := w.RetractIndirectExposureNodes(context.Background(), []string{"scope-1"}, "gen-1", "reducer/indirect-exposure"); err != nil {
		t.Fatalf("RetractIndirectExposureNodes error = %v", err)
	}
	if err := w.RetractScopeIndirectExposureNodes(context.Background(), []string{"scope-1"}, "gen-1", "reducer/indirect-exposure"); err != nil {
		t.Fatalf("RetractScopeIndirectExposureNodes error = %v", err)
	}
	if retractEdgeCalls != 1 || retractScopeEdgeCalls != 1 || retractNodeCalls != 1 || retractScopeNodeCalls != 1 {
		t.Fatalf("retract calls = (%d, %d, %d, %d), want (1, 1, 1, 1)", retractEdgeCalls, retractScopeEdgeCalls, retractNodeCalls, retractScopeNodeCalls)
	}
}

type advisoryLockTx struct {
	table      *advisoryLockTable
	held       []*sync.Mutex
	mu         sync.Mutex
	released   bool
	committed  bool
	rolledBack bool
}

func (tx *advisoryLockTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

func (tx *advisoryLockTx) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, nil
}

func (tx *advisoryLockTx) releaseAll() {
	tx.mu.Lock()
	if tx.released {
		tx.mu.Unlock()
		return
	}
	tx.released = true
	held := tx.held
	tx.held = nil
	tx.mu.Unlock()
	for i := len(held) - 1; i >= 0; i-- {
		held[i].Unlock()
	}
}

func (tx *advisoryLockTx) Commit() error {
	tx.committed = true
	tx.releaseAll()
	return nil
}

func (tx *advisoryLockTx) Rollback() error {
	tx.rolledBack = true
	tx.releaseAll()
	return nil
}

type advisoryLockTable struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func newAdvisoryLockTable() *advisoryLockTable {
	return &advisoryLockTable{locks: make(map[string]*sync.Mutex)}
}

func (t *advisoryLockTable) Begin(context.Context) (db.Transaction, error) {
	return &advisoryLockTx{table: t}, nil
}

func (t *advisoryLockTable) LockUIDs(_ context.Context, rawTx db.ExecQueryer, uids []string) error {
	tx, ok := rawTx.(*advisoryLockTx)
	if !ok {
		return fmt.Errorf("unexpected tx type %T", rawTx)
	}
	unique := make(map[string]struct{}, len(uids))
	sorted := make([]string, 0, len(uids))
	for _, u := range uids {
		trimmed := strings.TrimSpace(u)
		if trimmed == "" {
			continue
		}
		if _, dup := unique[trimmed]; dup {
			continue
		}
		unique[trimmed] = struct{}{}
		sorted = append(sorted, trimmed)
	}
	sort.Strings(sorted)

	t.mu.Lock()
	mutexes := make([]*sync.Mutex, 0, len(sorted))
	for _, u := range sorted {
		m, exists := t.locks[u]
		if !exists {
			m = &sync.Mutex{}
			t.locks[u] = m
		}
		mutexes = append(mutexes, m)
	}
	t.mu.Unlock()

	for _, m := range mutexes {
		m.Lock()
		tx.mu.Lock()
		tx.held = append(tx.held, m)
		tx.mu.Unlock()
	}
	return nil
}

// TestIndirectExposureLockedWriterConcurrentContention proves under -race that
// overlapping concurrent WriteIndirectExposureNodes calls serialize cleanly
// through LockOnlyGate using sorted per-UID locks without deadlocks or races.
func TestIndirectExposureLockedWriterConcurrentContention(t *testing.T) {
	t.Parallel()

	table := newAdvisoryLockTable()
	gate := &LockOnlyGate{database: table, store: table}

	// Intentionally unguarded by a mutex: only LockOnlyGate's per-UID advisory
	// locks protect concurrent read-modify-write inside writeNodes, so any
	// overlapping critical section fails immediately under -race or maxInFlight > 1.
	activePerUID := make(map[string]int)
	writeCounts := make(map[string]int)
	var overlapErr error

	writeNodes := func(_ context.Context, rows []map[string]any, _, _, _ string) error {
		for _, r := range rows {
			uid := r["uid"].(string)
			activePerUID[uid]++
			if activePerUID[uid] > 1 {
				overlapErr = fmt.Errorf("concurrent unsynchronized write on uid %s (active=%d)", uid, activePerUID[uid])
			}
			writeCounts[uid]++
		}
		runtime.Gosched()
		for _, r := range rows {
			uid := r["uid"].(string)
			activePerUID[uid]--
		}
		return nil
	}

	w := NewIndirectExposureLockedWriter(gate, nil, nil, nil, writeNodes, nil, nil)

	const workers = 8
	const iters = 5
	errs := make(chan error, workers*iters)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-start
			for iter := 0; iter < iters; iter++ {
				rows := []map[string]any{{"uid": "uid-shared-a"}, {"uid": "uid-shared-b"}}
				if (id+iter)%2 == 1 {
					// Alternate row order across goroutines to prove sorted lock acquisition avoids AB-BA deadlock.
					rows = []map[string]any{{"uid": "uid-shared-b"}, {"uid": "uid-shared-a"}}
				}
				errs <- w.WriteIndirectExposureNodes(
					context.Background(),
					rows,
					fmt.Sprintf("scope-%d", id),
					fmt.Sprintf("gen-%d", iter),
					"reducer/indirect-exposure",
				)
			}
		}(worker)
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent WriteIndirectExposureNodes error = %v", err)
		}
	}
	if overlapErr != nil {
		t.Fatal(overlapErr)
	}
	for _, uid := range []string{"uid-shared-a", "uid-shared-b"} {
		if writeCounts[uid] != workers*iters {
			t.Fatalf("writeCounts[%s] = %d, want %d", uid, writeCounts[uid], workers*iters)
		}
		if activePerUID[uid] != 0 {
			t.Fatalf("activePerUID[%s] = %d, want 0", uid, activePerUID[uid])
		}
	}
}
