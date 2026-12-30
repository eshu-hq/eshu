// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachability

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestCodeReachabilityProjectionRunnerProcessesPendingInputs(t *testing.T) {
	t.Parallel()

	loader := &fakeCodeReachabilityInputLoader{
		inputs: []CodeReachabilityProjectionInput{{
			ScopeID:      "scope-1",
			GenerationID: "generation-1",
			RepositoryID: "repo-1",
			Roots:        []CodeReachabilityRoot{{EntityID: "entity:root"}},
			Edges: []CodeReachabilityEdge{{
				SourceEntityID:   "entity:root",
				TargetEntityID:   "entity:leaf",
				RelationshipType: "CALLS",
				ResolutionMethod: "scip",
			}},
			MaxDepth:  5,
			UpdatedAt: time.Date(2026, 6, 17, 3, 59, 0, 0, time.UTC),
		}},
	}
	writer := &fakeCodeReachabilityRowWriter{}
	runner := CodeReachabilityProjectionRunner{
		InputLoader: loader,
		RowWriter:   writer,
		Config: CodeReachabilityProjectionRunnerConfig{
			BatchLimit: 10,
		},
	}

	result, err := runner.ProcessOnce(context.Background(), time.Date(2026, 6, 17, 4, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ProcessOnce() error = %v", err)
	}
	if got, want := result.InputsProcessed, 1; got != want {
		t.Fatalf("InputsProcessed = %d, want %d", got, want)
	}
	if got, want := result.RowsWritten, 2; got != want {
		t.Fatalf("RowsWritten = %d, want %d rows=%#v", got, want, writer.rows)
	}
	if writer.scopeID != "scope-1" || writer.generationID != "generation-1" || writer.repositoryID != "repo-1" {
		t.Fatalf("replacement keys = %q/%q/%q, want scope-1/generation-1/repo-1", writer.scopeID, writer.generationID, writer.repositoryID)
	}
	if got, want := writer.watermark, loader.inputs[0].UpdatedAt; !got.Equal(want) {
		t.Fatalf("watermark = %v, want loaded completed_at %v", got, want)
	}
	if got, want := writer.rows[1].EntityID, "entity:leaf"; got != want {
		t.Fatalf("written leaf entity = %q, want %q", got, want)
	}
}

// TestCodeReachabilityProjectionRunnerExcludesDowngradedControllerFromBFS is the
// #5376 runner harness proof: a mis-based *Controller whose superclass resolves
// repo-wide onward to a non-controller reject branch is (a) recorded as a
// downgraded verdict, and (b) removed from the BFS root set BEFORE reachability
// is materialized, so a helper reachable ONLY from that fake controller action
// gets no reachability row. A correctly-based controller's action stays a root
// and its uniquely-reached helper is still materialized.
func TestCodeReachabilityProjectionRunnerExcludesDowngradedControllerFromBFS(t *testing.T) {
	t.Parallel()

	loader := &fakeCodeReachabilityInputLoader{
		inputs: []CodeReachabilityProjectionInput{{
			ScopeID:      "scope-1",
			GenerationID: "generation-1",
			RepositoryID: "repo-1",
			Roots: []CodeReachabilityRoot{
				{EntityID: "fn:GoodController:index", RootKinds: []string{CodeRootKindRubyRailsControllerAction}, ClassContext: "GoodController"},
				{EntityID: "fn:FakeController:index", RootKinds: []string{CodeRootKindRubyRailsControllerAction}, ClassContext: "FakeController"},
			},
			RubyClasses: []RubyClassEntity{
				{Name: "GoodController", QualifiedBases: []string{"ApplicationController"}},
				{Name: "FakeController", QualifiedBases: []string{"ApplicationRecord"}},
				{Name: "ApplicationRecord", QualifiedBases: []string{"ActiveRecord::Base"}},
			},
			Edges: []CodeReachabilityEdge{
				{SourceEntityID: "fn:GoodController:index", TargetEntityID: "fn:good_helper", RelationshipType: "CALLS", ResolutionMethod: "scip"},
				{SourceEntityID: "fn:FakeController:index", TargetEntityID: "fn:fake_helper", RelationshipType: "CALLS", ResolutionMethod: "scip"},
			},
			MaxDepth:  5,
			UpdatedAt: time.Date(2026, 7, 20, 3, 59, 0, 0, time.UTC),
		}},
	}
	writer := &fakeCodeReachabilityRowWriter{}
	runner := CodeReachabilityProjectionRunner{InputLoader: loader, RowWriter: writer, Config: CodeReachabilityProjectionRunnerConfig{BatchLimit: 10}}

	result, err := runner.ProcessOnce(context.Background(), time.Date(2026, 7, 20, 4, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ProcessOnce() error = %v", err)
	}

	// Both controller actions get a verdict row (one confirmed, one downgraded).
	if got, want := result.VerdictsWritten, 2; got != want {
		t.Fatalf("VerdictsWritten = %d, want %d (%#v)", got, want, writer.verdicts)
	}
	if got, want := result.VerdictsDowngraded, 1; got != want {
		t.Fatalf("VerdictsDowngraded = %d, want %d", got, want)
	}
	downgradedFake := false
	for _, v := range writer.verdicts {
		if v.EntityID == "fn:FakeController:index" && v.Verdict == CodeRootVerdictDowngraded {
			downgradedFake = true
		}
		if v.EntityID == "fn:GoodController:index" && v.Verdict != CodeRootVerdictConfirmed {
			t.Fatalf("GoodController action must be confirmed, got %q", v.Verdict)
		}
	}
	if !downgradedFake {
		t.Fatalf("FakeController action must be downgraded, verdicts=%#v", writer.verdicts)
	}

	// Reachability: the good helper (reached from the confirmed root) is
	// materialized; the fake helper (reached only from the downgraded, removed
	// root) is NOT.
	reachable := map[string]bool{}
	for _, r := range writer.rows {
		reachable[r.EntityID] = true
	}
	if !reachable["fn:good_helper"] {
		t.Fatalf("good_helper reachable from a confirmed controller must be materialized, rows=%#v", writer.rows)
	}
	if reachable["fn:fake_helper"] {
		t.Fatalf("fake_helper is only reachable from a downgraded controller root and must NOT be materialized")
	}
	if reachable["fn:FakeController:index"] {
		t.Fatalf("downgraded controller action must not appear as its own reachability root")
	}
}

// TestCodeReachabilityProjectionRunnerExcludesRouteUnreachableControllerFromBFS
// is the #5494 runner harness proof: an ancestry-confirmed controller action
// with NO backing route, in a repo whose route surface is exact-only and
// proven observed, is (a) recorded as a route-downgraded verdict via the
// SAME BuildCodeRootVerdicts + ReplaceRepositoryRows path #5376 uses, and (b)
// removed from the BFS root set before reachability is materialized, so a
// helper reachable ONLY from it gets no reachability row. A routed sibling
// action stays a root and its uniquely-reached helper is still materialized.
func TestCodeReachabilityProjectionRunnerExcludesRouteUnreachableControllerFromBFS(t *testing.T) {
	t.Parallel()

	loader := &fakeCodeReachabilityInputLoader{
		inputs: []CodeReachabilityProjectionInput{{
			ScopeID:      "scope-1",
			GenerationID: "generation-1",
			RepositoryID: "repo-1",
			Roots: []CodeReachabilityRoot{
				{EntityID: "fn:OrdersController:index", RootKinds: []string{CodeRootKindRubyRailsControllerAction}, ClassContext: "OrdersController", ActionName: "index"},
				{EntityID: "fn:OrdersController:orphan", RootKinds: []string{CodeRootKindRubyRailsControllerAction}, ClassContext: "OrdersController", ActionName: "orphan"},
			},
			RubyClasses: []RubyClassEntity{
				{Name: "OrdersController", QualifiedBases: []string{"ApplicationController"}},
			},
			RubyRoutes: RubyRailsRouteFacts{
				HasAnyRouteEvidence: true,
				RoutedHandlers:      map[string]struct{}{"OrdersController.index": {}},
			},
			Edges: []CodeReachabilityEdge{
				{SourceEntityID: "fn:OrdersController:index", TargetEntityID: "fn:routed_helper", RelationshipType: "CALLS", ResolutionMethod: "scip"},
				{SourceEntityID: "fn:OrdersController:orphan", TargetEntityID: "fn:orphan_helper", RelationshipType: "CALLS", ResolutionMethod: "scip"},
			},
			MaxDepth:  5,
			UpdatedAt: time.Date(2026, 7, 22, 3, 59, 0, 0, time.UTC),
		}},
	}
	writer := &fakeCodeReachabilityRowWriter{}
	runner := CodeReachabilityProjectionRunner{InputLoader: loader, RowWriter: writer, Config: CodeReachabilityProjectionRunnerConfig{BatchLimit: 10}}

	result, err := runner.ProcessOnce(context.Background(), time.Date(2026, 7, 22, 4, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ProcessOnce() error = %v", err)
	}

	if got, want := result.VerdictsWritten, 2; got != want {
		t.Fatalf("VerdictsWritten = %d, want %d (%#v)", got, want, writer.verdicts)
	}
	if got, want := result.VerdictsDowngraded, 1; got != want {
		t.Fatalf("VerdictsDowngraded = %d, want %d", got, want)
	}
	if got, want := result.VerdictsRouteDowngraded, 1; got != want {
		t.Fatalf("VerdictsRouteDowngraded = %d, want %d", got, want)
	}

	downgradedOrphan := false
	for _, v := range writer.verdicts {
		if v.EntityID == "fn:OrdersController:orphan" {
			if v.Verdict != CodeRootVerdictDowngraded || v.Basis.Reason != ReasonRouteUnreachable {
				t.Fatalf("orphan action must be route-downgraded, got %+v", v)
			}
			downgradedOrphan = true
		}
		if v.EntityID == "fn:OrdersController:index" && v.Verdict != CodeRootVerdictConfirmed {
			t.Fatalf("routed index action must be confirmed, got %q", v.Verdict)
		}
	}
	if !downgradedOrphan {
		t.Fatalf("orphan action must appear as a downgraded verdict, verdicts=%#v", writer.verdicts)
	}

	reachable := map[string]bool{}
	for _, r := range writer.rows {
		reachable[r.EntityID] = true
	}
	if !reachable["fn:routed_helper"] {
		t.Fatalf("routed_helper reachable from the confirmed routed action must be materialized, rows=%#v", writer.rows)
	}
	if reachable["fn:orphan_helper"] {
		t.Fatalf("orphan_helper is only reachable from a route-downgraded root and must NOT be materialized")
	}
	if reachable["fn:OrdersController:orphan"] {
		t.Fatalf("route-downgraded controller action must not appear as its own reachability root")
	}
}

func TestCodeReachabilityProjectionRunnerRecordsEmptyInputWatermark(t *testing.T) {
	t.Parallel()

	completedAt := time.Date(2026, 6, 17, 4, 5, 0, 0, time.UTC)
	loader := &fakeCodeReachabilityInputLoader{
		inputs: []CodeReachabilityProjectionInput{{
			ScopeID:      "scope-empty",
			GenerationID: "generation-empty",
			RepositoryID: "repo-empty",
			UpdatedAt:    completedAt,
		}},
	}
	writer := &fakeCodeReachabilityRowWriter{}
	runner := CodeReachabilityProjectionRunner{
		InputLoader: loader,
		RowWriter:   writer,
	}

	result, err := runner.ProcessOnce(context.Background(), time.Date(2026, 6, 17, 4, 10, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ProcessOnce() error = %v", err)
	}
	if got, want := result.InputsProcessed, 1; got != want {
		t.Fatalf("InputsProcessed = %d, want %d", got, want)
	}
	if got, want := result.RowsWritten, 0; got != want {
		t.Fatalf("RowsWritten = %d, want %d", got, want)
	}
	if got, want := writer.watermark, completedAt; !got.Equal(want) {
		t.Fatalf("watermark = %v, want loaded completed_at %v", got, want)
	}
	if len(writer.rows) != 0 {
		t.Fatalf("rows = %#v, want empty replacement", writer.rows)
	}
}

func TestCodeReachabilityProjectionRunnerStampsZeroRootSnapshotTruncated(t *testing.T) {
	t.Parallel()

	loader := &fakeCodeReachabilityInputLoader{
		inputs: []CodeReachabilityProjectionInput{{
			ScopeID:      "scope-noroots",
			GenerationID: "generation-noroots",
			RepositoryID: "repo-noroots",
			Edges: []CodeReachabilityEdge{
				{SourceEntityID: "fn:a", TargetEntityID: "fn:b", RelationshipType: "CALLS", ResolutionMethod: "scip"},
			},
			UpdatedAt: time.Date(2026, 6, 17, 4, 5, 0, 0, time.UTC),
		}},
	}
	writer := &fakeCodeReachabilityRowWriter{}
	runner := CodeReachabilityProjectionRunner{InputLoader: loader, RowWriter: writer}

	result, err := runner.ProcessOnce(context.Background(), time.Date(2026, 6, 17, 4, 10, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ProcessOnce() error = %v", err)
	}
	if !writer.truncated {
		t.Fatalf("writer.truncated = false, want true: a zero-root snapshot cannot prove absence")
	}
	if got, want := result.SnapshotsTruncated, 1; got != want {
		t.Fatalf("SnapshotsTruncated = %d, want %d", got, want)
	}
}

func TestCodeReachabilityProjectionRunnerStampsCompleteSnapshotNotTruncated(t *testing.T) {
	t.Parallel()

	loader := &fakeCodeReachabilityInputLoader{
		inputs: []CodeReachabilityProjectionInput{{
			ScopeID:      "scope-ok",
			GenerationID: "generation-ok",
			RepositoryID: "repo-ok",
			Roots:        []CodeReachabilityRoot{{EntityID: "fn:a"}},
			Edges: []CodeReachabilityEdge{
				{SourceEntityID: "fn:a", TargetEntityID: "fn:b", RelationshipType: "CALLS", ResolutionMethod: "scip"},
			},
			UpdatedAt: time.Date(2026, 6, 17, 4, 5, 0, 0, time.UTC),
		}},
	}
	writer := &fakeCodeReachabilityRowWriter{}
	runner := CodeReachabilityProjectionRunner{InputLoader: loader, RowWriter: writer}

	result, err := runner.ProcessOnce(context.Background(), time.Date(2026, 6, 17, 4, 10, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ProcessOnce() error = %v", err)
	}
	if writer.truncated || result.SnapshotsTruncated != 0 {
		t.Fatalf("truncated = %v, SnapshotsTruncated = %d, want a complete snapshot", writer.truncated, result.SnapshotsTruncated)
	}
}

func TestCodeReachabilityProjectionRunnerStampsAllDowngradedRootsTruncatedNoRoots(t *testing.T) {
	t.Parallel()

	// The only root is a Rails controller action whose base is not a controller,
	// so it is downgraded and removed before the walk: zero live roots remain.
	loader := &fakeCodeReachabilityInputLoader{
		inputs: []CodeReachabilityProjectionInput{{
			ScopeID:      "scope-alldown",
			GenerationID: "generation-alldown",
			RepositoryID: "repo-alldown",
			Roots: []CodeReachabilityRoot{
				{EntityID: "fn:FakeController:index", RootKinds: []string{CodeRootKindRubyRailsControllerAction}, ClassContext: "FakeController"},
			},
			RubyClasses: []RubyClassEntity{
				{Name: "FakeController", QualifiedBases: []string{"ApplicationRecord"}},
				{Name: "ApplicationRecord", QualifiedBases: []string{"ActiveRecord::Base"}},
			},
			Edges: []CodeReachabilityEdge{
				{SourceEntityID: "fn:FakeController:index", TargetEntityID: "fn:helper", RelationshipType: "CALLS", ResolutionMethod: "scip"},
			},
			UpdatedAt: time.Date(2026, 6, 17, 4, 5, 0, 0, time.UTC),
		}},
	}
	writer := &fakeCodeReachabilityRowWriter{}
	runner := CodeReachabilityProjectionRunner{InputLoader: loader, RowWriter: writer}

	result, err := runner.ProcessOnce(context.Background(), time.Date(2026, 6, 17, 4, 10, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ProcessOnce() error = %v", err)
	}
	if got, want := result.VerdictsDowngraded, 1; got != want {
		t.Fatalf("VerdictsDowngraded = %d, want %d", got, want)
	}
	if len(writer.rows) != 0 || !writer.truncated || result.SnapshotsTruncated != 1 {
		t.Fatalf("rows=%d truncated=%v SnapshotsTruncated=%d, want no rows and a truncated watermark", len(writer.rows), writer.truncated, result.SnapshotsTruncated)
	}
}

func TestCodeReachabilityProjectionRunnerLogsTruncationReasonAtSeverity(t *testing.T) {
	t.Parallel()

	chain := func(hops int) []CodeReachabilityEdge {
		edges := make([]CodeReachabilityEdge, 0, hops)
		for i := 0; i < hops; i++ {
			edges = append(edges, CodeReachabilityEdge{
				SourceEntityID: fmt.Sprintf("fn:n%d", i), TargetEntityID: fmt.Sprintf("fn:n%d", i+1),
				RelationshipType: "CALLS", ResolutionMethod: "scip",
			})
		}
		return edges
	}
	for name, tc := range map[string]struct {
		roots     []CodeReachabilityRoot
		wantLevel string
		wantWhy   string
	}{
		"no roots stays INFO": {roots: nil, wantLevel: "INFO", wantWhy: CodeReachabilityTruncationNoRoots},
		"depth cutoff warns":  {roots: []CodeReachabilityRoot{{EntityID: "fn:n0"}}, wantLevel: "WARN", wantWhy: CodeReachabilityTruncationMaxDepth},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			runner := CodeReachabilityProjectionRunner{
				InputLoader: &fakeCodeReachabilityInputLoader{inputs: []CodeReachabilityProjectionInput{{
					ScopeID: "scope-log", GenerationID: "generation-log", RepositoryID: "repo-log",
					Roots: tc.roots, Edges: chain(12), UpdatedAt: time.Date(2026, 6, 17, 4, 5, 0, 0, time.UTC),
				}}},
				RowWriter: &fakeCodeReachabilityRowWriter{},
				Logger:    slog.New(slog.NewJSONHandler(&logs, nil)),
			}
			if _, err := runner.ProcessOnce(context.Background(), time.Date(2026, 6, 17, 4, 10, 0, 0, time.UTC)); err != nil {
				t.Fatalf("ProcessOnce() error = %v", err)
			}
			var found bool
			for _, line := range strings.Split(logs.String(), "\n") {
				var rec map[string]any
				if json.Unmarshal([]byte(line), &rec) != nil || rec["truncation_reason"] == nil {
					continue
				}
				found = true
				if rec["level"] != tc.wantLevel || rec["truncation_reason"] != tc.wantWhy {
					t.Fatalf("truncation log = level %v reason %v, want %s %s", rec["level"], rec["truncation_reason"], tc.wantLevel, tc.wantWhy)
				}
			}
			if !found {
				t.Fatalf("no truncation log line in %q", logs.String())
			}
		})
	}
}

type fakeCodeReachabilityInputLoader struct {
	inputs []CodeReachabilityProjectionInput
}

func (f *fakeCodeReachabilityInputLoader) LoadPendingCodeReachabilityInputs(
	_ context.Context,
	_ int,
) ([]CodeReachabilityProjectionInput, error) {
	return append([]CodeReachabilityProjectionInput(nil), f.inputs...), nil
}

// LatestCompletedIntentTime reports an unknown cursor: the shared unit-test
// fake never completed an intent through the probe path, so every cycle
// audits. Probe behavior is covered by probeFakeCodeReachabilityInputLoader.
func (f *fakeCodeReachabilityInputLoader) LatestCompletedIntentTime(
	_ context.Context,
) (time.Time, bool, error) {
	return time.Time{}, false, nil
}

type fakeCodeReachabilityRowWriter struct {
	scopeID      string
	generationID string
	repositoryID string
	watermark    time.Time
	truncated    bool
	rows         []CodeReachabilityRow
	verdicts     []CodeRootVerdictRow
}

func (f *fakeCodeReachabilityRowWriter) ReplaceRepositoryRows(
	_ context.Context,
	scopeID string,
	generationID string,
	repositoryID string,
	rows []CodeReachabilityRow,
	verdicts []CodeRootVerdictRow,
	watermark time.Time,
	truncated bool,
) error {
	f.scopeID = scopeID
	f.generationID = generationID
	f.repositoryID = repositoryID
	f.watermark = watermark
	f.truncated = truncated
	f.rows = append(f.rows, rows...)
	f.verdicts = append(f.verdicts, verdicts...)
	return nil
}
