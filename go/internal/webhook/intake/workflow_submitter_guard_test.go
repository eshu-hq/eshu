// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"go.opentelemetry.io/otel/codes"
)

func TestWorkflowSubmitterOpenRunGuardCoversAllNonTerminalStatusesAndTerminalAllows(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 10, 31, 10, 0, 5, 0, time.UTC)
	trigger := awsfreshness.Trigger{
		EventID:     "evt-1",
		Kind:        awsfreshness.EventKindConfigChange,
		AccountID:   "123456789012",
		Region:      "us-east-1",
		ServiceKind: "ec2",
		ObservedAt:  now,
	}
	openRun := workflow.Run{
		RunID:              "aws:aws-1:schedule:existing",
		TriggerKind:        workflow.TriggerKindSchedule,
		RequestedCollector: string(scope.CollectorAWS),
		RequestedScopeSet:  `{"collector_instance_id":"aws-1","targets":[{"scope_id":"aws:123456789012:us-east-1:ec2"}]}`,
	}

	for _, status := range []workflow.RunStatus{
		workflow.RunStatusCollectionPending,
		workflow.RunStatusCollectionActive,
		workflow.RunStatusCollectionComplete,
		workflow.RunStatusReducerConverging,
	} {
		t.Run("blocks_"+string(status), func(t *testing.T) {
			t.Parallel()
			plane := newFakeClaimPlane(awsCollectorInstance("aws-1", "123456789012", []string{"us-east-1"}, []string{"ec2"}))
			run := openRun
			run.Status = status
			plane.runsByStatus[status] = []workflow.Run{run}

			submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{})
			if err != nil {
				t.Fatalf("NewWorkflowSubmitter() error = %v", err)
			}
			stored, err := submitter.SubmitAWS(context.Background(), trigger, now)
			if err != nil {
				t.Fatalf("SubmitAWS() error = %v", err)
			}
			if stored.DuplicateCount == 0 {
				t.Fatalf("status %s: DuplicateCount = 0, want > 0 (coalesced)", status)
			}
			if plane.createRunCalls != 0 || plane.enqueueCalls != 0 {
				t.Fatalf("status %s: admitted run despite open run (create=%d enqueue=%d)", status, plane.createRunCalls, plane.enqueueCalls)
			}
		})
	}

	for _, status := range []workflow.RunStatus{workflow.RunStatusComplete, workflow.RunStatusFailed} {
		t.Run("allows_after_"+string(status), func(t *testing.T) {
			t.Parallel()
			plane := newFakeClaimPlane(awsCollectorInstance("aws-1", "123456789012", []string{"us-east-1"}, []string{"ec2"}))
			run := openRun
			run.Status = status
			plane.runsByStatus[status] = []workflow.Run{run}

			submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{})
			if err != nil {
				t.Fatalf("NewWorkflowSubmitter() error = %v", err)
			}
			stored, err := submitter.SubmitAWS(context.Background(), trigger, now)
			if err != nil {
				t.Fatalf("SubmitAWS() error = %v", err)
			}
			if stored.DuplicateCount != 0 || plane.createRunCalls != 1 {
				t.Fatalf("terminal status %s blocked admission: dup=%d creates=%d", status, stored.DuplicateCount, plane.createRunCalls)
			}
		})
	}
}

func TestWorkflowSubmitterOpenRunPaginationAndCapFailClosed(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 10, 31, 10, 0, 5, 0, time.UTC)
	trigger := awsfreshness.Trigger{
		EventID:     "evt-1",
		Kind:        awsfreshness.EventKindConfigChange,
		AccountID:   "123456789012",
		Region:      "us-east-1",
		ServiceKind: "ec2",
		ObservedAt:  now,
	}

	t.Run("finds_open_run_on_page_2", func(t *testing.T) {
		t.Parallel()
		plane := newFakeClaimPlane(awsCollectorInstance("aws-1", "123456789012", []string{"us-east-1"}, []string{"ec2"}))
		plane.runsByStatus[workflow.RunStatusCollectionPending] = []workflow.Run{
			{
				RunID:              "aws:aws-1:schedule:unrelated",
				TriggerKind:        workflow.TriggerKindSchedule,
				Status:             workflow.RunStatusCollectionPending,
				RequestedCollector: string(scope.CollectorAWS),
				RequestedScopeSet:  `{"collector_instance_id":"aws-1","targets":[{"scope_id":"aws:123456789012:us-west-2:s3"}]}`,
			},
			{
				RunID:              "aws:aws-1:schedule:target",
				TriggerKind:        workflow.TriggerKindSchedule,
				Status:             workflow.RunStatusCollectionPending,
				RequestedCollector: string(scope.CollectorAWS),
				RequestedScopeSet:  `{"collector_instance_id":"aws-1","targets":[{"scope_id":"aws:123456789012:us-east-1:ec2"}]}`,
			},
		}
		submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{
			OpenRunPageLimit: 1,
			MaxOpenRunPages:  3,
		})
		if err != nil {
			t.Fatalf("NewWorkflowSubmitter() error = %v", err)
		}
		stored, err := submitter.SubmitAWS(context.Background(), trigger, now)
		if err != nil {
			t.Fatalf("SubmitAWS() error = %v", err)
		}
		if stored.DuplicateCount == 0 || plane.createRunCalls != 0 {
			t.Fatalf("expected open run on page 2 to coalesce: dup=%d creates=%d", stored.DuplicateCount, plane.createRunCalls)
		}
	})

	t.Run("page_cap_exhausted_fails_closed", func(t *testing.T) {
		t.Parallel()
		plane := newFakeClaimPlane(awsCollectorInstance("aws-1", "123456789012", []string{"us-east-1"}, []string{"ec2"}))
		plane.runsByStatus[workflow.RunStatusCollectionPending] = []workflow.Run{
			{RunID: "r1", Status: workflow.RunStatusCollectionPending},
			{RunID: "r2", Status: workflow.RunStatusCollectionPending},
			{RunID: "r3", Status: workflow.RunStatusCollectionPending},
		}
		submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{
			OpenRunPageLimit: 1,
			MaxOpenRunPages:  2,
		})
		if err != nil {
			t.Fatalf("NewWorkflowSubmitter() error = %v", err)
		}
		_, err = submitter.SubmitAWS(context.Background(), trigger, now)
		if !errors.Is(err, ErrClaimPlaneUnavailable) {
			t.Fatalf("page cap error = %v, want ErrClaimPlaneUnavailable", err)
		}
		if plane.createRunCalls != 0 {
			t.Fatalf("admitted run after page cap exhaustion: createRunCalls = %d", plane.createRunCalls)
		}
	})

	t.Run("cursor_loop_fails_closed", func(t *testing.T) {
		t.Parallel()
		plane := newFakeClaimPlane(awsCollectorInstance("aws-1", "123456789012", []string{"us-east-1"}, []string{"ec2"}))
		plane.listRunsHook = func(_ workflow.RunStatus, _ int, _ string) (workflow.RunPage, error) {
			return workflow.RunPage{NextCursor: "stuck-cursor"}, nil
		}
		submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{MaxOpenRunPages: 5})
		if err != nil {
			t.Fatalf("NewWorkflowSubmitter() error = %v", err)
		}
		_, err = submitter.SubmitAWS(context.Background(), trigger, now)
		if !errors.Is(err, ErrClaimPlaneUnavailable) {
			t.Fatalf("cursor loop error = %v, want ErrClaimPlaneUnavailable", err)
		}
	})
}

func TestIntakeHTTPWorkflowClaimPlaneFailureReturns503WithMetricsSpansAndLogs(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		failPlane func(*fakeClaimPlane)
	}{
		{"list_instances_error", func(p *fakeClaimPlane) { p.listInstErr = errors.New("connection refused") }},
		{"list_runs_error", func(p *fakeClaimPlane) { p.listRunsErr = errors.New("503 upstream") }},
		{"create_run_error", func(p *fakeClaimPlane) { p.createRunErr = errors.New("timeout") }},
		{"enqueue_error", func(p *fakeClaimPlane) { p.enqueueErr = errors.New("server error") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			plane := newFakeClaimPlane(
				awsCollectorInstance("aws-1", "123456789012", []string{"us-east-1"}, []string{"lambda"}),
			)
			tc.failPlane(plane)
			buf, logger := tracedLogger(t)
			submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{Logger: logger})
			if err != nil {
				t.Fatalf("NewWorkflowSubmitter() error = %v", err)
			}
			mh := newMetricsHarness(t)
			sh := newSpanHarness()
			server := NewServer(ServerConfig{
				Token:       "core-intake-token",
				Logger:      logger,
				Instruments: mh.inst,
				Tracer:      sh.tracer,
			}, submitter.Stores(&fakeRepositoryStore{}))

			route := intakeRoutes()[2]
			rec := postIntake(t, server.Mux(), route.path, route.payload)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d (%s), want 503", rec.Code, rec.Body.String())
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if body["code"] != codeWorkflowUnavailable {
				t.Fatalf("body code = %#v, want %q", body["code"], codeWorkflowUnavailable)
			}
			if got := mh.counter(t, metricDecisions, decisionAttrs("aws_freshness", "config_change", "accepted", "none", "failed")); got != 1 {
				t.Fatalf("failed trigger decision = %d, want 1", got)
			}
			if got := mh.counter(t, metricAWSFreshnessEvents, map[string]string{"kind": "config_change", "action": "intake_failed"}); got != 1 {
				t.Fatalf("aws intake_failed = %d, want 1", got)
			}
			storeSpan := onlySpan(t, sh, spanStore)
			if storeSpan.Status().Code != codes.Error {
				t.Fatalf("store span status = %v, want Error", storeSpan.Status().Code)
			}
			handleSpan := onlySpan(t, sh, spanHandle)
			record := logRecord(t, buf, "intake workflow claim plane unavailable")
			if record["trace_id"] != handleSpan.SpanContext().TraceID().String() {
				t.Fatalf("log trace_id = %v, want %s", record["trace_id"], handleSpan.SpanContext().TraceID())
			}
		})
	}
}

func TestWorkflowSubmitterConcurrentDeliveriesAreRaceFreeAndIdempotent(t *testing.T) {
	t.Parallel()

	plane := newFakeClaimPlane(
		awsCollectorInstance("aws-1", "123456789012", []string{"us-east-1"}, []string{"ec2", "s3"}),
	)
	submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{})
	if err != nil {
		t.Fatalf("NewWorkflowSubmitter() error = %v", err)
	}
	now := time.Date(2026, 10, 31, 10, 0, 5, 0, time.UTC)

	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			service := "ec2"
			if idx%2 == 1 {
				service = "s3"
			}
			_, callErr := submitter.SubmitAWS(context.Background(), awsfreshness.Trigger{
				EventID:     fmt.Sprintf("evt-%d", idx),
				Kind:        awsfreshness.EventKindConfigChange,
				AccountID:   "123456789012",
				Region:      "us-east-1",
				ServiceKind: service,
				ObservedAt:  now,
			}, now)
			if callErr != nil {
				errs <- callErr
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for callErr := range errs {
		t.Fatalf("concurrent SubmitAWS() error = %v", callErr)
	}
	if got := len(plane.createdRuns); got != 2 {
		t.Fatalf("distinct created runs = %d, want 2 (one per target tuple)", got)
	}
	if got := len(plane.enqueued); got != 2 {
		t.Fatalf("distinct enqueued work items = %d, want 2 (one per target tuple)", got)
	}
}
