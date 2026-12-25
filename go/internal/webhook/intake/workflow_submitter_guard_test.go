// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/coordinator/gcp"
	gcpfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/gcp/freshness"
	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/webhook"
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

func TestWorkflowSubmitterPartialAdmissionRedeliveryLandsWorkItem(t *testing.T) {
	t.Parallel()

	plane := newFakeClaimPlane(
		awsCollectorInstance("aws-1", "123456789012", []string{"us-east-1"}, []string{"ec2"}),
	)
	plane.enqueueErr = errors.New("transient enqueue timeout")

	submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{CoalesceWindow: 30 * time.Second})
	if err != nil {
		t.Fatalf("NewWorkflowSubmitter() error = %v", err)
	}
	server := NewServer(ServerConfig{Token: "core-intake-token"}, submitter.Stores(&fakeRepositoryStore{}))

	payload := map[string]any{
		"api_version":   "v1",
		"event_id":      "evt-1",
		"kind":          "config_change",
		"account_id":    "123456789012",
		"region":        "us-east-1",
		"service_kind":  "ec2",
		"resource_type": "AWS::EC2::Instance",
		"resource_id":   "i-1",
		"observed_at":   "2026-10-31T10:00:05Z",
	}
	rec := postIntake(t, server.Mux(), "/api/v1/webhook/intake/aws", payload)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("first delivery status = %d (%s), want 503", rec.Code, rec.Body.String())
	}
	if len(plane.createdOrder) != 1 || len(plane.enqueuedList) != 0 {
		t.Fatalf("after failed enqueue: runs=%d items=%d, want 1/0", len(plane.createdOrder), len(plane.enqueuedList))
	}

	plane.enqueueErr = nil
	recRetry := postIntake(t, server.Mux(), "/api/v1/webhook/intake/aws", payload)
	if recRetry.Code != http.StatusAccepted {
		t.Fatalf("redelivery status = %d (%s), want 202", recRetry.Code, recRetry.Body.String())
	}
	if len(plane.createdOrder) != 1 || len(plane.enqueuedList) != 1 {
		t.Fatalf("after redelivery: runs=%d items=%d, want 1/1 (work item must not be lost)", len(plane.createdOrder), len(plane.enqueuedList))
	}
}

func TestWorkflowSubmitterGCPPartialFanOutRedeliveryCompletesSecondWithoutDuplicatingFirst(t *testing.T) {
	t.Parallel()

	inst1 := gcpCollectorInstance("gcp-1", map[string]any{
		"parent_scope_kind": "project",
		"parent_scope_id":   "demo-proj",
		"asset_type_family": "compute",
		"content_family":    "resource",
		"location_bucket":   "us-central1",
		"credential_ref":    "cred-1",
		"enabled":           true,
	})
	inst2 := gcpCollectorInstance("gcp-2", map[string]any{
		"parent_scope_kind": "project",
		"parent_scope_id":   "demo-proj",
		"asset_type_family": "compute",
		"content_family":    "iam_policy",
		"location_bucket":   "us-central1",
		"credential_ref":    "cred-2",
		"enabled":           true,
	})
	plane := newFakeClaimPlane(inst1, inst2)
	failSecond := true
	plane.enqueueHook = func(items []workflow.WorkItem) error {
		if failSecond && len(items) > 0 && items[0].CollectorInstanceID == "gcp-2" {
			return errors.New("gcp-2 enqueue transient failure")
		}
		return nil
	}

	submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{CoalesceWindow: 30 * time.Second})
	if err != nil {
		t.Fatalf("NewWorkflowSubmitter() error = %v", err)
	}
	now := time.Date(2026, 10, 31, 10, 0, 5, 0, time.UTC)
	trigger := gcpfreshness.Trigger{
		EventID:         "cai-partial-1",
		Kind:            gcpfreshness.EventKindAssetChange,
		ParentScopeKind: gcp.ParentScopeProject,
		ParentScopeID:   "demo-proj",
		AssetType:       "compute.googleapis.com/Instance",
		Location:        "us-central1",
		ObservedAt:      now,
	}

	if _, err := submitter.SubmitGCP(context.Background(), trigger, now); !errors.Is(err, ErrClaimPlaneUnavailable) {
		t.Fatalf("first SubmitGCP() error = %v, want ErrClaimPlaneUnavailable", err)
	}
	if len(plane.createdRuns) != 2 || len(plane.enqueued) != 1 {
		t.Fatalf("after partial failure: runs=%d items=%d, want 2/1", len(plane.createdRuns), len(plane.enqueued))
	}

	failSecond = false
	if _, err := submitter.SubmitGCP(context.Background(), trigger, now.Add(5*time.Second)); err != nil {
		t.Fatalf("replay SubmitGCP() error = %v", err)
	}
	if len(plane.createdRuns) != 2 || len(plane.enqueued) != 2 || len(plane.enqueuedList) != 2 {
		t.Fatalf("after replay: runs=%d uniqueItems=%d listItems=%d, want 2/2/2",
			len(plane.createdRuns), len(plane.enqueued), len(plane.enqueuedList))
	}
}

func TestWorkflowSubmitterOpenRunGuardMatchesScheduledArrayAndPostgresJSONB(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 10, 31, 10, 0, 5, 0, time.UTC)
	trigger := awsfreshness.Trigger{
		EventID:     "evt-sched-1",
		Kind:        awsfreshness.EventKindConfigChange,
		AccountID:   "123456789012",
		Region:      "us-east-1",
		ServiceKind: "ec2",
		ObservedAt:  now,
	}

	t.Run("eshu_workflow_coordinator_array_shape", func(t *testing.T) {
		t.Parallel()
		plane := newFakeClaimPlane(
			awsCollectorInstance("aws-prod-1", "123456789012", []string{"us-east-1"}, []string{"ec2"}),
		)
		plane.runsByStatus[workflow.RunStatusCollectionActive] = []workflow.Run{
			{
				RunID:              "sched-aws-aws-prod-1-1793440800",
				TriggerKind:        workflow.TriggerKindSchedule,
				Status:             workflow.RunStatusCollectionActive,
				RequestedCollector: "aws-prod-1",
				RequestedScopeSet:  `["aws:123456789012:us-east-1:ec2", "aws:123456789012:us-east-1:s3"]`,
				CreatedAt:          now,
				UpdatedAt:          now,
			},
		}
		submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{})
		if err != nil {
			t.Fatalf("NewWorkflowSubmitter() error = %v", err)
		}
		stored, err := submitter.SubmitAWS(context.Background(), trigger, now)
		if err != nil {
			t.Fatalf("SubmitAWS() error = %v", err)
		}
		if stored.DuplicateCount == 0 || plane.createRunCalls != 0 || plane.enqueueCalls != 0 {
			t.Fatalf("scheduled array open run did not coalesce: dup=%d creates=%d enqueues=%d",
				stored.DuplicateCount, plane.createRunCalls, plane.enqueueCalls)
		}
	})

	t.Run("postgres_jsonb_reordered_object_shape", func(t *testing.T) {
		t.Parallel()
		plane := newFakeClaimPlane(
			awsCollectorInstance("aws-prod-1", "123456789012", []string{"us-east-1"}, []string{"ec2"}),
		)
		plane.runsByStatus[workflow.RunStatusCollectionPending] = []workflow.Run{
			{
				RunID:              "aws:aws-prod-1:schedule:pg-jsonb",
				TriggerKind:        workflow.TriggerKindSchedule,
				Status:             workflow.RunStatusCollectionPending,
				RequestedCollector: string(scope.CollectorAWS),
				RequestedScopeSet:  `{"targets": [{"scope_id": "aws:123456789012:us-east-1:ec2"}], "collector_instance_id": "aws-prod-1"}`,
				CreatedAt:          now,
				UpdatedAt:          now,
			},
		}
		submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{})
		if err != nil {
			t.Fatalf("NewWorkflowSubmitter() error = %v", err)
		}
		stored, err := submitter.SubmitAWS(context.Background(), trigger, now)
		if err != nil {
			t.Fatalf("SubmitAWS() error = %v", err)
		}
		if stored.DuplicateCount == 0 || plane.createRunCalls != 0 {
			t.Fatalf("postgres jsonb open run did not coalesce: dup=%d creates=%d", stored.DuplicateCount, plane.createRunCalls)
		}
	})

	t.Run("unrecognized_scope_set_logs_warning_without_payload", func(t *testing.T) {
		t.Parallel()
		plane := newFakeClaimPlane(
			awsCollectorInstance("aws-prod-1", "123456789012", []string{"us-east-1"}, []string{"ec2"}),
		)
		plane.runsByStatus[workflow.RunStatusCollectionActive] = []workflow.Run{
			{
				RunID:              "sched-unknown-run",
				TriggerKind:        workflow.TriggerKindSchedule,
				Status:             workflow.RunStatusCollectionActive,
				RequestedCollector: "aws-prod-1",
				RequestedScopeSet:  `{"secret_field":"do-not-log-this"}`,
				CreatedAt:          now,
				UpdatedAt:          now,
			},
		}
		buf, logger := tracedLogger(t)
		submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{Logger: logger})
		if err != nil {
			t.Fatalf("NewWorkflowSubmitter() error = %v", err)
		}
		open, err := submitter.loadOpenRuns(context.Background(), indexInstanceKinds(plane.instances))
		if err != nil {
			t.Fatalf("loadOpenRuns() error = %v", err)
		}
		if open.unrecognizedRuns != 1 {
			t.Fatalf("open.unrecognizedRuns = %d, want 1", open.unrecognizedRuns)
		}
		record := logRecord(t, buf, "webhook open-run guard encountered unrecognized requested_scope_set")
		if record["run_id"] != "sched-unknown-run" {
			t.Fatalf("warning run_id = %v, want sched-unknown-run", record["run_id"])
		}
		if strings.Contains(buf.String(), "do-not-log-this") {
			t.Fatalf("warning log leaked raw requested_scope_set payload: %s", buf.String())
		}
	})

	t.Run("sched_run_id_fallback_without_instance_map", func(t *testing.T) {
		t.Parallel()
		idx := newOpenRunIndex()
		indexOpenRun(context.Background(), idx, workflow.Run{
			RunID:              "sched-ci_cd_run-cicd-prod-1-1793440800",
			TriggerKind:        workflow.TriggerKindSchedule,
			Status:             workflow.RunStatusCollectionActive,
			RequestedCollector: "cicd-prod-1",
			RequestedScopeSet:  `["cicd:github:octo/repo"]`,
			CreatedAt:          now,
			UpdatedAt:          now,
		}, nil, nil)
		if idx.unrecognizedRuns != 0 {
			t.Fatalf("unrecognizedRuns = %d, want 0", idx.unrecognizedRuns)
		}
		if !idx.hasOtherRunCoveringScope(scope.CollectorCICDRun, "cicd-prod-1", "cicd:github:octo/repo", "ci_cd_run:cicd-prod-1:webhook:new") {
			t.Fatal("expected sched- run ID fallback to index scope for cicd-prod-1")
		}
	})
}

func TestWorkflowSubmitterAWSComponentBurstBoundCoalescesAcrossTargets(t *testing.T) {
	t.Parallel()

	plane := newFakeClaimPlane(
		awsComponentInstance("aws-comp-1", "123456789012", "us-east-1", []string{"us-east-1", "us-west-2"}, []string{"ec2", "s3"}),
	)
	submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{
		CoalesceWindow:          30 * time.Second,
		AWSComponentMinInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("NewWorkflowSubmitter() error = %v", err)
	}
	phase := schedule.InstancePhaseOffset("aws-comp-1", time.Hour, 30*time.Second)
	t0 := time.Date(2026, 10, 31, 10, 0, 0, 0, time.UTC).Add(phase).Add(5 * time.Minute)

	first := awsfreshness.Trigger{
		EventID:     "evt-ec2",
		Kind:        awsfreshness.EventKindConfigChange,
		AccountID:   "123456789012",
		Region:      "us-east-1",
		ServiceKind: "ec2",
		ObservedAt:  t0,
	}
	if _, err := submitter.SubmitAWS(context.Background(), first, t0); err != nil {
		t.Fatalf("first component SubmitAWS() error = %v", err)
	}
	if len(plane.createdOrder) != 1 || len(plane.enqueuedList) != 1 {
		t.Fatalf("after first event: runs=%d items=%d, want 1/1", len(plane.createdOrder), len(plane.enqueuedList))
	}
	firstRunID := plane.createdOrder[0].RunID
	firstItemID := plane.enqueuedList[0].WorkItemID

	// Even after the first scan completes and 2 minutes pass (beyond the 30s
	// coalesce window), a different target on the same component activation in
	// the same 1h burst-bound bucket must converge onto the same RunID/WorkItemID.
	plane.markRunStatus(firstRunID, workflow.RunStatusComplete)
	second := awsfreshness.Trigger{
		EventID:     "evt-s3",
		Kind:        awsfreshness.EventKindConfigChange,
		AccountID:   "123456789012",
		Region:      "us-west-2",
		ServiceKind: "s3",
		ObservedAt:  t0.Add(2 * time.Minute),
	}
	if _, err := submitter.SubmitAWS(context.Background(), second, t0.Add(2*time.Minute)); err != nil {
		t.Fatalf("second component SubmitAWS() error = %v", err)
	}
	if len(plane.createdRuns) != 1 || len(plane.enqueued) != 1 {
		t.Fatalf("burst bound broken across targets in same 1h bucket: runs=%d items=%d, want 1/1",
			len(plane.createdRuns), len(plane.enqueued))
	}
	if plane.createdRuns[firstRunID].Status != workflow.RunStatusComplete {
		t.Fatalf("completed run status was overwritten to %q", plane.createdRuns[firstRunID].Status)
	}
	if plane.enqueuedList[0].WorkItemID != firstItemID {
		t.Fatalf("work item id changed from %q to %q", firstItemID, plane.enqueuedList[0].WorkItemID)
	}

	// Next 1h bucket admits a new run and work item.
	third := second
	third.EventID = "evt-next-hour"
	third.ObservedAt = t0.Add(time.Hour)
	if _, err := submitter.SubmitAWS(context.Background(), third, t0.Add(time.Hour)); err != nil {
		t.Fatalf("next-bucket component SubmitAWS() error = %v", err)
	}
	if len(plane.createdRuns) != 2 || len(plane.enqueued) != 2 {
		t.Fatalf("next bucket did not admit new run: runs=%d items=%d, want 2/2",
			len(plane.createdRuns), len(plane.enqueued))
	}
}

func TestWorkflowSubmitterActionsMalformedConfigFailsClosed503(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 10, 31, 10, 0, 5, 0, time.UTC)
	broken := workflow.CollectorInstance{
		InstanceID:     "cicd-broken",
		CollectorKind:  scope.CollectorCICDRun,
		Mode:           workflow.CollectorModeScheduled,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  `{"targets":[{"provider":"github_actions","scope_id":""}]}`,
		LastObservedAt: now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	plane := newFakeClaimPlane(broken)
	submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{})
	if err != nil {
		t.Fatalf("NewWorkflowSubmitter() error = %v", err)
	}

	_, err = submitter.SubmitActions(context.Background(), webhook.ActionsTrigger{
		DeliveryID:   "deliv-broken-1",
		EventKind:    "workflow_run",
		Action:       "completed",
		RepositoryID: "42",
		Repository:   "octo/repo",
		RunID:        "9001",
	}, now)
	if !errors.Is(err, ErrClaimPlaneUnavailable) {
		t.Fatalf("SubmitActions(malformed config) error = %v, want ErrClaimPlaneUnavailable", err)
	}

	server := NewServer(ServerConfig{Token: "core-intake-token"}, submitter.Stores(&fakeRepositoryStore{}))
	payload := map[string]any{
		"api_version":   "v1",
		"provider":      "github",
		"delivery_id":   "deliv-broken-2",
		"event_kind":    "workflow_run",
		"action":        "completed",
		"repository_id": "42",
		"repository":    "octo/repo",
		"run_id":        "9001",
	}
	rec := postIntake(t, server.Mux(), "/api/v1/webhook/intake/actions", payload)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("HTTP status for malformed ci_cd_run config = %d (%s), want 503", rec.Code, rec.Body.String())
	}
}

func TestWorkflowSubmitterPriorityAndListRunsDefaultLimit(t *testing.T) {
	t.Parallel()

	if WebhookClaimPriority >= 0 {
		t.Fatalf("WebhookClaimPriority = %d, want < 0 so webhook work strictly preempts scheduled work (0) under claim_priority ASC", WebhookClaimPriority)
	}

	plane := newFakeClaimPlane(
		awsCollectorInstance("aws-1", "123456789012", []string{"us-east-1"}, []string{"ec2"}),
	)
	submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{})
	if err != nil {
		t.Fatalf("NewWorkflowSubmitter() error = %v", err)
	}
	now := time.Date(2026, 10, 31, 10, 0, 5, 0, time.UTC)
	if _, err := submitter.SubmitAWS(context.Background(), awsfreshness.Trigger{
		EventID:     "evt-limit",
		Kind:        awsfreshness.EventKindConfigChange,
		AccountID:   "123456789012",
		Region:      "us-east-1",
		ServiceKind: "ec2",
		ObservedAt:  now,
	}, now); err != nil {
		t.Fatalf("SubmitAWS() error = %v", err)
	}
	if plane.lastListRunsLimit != 1000 {
		t.Fatalf("default ListRuns limit = %d, want 1000", plane.lastListRunsLimit)
	}

	for _, bad := range []time.Duration{30 * time.Second, 25 * time.Hour, -time.Minute} {
		if _, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{AWSComponentMinInterval: bad}); err == nil {
			t.Fatalf("NewWorkflowSubmitter(AWSComponentMinInterval=%s) error = nil, want range error", bad)
		}
	}
	if _, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{OpenRunPageLimit: 1001}); err == nil {
		t.Fatal("NewWorkflowSubmitter(OpenRunPageLimit=1001) error = nil, want server-max error")
	}
}
