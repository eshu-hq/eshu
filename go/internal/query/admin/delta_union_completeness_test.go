// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apilibadmin "github.com/eshu-hq/eshu/go/apilib/admin"
	"github.com/eshu-hq/eshu/go/internal/goldengate"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubDeltaUnionActive struct {
	snapshot pgstatus.DeltaUnionActiveSnapshot
	err      error
	scopes   []string
}

func (s *stubDeltaUnionActive) ReadDeltaUnionActive(_ context.Context, scopeIDs []string) (pgstatus.DeltaUnionActiveSnapshot, error) {
	s.scopes = scopeIDs
	return s.snapshot, s.err
}

type stubDeltaUnionGraph struct {
	rows map[string][]map[string]any
	err  error
}

func (s *stubDeltaUnionGraph) Run(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
	if s.err != nil {
		return nil, s.err
	}
	text, _ := params["repo_id"].(string)
	return s.rows[text], nil
}

func (s *stubDeltaUnionGraph) RunSingle(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
	return nil, nil
}

func deltaUnionActiveSnapshot() pgstatus.DeltaUnionActiveSnapshot {
	return pgstatus.DeltaUnionActiveSnapshot{
		Rows: []goldengate.DeltaUnionActiveRow{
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
		Deltas: map[string]goldengate.DeltaUnionDeltaPaths{
			"scope-1": {BaselineCommit: "commit-a", Changed: []string{"keep.go", "x.go"}, Deleted: []string{"w.go"}},
		},
	}
}

func deltaUnionChecker() (*DeltaUnionCompletenessChecker, *stubDeltaUnionActive) {
	active := &stubDeltaUnionActive{snapshot: deltaUnionActiveSnapshot()}
	graph := &stubDeltaUnionGraph{rows: map[string][]map[string]any{
		"repo-1": {
			{"rel": "keep.go", "entities": int64(0)},
			{"rel": "x.go", "entities": int64(0)},
		},
	}}
	return &DeltaUnionCompletenessChecker{Active: active, Graph: graph}, active
}

func TestDeltaUnionCompletenessCheckPasses(t *testing.T) {
	checker, active := deltaUnionChecker()

	report, err := checker.Check(context.Background(), []string{"scope-1"})
	if err != nil {
		t.Fatalf("Check() error = %v, want nil", err)
	}
	if len(active.scopes) != 1 || active.scopes[0] != "scope-1" {
		t.Fatalf("scope filter = %v, want [scope-1]", active.scopes)
	}
	if len(report.Repos) != 1 || report.Repos[0].Outcome != "complete" {
		t.Fatalf("report = %+v, want one complete repo", report)
	}
	if report.Mismatches != 0 {
		t.Fatalf("mismatches = %d, want 0", report.Mismatches)
	}
}

func TestDeltaUnionCompletenessCheckMismatchListsDiff(t *testing.T) {
	checker, _ := deltaUnionChecker()
	checker.Graph.(*stubDeltaUnionGraph).rows["repo-1"] = []map[string]any{
		{"rel": "keep.go", "entities": int64(0)},
		{"rel": "x.go", "entities": int64(0)},
		{"rel": "w.go", "entities": int64(0)},
	}

	report, err := checker.Check(context.Background(), []string{"scope-1"})
	if err != nil {
		t.Fatalf("Check() error = %v, want nil", err)
	}
	if len(report.Repos) != 1 || report.Repos[0].Outcome != "mismatch" {
		t.Fatalf("report = %+v, want one mismatched repo", report)
	}
	if len(report.Repos[0].Extra) != 1 || report.Repos[0].Extra[0] != "w.go" {
		t.Fatalf("extra = %v, want [w.go]", report.Repos[0].Extra)
	}
	if report.Repos[0].Base.GenerationID != "gen-base" || report.Repos[0].Active.GenerationID != "gen-delta" {
		t.Fatalf("generations = %+v %+v, want base gen-base and active gen-delta",
			report.Repos[0].Base, report.Repos[0].Active)
	}
	if report.Mismatches != 1 {
		t.Fatalf("mismatches = %d, want 1", report.Mismatches)
	}
}

// A scope whose active generation is a full generation, not a delta, is
// reported skipped without touching the graph (#7797): the check covers
// delta-active scopes only. The erroring graph stub proves no read is
// issued.
func TestDeltaUnionCompletenessCheckNonDeltaSkipsWithoutGraphRead(t *testing.T) {
	active := &stubDeltaUnionActive{snapshot: pgstatus.DeltaUnionActiveSnapshot{
		Rows: []goldengate.DeltaUnionActiveRow{
			{
				RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-full", GenerationStatus: "active",
				Kind: "file", StableKey: "file:repo-1:config.yaml", Path: "config.yaml",
			},
			{
				RepoID: "repo-1", ScopeID: "scope-1", GenerationID: "gen-full", GenerationStatus: "active",
				Kind: "content_entity", StableKey: "content_entity:cfg-a", Path: "config.yaml",
			},
		},
		Deltas: map[string]goldengate.DeltaUnionDeltaPaths{},
	}}
	graph := &stubDeltaUnionGraph{err: errors.New("graph must not be read for a non-delta scope")}
	checker := &DeltaUnionCompletenessChecker{Active: active, Graph: graph}

	report, err := checker.Check(context.Background(), []string{"scope-1"})
	if err != nil {
		t.Fatalf("Check() error = %v, want nil (non-delta scope skips without a graph read)", err)
	}
	if len(report.Repos) != 1 {
		t.Fatalf("repos = %+v, want one skipped repo", report.Repos)
	}
	if report.Repos[0].Outcome != "skipped" {
		t.Fatalf("outcome = %q, want skipped: %+v", report.Repos[0].Outcome, report.Repos[0])
	}
	if report.Mismatches != 0 {
		t.Fatalf("mismatches = %d, want 0", report.Mismatches)
	}
}

// A requested scope with no rows and no delta entry (unknown or typo'd)
// carries no active generation, so the check reports it skipped with a
// reason instead of returning an all-clear with no entries (#7797 F1).
// The erroring graph stub proves no read is issued for it.
func TestDeltaUnionCompletenessCheckUnknownScopeSkipsWithReason(t *testing.T) {
	active := &stubDeltaUnionActive{snapshot: pgstatus.DeltaUnionActiveSnapshot{
		Rows:   nil,
		Deltas: map[string]goldengate.DeltaUnionDeltaPaths{},
	}}
	graph := &stubDeltaUnionGraph{err: errors.New("graph must not be read for a scope with no active generation")}
	checker := &DeltaUnionCompletenessChecker{Active: active, Graph: graph}

	report, err := checker.Check(context.Background(), []string{"nope-scope"})
	if err != nil {
		t.Fatalf("Check() error = %v, want nil (unknown scope skips without a graph read)", err)
	}
	if len(report.Repos) != 1 {
		t.Fatalf("repos = %+v, want exactly one skipped entry for the unknown scope", report.Repos)
	}
	entry := report.Repos[0]
	if entry.Outcome != "skipped" {
		t.Fatalf("outcome = %q, want skipped: %+v", entry.Outcome, entry)
	}
	if entry.ScopeID != "nope-scope" {
		t.Fatalf("scope = %q, want nope-scope: %+v", entry.ScopeID, entry)
	}
	if !strings.Contains(entry.Annotation, "nope-scope") || !strings.Contains(entry.Annotation, "no active generation") {
		t.Fatalf("annotation = %q, want it to name the scope and the no-active-generation reason", entry.Annotation)
	}
	if report.Mismatches != 0 {
		t.Fatalf("mismatches = %d, want 0", report.Mismatches)
	}
}

// A Module content_entity row on a delta-active scope must not drift the
// per-path count (#7797 P1): the ACTIVE read leaves its Entity flag false
// (graph readers count only :Function nodes), so the Function-count graph
// still compares complete.
func TestDeltaUnionCompletenessCheckIgnoresNonFunctionEntities(t *testing.T) {
	active := &stubDeltaUnionActive{snapshot: pgstatus.DeltaUnionActiveSnapshot{
		Rows: []goldengate.DeltaUnionActiveRow{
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
		Deltas: map[string]goldengate.DeltaUnionDeltaPaths{
			"scope-1": {BaselineCommit: "commit-a", Changed: []string{"keep.go"}},
		},
	}}
	graph := &stubDeltaUnionGraph{rows: map[string][]map[string]any{
		"repo-1": {
			{"rel": "keep.go", "entities": int64(0)},
			{"rel": "other.go", "entities": int64(1)},
		},
	}}
	checker := &DeltaUnionCompletenessChecker{Active: active, Graph: graph}

	report, err := checker.Check(context.Background(), []string{"scope-1"})
	if err != nil {
		t.Fatalf("Check() error = %v, want nil", err)
	}
	if len(report.Repos) != 1 || report.Repos[0].Outcome != "complete" {
		t.Fatalf("report = %+v, want one complete repo", report)
	}
}

func TestDeltaUnionCompletenessCheckRequiresConfiguration(t *testing.T) {
	checker := &DeltaUnionCompletenessChecker{}
	if _, err := checker.Check(context.Background(), nil); err == nil {
		t.Fatal("Check() error = nil, want configuration error")
	}
}

// Past the repository cap the call must fail before the ACTIVE fact
// fan-out (#7797 P2): the fan-out reads every fact of every in-filter
// generation plus their bases, so rejecting after it always pays the
// expensive reads first. The erroring ACTIVE stub proves no read is issued.
func TestDeltaUnionCompletenessCheckCapsFilterBeforeActiveRead(t *testing.T) {
	active := &stubDeltaUnionActive{err: errors.New("active must not fan out past the cap")}
	graph := &stubDeltaUnionGraph{}
	checker := &DeltaUnionCompletenessChecker{Active: active, Graph: graph, MaxRepos: 1}

	_, err := checker.Check(context.Background(), []string{"scope-1", "scope-2"})
	if err == nil {
		t.Fatal("Check() error = nil, want repo cap error")
	} else if got := err.Error(); !strings.Contains(got, "scope filter") {
		t.Fatalf("Check() error = %q, want a narrow-the-filter error", got)
	}
	if active.scopes != nil {
		t.Fatalf("active scopes = %v, want no ACTIVE read past the cap", active.scopes)
	}
}

func TestDeltaUnionCompletenessCheckCapsRepos(t *testing.T) {
	checker, active := deltaUnionChecker()
	checker.MaxRepos = 1
	// A second delta-active scope: non-delta scopes skip without a graph
	// read and stay outside the cap, so the cap fixture must be delta.
	active.snapshot.Rows = append(active.snapshot.Rows,
		goldengate.DeltaUnionActiveRow{
			RepoID: "repo-2", ScopeID: "scope-2", GenerationID: "gen-delta-2",
			GenerationStatus: "active", IsDelta: true,
			Kind: "file", StableKey: "file:repo-2:a.go", Path: "a.go",
		})
	if _, err := checker.Check(context.Background(), []string{"scope-1", "scope-2"}); err == nil {
		t.Fatal("Check() error = nil, want repo cap error")
	} else if got := err.Error(); !strings.Contains(got, "scope filter") {
		t.Fatalf("Check() error = %q, want a narrow-the-filter error", got)
	}
}

// TestDeltaUnionCompletenessCheckFactRowCapSurvivesCoreAdapter pins #11734:
// the fact-rows cap error the ACTIVE source returns reaches the core route
// through errors.As after the adapter and the apilib checker's wrap, so the
// route answers the narrow-the-filter text instead of the fixed 500.
func TestDeltaUnionCompletenessCheckFactRowCapSurvivesCoreAdapter(t *testing.T) {
	checker, active := deltaUnionChecker()
	active.err = &apilibadmin.DeltaUnionCapError{Count: 500_001, Limit: 500_000, Unit: "fact rows", AtLeast: true}

	_, err := checker.Check(context.Background(), []string{"scope-1"})
	var overCap *apilibadmin.DeltaUnionCapError
	if !errors.As(err, &overCap) {
		t.Fatalf("Check() error = %v, want *DeltaUnionCapError through the core adapter", err)
	}
	if overCap.Count != 500_001 || overCap.Limit != 500_000 || overCap.Unit != "fact rows" || !overCap.AtLeast {
		t.Fatalf("cap error = %+v, want Count=500001 Limit=500000 Unit=fact rows AtLeast=true", overCap)
	}
}

type overCapScopesFakeRows struct {
	total int
	index int
}

func (r *overCapScopesFakeRows) Next() bool { return r.index < r.total }

func (r *overCapScopesFakeRows) Scan(dest ...any) error {
	*dest[0].(*string) = fmt.Sprintf("scope-%04d", r.index+1)
	*dest[1].(*string) = fmt.Sprintf("gen-%04d", r.index+1)
	*dest[2].(*bool) = false
	*dest[3].(*string) = ""
	r.index++
	return nil
}

func (r *overCapScopesFakeRows) Err() error   { return nil }
func (r *overCapScopesFakeRows) Close() error { return nil }

type overCapScopesFakeDB struct {
	activeScopes int
	calls        int
}

func (d *overCapScopesFakeDB) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	d.calls++
	if d.calls > 1 {
		return nil, errors.New("unexpected query after active generations cap refusal")
	}
	return &overCapScopesFakeRows{total: d.activeScopes}, nil
}

func (d *overCapScopesFakeDB) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return nil, errors.New("unexpected exec")
}

// TestDeltaUnionCompletenessCheckScopeCapSurvivesCoreAdapter pins #12300: when
// FactStore.ReadDeltaUnionActive sees more than 2000 active scopes, its
// *apilibadmin.DeltaUnionCapError (Unit: "scopes", AtLeast: true) survives the
// core adapter via errors.As and renders the lower-bound 500 detail.
func TestDeltaUnionCompletenessCheckScopeCapSurvivesCoreAdapter(t *testing.T) {
	checker := &DeltaUnionCompletenessChecker{
		Active: pgstatus.NewFactStore(&overCapScopesFakeDB{activeScopes: 2001}),
		Graph:  &stubDeltaUnionGraph{err: errors.New("graph must not be read past scope cap")},
	}

	_, err := checker.Check(context.Background(), []string{"scope-1"})
	var overCap *apilibadmin.DeltaUnionCapError
	if !errors.As(err, &overCap) {
		t.Fatalf("Check() error = %v, want *DeltaUnionCapError through the core adapter", err)
	}
	if overCap.Count != 2001 || overCap.Limit != 2000 || overCap.Unit != "scopes" || !overCap.AtLeast {
		t.Fatalf("cap error = %+v, want Count=2001 Limit=2000 Unit=scopes AtLeast=true", overCap)
	}

	checker2 := &DeltaUnionCompletenessChecker{
		Active: pgstatus.NewFactStore(&overCapScopesFakeDB{activeScopes: 2001}),
		Graph:  &stubDeltaUnionGraph{err: errors.New("graph must not be read past scope cap")},
	}
	handler := &Handler{Completeness: checker2}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/admin/delta-union/completeness?scope=scope-1", nil)
	rec := httptest.NewRecorder()
	handler.deltaUnionCompleteness(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	const wantDetail = "delta union completeness covers at least 2001 scopes, past the 2000 cap: narrow the scope filter"
	if body["detail"] != wantDetail {
		t.Fatalf("detail = %q, want %q", body["detail"], wantDetail)
	}
}

// An empty scope filter fans out over every active generation plus one
// anchored graph query per repository (#7797: p95 1.648s past the 1.5s
// default budget), so the route requires at least one explicit ?scope=.
func TestDeltaUnionCompletenessCheckRequiresScope(t *testing.T) {
	checker, _ := deltaUnionChecker()
	if _, err := checker.Check(context.Background(), nil); err == nil {
		t.Fatal("Check() error = nil, want scope-required error")
	} else if got := err.Error(); !strings.Contains(got, "scope") {
		t.Fatalf("Check() error = %q, want a pass-a-scope error", got)
	}
}

func TestDeltaUnionCompletenessHandlerRequiresScope(t *testing.T) {
	checker, _ := deltaUnionChecker()
	handler := &Handler{Completeness: checker}

	request := httptest.NewRequest(http.MethodGet, "/api/v0/admin/delta-union/completeness", nil)
	recorder := httptest.NewRecorder()
	handler.deltaUnionCompleteness(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for an empty scope filter", recorder.Code)
	}
}

func TestDeltaUnionCompletenessHandlerServesReport(t *testing.T) {
	checker, _ := deltaUnionChecker()
	handler := &Handler{Completeness: checker}

	request := httptest.NewRequest(http.MethodGet, "/api/v0/admin/delta-union/completeness?scope=scope-1", nil)
	recorder := httptest.NewRecorder()
	handler.deltaUnionCompleteness(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
	var report map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	repos, _ := report["repos"].([]any)
	if len(repos) != 1 {
		t.Fatalf("repos = %v, want one entry", report["repos"])
	}
}

func TestDeltaUnionCompletenessHandlerUnavailableWithoutChecker(t *testing.T) {
	handler := &Handler{}

	request := httptest.NewRequest(http.MethodGet, "/api/v0/admin/delta-union/completeness", nil)
	recorder := httptest.NewRecorder()
	handler.deltaUnionCompleteness(recorder, request)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", recorder.Code)
	}
}

var _ querycontract.GraphQuery = (*stubDeltaUnionGraph)(nil)
