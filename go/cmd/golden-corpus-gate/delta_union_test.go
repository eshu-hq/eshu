// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	gg "github.com/eshu-hq/eshu/go/internal/goldengate"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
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
		Rows: []gg.DeltaUnionActiveRow{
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
		Deltas: map[string]gg.DeltaUnionDeltaPaths{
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
		Rows: []gg.DeltaUnionActiveRow{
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
		Rows: []gg.DeltaUnionActiveRow{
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
		Deltas: map[string]gg.DeltaUnionDeltaPaths{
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
	phases := phaseSet("all")
	if !phases["delta-union"] {
		t.Fatal("phaseSet(all) omits delta-union")
	}
	if phases["statement-coverage"] {
		t.Fatal("phaseSet(all) must keep excluding opt-in statement-coverage")
	}
	if needsSnapshot(map[string]bool{"delta-union": true}) {
		t.Fatal("pure -phase=delta-union must skip the snapshot load")
	}
}
