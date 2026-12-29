// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	gg "github.com/eshu-hq/eshu/go/tools/internal/goldengate"
)

type stubDeltaUnionGraphFiles struct {
	files map[string]map[string]int64
	err   error
}

func (s *stubDeltaUnionGraphFiles) DeltaUnionRepoFiles(_ context.Context, repoID string) (map[string]int64, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.files[repoID], nil
}

func deltaUnionPhaseSnapshot() pgstatus.DeltaUnionActiveSnapshot {
	return pgstatus.DeltaUnionActiveSnapshot{
		Rows: []pgstatus.DeltaUnionActiveRow{
			{
				RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-base", GenerationStatus: "superseded",
				Kind: "file", StableKey: "file:repo-1:keep.go", Path: "keep.go",
			},
			{
				RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-base", GenerationStatus: "superseded",
				Kind: "file", StableKey: "file:repo-1:w.go", Path: "w.go",
			},
			{
				RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-delta", GenerationStatus: "active", IsDelta: true,
				Kind: "file", StableKey: "file:repo-1:keep.go", Path: "keep.go",
			},
			{
				RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-delta", GenerationStatus: "active", IsDelta: true,
				Kind: "file", StableKey: "file:repo-1:x.go", Path: "x.go",
			},
		},
		Deltas: map[string]pgstatus.DeltaUnionDeltaPaths{
			"scope-1": {BaselineCommit: "commit-a", Changed: []string{"keep.go", "x.go"}, Deleted: []string{"w.go"}},
		},
	}
}

func TestEvaluateDeltaUnionSnapshotPasses(t *testing.T) {
	var r Report
	graph := &stubDeltaUnionGraphFiles{files: map[string]map[string]int64{
		"repo-1": {"keep.go": 0, "x.go": 0},
	}}
	if err := evaluateDeltaUnionSnapshot(context.Background(), deltaUnionPhaseSnapshot(), graph, &r); err != nil {
		t.Fatalf("evaluate() error = %v, want nil", err)
	}
	if r.Failed() {
		t.Fatalf("report failed, want pass: %+v", r)
	}
}

func TestEvaluateDeltaUnionSnapshotMismatchFails(t *testing.T) {
	var r Report
	graph := &stubDeltaUnionGraphFiles{files: map[string]map[string]int64{
		"repo-1": {"keep.go": 0, "x.go": 0, "w.go": 0},
	}}
	if err := evaluateDeltaUnionSnapshot(context.Background(), deltaUnionPhaseSnapshot(), graph, &r); err != nil {
		t.Fatalf("evaluate() error = %v, want nil", err)
	}
	if !r.Failed() {
		t.Fatal("report passed, want required failure on resurrected file")
	}
}

// A scope whose active generation is a full generation, not a delta, skips
// the delta-union phase without touching the graph (#7797): the check
// covers delta-active scopes only. The erroring graph stub proves the
// phase issues no read for such scopes.
func TestEvaluateDeltaUnionSnapshotNonDeltaSkips(t *testing.T) {
	snapshot := pgstatus.DeltaUnionActiveSnapshot{
		Rows: []pgstatus.DeltaUnionActiveRow{
			{
				RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-full", GenerationStatus: "active",
				Kind: "file", StableKey: "file:repo-1:config.yaml", Path: "config.yaml",
			},
			{
				RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-full", GenerationStatus: "active",
				Kind: "content_entity", StableKey: "content_entity:cfg-a", Path: "config.yaml",
			},
			{
				RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-full", GenerationStatus: "active",
				Kind: "content_entity", StableKey: "content_entity:cfg-b", Path: "config.yaml",
			},
		},
	}
	var r Report
	graph := &stubDeltaUnionGraphFiles{err: errors.New("graph must not be read for a non-delta scope")}
	if err := evaluateDeltaUnionSnapshot(context.Background(), snapshot, graph, &r); err != nil {
		t.Fatalf("evaluate() error = %v, want nil (non-delta scope skips without a graph read)", err)
	}
	if r.Failed() {
		t.Fatalf("report failed, want skip-with-reason: %+v", r)
	}
	if len(r.Findings) != 1 {
		t.Fatalf("findings = %d, want 1 skip check: %+v", len(r.Findings), r)
	}
	if got := r.Findings[0].Detail; !strings.Contains(got, "skip:") {
		t.Fatalf("finding detail = %q, want a skip-with-reason check", got)
	}
}

// A Module content_entity row on a delta-active scope must not drift the
// per-path count (#7797 P1): the ACTIVE read leaves its Entity flag false
// (graph readers count only :Function nodes), so the Function-count graph
// still passes the phase.
func TestEvaluateDeltaUnionSnapshotIgnoresNonFunctionEntities(t *testing.T) {
	snapshot := pgstatus.DeltaUnionActiveSnapshot{
		Rows: []pgstatus.DeltaUnionActiveRow{
			{
				RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-base", GenerationStatus: "superseded",
				Kind: "file", StableKey: "file:repo-1:other.go", Path: "other.go",
			},
			{
				RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-base", GenerationStatus: "superseded",
				Kind: "content_entity", StableKey: "content_entity:other-fn", Path: "other.go", Entity: true,
			},
			{
				RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-base", GenerationStatus: "superseded",
				Kind: "content_entity", StableKey: "content_entity:other-mod", Path: "other.go", Entity: false,
			},
			{
				RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-delta", GenerationStatus: "active", IsDelta: true,
				Kind: "file", StableKey: "file:repo-1:keep.go", Path: "keep.go",
			},
		},
		Deltas: map[string]pgstatus.DeltaUnionDeltaPaths{
			"scope-1": {BaselineCommit: "commit-a", Changed: []string{"keep.go"}},
		},
	}
	var r Report
	graph := &stubDeltaUnionGraphFiles{files: map[string]map[string]int64{
		"repo-1": {"keep.go": 0, "other.go": 1},
	}}
	if err := evaluateDeltaUnionSnapshot(context.Background(), snapshot, graph, &r); err != nil {
		t.Fatalf("evaluate() error = %v, want nil", err)
	}
	if r.Failed() {
		t.Fatalf("report failed, want pass: %+v", r)
	}
}

func TestEvaluateDeltaUnionSnapshotGraphErrorFails(t *testing.T) {
	var r Report
	graph := &stubDeltaUnionGraphFiles{err: errors.New("bolt unavailable")}
	if err := evaluateDeltaUnionSnapshot(context.Background(), deltaUnionPhaseSnapshot(), graph, &r); err == nil {
		t.Fatal("evaluate() error = nil, want graph read failure")
	}
}

func TestDeltaUnionPhaseRegistered(t *testing.T) {
	phases, err := phaseSet("all")
	if err != nil {
		t.Fatalf("phaseSet(all): %v", err)
	}
	if !phases["delta-union"] {
		t.Fatal("phaseSet(all) omits delta-union")
	}
	if phases["delta-readers"] {
		t.Fatal("phaseSet(all) must keep excluding opt-in delta-readers")
	}
	if needsSnapshot(map[string]bool{"delta-union": true}) {
		t.Fatal("pure -phase=delta-union must skip the snapshot load")
	}
}

func TestDeltaUnionBoundaryStructsMatchPostgres(t *testing.T) {
	t.Parallel()

	assertStructFields := func(name string, a, b reflect.Type) {
		t.Helper()
		if a.NumField() != b.NumField() {
			t.Fatalf("%s field count mismatch: %s has %d, %s has %d", name, a, a.NumField(), b, b.NumField())
		}
		for i := 0; i < a.NumField(); i++ {
			fa, fb := a.Field(i), b.Field(i)
			if fa.Name != fb.Name {
				t.Fatalf("%s field %d name mismatch: %s vs %s", name, i, fa.Name, fb.Name)
			}
			if fa.Type.Kind() != fb.Type.Kind() {
				t.Fatalf("%s.%s kind mismatch: %s vs %s", name, fa.Name, fa.Type, fb.Type)
			}
		}
	}

	assertStructFields("DeltaUnionActiveRow", reflect.TypeOf(pgstatus.DeltaUnionActiveRow{}), reflect.TypeOf(gg.DeltaUnionActiveRow{}))
	assertStructFields("DeltaUnionChainLink", reflect.TypeOf(pgstatus.DeltaUnionChainLink{}), reflect.TypeOf(gg.DeltaUnionChainLink{}))
	assertStructFields("DeltaUnionDeltaPaths", reflect.TypeOf(pgstatus.DeltaUnionDeltaPaths{}), reflect.TypeOf(gg.DeltaUnionDeltaPaths{}))
}

func TestEvaluateDeltaUnionSnapshotForwardsIncrementalChain(t *testing.T) {
	t.Parallel()

	snapshot := pgstatus.DeltaUnionActiveSnapshot{
		Rows: []pgstatus.DeltaUnionActiveRow{
			{RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-full", GenerationStatus: "superseded", Kind: "file", StableKey: "file:base.go", Path: "base.go"},
			{RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-full", GenerationStatus: "superseded", Kind: "file", StableKey: "file:removed.go", Path: "removed.go"},
			{RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-d1", GenerationStatus: "superseded", IsDelta: true, Kind: "file", StableKey: "file:d1.go", Path: "d1.go"},
			{RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-d2", GenerationStatus: "active", IsDelta: true, Kind: "file", StableKey: "file:d2.go", Path: "d2.go"},
		},
		Deltas: map[string]pgstatus.DeltaUnionDeltaPaths{
			"scope-1": {
				BaselineCommit: "commit-a",
				Changed:        []string{"d2.go"},
				Deleted:        []string{"removed.go"},
				Chain: []pgstatus.DeltaUnionChainLink{
					{GenerationID: "gen-d1", Changed: []string{"d1.go"}},
					{GenerationID: "gen-d2", Changed: []string{"d2.go"}, Deleted: []string{"removed.go"}},
				},
			},
		},
	}
	var r Report
	graph := &stubDeltaUnionGraphFiles{files: map[string]map[string]int64{
		"repo-1": {"base.go": 0, "d1.go": 0, "d2.go": 0},
	}}
	if err := evaluateDeltaUnionSnapshot(context.Background(), snapshot, graph, &r); err != nil {
		t.Fatalf("evaluate() error = %v, want nil", err)
	}
	if r.Failed() {
		t.Fatalf("report failed for multi-link chain, want pass: %+v", r)
	}
}
