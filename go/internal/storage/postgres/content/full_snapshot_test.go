// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"

	pgfake "github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"

	contentpkg "github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// deletedPathsByTable returns, per table, the (repo_id, relative_path) pairs the
// recorded (repo_id, relative_path) IN (...) deletes carried, as "repo|path".
func deletedPathsByTable(fake *pgfake.ExecQueryer) map[string][]string {
	out := map[string][]string{}
	for _, exec := range fake.Execs {
		for _, table := range []string{"content_entities", "content_file_references", "content_files"} {
			if !strings.HasPrefix(exec.Query, "DELETE FROM "+table+" WHERE (repo_id, relative_path) IN (") {
				continue
			}
			for i := 0; i+1 < len(exec.Args); i += 2 {
				out[table] = append(out[table], exec.Args[i].(string)+"|"+exec.Args[i+1].(string))
			}
		}
	}
	for table := range out {
		sort.Strings(out[table])
	}
	return out
}

// requireSubset fails unless every want pair is in got.
func requireSubset(t *testing.T, label string, want, got []string) {
	t.Helper()
	have := make(map[string]struct{}, len(got))
	for _, pair := range got {
		have[pair] = struct{}{}
	}
	for _, pair := range want {
		if _, ok := have[pair]; !ok {
			t.Fatalf("%s = %v, missing %s", label, got, pair)
		}
	}
}

// requireOnlyFreshDeletes fails when any entity or file row is deleted, or when
// a reference delete names a path outside fresh. The reference refresh of a
// touched file is expected and is the only delete a write with nothing stale
// may issue.
func requireOnlyFreshDeletes(t *testing.T, deletes map[string][]string, fresh ...string) {
	t.Helper()
	for _, table := range []string{"content_entities", "content_files"} {
		if len(deletes[table]) != 0 {
			t.Fatalf("%s deletes = %v, want none", table, deletes[table])
		}
	}
	allowed := make(map[string]struct{}, len(fresh))
	for _, pair := range fresh {
		allowed[pair] = struct{}{}
	}
	for _, pair := range deletes["content_file_references"] {
		if _, ok := allowed[pair]; !ok {
			t.Fatalf("content_file_references delete names %s, which is not a fresh path %v", pair, fresh)
		}
	}
}

func listedContentFilePathReads(fake *pgfake.ExecQueryer) int {
	reads := 0
	for _, query := range fake.Queries {
		if query.Query == listContentFilePathsSQL {
			reads++
		}
	}
	return reads
}

func storedPathRows(paths ...string) [][]any {
	rows := make([][]any, 0, len(paths))
	for _, path := range paths {
		rows = append(rows, []any{path})
	}
	return rows
}

// TestContentWriterFullSnapshotDeletesStoredPathsItLacks pins the writer-side
// contract of #7447 item 5 without a database: a full snapshot reads the
// repository's stored paths once, and exactly the stored paths its Records do
// not carry go through the entity, reference and file deletes. The live tests
// prove the same against PostgreSQL; this one runs in the default pass.
func TestContentWriterFullSnapshotDeletesStoredPathsItLacks(t *testing.T) {
	t.Parallel()

	fake := &pgfake.ExecQueryer{FallbackRoutes: contentFakeFallbackRoutes(), Routes: []pgfake.Route{staleFingerprintRoute(nil), contentFilePathsRoute(storedPathRows("keep.go", "x.go", "old/b.go", "y.go"))}}
	writer := NewContentWriter(withTransactions(fake))

	_, err := writer.Write(context.Background(), contentpkg.Materialization{
		RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-d", FullSnapshot: true,
		Records: []contentpkg.Record{
			{Path: "keep.go", Body: "package p\n"},
			{Path: "y.go", Body: "package p\n"},
		},
	})
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	if got := listedContentFilePathReads(fake); got != 1 {
		t.Fatalf("stored-path reads = %d, want 1", got)
	}
	want := []string{"repo-1|old/b.go", "repo-1|x.go"}
	deletes := deletedPathsByTable(fake)
	// Only the reap deletes entity and file rows for a path the Records carry
	// no tombstone for, so those two tables must match the stale set exactly.
	for _, table := range []string{"content_entities", "content_files"} {
		if !reflect.DeepEqual(deletes[table], want) {
			t.Fatalf("%s deleted pairs = %v, want %v", table, deletes[table], want)
		}
	}
	// Every touched file also has its references deleted before they are
	// re-inserted, with the same statement text, so that table must contain the
	// stale set and may also name the fresh paths.
	requireSubset(t, "content_file_references deleted pairs", want, deletes["content_file_references"])
}

// TestContentWriterDeltaMaterializationNeverReadsStoredPaths pins the zero
// value: without FullSnapshot no stored-path read is issued and nothing is
// deleted for a path the Records do not name.
func TestContentWriterDeltaMaterializationNeverReadsStoredPaths(t *testing.T) {
	t.Parallel()

	fake := &pgfake.ExecQueryer{FallbackRoutes: contentFakeFallbackRoutes(), Routes: []pgfake.Route{staleFingerprintRoute(nil), contentFilePathsRoute(storedPathRows("keep.go", "x.go"))}}
	writer := NewContentWriter(withTransactions(fake))

	_, err := writer.Write(context.Background(), contentpkg.Materialization{
		RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-b",
		Records: []contentpkg.Record{{Path: "keep.go", Body: "package p\n"}},
	})
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	if got := listedContentFilePathReads(fake); got != 0 {
		t.Fatalf("stored-path reads = %d, want 0 for a materialization that is not a full snapshot", got)
	}
	requireOnlyFreshDeletes(t, deletedPathsByTable(fake), "repo-1|keep.go")
}

// TestContentWriterFullSnapshotWithNothingStaleDeletesNothing pins the common
// case, every first generation and most reconciliation snapshots: one read and
// no delete.
func TestContentWriterFullSnapshotWithNothingStaleDeletesNothing(t *testing.T) {
	t.Parallel()

	fake := &pgfake.ExecQueryer{FallbackRoutes: contentFakeFallbackRoutes(), Routes: []pgfake.Route{staleFingerprintRoute(nil), contentFilePathsRoute(storedPathRows("keep.go"))}}
	writer := NewContentWriter(withTransactions(fake))

	_, err := writer.Write(context.Background(), contentpkg.Materialization{
		RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-d", FullSnapshot: true,
		Records: []contentpkg.Record{{Path: "keep.go", Body: "package p\n"}},
	})
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	if got := listedContentFilePathReads(fake); got != 1 {
		t.Fatalf("stored-path reads = %d, want 1", got)
	}
	requireOnlyFreshDeletes(t, deletedPathsByTable(fake), "repo-1|keep.go")
}

// TestContentWriterFullSnapshotDerivesInfraInventoryForReapedPaths pins that a
// reaped path also leaves the infra read model. The derive mirrors exactly the
// paths of the Records it is given, so a stale path that was deleted from
// content_entities but never handed to it would keep its
// infra_resource_entities rows, and the read model would stop mirroring the
// content store with nothing marking the repository dirty.
func TestContentWriterFullSnapshotDerivesInfraInventoryForReapedPaths(t *testing.T) {
	t.Parallel()

	inner := &pgfake.ExecQueryer{FallbackRoutes: contentFakeFallbackRoutes(), Routes: []pgfake.Route{staleFingerprintRoute(nil), contentFilePathsRoute(storedPathRows("a.tf", "b.tf"))}}
	database := withTransactions(inner)
	writer := NewContentWriter(database)

	_, err := writer.Write(context.Background(), contentpkg.Materialization{
		RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-d", FullSnapshot: true,
		Records: []contentpkg.Record{{Path: "a.tf", Body: "resource {}"}},
	})
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	var derived []string
	for _, call := range database.txExecs {
		if strings.Contains(call.Query, "DELETE FROM infra_resource_entities") {
			derived = append(derived, []string(call.Args[1].(array.StringArray))...)
		}
	}
	sort.Strings(derived)
	if want := []string{"a.tf", "b.tf"}; !reflect.DeepEqual(derived, want) {
		t.Fatalf("infra derive paths = %v, want %v: the reaped path b.tf must be re-derived", derived, want)
	}

	deletedReaped := false
	for _, call := range append(append([]pgfake.ExecCall(nil), database.txExecs...), inner.Execs...) {
		if !strings.Contains(call.Query, "DELETE FROM content_files") {
			continue
		}
		for _, arg := range call.Args {
			if s, ok := arg.(string); ok && s == "b.tf" {
				deletedReaped = true
			}
			if s, ok := arg.(string); ok && s == "a.tf" {
				t.Fatalf("content_files delete args = %v, must not include retained a.tf", call.Args)
			}
		}
	}
	if !deletedReaped {
		t.Fatalf("no content_files delete carried reaped b.tf (the reaped path must ride a Deleted record)")
	}
	for _, call := range append(append([]pgfake.ExecCall(nil), database.txExecs...), inner.Execs...) {
		if !strings.Contains(call.Query, "INSERT INTO content_files") {
			continue
		}
		for _, arg := range call.Args {
			if s, ok := arg.(string); ok && s == "b.tf" {
				t.Fatalf("content_files upsert carried reaped b.tf as a live record; the reaped path must ride a Deleted record")
			}
		}
	}
	for _, call := range inner.Queries {
		if !strings.Contains(call.Query, "INSERT INTO content_files") {
			continue
		}
		for _, arg := range call.Args {
			if s, ok := arg.(string); ok && s == "b.tf" {
				t.Fatalf("content_files upsert query carried reaped b.tf as a live record; the reaped path must ride a Deleted record")
			}
		}
	}
}

// TestContentWriterFullSnapshotKeepsRetainedPaths pins the collector-skip case
// from the #7447 review. A file whose body could not be re-read has a file fact
// (the graph File node stays) but no content Record, so the projector passes its
// path as retained. The reap must leave its stored content alone and still
// remove a path that is in neither the Records nor the retained set.
func TestContentWriterFullSnapshotKeepsRetainedPaths(t *testing.T) {
	t.Parallel()

	fake := &pgfake.ExecQueryer{FallbackRoutes: contentFakeFallbackRoutes(), Routes: []pgfake.Route{staleFingerprintRoute(nil), contentFilePathsRoute(storedPathRows("kept.go", "skipped.go", "gone.go"))}}
	writer := NewContentWriter(withTransactions(fake))

	_, err := writer.Write(context.Background(), contentpkg.Materialization{
		RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-d", FullSnapshot: true,
		Records:       []contentpkg.Record{{Path: "kept.go", Body: "package p\n"}},
		RetainedPaths: []string{"skipped.go"},
	})
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	want := []string{"repo-1|gone.go"}
	deletes := deletedPathsByTable(fake)
	for _, table := range []string{"content_entities", "content_files"} {
		if !reflect.DeepEqual(deletes[table], want) {
			t.Fatalf("%s deleted pairs = %v, want only the path absent from the snapshot %v", table, deletes[table], want)
		}
	}
}

// TestContentWriterFullSnapshotDoesNotCountTombstonedPathsAsStale pins the
// review nit: a path the snapshot explicitly tombstones is deleted by the
// tombstone loop, so it must not also be classified stale, which would delete it
// twice and blur stale_file_count.
func TestContentWriterFullSnapshotDoesNotCountTombstonedPathsAsStale(t *testing.T) {
	t.Parallel()

	fake := &pgfake.ExecQueryer{FallbackRoutes: contentFakeFallbackRoutes(), Routes: []pgfake.Route{staleFingerprintRoute(nil), contentFilePathsRoute(storedPathRows("keep.go", "tomb.go", "gone.go"))}}
	writer := NewContentWriter(withTransactions(fake))

	_, err := writer.Write(context.Background(), contentpkg.Materialization{
		RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-d", FullSnapshot: true,
		Records: []contentpkg.Record{
			{Path: "keep.go", Body: "package p\n"},
			{Path: "tomb.go", Deleted: true},
		},
	})
	if err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	deletes := deletedPathsByTable(fake)
	want := []string{"repo-1|gone.go", "repo-1|tomb.go"}
	for _, table := range []string{"content_entities", "content_files"} {
		if !reflect.DeepEqual(deletes[table], want) {
			t.Fatalf("%s deleted pairs = %v, want each path exactly once %v", table, deletes[table], want)
		}
	}
}
