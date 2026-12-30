// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachabilitystore

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/codeprovenance"
	codeintel "github.com/eshu-hq/eshu/go/internal/reducer/code/reachability"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestNormalizeRepoRelativePath(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		raw       string
		repoPaths []string
		want      string
	}{
		{
			name:      "absolute_unix_path_under_repo",
			raw:       "/workspace/repos/app/src/caller.go",
			repoPaths: []string{"/workspace/repos/app"},
			want:      "src/caller.go",
		},
		{
			name:      "repo_path_with_trailing_slash",
			raw:       "/workspace/repos/app/src/sub/../callee.go",
			repoPaths: []string{"/workspace/repos/app/"},
			want:      "src/callee.go",
		},
		{
			name:      "already_relative_with_dot_slash",
			raw:       "./src//caller.go",
			repoPaths: []string{"/workspace/repos/app"},
			want:      "src/caller.go",
		},
		{
			name:      "windows_separators",
			raw:       `src\pkg\caller.go`,
			repoPaths: []string{"/workspace/repos/app"},
			want:      "src/pkg/caller.go",
		},
		{
			name:      "cross_repo_absolute_path_preserved_cleanly",
			raw:       "/workspace/repos/other/lib/util.go",
			repoPaths: []string{"/workspace/repos/app"},
			want:      "/workspace/repos/other/lib/util.go",
		},
		{
			name:      "multiple_checkout_roots_longest_match",
			raw:       "/tmp/worker-2/repo/pkg/a.go",
			repoPaths: []string{"/tmp/worker-1/repo", "/tmp/worker-2/repo"},
			want:      "pkg/a.go",
		},
		{
			name:      "empty_path",
			raw:       "  ",
			repoPaths: []string{"/workspace/repos/app"},
			want:      "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := normalizeRepoRelativePath(tc.raw, tc.repoPaths...); got != tc.want {
				t.Fatalf("normalizeRepoRelativePath(%q, %v) = %q, want %q", tc.raw, tc.repoPaths, got, tc.want)
			}
		})
	}
}

func TestFoldDeltaReachabilityChainAndReconcileTargets(t *testing.T) {
	t.Parallel()

	// Base full F has edges in a.go, b.go (deleted in D1), c.go (unchanged caller
	// targeting moved callee in m.go and deleted callee in b.go), x.go (cross-repo
	// callee), and inh.go (inheritance edge whose parent is deleted).
	baseEdges := []deltaReachabilityEdge{
		{
			sourceEntityID:   "e:a:main",
			targetEntityID:   "e:a:old_helper",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
			sourceFile:       "src/a.go",
			calleeFile:       "src/a.go",
		},
		{
			sourceEntityID:   "e:b:dead_caller",
			targetEntityID:   "e:x:live_target",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
			sourceFile:       "src/b.go",
			calleeFile:       "src/x.go",
		},
		{
			sourceEntityID:   "e:c:caller",
			targetEntityID:   "e:m:moved_old",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
			sourceFile:       "src/c.go",
			calleeFile:       "src/m.go",
			calleeSymbol:     "scip-go gomod app/m/Run().",
			calleeEntityType: "Function",
			fullName:         "m.Run",
		},
		{
			sourceEntityID:   "e:c:caller_name",
			targetEntityID:   "e:m:name_moved_old",
			relationshipType: "CALLS",
			resolutionMethod: "import_exact",
			sourceFile:       "src/c.go",
			calleeFile:       "src/m.go",
			calleeEntityType: "Function",
			fullName:         "pkg.Compute",
		},
		{
			sourceEntityID:   "e:c:caller_deleted_target",
			targetEntityID:   "e:b:deleted_fn",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
			sourceFile:       "src/c.go",
			calleeFile:       "src/b.go",
			calleeSymbol:     "scip-go gomod app/b/Gone().",
		},
		{
			sourceEntityID:   "e:c:caller_cross_repo",
			targetEntityID:   "e:other_repo:util",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
			sourceFile:       "src/c.go",
			calleeFile:       "src/b.go", // same relative name as deleted file in this repo, but target is live!
		},
		{
			sourceEntityID:   "e:c:caller_ambiguous",
			targetEntityID:   "e:m:ambig_old",
			relationshipType: "CALLS",
			resolutionMethod: "import_exact",
			sourceFile:       "src/c.go",
			calleeFile:       "src/m.go",
			calleeEntityType: "Function",
			fullName:         "Dup",
		},
		{
			sourceEntityID:   "e:inh:child",
			targetEntityID:   "e:inh:deleted_parent",
			relationshipType: "INHERITS",
			resolutionMethod: "ast",
			sourceFile:       "src/inh.go",
		},
		{
			sourceEntityID:   "e:inh:child_live",
			targetEntityID:   "e:inh:live_parent",
			relationshipType: "INHERITS",
			resolutionMethod: "ast",
			sourceFile:       "src/inh.go",
		},
	}

	steps := []deltaFoldStep{
		{
			changed: setOf("src/a.go", "src/m.go"),
			deleted: setOf("src/b.go"),
			edges: []deltaReachabilityEdge{
				{
					sourceEntityID:   "e:a:main",
					targetEntityID:   "e:a:new_helper",
					relationshipType: "CALLS",
					resolutionMethod: "scip",
					sourceFile:       "src/a.go",
					calleeFile:       "src/a.go",
				},
			},
		},
	}

	folded := foldDeltaReachabilityChain(baseEdges, steps)
	liveEntities := map[string]struct{}{
		"e:a:main":              {},
		"e:a:new_helper":        {},
		"e:c:caller":            {},
		"e:c:caller_name":       {},
		"e:c:caller_cross_repo": {},
		"e:other_repo:util":     {},
		"e:inh:child_live":      {},
		"e:inh:live_parent":     {},
	}
	modifiedEntities := []deltaLiveEntity{
		{
			entityID:     "e:m:moved_new",
			relativePath: "src/m.go",
			entityName:   "Run",
			entityType:   "Function",
			scipSymbol:   "scip-go gomod app/m/Run().",
		},
		{
			entityID:     "e:m:name_moved_new",
			relativePath: "src/m.go",
			entityName:   "Compute",
			entityType:   "Function",
		},
		{
			entityID:     "e:m:dup_1",
			relativePath: "src/m.go",
			entityName:   "Dup",
			entityType:   "Function",
		},
		{
			entityID:     "e:m:dup_2",
			relativePath: "src/m.go",
			entityName:   "Dup",
			entityType:   "Function",
		},
	}

	got := reconcileAndFinalizeDeltaEdges("repo-app", folded.edges, liveEntities, folded.netDeleted, folded.allModified, modifiedEntities)
	want := []codeintel.CodeReachabilityEdge{
		{
			SourceEntityID:   "e:a:main",
			TargetEntityID:   "e:a:new_helper",
			RelationshipType: "CALLS",
			ResolutionMethod: "scip",
		},
		{
			SourceEntityID:   "e:c:caller",
			TargetEntityID:   "e:m:moved_new",
			RelationshipType: "CALLS",
			ResolutionMethod: "scip",
		},
		{
			SourceEntityID:   "e:c:caller_cross_repo",
			TargetEntityID:   "e:other_repo:util",
			RelationshipType: "CALLS",
			ResolutionMethod: "scip",
		},
		{
			SourceEntityID:   "e:c:caller_name",
			TargetEntityID:   "e:m:name_moved_new",
			RelationshipType: "CALLS",
			ResolutionMethod: "import_exact",
		},
		{
			SourceEntityID:   "e:inh:child_live",
			TargetEntityID:   "e:inh:live_parent",
			RelationshipType: "INHERITS",
			ResolutionMethod: "ast",
		},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reconcileAndFinalizeDeltaEdges() =\n%+v\nwant:\n%+v", got, want)
	}
}

func TestFoldDeltaReachabilityChainDeleteThenReadd(t *testing.T) {
	t.Parallel()

	baseEdges := []deltaReachabilityEdge{
		{
			sourceEntityID:   "e:c:caller",
			targetEntityID:   "e:b:v1",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
			sourceFile:       "src/c.go",
			calleeFile:       "src/b.go",
			calleeSymbol:     "scip-go gomod app/b/Fn().",
		},
	}
	steps := []deltaFoldStep{
		{deleted: setOf("src/b.go")},
		{changed: setOf("src/b.go")},
	}

	folded := foldDeltaReachabilityChain(baseEdges, steps)
	if _, stillDeleted := folded.netDeleted["src/b.go"]; stillDeleted {
		t.Fatalf("src/b.go should not remain in netDeleted after re-add")
	}
	if _, mod := folded.allModified["src/b.go"]; !mod {
		t.Fatalf("src/b.go should be in allModified after re-add")
	}
	got := reconcileAndFinalizeDeltaEdges(
		"repo-app",
		folded.edges,
		setOf("e:c:caller"),
		folded.netDeleted,
		folded.allModified,
		[]deltaLiveEntity{{
			entityID:     "e:b:v2",
			relativePath: "src/b.go",
			entityName:   "Fn",
			entityType:   "Function",
			scipSymbol:   "scip-go gomod app/b/Fn().",
		}},
	)
	want := []codeintel.CodeReachabilityEdge{{
		SourceEntityID:   "e:c:caller",
		TargetEntityID:   "e:b:v2",
		RelationshipType: "CALLS",
		ResolutionMethod: "scip",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func setOf(items ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(items))
	for _, item := range items {
		out[item] = struct{}{}
	}
	return out
}

func TestTrailingEntityName(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"greet":            "greet",
		"mb.helper":        "helper",
		"Demo.Basic.greet": "greet",
		"$this->factory->createService()->log.info": "info",
		"Pkg::Sub::Build()":                         "Build",
		"  ":                                        "",
	}
	for input, want := range cases {
		if got := trailingEntityName(input); got != want {
			t.Fatalf("trailingEntityName(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestDeltaDeduplicationPrefersStrongerResolutionMethod(t *testing.T) {
	t.Parallel()
	edges := []deltaReachabilityEdge{
		{
			sourceEntityID:   "e:a",
			targetEntityID:   "e:b",
			relationshipType: "CALLS",
			resolutionMethod: "heuristic",
		},
		{
			sourceEntityID:   "e:a",
			targetEntityID:   "e:b",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
		},
	}
	got := reconcileAndFinalizeDeltaEdges("repo-app", edges, setOf("e:a", "e:b"), nil, nil, nil)
	want := []codeintel.CodeReachabilityEdge{{
		SourceEntityID:   "e:a",
		TargetEntityID:   "e:b",
		RelationshipType: "CALLS",
		ResolutionMethod: "scip",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestDeltaRetentionHashIDFormat(t *testing.T) {
	t.Parallel()
	got := deltaRetentionHashID("scope", "scope-1")
	if len(got) != 64 {
		t.Fatalf("hash length = %d, want 64 hex chars", len(got))
	}
	if got == deltaRetentionHashID("generation", "scope-1") {
		t.Fatalf("distinct kinds produced identical hash %q", got)
	}
}

// TestReconcileDoesNotRebindCrossRepoCalleeToSameRepoFile proves R-F7:
// a missing cross-repo callee at pkg/process.go must NOT be rebound onto a
// same-repo entity at pkg/process.go even when the local file was modified in
// the delta chain and exports a matching symbol/name.
func TestReconcileDoesNotRebindCrossRepoCalleeToSameRepoFile(t *testing.T) {
	t.Parallel()

	edges := []deltaReachabilityEdge{
		{
			sourceEntityID:   "e:app:caller_cross_repo_id",
			targetEntityID:   "e:other:missing_process_1",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
			sourceFile:       "cmd/main.go",
			calleeFile:       "pkg/process.go",
			calleeSymbol:     "scip-go gomod app/pkg/Process().",
			calleeEntityType: "Function",
			fullName:         "pkg.Process",
			calleeRepoID:     "repo-other",
		},
		{
			sourceEntityID:   "e:app:caller_cross_method",
			targetEntityID:   "e:other:missing_process_2",
			relationshipType: "CALLS",
			resolutionMethod: string(codeprovenance.MethodCrossRepoExportPackage),
			sourceFile:       "cmd/main.go",
			calleeFile:       "pkg/process.go",
			calleeEntityType: "Function",
			fullName:         "pkg.Process",
		},
		{
			sourceEntityID:   "e:app:caller_cross_abs_path",
			targetEntityID:   "e:other:missing_process_3",
			relationshipType: "CALLS",
			resolutionMethod: "import_exact",
			sourceFile:       "cmd/main.go",
			calleeFile:       "/workspace/repos/other/pkg/process.go",
			calleeEntityType: "Function",
			fullName:         "pkg.Process",
		},
		{
			sourceEntityID:   "e:app:caller_absent_file",
			targetEntityID:   "e:other:missing_process_4",
			relationshipType: "CALLS",
			resolutionMethod: "import_exact",
			sourceFile:       "cmd/main.go",
			calleeFile:       "",
			calleeEntityType: "Function",
			fullName:         "pkg.Process",
		},
		{
			sourceEntityID:   "e:app:caller_local",
			targetEntityID:   "e:app:old_local_process",
			relationshipType: "CALLS",
			resolutionMethod: "import_exact",
			sourceFile:       "cmd/main.go",
			calleeFile:       "pkg/process.go",
			calleeEntityType: "Function",
			fullName:         "pkg.Process",
			calleeRepoID:     "repo-app",
		},
	}
	liveEntities := setOf(
		"e:app:caller_cross_repo_id",
		"e:app:caller_cross_method",
		"e:app:caller_cross_abs_path",
		"e:app:caller_absent_file",
		"e:app:caller_local",
	)
	modifiedEntities := []deltaLiveEntity{{
		entityID:     "e:app:new_local_process",
		relativePath: "pkg/process.go",
		entityName:   "Process",
		entityType:   "Function",
		scipSymbol:   "scip-go gomod app/pkg/Process().",
	}}

	got := reconcileAndFinalizeDeltaEdges("repo-app", edges, liveEntities, nil, setOf("pkg/process.go"), modifiedEntities)
	want := []codeintel.CodeReachabilityEdge{{
		SourceEntityID:   "e:app:caller_local",
		TargetEntityID:   "e:app:new_local_process",
		RelationshipType: "CALLS",
		ResolutionMethod: "import_exact",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reconcileAndFinalizeDeltaEdges() =\n%+v\nwant:\n%+v", got, want)
	}
}

// TestReconcileDropsDeletedSourceWithoutFilePath proves M-10: an edge whose
// caller entity was deleted from content_entities must be dropped even when
// caller_file/source_file was missing from the intent payload.
func TestReconcileDropsDeletedSourceWithoutFilePath(t *testing.T) {
	t.Parallel()

	edges := []deltaReachabilityEdge{
		{
			sourceEntityID:   "e:deleted_caller",
			targetEntityID:   "e:live_target",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
			sourceFile:       "", // missing caller_file -> fold couldn't retract by path
		},
		{
			sourceEntityID:   "e:live_caller",
			targetEntityID:   "e:live_target",
			relationshipType: "CALLS",
			resolutionMethod: "scip",
			sourceFile:       "",
		},
	}
	ids := collectUniqueEndpointEntityIDs(edges)
	wantIDs := []string{"e:deleted_caller", "e:live_target", "e:live_caller"}
	if !reflect.DeepEqual(ids, wantIDs) {
		t.Fatalf("collectUniqueEndpointEntityIDs() = %v, want %v", ids, wantIDs)
	}

	liveEntities := setOf("e:live_caller", "e:live_target")

	got := reconcileAndFinalizeDeltaEdges("repo-app", edges, liveEntities, nil, nil, nil)
	want := []codeintel.CodeReachabilityEdge{{
		SourceEntityID:   "e:live_caller",
		TargetEntityID:   "e:live_target",
		RelationshipType: "CALLS",
		ResolutionMethod: "scip",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("reconcileAndFinalizeDeltaEdges() =\n%+v\nwant:\n%+v", got, want)
	}
}

// TestLoadDeltaTargetGenerationSupersededFailsClosed proves M-10: when the
// target delta generation is no longer active inside the snapshot read,
// loadDeltaCodeReachabilityEdges fails closed with target_generation_superseded.
func TestLoadDeltaTargetGenerationSupersededFailsClosed(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	stub := &supersededTargetStubDB{activatedAt: t0}
	var logs bytes.Buffer
	var outcomes []string
	store := NewCodeReachabilityStore(stub)
	store.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	store.DeltaLoadObserver = func(_ context.Context, outcome string) {
		outcomes = append(outcomes, outcome)
	}

	edges, ok, err := store.loadDeltaCodeReachabilityEdges(context.Background(), "scope-1", "repo-1", "run-1", "gen-d1")
	if err != nil {
		t.Fatalf("loadDeltaCodeReachabilityEdges() error = %v", err)
	}
	if ok || len(edges) != 0 {
		t.Fatalf("got (edges=%+v, ok=%v), want (nil, false)", edges, ok)
	}
	if len(outcomes) != 1 || outcomes[0] != DeltaLoadOutcomeBaseUnavailable {
		t.Fatalf("outcomes = %v, want [%s]", outcomes, DeltaLoadOutcomeBaseUnavailable)
	}
	if !strings.Contains(logs.String(), "target_generation_superseded") {
		t.Fatalf("expected target_generation_superseded in WARN log, got:\n%s", logs.String())
	}
}

type supersededTargetStubDB struct {
	activatedAt time.Time
}

func (s *supersededTargetStubDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("unexpected ExecContext")
}

func (s *supersededTargetStubDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if strings.Contains(query, "still_active") {
		return &deltaStubRows{rows: [][]any{{
			"gen-d1", "superseded", true, "sha-b", "sha-a", "sha-a", true,
			sql.NullTime{Time: s.activatedAt, Valid: true},
			false,
		}}}, nil
	}
	return nil, fmt.Errorf("unexpected query after superseded target: %s", query)
}

type paginationStubDB struct {
	t              *testing.T
	candidatePages [][][]any
	pageCalls      int
	cursorArgs     [][]any
}

func (p *paginationStubDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, fmt.Errorf("unexpected ExecContext")
}

func (p *paginationStubDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	switch {
	case strings.Contains(query, "WITH ready AS MATERIALIZED"):
		if len(args) > 2 {
			p.cursorArgs = append(p.cursorArgs, append([]any(nil), args[2:]...))
		}
		idx := p.pageCalls
		p.pageCalls++
		if idx >= len(p.candidatePages) {
			return &deltaStubRows{}, nil
		}
		return &deltaStubRows{rows: p.candidatePages[idx]}, nil
	case strings.Contains(query, "FROM scope_generations"):
		// Refused delta: target generation not found.
		return &deltaStubRows{}, nil
	case strings.Contains(query, "FROM shared_projection_intents"):
		return &deltaStubRows{rows: [][]any{{"e:root", "e:leaf", "CALLS", "scip"}}}, nil
	case strings.Contains(query, "FROM content_entities"):
		return &deltaStubRows{rows: [][]any{{"e:root", []byte(`["go.main_function"]`), sql.NullString{}, sql.NullString{String: "main", Valid: true}}}}, nil
	default:
		return nil, fmt.Errorf("unexpected query: %s", query)
	}
}

type deltaStubRows struct {
	rows [][]any
	idx  int
}

func (r *deltaStubRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *deltaStubRows) Scan(dest ...any) error {
	row := r.rows[r.idx-1]
	if len(dest) != len(row) {
		return fmt.Errorf("scan dest=%d row=%d", len(dest), len(row))
	}
	for i, v := range row {
		switch d := dest[i].(type) {
		case *string:
			*d = v.(string)
		case *bool:
			*d = v.(bool)
		case *time.Time:
			*d = v.(time.Time)
		case *[]byte:
			*d = v.([]byte)
		case *sql.NullString:
			*d = v.(sql.NullString)
		case *sql.NullTime:
			*d = v.(sql.NullTime)
		default:
			return fmt.Errorf("unsupported dest %T", dest[i])
		}
	}
	return nil
}

func (r *deltaStubRows) Err() error   { return nil }
func (r *deltaStubRows) Close() error { return nil }

// TestLoadPendingCodeReachabilityInputsPaginatesPastRefusedDeltas proves R-F1 +
// M-6 + M-10 fallback logging: when page 1 is full of refused delta candidates,
// the loader paginates forward via keyset continuation until it loads the newer
// healthy repository, and logs the non-transactional snapshot fallback once.
func TestLoadPendingCodeReachabilityInputsPaginatesPastRefusedDeltas(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	stub := &paginationStubDB{
		t: t,
		candidatePages: [][][]any{
			{
				{"scope-bad-1", "repo-bad-1", "run-1", "gen-1", t0, true},
				{"scope-bad-2", "repo-bad-2", "run-2", "gen-2", t0.Add(time.Second), true},
			},
			{
				{"scope-bad-3", "repo-bad-3", "run-3", "gen-3", t0.Add(2 * time.Second), true},
				{"scope-good", "repo-good", "run-good", "gen-good", t0.Add(3 * time.Second), false},
			},
		},
	}

	var logs bytes.Buffer
	store := NewCodeReachabilityStore(stub)
	store.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	inputs, err := store.LoadPendingCodeReachabilityInputs(context.Background(), 2)
	if err != nil {
		t.Fatalf("LoadPendingCodeReachabilityInputs() error = %v", err)
	}
	if len(inputs) != 1 || inputs[0].RepositoryID != "repo-good" {
		t.Fatalf("inputs = %+v, want [repo-good]", inputs)
	}
	if len(stub.cursorArgs) == 0 {
		t.Fatalf("expected keyset continuation query with cursor args, got none")
	}
	if got := strings.Count(logs.String(), "REPEATABLE READ"); got != 1 {
		t.Fatalf("expected non-transactional snapshot fallback warning once, got %d in:\n%s", got, logs.String())
	}
}

func TestLoadPendingCodeReachabilityInputsDrainsPastTenRefusedPages(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	pages := make([][][]any, 0, 13)
	for i := range 12 {
		pages = append(pages, [][]any{{
			fmt.Sprintf("scope-bad-%d", i),
			fmt.Sprintf("repo-bad-%d", i),
			fmt.Sprintf("run-%d", i),
			fmt.Sprintf("gen-%d", i),
			t0.Add(time.Duration(i) * time.Second),
			true,
		}})
	}
	pages = append(pages, [][]any{{
		"scope-good",
		"repo-good",
		"run-good",
		"gen-good",
		t0.Add(12 * time.Second),
		false,
	}})

	store := NewCodeReachabilityStore(&paginationStubDB{t: t, candidatePages: pages})
	inputs, err := store.LoadPendingCodeReachabilityInputs(context.Background(), 1)
	if err != nil {
		t.Fatalf("LoadPendingCodeReachabilityInputs() error = %v", err)
	}
	if len(inputs) != 1 || inputs[0].RepositoryID != "repo-good" {
		t.Fatalf("inputs = %+v, want [repo-good] after draining 12 refused pages", inputs)
	}
}

func TestLoadPendingCodeReachabilityInputsLogsWarningAtPageCap(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	pages := make([][][]any, 0, maxPendingCodeReachabilityPages+2)
	for i := range maxPendingCodeReachabilityPages + 2 {
		pages = append(pages, [][]any{{
			fmt.Sprintf("scope-bad-%d", i),
			fmt.Sprintf("repo-bad-%d", i),
			fmt.Sprintf("run-%d", i),
			fmt.Sprintf("gen-%d", i),
			t0.Add(time.Duration(i) * time.Second),
			true,
		}})
	}

	var logs bytes.Buffer
	store := NewCodeReachabilityStore(&paginationStubDB{t: t, candidatePages: pages})
	store.Logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))

	inputs, err := store.LoadPendingCodeReachabilityInputs(context.Background(), 1)
	if err != nil {
		t.Fatalf("LoadPendingCodeReachabilityInputs() error = %v", err)
	}
	if len(inputs) != 0 {
		t.Fatalf("inputs = %+v, want empty when all scanned pages are refused", inputs)
	}
	if !strings.Contains(logs.String(), "code_reachability.pending_scan_cap_reached") {
		t.Fatalf("expected scan-cap warning in logs, got:\n%s", logs.String())
	}
}
