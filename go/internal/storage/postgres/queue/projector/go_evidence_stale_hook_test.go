// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

type goStaleEvidenceHookOrderFake struct {
	mu          sync.Mutex
	events      []string
	repoIDs     []string
	hookCtxErrs []error
	hasDeadline []bool
	result      scannercomponent.StaleEvidenceFenceResult
	fenceErr    error
}

func (f *goStaleEvidenceHookOrderFake) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	f.mu.Lock()
	f.events = append(f.events, "exec")
	f.mu.Unlock()
	return projectorRowsAffectedResult{rowsAffected: 1}, nil
}

func (f *goStaleEvidenceHookOrderFake) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if query == DeltaBaselineFenceQuery {
		return &recordingRows{}, nil
	}
	if query == reducerqueue.TerminalGenerationActiveWaitKeysQuery {
		return &recordingRows{}, nil
	}
	if strings.Contains(query, "reducer_waiting_items") {
		return &waitingWakeCountRows{}, nil
	}
	return nil, errors.New("unexpected query in go stale evidence hook test")
}

func (f *goStaleEvidenceHookOrderFake) Begin(context.Context) (db.Transaction, error) {
	return f, nil
}

func (f *goStaleEvidenceHookOrderFake) Commit() error {
	f.mu.Lock()
	f.events = append(f.events, "commit")
	f.mu.Unlock()
	return nil
}

func (f *goStaleEvidenceHookOrderFake) Rollback() error {
	f.mu.Lock()
	f.events = append(f.events, "rollback")
	f.mu.Unlock()
	return nil
}

func (f *goStaleEvidenceHookOrderFake) FenceStaleGoEvidenceForRepository(
	ctx context.Context,
	repositoryID string,
	_ time.Time,
) (scannercomponent.StaleEvidenceFenceResult, error) {
	_, hasDeadline := ctx.Deadline()
	f.mu.Lock()
	f.events = append(f.events, "hook-stale-go-fence")
	f.repoIDs = append(f.repoIDs, repositoryID)
	f.hookCtxErrs = append(f.hookCtxErrs, ctx.Err())
	f.hasDeadline = append(f.hasDeadline, hasDeadline)
	f.mu.Unlock()
	return f.result, f.fenceErr
}

// TestProjectorQueueAckRunsGoStaleEvidenceFenceAfterCommit proves lock-order
// safety (#11327, #13294): FenceStaleGoEvidenceForRepository runs strictly
// AFTER Ack's transaction commits (never while holding Ack's repository scope
// lock), and a fence error never fails the already-committed Ack.
func TestProjectorQueueAckRunsGoStaleEvidenceFenceAfterCommit(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		result   scannercomponent.StaleEvidenceFenceResult
		fenceErr error
	}{
		"fenced":      {result: scannercomponent.StaleEvidenceFenceResult{Fenced: 1, HoldersReopened: 2}},
		"fence_error": {fenceErr: errors.New("lock timeout")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &goStaleEvidenceHookOrderFake{result: tc.result, fenceErr: tc.fenceErr}
			queue := ProjectorQueue{
				database:              fake,
				LeaseOwner:            "test-owner",
				LeaseDuration:         time.Minute,
				GoStaleEvidenceFencer: fake,
			}
			work := projector.ScopeGenerationWork{
				WorkItemID: "work-repo-1",
				Scope: scope.IngestionScope{
					ScopeID:      scope.GitRepositoryScopePrefix + "repository:r_1234abcd",
					SourceSystem: "git",
					ScopeKind:    scope.KindRepository,
					Metadata:     map[string]string{"source_key": "repository:r_1234abcd"},
				},
				Generation: scope.ScopeGeneration{GenerationID: "gen-repo-2"},
			}
			if err := queue.Ack(t.Context(), work, runtime.Result{}); err != nil {
				t.Fatalf("Ack() error = %v, want nil", err)
			}
			commitIdx, hookIdx := -1, -1
			for i, ev := range fake.events {
				if ev == "commit" {
					commitIdx = i
				}
				if ev == "hook-stale-go-fence" {
					hookIdx = i
				}
			}
			if commitIdx == -1 || hookIdx == -1 || hookIdx <= commitIdx {
				t.Fatalf("events = %v, want hook-stale-go-fence strictly after commit", fake.events)
			}
			if len(fake.repoIDs) != 1 || fake.repoIDs[0] != "repository:r_1234abcd" {
				t.Fatalf("repoIDs = %v, want [repository:r_1234abcd]", fake.repoIDs)
			}
		})
	}
}

func TestProjectorQueueAckSkipsGoStaleEvidenceFenceForNonEligibleScopes(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		wireFencer bool
		workScope  scope.IngestionScope
	}{
		"nil fencer": {
			wireFencer: false,
			workScope: scope.IngestionScope{
				ScopeID:      scope.GitRepositoryScopePrefix + "repository:r_1234abcd",
				SourceSystem: "git",
				ScopeKind:    scope.KindRepository,
				Metadata:     map[string]string{"source_key": "repository:r_1234abcd"},
			},
		},
		"non-git source system": {
			wireFencer: true,
			workScope: scope.IngestionScope{
				ScopeID:      scope.GitRepositoryScopePrefix + "repository:r_1234abcd",
				SourceSystem: "scanner_worker",
				ScopeKind:    scope.KindRepository,
				Metadata:     map[string]string{"source_key": "repository:r_1234abcd"},
			},
		},
		"non-repository scope kind": {
			wireFencer: true,
			workScope: scope.IngestionScope{
				ScopeID:      "go-reachability://repository:r_1234abcd",
				SourceSystem: "git",
				ScopeKind:    scope.KindAccount,
				Metadata:     map[string]string{"source_key": "repository:r_1234abcd"},
			},
		},
		"non-canonical source key": {
			wireFencer: true,
			workScope: scope.IngestionScope{
				ScopeID:      scope.GitRepositoryScopePrefix + "not-canonical",
				SourceSystem: "git",
				ScopeKind:    scope.KindRepository,
				Metadata:     map[string]string{"source_key": "not-canonical"},
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := &goStaleEvidenceHookOrderFake{}
			queue := ProjectorQueue{
				database:      fake,
				LeaseOwner:    "test-owner",
				LeaseDuration: time.Minute,
			}
			if tc.wireFencer {
				queue.GoStaleEvidenceFencer = fake
			}
			work := projector.ScopeGenerationWork{
				WorkItemID: "work-skip",
				Scope:      tc.workScope,
				Generation: scope.ScopeGeneration{GenerationID: "gen-skip"},
			}
			if err := queue.Ack(t.Context(), work, runtime.Result{}); err != nil {
				t.Fatalf("Ack() error = %v", err)
			}
			if len(fake.repoIDs) != 0 {
				t.Fatalf("repoIDs = %v, want zero fencer invocations", fake.repoIDs)
			}
		})
	}
}

func TestProjectorQueueAckGoStaleEvidenceHookConcurrent(t *testing.T) {
	t.Parallel()

	fake := &goStaleEvidenceHookOrderFake{
		result: scannercomponent.StaleEvidenceFenceResult{Fenced: 1, HoldersReopened: 1},
	}
	queue := ProjectorQueue{
		database:              fake,
		LeaseOwner:            "test-owner",
		LeaseDuration:         time.Minute,
		GoStaleEvidenceFencer: fake,
	}
	work := projector.ScopeGenerationWork{
		WorkItemID: "work-concurrent",
		Scope: scope.IngestionScope{
			ScopeID:      scope.GitRepositoryScopePrefix + "repository:r_1234abcd",
			SourceSystem: "git",
			ScopeKind:    scope.KindRepository,
		},
		Generation: scope.ScopeGeneration{GenerationID: "gen-concurrent"},
	}

	const workers = 6
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- queue.Ack(t.Context(), work, runtime.Result{})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Ack() error = %v", err)
		}
	}
	fake.mu.Lock()
	gotCalls := len(fake.repoIDs)
	fake.mu.Unlock()
	if gotCalls != workers {
		t.Fatalf("fencer calls = %d, want %d", gotCalls, workers)
	}
}

func TestProjectorQueueAckGoStaleEvidenceHookLogging(t *testing.T) {
	work := projector.ScopeGenerationWork{
		WorkItemID: "work-repo-log",
		Scope: scope.IngestionScope{
			ScopeID:      scope.GitRepositoryScopePrefix + "repository:r_1234abcd",
			SourceSystem: "git",
			ScopeKind:    scope.KindRepository,
			Metadata:     map[string]string{"source_key": "repository:r_1234abcd"},
		},
		Generation: scope.ScopeGeneration{GenerationID: "gen-repo-log"},
	}

	for name, tc := range map[string]struct {
		result       scannercomponent.StaleEvidenceFenceResult
		fenceErr     error
		wantContains []string
		wantAbsent   []string
	}{
		"fenced logs info only": {
			result:       scannercomponent.StaleEvidenceFenceResult{Fenced: 1, HoldersReopened: 2},
			wantContains: []string{"level=INFO", "go_evidence.stale_fenced"},
			wantAbsent:   []string{"level=ERROR", "go_evidence.stale_fence_failed"},
		},
		"zero fenced logs nothing": {
			result:     scannercomponent.StaleEvidenceFenceResult{Fenced: 0},
			wantAbsent: []string{"go_evidence.stale_fenced", "go_evidence.stale_fence_failed"},
		},
		"error logs error only": {
			fenceErr:     errors.New("lock timeout"),
			wantContains: []string{"level=ERROR", "go_evidence.stale_fence_failed"},
			wantAbsent:   []string{"go_evidence.stale_fenced"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			buf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
				return slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})
			})
			fake := &goStaleEvidenceHookOrderFake{result: tc.result, fenceErr: tc.fenceErr}
			queue := ProjectorQueue{
				database:              fake,
				LeaseOwner:            "test-owner",
				LeaseDuration:         time.Minute,
				GoStaleEvidenceFencer: fake,
				goStaleFenceErrorLog:  newLogSampler(time.Minute, func() time.Time { return time.Unix(1000, 0) }),
			}
			if err := queue.Ack(t.Context(), work, runtime.Result{}); err != nil {
				t.Fatalf("Ack() error = %v", err)
			}
			logs := buf.String()
			for _, want := range tc.wantContains {
				if !strings.Contains(logs, want) {
					t.Errorf("logs missing %q:\n%s", want, logs)
				}
			}
			for _, absent := range tc.wantAbsent {
				if strings.Contains(logs, absent) {
					t.Errorf("logs unexpectedly contained %q:\n%s", absent, logs)
				}
			}
		})
	}
}

func TestProjectorQueueAckGoStaleEvidenceHookDetachedTimeoutAndErrorSampling(t *testing.T) {
	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	buf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})
	})
	fake := &goStaleEvidenceHookOrderFake{fenceErr: errors.New("lock busy")}
	sampler := newLogSampler(time.Minute, func() time.Time { return now })
	queue := ProjectorQueue{
		database:              fake,
		LeaseOwner:            "test-owner",
		LeaseDuration:         time.Minute,
		GoStaleEvidenceFencer: fake,
		goStaleFenceErrorLog:  sampler,
	}
	work := projector.ScopeGenerationWork{
		WorkItemID: "work-repo-sample",
		Scope: scope.IngestionScope{
			ScopeID:      scope.GitRepositoryScopePrefix + "repository:r_1234abcd",
			SourceSystem: "git",
			ScopeKind:    scope.KindRepository,
			Metadata:     map[string]string{"source_key": "repository:r_1234abcd"},
		},
		Generation: scope.ScopeGeneration{GenerationID: "gen-repo-sample"},
	}
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 3 {
		queue.runGoStaleEvidenceFenceHook(canceledCtx, work, now)
	}
	if len(fake.hookCtxErrs) != 3 {
		t.Fatalf("hook calls = %d, want 3", len(fake.hookCtxErrs))
	}
	for i := range 3 {
		if fake.hookCtxErrs[i] != nil || !fake.hasDeadline[i] {
			t.Fatalf("call %d ctxErr=%v hasDeadline=%v, want nil and true", i, fake.hookCtxErrs[i], fake.hasDeadline[i])
		}
	}
	if got := strings.Count(buf.String(), "go_evidence.stale_fence_failed"); got != 1 {
		t.Fatalf("sampled error log count = %d, want 1:\n%s", got, buf.String())
	}
	now = now.Add(2 * time.Minute)
	queue.runGoStaleEvidenceFenceHook(canceledCtx, work, now)
	if !strings.Contains(buf.String(), "fence_errors_suppressed_since_last_log=2") {
		t.Fatalf("expected suppressed count=2 in logs:\n%s", buf.String())
	}
}
