// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/content"
)

// --- GetFileContent tests ---

// --- GetEntityContent tests ---

// --- SearchFileContent tests ---

// --- SearchEntityContent tests ---

// --- UpsertFileBatch tests ---

func TestContentStoreUpsertFileBatchInsertsRows(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	store := ContentStore{database: db}

	files := []content.Record{
		{Path: "main.go", Body: "package main\n", Metadata: map[string]string{"language": "go"}},
		{Path: "util.go", Body: "package util\n", Metadata: map[string]string{"language": "go"}},
	}

	if err := store.UpsertFileBatch(context.Background(), "repo-1", "generation-1", files); err != nil {
		t.Fatalf("UpsertFileBatch() error = %v, want nil", err)
	}
	if got, want := len(db.execs), 2; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	for _, exec := range db.execs {
		if !strings.Contains(exec.query, "INSERT INTO content_files") {
			t.Fatalf("query = %q, want content_files insert", exec.query)
		}
	}
}

func TestContentStoreUpsertFileBatchDeletesTombstoned(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	store := ContentStore{database: db}

	files := []content.Record{
		{Path: "deleted.go", Deleted: true},
	}

	if err := store.UpsertFileBatch(context.Background(), "repo-1", "generation-1", files); err != nil {
		t.Fatalf("UpsertFileBatch() error = %v, want nil", err)
	}
	if got, want := len(db.execs), 2; got != want {
		t.Fatalf("exec count = %d, want %d (entity delete + file delete)", got, want)
	}
	if !strings.Contains(db.execs[0].query, "DELETE FROM content_entities") {
		t.Fatalf("exec[0] = %q, want entity delete", db.execs[0].query)
	}
	if !strings.Contains(db.execs[1].query, "DELETE FROM content_files") {
		t.Fatalf("exec[1] = %q, want file delete", db.execs[1].query)
	}
}

func TestContentStoreUpsertFileBatchRejectsEmptyRepoID(t *testing.T) {
	t.Parallel()

	store := ContentStore{database: &fakeExecQueryer{}}

	err := store.UpsertFileBatch(context.Background(), "", "generation-1", []content.Record{{Path: "a.go"}})
	if err == nil {
		t.Fatal("UpsertFileBatch() error = nil, want non-nil")
	}
}

func TestContentStoreUpsertFileBatchRejectsEmptyPath(t *testing.T) {
	t.Parallel()

	store := ContentStore{database: &fakeExecQueryer{}}

	err := store.UpsertFileBatch(context.Background(), "repo-1", "generation-1", []content.Record{{Path: ""}})
	if err == nil {
		t.Fatal("UpsertFileBatch() error = nil, want non-nil")
	}
}

func TestContentStoreUpsertFileBatchBindsNullForBlankGeneration(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	store := ContentStore{database: db}

	files := []content.Record{{Path: "main.go", Body: "package main\n"}}
	if err := store.UpsertFileBatch(context.Background(), "repo-1", "   ", files); err != nil {
		t.Fatalf("UpsertFileBatch() error = %v, want nil", err)
	}
	if got := len(db.execs); got != 1 {
		t.Fatalf("exec count = %d, want 1", got)
	}
	// generation_id is the 12th bound arg; a blank writing generation must
	// bind NULL (backfill-eligible), not an empty string (#7889 review).
	args := db.execs[0].args
	if got := len(args); got != 12 {
		t.Fatalf("arg count = %d, want 12", got)
	}
	if args[11] != nil {
		t.Fatalf("generation_id arg = %v, want nil", args[11])
	}
}

func TestContentStoreUpsertFileBatchSkipsEmpty(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	store := ContentStore{database: db}

	if err := store.UpsertFileBatch(context.Background(), "repo-1", "generation-1", nil); err != nil {
		t.Fatalf("UpsertFileBatch() error = %v, want nil", err)
	}
	if got := len(db.execs); got != 0 {
		t.Fatalf("exec count = %d, want 0", got)
	}
}

// --- UpsertEntityBatch tests ---

func TestContentStoreUpsertEntityBatchInsertsRows(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	store := ContentStore{database: db}

	entities := []content.EntityRecord{
		{
			EntityID:   "entity-1",
			Path:       "main.go",
			EntityType: "function",
			EntityName: "main",
			StartLine:  1,
			EndLine:    10,
		},
	}

	if err := store.UpsertEntityBatch(context.Background(), "repo-1", entities); err != nil {
		t.Fatalf("UpsertEntityBatch() error = %v, want nil", err)
	}
	if got, want := len(db.execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(db.execs[0].query, "INSERT INTO content_entities") {
		t.Fatalf("query = %q, want content_entities insert", db.execs[0].query)
	}
}

func TestContentStoreUpsertEntityBatchDeletesTombstoned(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	store := ContentStore{database: db}

	entities := []content.EntityRecord{
		{
			EntityID:   "entity-1",
			Path:       "main.go",
			EntityType: "function",
			EntityName: "main",
			StartLine:  1,
			Deleted:    true,
		},
	}

	if err := store.UpsertEntityBatch(context.Background(), "repo-1", entities); err != nil {
		t.Fatalf("UpsertEntityBatch() error = %v, want nil", err)
	}
	if got, want := len(db.execs), 1; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(db.execs[0].query, "DELETE FROM content_entities") {
		t.Fatalf("query = %q, want entity delete", db.execs[0].query)
	}
}

func TestContentStoreUpsertEntityBatchRejectsEmptyRepoID(t *testing.T) {
	t.Parallel()

	store := ContentStore{database: &fakeExecQueryer{}}

	err := store.UpsertEntityBatch(context.Background(), "", []content.EntityRecord{
		{EntityID: "e1", Path: "a.go", EntityType: "function", EntityName: "f", StartLine: 1},
	})
	if err == nil {
		t.Fatal("UpsertEntityBatch() error = nil, want non-nil")
	}
}

func TestContentStoreUpsertEntityBatchRejectsInvalidEntity(t *testing.T) {
	t.Parallel()

	store := ContentStore{database: &fakeExecQueryer{}}

	err := store.UpsertEntityBatch(context.Background(), "repo-1", []content.EntityRecord{
		{EntityID: "", Path: "a.go", EntityType: "function", EntityName: "f", StartLine: 1},
	})
	if err == nil {
		t.Fatal("UpsertEntityBatch() error = nil, want non-nil for empty entity ID")
	}
}

func TestContentStoreUpsertEntityBatchSkipsEmpty(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	store := ContentStore{database: db}

	if err := store.UpsertEntityBatch(context.Background(), "repo-1", nil); err != nil {
		t.Fatalf("UpsertEntityBatch() error = %v, want nil", err)
	}
	if got := len(db.execs); got != 0 {
		t.Fatalf("exec count = %d, want 0", got)
	}
}
