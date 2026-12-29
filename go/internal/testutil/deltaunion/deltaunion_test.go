// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltaunion

import "testing"

func TestCompareRepoNonDeltaActiveSkips(t *testing.T) {
	t.Parallel()

	expected := Expectation{
		RepoID: "repo-1", ScopeID: "scope-1",
		ActiveGenerationID: "gen-full", ActiveIsDelta: false,
		Files: map[string]int64{"keep.go": 2},
	}
	observed := Observation{
		RepoID: "repo-1",
		Files:  map[string]int64{"keep.go": 1},
	}
	result := CompareRepo(expected, observed)
	if result.Outcome != RepoSkipped {
		t.Fatalf("CompareRepo() outcome = %q, want %q (missing=%v extra=%v drifted=%v)",
			result.Outcome, RepoSkipped, result.Missing, result.Extra, result.Drifted)
	}
}

func TestAssembleExpectationsOverlaysBaseWithDelta(t *testing.T) {
	t.Parallel()

	rows := []ActiveRow{
		{
			RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-base", GenerationStatus: "superseded", IsDelta: false,
			Kind: "file", StableKey: "file:repo-1:keep.go", Path: "keep.go",
		},
		{
			RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-base", GenerationStatus: "superseded", IsDelta: false,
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
		{
			RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-delta", GenerationStatus: "active", IsDelta: true,
			Kind: "content_entity", StableKey: "content_entity:gone", Path: "w.go", Tombstone: true,
		},
	}
	got := AssembleExpectations(rows, map[string]DeltaPaths{
		"scope-1": {BaselineCommit: "commit-a", Changed: []string{"keep.go", "x.go"}, Deleted: []string{"w.go"}},
	})
	if len(got) != 1 {
		t.Fatalf("expectations = %d, want 1", len(got))
	}
	exp := got[0]
	if exp.BaseGenerationID != "gen-base" || exp.ActiveGenerationID != "gen-delta" || !exp.ActiveIsDelta {
		t.Fatalf("generation annotation = %+v, want base gen-base and active delta gen-delta", exp)
	}
	for _, want := range []string{"keep.go", "x.go"} {
		if _, ok := exp.Files[want]; !ok {
			t.Fatalf("expected files = %v, want %q", exp.Files, want)
		}
	}
	if _, ok := exp.Files["w.go"]; ok {
		t.Fatalf("expected files = %v, want no deleted w.go", exp.Files)
	}
}

func TestAssembleExpectationsIgnoresNonFunctionEntities(t *testing.T) {
	t.Parallel()

	rows := []ActiveRow{
		{
			RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-base", GenerationStatus: "superseded", IsDelta: false,
			Kind: "file", StableKey: "file:repo-1:other.go", Path: "other.go",
		},
		{
			RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-base", GenerationStatus: "superseded", IsDelta: false,
			Kind: "content_entity", StableKey: "content_entity:other-fn", Path: "other.go", Entity: true,
		},
		{
			RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-base", GenerationStatus: "superseded", IsDelta: false,
			Kind: "content_entity", StableKey: "content_entity:other-mod", Path: "other.go", Entity: false,
		},
		{
			RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-delta", GenerationStatus: "active", IsDelta: true,
			Kind: "file", StableKey: "file:repo-1:keep.go", Path: "keep.go",
		},
	}
	got := AssembleExpectations(rows, map[string]DeltaPaths{
		"scope-1": {BaselineCommit: "commit-a", Changed: []string{"keep.go"}},
	})
	if len(got) != 1 {
		t.Fatalf("expectations = %d, want 1", len(got))
	}
	if got[0].Files["other.go"] != 1 {
		t.Fatalf("expected other.go entities = %d, want 1", got[0].Files["other.go"])
	}
	result := CompareRepo(got[0], Observation{
		RepoID: "repo-1", Files: map[string]int64{"keep.go": 0, "other.go": 1},
	})
	if result.Outcome != RepoComplete {
		t.Fatalf("CompareRepo() outcome = %q, want %q (missing=%v extra=%v drifted=%v)",
			result.Outcome, RepoComplete, result.Missing, result.Extra, result.Drifted)
	}
}

func TestAssembleExpectationsFoldsMultiLinkChain(t *testing.T) {
	t.Parallel()

	rows := []ActiveRow{
		{
			RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-f", GenerationStatus: "superseded", IsDelta: false,
			Kind: "file", StableKey: "file:repo-1:keep.go", Path: "keep.go",
		},
		{
			RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-f", GenerationStatus: "superseded", IsDelta: false,
			Kind: "file", StableKey: "file:repo-1:gone.go", Path: "gone.go",
		},
		{
			RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-d1", GenerationStatus: "superseded", IsDelta: true,
			Kind: "file", StableKey: "file:repo-1:d1only.go", Path: "d1only.go",
		},
		{
			RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-d2", GenerationStatus: "active", IsDelta: true,
			Kind: "file", StableKey: "file:repo-1:d2.go", Path: "d2.go",
		},
	}
	expected := AssembleExpectations(rows, map[string]DeltaPaths{
		"scope-1": {
			BaselineCommit: "commit-d1",
			Chain: []ChainLink{
				{GenerationID: "gen-d1", Changed: []string{"d1only.go"}, Deleted: []string{"gone.go"}},
				{GenerationID: "gen-d2", Changed: []string{"d2.go"}, Deleted: []string{"d1only.go"}},
			},
		},
	})
	if len(expected) != 1 {
		t.Fatalf("expected len = %d, want 1", len(expected))
	}
	for _, want := range []string{"keep.go", "d2.go"} {
		if _, ok := expected[0].Files[want]; !ok {
			t.Fatalf("missing file %s in %+v", want, expected[0].Files)
		}
	}
	for _, deleted := range []string{"gone.go", "d1only.go"} {
		if _, ok := expected[0].Files[deleted]; ok {
			t.Fatalf("deleted file %s resurrected in %+v", deleted, expected[0].Files)
		}
	}
}
