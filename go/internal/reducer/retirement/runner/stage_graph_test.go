// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	runner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
	pgretirement "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
)

type fakeGraphStore struct {
	cursorCalls []graphCursorCall
	phaseCalls  [][2]string
	cursorErr   error
	phaseErr    error
}

type graphCursorCall struct {
	phase  string
	cursor int
	key    string
	delta  int64
}

func (f *fakeGraphStore) AdvanceGraphCursor(_ context.Context, _, _ string, _ int64, phase string, cursor int, key string, delta int64) error {
	f.cursorCalls = append(f.cursorCalls, graphCursorCall{phase, cursor, key, delta})
	return f.cursorErr
}

func (f *fakeGraphStore) AdvancePhase(_ context.Context, _, _ string, _ int64, expected, next string) error {
	f.phaseCalls = append(f.phaseCalls, [2]string{expected, next})
	return f.phaseErr
}

type fakeGraphPort struct {
	domainCalls    []string
	dedicatedCalls []string
	executed       []string
	rootReads      int
	shared         []string
	nested         []string
	rootErr        error
	domainErr      map[string]error
	dedicatedErr   map[string]error
	stmtsErr       map[string]error
	execErr        map[string]error
	censusCounts   map[string]int64
	censusErr      map[string]error
	censusArmsErr  error
	lastCensusIncl bool
	stmtsForInputs []runner.GraphStepInputs
	deadlines      []bool
	deadlineDeltas []time.Duration
	emptyStmts     map[string]bool
}

func (f *fakeGraphPort) noteDeadline(ctx context.Context) {
	deadline, ok := ctx.Deadline()
	f.deadlines = append(f.deadlines, ok)
	if ok {
		f.deadlineDeltas = append(f.deadlineDeltas, time.Until(deadline))
	}
}

func (f *fakeGraphPort) RetractDomain(ctx context.Context, domain, _ string, _ []string) error {
	f.noteDeadline(ctx)
	f.domainCalls = append(f.domainCalls, domain)
	return f.domainErr[domain]
}

func (f *fakeGraphPort) RetractDedicated(ctx context.Context, step, _ string, _ []string) error {
	f.noteDeadline(ctx)
	f.dedicatedCalls = append(f.dedicatedCalls, step)
	return f.dedicatedErr[step]
}

func (f *fakeGraphPort) StatementsFor(step string, in runner.GraphStepInputs) ([]runner.GraphStatement, error) {
	f.stmtsForInputs = append(f.stmtsForInputs, in)
	if err := f.stmtsErr[step]; err != nil {
		return nil, err
	}
	if f.emptyStmts[step] {
		return nil, nil
	}
	return []runner.GraphStatement{{Name: step, Cypher: "stmt:" + step}}, nil
}

func (f *fakeGraphPort) Execute(ctx context.Context, stmt runner.GraphStatement) error {
	f.noteDeadline(ctx)
	f.executed = append(f.executed, stmt.Name)
	return f.execErr[stmt.Name]
}

func (f *fakeGraphPort) RootReads(ctx context.Context, _, _ string) ([]string, []string, error) {
	f.noteDeadline(ctx)
	f.rootReads++
	return f.shared, f.nested, f.rootErr
}

func (f *fakeGraphPort) CensusArms(_ runner.GraphStepInputs, includeParameters bool) ([]runner.GraphStatement, error) {
	f.lastCensusIncl = includeParameters
	if f.censusArmsErr != nil {
		return nil, f.censusArmsErr
	}
	arms := []runner.GraphStatement{{Name: "file_residue"}, {Name: "repository_outgoing_edges"}}
	if includeParameters {
		arms = append(arms, runner.GraphStatement{Name: "parameter_residue"})
	}
	return arms, nil
}

func (f *fakeGraphPort) QueryCount(ctx context.Context, stmt runner.GraphStatement) (int64, error) {
	f.noteDeadline(ctx)
	if err := f.censusErr[stmt.Name]; err != nil {
		return 0, err
	}
	return f.censusCounts[stmt.Name], nil
}

func graphRec() *pgretirement.ClaimedRetirement {
	return &pgretirement.ClaimedRetirement{
		RetirementID: "rr_1", RepoID: "repo-1", Phase: "graph_retract",
		GraphScopeIDs: []string{"scope-1"}, GraphRepoRoot: "/repo/one",
		LeaseOwner: "owner-a", LeaseEpoch: 3,
	}
}

func graphStage(store *fakeGraphStore, port *fakeGraphPort) *runner.GraphRetractStage {
	return &runner.GraphRetractStage{Store: store, Port: port, Backoff: time.Minute}
}

func TestGraphRetractStageRunsPlanAndAdvancesToCensus(t *testing.T) {
	t.Parallel()
	store, port := &fakeGraphStore{}, &fakeGraphPort{nested: []string{"/repo/one/nested"}}
	rec := graphRec()
	if err := graphStage(store, port).Run(context.Background(), rec); err != nil {
		t.Fatalf("Run: %v", err)
	}
	steps := runner.GraphRetractSteps()
	if len(store.cursorCalls) != len(steps) {
		t.Fatalf("cursor advances = %d, want %d", len(store.cursorCalls), len(steps))
	}
	for i, call := range store.cursorCalls {
		if call.cursor != i+1 || call.phase != "graph_retract" {
			t.Fatalf("cursor call %d = %+v, want cursor %d at graph_retract", i, call, i+1)
		}
	}
	if rec.Phase != "census" || len(store.phaseCalls) != 1 || store.phaseCalls[0] != [2]string{"graph_retract", "census"} {
		t.Fatalf("phase advance = %v rec.Phase=%s", store.phaseCalls, rec.Phase)
	}
	if len(port.domainCalls) != 14 || len(port.dedicatedCalls) != 6 {
		t.Fatalf("domain=%v dedicated=%v", port.domainCalls, port.dedicatedCalls)
	}
	// G5, G5f, G5w, G5s, G5p, G5R, G6 each executed one statement, in order.
	wantExec := []string{
		runner.StepG5Canonical, runner.StepG5File, runner.StepG5Workload,
		runner.StepG5ScopeNodes, runner.StepG5Parameter, runner.StepG5RepoOutgoingEdges, runner.StepG6Demote,
	}
	if fmt.Sprint(port.executed) != fmt.Sprint(wantExec) {
		t.Fatalf("executed = %v, want %v", port.executed, wantExec)
	}
	// G5p received the nested roots from the shared-root read.
	last := port.stmtsForInputs[len(port.stmtsForInputs)-3]
	if fmt.Sprint(last.NestedRoots) != "[/repo/one/nested]" || last.RepoRoot != "/repo/one" {
		t.Fatalf("G5p inputs = %+v", last)
	}
	for _, d := range port.deadlines {
		if !d {
			t.Fatal("a graph call ran without a statement deadline")
		}
	}
	if rec.GraphStepCursor != len(steps) {
		t.Fatalf("rec cursor = %d, want %d", rec.GraphStepCursor, len(steps))
	}
}

func TestGraphRetractStageSkipsOtherPhasesAndResumesFromCursor(t *testing.T) {
	t.Parallel()
	store, port := &fakeGraphStore{}, &fakeGraphPort{}
	rec := graphRec()
	rec.Phase = "barrier"
	if err := graphStage(store, port).Run(context.Background(), rec); err != nil || len(store.cursorCalls) != 0 {
		t.Fatalf("barrier-phase run = %v calls=%v", err, store.cursorCalls)
	}
	rec = graphRec()
	rec.GraphStepCursor = len(runner.GraphRetractSteps()) - 1 // only G6 remains
	if err := graphStage(store, port).Run(context.Background(), rec); err != nil {
		t.Fatalf("resume Run: %v", err)
	}
	if len(port.domainCalls) != 0 || fmt.Sprint(port.executed) != "["+runner.StepG6Demote+"]" {
		t.Fatalf("resume ran domains=%v executed=%v, want G6 only", port.domainCalls, port.executed)
	}
	if len(store.cursorCalls) != 1 || store.cursorCalls[0].cursor != len(runner.GraphRetractSteps()) {
		t.Fatalf("resume cursor calls = %v", store.cursorCalls)
	}
}

func TestGraphRetractStageFailsClosedOnBadCursorAndMissingCapture(t *testing.T) {
	t.Parallel()
	var failErr *runner.FailError
	rec := graphRec()
	rec.GraphStepCursor = len(runner.GraphRetractSteps()) + 1
	err := graphStage(&fakeGraphStore{}, &fakeGraphPort{}).Run(context.Background(), rec)
	if !errors.As(err, &failErr) || failErr.FailureClass != runner.FailureClassCursorPlan {
		t.Fatalf("past-end cursor err = %v, want plan_hash_mismatch fail", err)
	}
	rec = graphRec()
	rec.GraphStepCursor = -1
	if err := graphStage(&fakeGraphStore{}, &fakeGraphPort{}).Run(context.Background(), rec); !errors.As(err, &failErr) {
		t.Fatalf("negative cursor err = %v, want fail", err)
	}
	rec = graphRec()
	rec.GraphScopeIDs = nil
	err = graphStage(&fakeGraphStore{}, &fakeGraphPort{}).Run(context.Background(), rec)
	if !errors.As(err, &failErr) || failErr.FailureClass != "missing_graph_capture" {
		t.Fatalf("missing capture err = %v", err)
	}
}

func TestGraphRetractStageSharedOrEmptyRootSkipsG5P(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*pgretirement.ClaimedRetirement, *fakeGraphPort){
		"shared root": func(_ *pgretirement.ClaimedRetirement, p *fakeGraphPort) { p.shared = []string{"repo-live"} },
		"empty root":  func(r *pgretirement.ClaimedRetirement, _ *fakeGraphPort) { r.GraphRepoRoot = "" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store, port := &fakeGraphStore{}, &fakeGraphPort{}
			rec := graphRec()
			mutate(rec, port)
			if err := graphStage(store, port).Run(context.Background(), rec); err != nil {
				t.Fatalf("Run: %v", err)
			}
			for _, name := range port.executed {
				if name == runner.StepG5Parameter {
					t.Fatalf("G5p executed despite skip: %v", port.executed)
				}
			}
			if rec.RowsDeleted[pgretirement.ParameterRetractSkippedKey] != 1 {
				t.Fatalf("skip flag = %v, want 1", rec.RowsDeleted)
			}
			idx := 0
			for i, step := range runner.GraphRetractSteps() {
				if step.Name == runner.StepG5Parameter {
					idx = i + 1
				}
			}
			call := store.cursorCalls[idx-1]
			if call.key != pgretirement.ParameterRetractSkippedKey || call.delta != 1 {
				t.Fatalf("G5p cursor call = %+v, want skip flag", call)
			}
		})
	}
}

func TestGraphRetractStageParksOnGraphUnavailable(t *testing.T) {
	t.Parallel()
	boom := errors.New("neo4j unreachable")
	port := &fakeGraphPort{domainErr: map[string]error{"code_calls": boom}}
	stage := graphStage(&fakeGraphStore{}, port)
	stage.IsGraphUnavailable = func(err error) bool { return errors.Is(err, boom) }
	var parkErr *runner.ParkError
	err := stage.Run(context.Background(), graphRec())
	if !errors.As(err, &parkErr) || parkErr.Reason != runner.BlockedGraphUnavailable {
		t.Fatalf("err = %v, want graph_unavailable park", err)
	}
	if parkErr.NextAttemptAt.IsZero() {
		t.Fatal("park carries no next attempt")
	}
	// Statement timeout with a live parent also parks.
	port = &fakeGraphPort{execErr: map[string]error{runner.StepG5Canonical: context.DeadlineExceeded}}
	stage = graphStage(&fakeGraphStore{}, port)
	if err := stage.Run(context.Background(), graphRec()); !errors.As(err, &parkErr) {
		t.Fatalf("deadline err = %v, want park", err)
	}
	// A non-transient error surfaces raw (RunOnce parks pending).
	port = &fakeGraphPort{dedicatedErr: map[string]error{runner.StepSemanticEntity: boom}}
	stage = graphStage(&fakeGraphStore{}, port)
	if err := stage.Run(context.Background(), graphRec()); !errors.Is(err, boom) || errors.As(err, &parkErr) {
		t.Fatalf("raw err = %v, want wrapped boom without park", err)
	}
	// Root-read and statement-build failures surface with their cause.
	port = &fakeGraphPort{rootErr: boom}
	if err := graphStage(&fakeGraphStore{}, port).Run(context.Background(), graphRec()); !errors.Is(err, boom) {
		t.Fatalf("root read err = %v", err)
	}
	port = &fakeGraphPort{stmtsErr: map[string]error{runner.StepG5File: boom}}
	var failErr *runner.FailError
	if err := graphStage(&fakeGraphStore{}, port).Run(context.Background(), graphRec()); !errors.As(err, &failErr) ||
		failErr.FailureClass != runner.FailureClassGraphPlanBuild || !errors.Is(err, boom) {
		t.Fatalf("build err = %v, want FailError(%s) wrapping boom", err, runner.FailureClassGraphPlanBuild)
	}
	// Corrupt filesystem-root "/" capture fails closed before RootReads
	// instead of looping pending forever (no stubbed StatementsFor error).
	port = &fakeGraphPort{}
	slashRec := graphRec()
	slashRec.GraphRepoRoot = "/"
	if err := graphStage(&fakeGraphStore{}, port).Run(context.Background(), slashRec); !errors.As(err, &failErr) ||
		failErr.FailureClass != runner.FailureClassGraphPlanBuild || port.rootReads != 0 {
		t.Fatalf("slash-root retract err = %v rootReads=%d, want FailError(%s) before RootReads", err, port.rootReads, runner.FailureClassGraphPlanBuild)
	}
	// Lease loss on the cursor write surfaces (never a false advance).
	store := &fakeGraphStore{cursorErr: pgretirement.ErrLeaseLost}
	if err := graphStage(store, &fakeGraphPort{}).Run(context.Background(), graphRec()); !errors.Is(err, pgretirement.ErrLeaseLost) {
		t.Fatalf("lease lost err = %v", err)
	}
	// Phase-advance failure surfaces after all steps committed.
	store = &fakeGraphStore{phaseErr: boom}
	if err := graphStage(store, &fakeGraphPort{}).Run(context.Background(), graphRec()); !errors.Is(err, boom) {
		t.Fatalf("phase err = %v", err)
	}
	// Missing wiring fails loud instead of pretending to retract:
	// either seam alone being nil is enough.
	if err := (&runner.GraphRetractStage{}).Run(context.Background(), graphRec()); err == nil {
		t.Fatal("unwired stage accepted")
	}
	if err := (&runner.GraphRetractStage{Store: &fakeGraphStore{}}).Run(context.Background(), graphRec()); err == nil {
		t.Fatal("stage without a graph port accepted")
	}
	if err := (&runner.GraphRetractStage{Port: &fakeGraphPort{}}).Run(context.Background(), graphRec()); err == nil {
		t.Fatal("stage without a store accepted")
	}
}

// retryableGraphError is the transient-error shape the wiring layer
// returns (reducercontract.IsRetryable sees Retryable() bool).
type retryableGraphError struct{ msg string }

func (e retryableGraphError) Error() string   { return e.msg }
func (e retryableGraphError) Retryable() bool { return true }

func TestGraphStageUnavailableClassification(t *testing.T) {
	t.Parallel()
	var parkErr *runner.ParkError
	transient := retryableGraphError{"connection reset"}
	// No classifier: a retryable error parks through IsRetryable.
	stage := graphStage(&fakeGraphStore{}, &fakeGraphPort{domainErr: map[string]error{"repo_dependency": transient}})
	if err := stage.Run(context.Background(), graphRec()); !errors.As(err, &parkErr) {
		t.Fatalf("retryable err = %v, want park via IsRetryable", err)
	}
	// A classifier that says no overrides the retryable default: the
	// error surfaces raw instead of parking.
	stage = graphStage(&fakeGraphStore{}, &fakeGraphPort{domainErr: map[string]error{"repo_dependency": transient}})
	stage.IsGraphUnavailable = func(error) bool { return false }
	err := stage.Run(context.Background(), graphRec())
	if errors.As(err, &parkErr) || !errors.Is(err, transient) {
		t.Fatalf("classifier-no err = %v, want raw transient without park", err)
	}
	// A census-stage classifier that says no behaves the same.
	census := &runner.CensusStage{
		Store:              &fakeGraphStore{},
		Port:               &fakeGraphPort{censusErr: map[string]error{"file_residue": transient}},
		IsGraphUnavailable: func(error) bool { return false },
	}
	rec := graphRec()
	rec.Phase = "census"
	if err := census.Run(context.Background(), rec); errors.As(err, &parkErr) || !errors.Is(err, transient) {
		t.Fatalf("census classifier-no err = %v, want raw transient", err)
	}
	// A canceled or expired parent (lease loss) must NEVER park
	// graph_unavailable even when the error is retryable, classified as
	// unavailable, or context.DeadlineExceeded — so takeover owns the row.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, errVal := range map[string]error{
		"retryable": transient,
		"deadline":  context.DeadlineExceeded,
	} {
		stage = graphStage(&fakeGraphStore{}, &fakeGraphPort{domainErr: map[string]error{"repo_dependency": errVal}})
		if err := stage.Run(canceledCtx, graphRec()); errors.As(err, &parkErr) || !errors.Is(err, errVal) {
			t.Fatalf("canceled parent retract (%s) err = %v, want raw error without park", name, err)
		}
		stage = graphStage(&fakeGraphStore{}, &fakeGraphPort{domainErr: map[string]error{"repo_dependency": errVal}})
		stage.IsGraphUnavailable = func(error) bool { return true }
		if err := stage.Run(canceledCtx, graphRec()); errors.As(err, &parkErr) || !errors.Is(err, errVal) {
			t.Fatalf("canceled parent retract classifier-yes (%s) err = %v, want raw error without park", name, err)
		}
		censusCanceled := &runner.CensusStage{
			Store: &fakeGraphStore{},
			Port:  &fakeGraphPort{censusErr: map[string]error{"file_residue": errVal}},
		}
		recCanceled := graphRec()
		recCanceled.Phase = "census"
		if err := censusCanceled.Run(canceledCtx, recCanceled); errors.As(err, &parkErr) || !errors.Is(err, errVal) {
			t.Fatalf("canceled parent census (%s) err = %v, want raw error without park", name, err)
		}
	}
	// Per-statement deadlines: the default and a negative timeout both
	// resolve to the 30s ceiling (capped by the parent), and a
	// configured timeout is honored as-is.
	for name, configured := range map[string]time.Duration{"default": 0, "negative": -time.Second} {
		port := &fakeGraphPort{}
		stage := &runner.GraphRetractStage{Store: &fakeGraphStore{}, Port: port, StatementTimeout: configured}
		if err := stage.Run(context.Background(), graphRec()); err != nil {
			t.Fatalf("%s timeout Run: %v", name, err)
		}
		for _, delta := range port.deadlineDeltas {
			if delta <= 25*time.Second || delta > 30*time.Second {
				t.Fatalf("%s timeout delta = %s, want within (25s, 30s]", name, delta)
			}
		}
	}
	port := &fakeGraphPort{}
	stage = &runner.GraphRetractStage{Store: &fakeGraphStore{}, Port: port, StatementTimeout: 5 * time.Second}
	if err := stage.Run(context.Background(), graphRec()); err != nil {
		t.Fatalf("configured timeout Run: %v", err)
	}
	for _, delta := range port.deadlineDeltas {
		if delta <= 0 || delta > 5*time.Second {
			t.Fatalf("configured timeout delta = %s, want within (0, 5s]", delta)
		}
	}
	// A statement step that builds zero statements advances the cursor
	// without minting a zero count in the durable ledger mirror.
	port = &fakeGraphPort{emptyStmts: map[string]bool{runner.StepG5File: true}}
	rec = graphRec()
	if err := graphStage(&fakeGraphStore{}, port).Run(context.Background(), rec); err != nil {
		t.Fatalf("empty-statements Run: %v", err)
	}
	if _, ok := rec.RowsDeleted[runner.StepG5File]; ok {
		t.Fatalf("RowsDeleted = %v, want no zero-count key for an empty step", rec.RowsDeleted)
	}
}

func TestCensusStageArms(t *testing.T) {
	t.Parallel()
	censusRec := func() *pgretirement.ClaimedRetirement {
		rec := graphRec()
		rec.Phase = "census"
		return rec
	}
	// Clean census advances census -> purge, parameters included.
	store, port := &fakeGraphStore{}, &fakeGraphPort{nested: []string{"/repo/one/nested"}}
	rec := censusRec()
	stage := &runner.CensusStage{Store: store, Port: port, Backoff: time.Minute}
	if err := stage.Run(context.Background(), rec); err != nil {
		t.Fatalf("census Run: %v", err)
	}
	if !port.lastCensusIncl || rec.Phase != "purge" || store.phaseCalls[0] != [2]string{"census", "purge"} {
		t.Fatalf("clean census incl=%v phase=%s calls=%v", port.lastCensusIncl, rec.Phase, store.phaseCalls)
	}
	// Skipped G5p flag keeps the parameter arm out, no root read needed.
	store, port = &fakeGraphStore{}, &fakeGraphPort{}
	rec = censusRec()
	rec.RowsDeleted = map[string]int64{pgretirement.ParameterRetractSkippedKey: 1}
	if err := stage.Run(context.Background(), rec); err != nil {
		t.Fatalf("skipped census Run: %v", err)
	}
	if port.lastCensusIncl || port.rootReads != 0 {
		t.Fatalf("skipped census incl=%v rootReads=%d, want excluded without a read", port.lastCensusIncl, port.rootReads)
	}
	// A shared root discovered at census time also excludes the arm.
	store, port = &fakeGraphStore{}, &fakeGraphPort{shared: []string{"repo-live"}}
	stage = &runner.CensusStage{Store: store, Port: port}
	if err := stage.Run(context.Background(), censusRec()); err != nil || port.lastCensusIncl {
		t.Fatalf("shared census err=%v incl=%v", err, port.lastCensusIncl)
	}
	// Empty root excludes parameters without a read.
	store, port = &fakeGraphStore{}, &fakeGraphPort{}
	stage = &runner.CensusStage{Store: store, Port: port}
	rec = censusRec()
	rec.GraphRepoRoot = ""
	if err := stage.Run(context.Background(), rec); err != nil || port.lastCensusIncl || port.rootReads != 0 {
		t.Fatalf("empty-root census err=%v incl=%v reads=%d", err, port.lastCensusIncl, port.rootReads)
	}
	// Residue fails closed with per-arm counts.
	port = &fakeGraphPort{censusCounts: map[string]int64{"file_residue": 3, "parameter_residue": 2}}
	stage = &runner.CensusStage{Store: &fakeGraphStore{}, Port: port}
	var failErr *runner.FailError
	err := stage.Run(context.Background(), censusRec())
	if !errors.As(err, &failErr) || failErr.FailureClass != runner.FailureClassGraphResidue {
		t.Fatalf("residue err = %v, want graph_residue_remaining", err)
	}
	var details map[string]int64
	if json.Unmarshal(failErr.Details, &details) != nil || details["file_residue"] != 3 || details["parameter_residue"] != 2 || len(details) != 2 {
		t.Fatalf("residue details = %s", failErr.Details)
	}
	// Other phases skip; missing capture fails; transient parks.
	rec = censusRec()
	rec.Phase = "graph_retract"
	if err := stage.Run(context.Background(), rec); err != nil {
		t.Fatalf("wrong-phase census = %v", err)
	}
	rec = censusRec()
	rec.GraphScopeIDs = nil
	if err := stage.Run(context.Background(), rec); !errors.As(err, &failErr) || failErr.FailureClass != "missing_graph_capture" {
		t.Fatalf("missing capture census = %v", err)
	}
	boom := errors.New("graph down")
	port = &fakeGraphPort{censusErr: map[string]error{"file_residue": boom}}
	stage = &runner.CensusStage{
		Store: &fakeGraphStore{}, Port: port,
		IsGraphUnavailable: func(err error) bool { return errors.Is(err, boom) },
	}
	var parkErr *runner.ParkError
	if err := stage.Run(context.Background(), censusRec()); !errors.As(err, &parkErr) || parkErr.Reason != runner.BlockedGraphUnavailable {
		t.Fatalf("transient census = %v, want park", err)
	}
	// Builder failures and corrupt "/" filesystem-root captures fail closed
	// before RootReads; negative-count, root-read, and phase failures surface.
	slashPort := &fakeGraphPort{}
	slashCensus := censusRec()
	slashCensus.GraphRepoRoot = "/"
	stage = &runner.CensusStage{Store: &fakeGraphStore{}, Port: slashPort}
	if err := stage.Run(context.Background(), slashCensus); !errors.As(err, &failErr) ||
		failErr.FailureClass != runner.FailureClassGraphPlanBuild || slashPort.rootReads != 0 {
		t.Fatalf("slash-root census err = %v rootReads=%d, want FailError(%s) before RootReads", err, slashPort.rootReads, runner.FailureClassGraphPlanBuild)
	}
	stage = &runner.CensusStage{Store: &fakeGraphStore{}, Port: &fakeGraphPort{censusArmsErr: boom}}
	if err := stage.Run(context.Background(), censusRec()); !errors.As(err, &failErr) ||
		failErr.FailureClass != runner.FailureClassGraphPlanBuild || !errors.Is(err, boom) {
		t.Fatalf("arms err = %v, want FailError(%s) wrapping boom", err, runner.FailureClassGraphPlanBuild)
	}
	stage = &runner.CensusStage{Store: &fakeGraphStore{}, Port: &fakeGraphPort{censusCounts: map[string]int64{"file_residue": -1}}}
	if err := stage.Run(context.Background(), censusRec()); err == nil {
		t.Fatal("negative census count accepted")
	}
	stage = &runner.CensusStage{Store: &fakeGraphStore{}, Port: &fakeGraphPort{rootErr: boom}}
	if err := stage.Run(context.Background(), censusRec()); !errors.Is(err, boom) {
		t.Fatalf("census root err = %v", err)
	}
	stage = &runner.CensusStage{Store: &fakeGraphStore{phaseErr: boom}, Port: &fakeGraphPort{}}
	if err := stage.Run(context.Background(), censusRec()); !errors.Is(err, boom) {
		t.Fatalf("census phase err = %v", err)
	}
	if err := (&runner.CensusStage{}).Run(context.Background(), censusRec()); err == nil {
		t.Fatal("unwired census accepted")
	}
	if err := (&runner.CensusStage{Store: &fakeGraphStore{}}).Run(context.Background(), censusRec()); err == nil {
		t.Fatal("census without a graph port accepted")
	}
	if err := (&runner.CensusStage{Port: &fakeGraphPort{}}).Run(context.Background(), censusRec()); err == nil {
		t.Fatal("census without a store accepted")
	}
}
