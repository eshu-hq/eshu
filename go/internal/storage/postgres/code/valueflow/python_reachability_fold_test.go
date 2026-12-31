// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package valueflow

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

type foldTestDB struct {
	*recordingExecQueryer
}

func (d *foldTestDB) BeginReadOnlyRepeatableRead(_ context.Context) (db.Transaction, error) {
	return d, nil
}

func (d *foldTestDB) Commit() error   { return nil }
func (d *foldTestDB) Rollback() error { return nil }

type fakePythonFileFold struct {
	factIDs []string
}

func (f *fakePythonFileFold) Clone() contractsupply.FileFoldSnapshot {
	return &fakePythonFileFold{factIDs: append([]string(nil), f.factIDs...)}
}

func (f *fakePythonFileFold) ReplaceFrom(other contractsupply.FileFoldSnapshot) {
	if o, ok := other.(*fakePythonFileFold); ok && o != nil {
		f.factIDs = append([]string(nil), o.factIDs...)
	}
}

func (f *fakePythonFileFold) Add(envelope facts.Envelope) bool {
	f.factIDs = append(f.factIDs, envelope.FactID)
	return true
}

func makeTypedFileRow(idx int, observedAt time.Time) []any {
	raw := []byte(fmt.Sprintf(`{"relative_path":"pkg/mod_%d.py","language":"python"}`, idx))
	return []any{
		fmt.Sprintf("fact-%04d", idx),
		"scope-py",
		"gen-1",
		"file",
		fmt.Sprintf("key-%04d", idx),
		"v1",
		"git",
		int64(1),
		"high",
		"git",
		fmt.Sprintf("src-%04d", idx),
		"file://pkg",
		fmt.Sprintf("rec-%04d", idx),
		observedAt,
		false,
		raw,
	}
}

func TestFoldPythonReachabilityFilesRejectsNilDB(t *testing.T) {
	t.Parallel()

	fold := &fakePythonFileFold{}
	_, _, err := FoldPythonReachabilityFiles(
		context.Background(),
		PythonReachabilityEnv{},
		"scope-py",
		"gen-1",
		"language",
		[]string{"python"},
		fold,
	)
	if err == nil || !strings.Contains(err.Error(), "database is required") {
		t.Fatalf("FoldPythonReachabilityFiles(nil DB) err = %v, want database is required", err)
	}
}

func TestFoldPythonReachabilityFilesPaginatesFullPageBoundary(t *testing.T) {
	t.Parallel()

	baseTime := time.Date(2026, 12, 31, 6, 0, 0, 0, time.UTC)
	page1 := make([][]any, pgshared.ListFactsByKindPageSize)
	for i := range page1 {
		page1[i] = makeTypedFileRow(i, baseTime.Add(time.Duration(i)*time.Millisecond))
	}
	page2 := [][]any{
		makeTypedFileRow(pgshared.ListFactsByKindPageSize, baseTime.Add(time.Second)),
	}

	stub := &foldTestDB{
		recordingExecQueryer: &recordingExecQueryer{
			queryRows: []db.Rows{
				&fake.Rows{Data: page1},
				&fake.Rows{Data: page2},
			},
		},
	}
	fold := &fakePythonFileFold{}
	files, payloadBytes, err := FoldPythonReachabilityFiles(
		context.Background(),
		PythonReachabilityEnv{DB: stub},
		"scope-py",
		"gen-1",
		"language",
		[]string{"python"},
		fold,
	)
	if err != nil {
		t.Fatalf("FoldPythonReachabilityFiles: %v", err)
	}
	wantFiles := pgshared.ListFactsByKindPageSize + 1
	if files != wantFiles {
		t.Fatalf("files = %d, want %d", files, wantFiles)
	}
	if len(fold.factIDs) != wantFiles {
		t.Fatalf("folded factIDs = %d, want %d", len(fold.factIDs), wantFiles)
	}
	if payloadBytes <= 0 {
		t.Fatalf("payloadBytes = %d, want > 0", payloadBytes)
	}
	if len(stub.queries) != 2 {
		t.Fatalf("queries = %d, want 2 pages", len(stub.queries))
	}
}
