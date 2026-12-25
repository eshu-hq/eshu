// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/coordinator/gcp"
	gcpfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/gcp/freshness"
	"github.com/eshu-hq/eshu/go/internal/webhook"
	"github.com/eshu-hq/eshu/go/internal/webhook/intake"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/jackc/pgx/v5/pgconn"
)

type fakeRetiredAWSStore struct {
	mu          sync.Mutex
	queued      []awsfreshness.StoredTrigger
	reapErr     error
	claimErr    error
	markErr     error
	reapCalls   int
	claimCalls  int
	handedOff   []awsfreshness.StoredTrigger
	failed      []awsfreshness.StoredTrigger
	failedClass string
	order       []string
}

func (f *fakeRetiredAWSStore) ReapExpiredTriggerClaims(_ context.Context, _ time.Time, _ int) ([]awsfreshness.StoredTrigger, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reapCalls++
	f.order = append(f.order, "reap")
	if f.reapErr != nil {
		return nil, f.reapErr
	}
	return nil, nil
}

func (f *fakeRetiredAWSStore) ClaimQueuedTriggers(_ context.Context, _ string, _ time.Time, limit int, _ time.Duration) ([]awsfreshness.StoredTrigger, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.claimCalls++
	f.order = append(f.order, "claim")
	if f.claimErr != nil {
		return nil, f.claimErr
	}
	if len(f.queued) == 0 {
		return nil, nil
	}
	n := limit
	if n > len(f.queued) {
		n = len(f.queued)
	}
	batch := make([]awsfreshness.StoredTrigger, n)
	copy(batch, f.queued[:n])
	f.queued = f.queued[n:]
	return batch, nil
}

func (f *fakeRetiredAWSStore) MarkTriggersHandedOff(_ context.Context, triggers []awsfreshness.StoredTrigger, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.markErr != nil {
		return f.markErr
	}
	f.handedOff = append(f.handedOff, triggers...)
	return nil
}

func (f *fakeRetiredAWSStore) MarkTriggersFailed(_ context.Context, triggers []awsfreshness.StoredTrigger, _ time.Time, failureClass, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.markErr != nil {
		return f.markErr
	}
	f.failedClass = failureClass
	f.failed = append(f.failed, triggers...)
	return nil
}

type fakeRetiredGCPStore struct {
	mu          sync.Mutex
	queued      []gcpfreshness.StoredTrigger
	reapErr     error
	claimErr    error
	handedOff   []gcpfreshness.StoredTrigger
	failed      []gcpfreshness.StoredTrigger
	failedClass string
}

func (f *fakeRetiredGCPStore) ReapExpiredTriggerClaims(_ context.Context, _ time.Time, _ int) ([]gcpfreshness.StoredTrigger, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reapErr != nil {
		return nil, f.reapErr
	}
	return nil, nil
}

func (f *fakeRetiredGCPStore) ClaimQueuedTriggers(_ context.Context, _ string, _ time.Time, limit int, _ time.Duration) ([]gcpfreshness.StoredTrigger, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.claimErr != nil {
		return nil, f.claimErr
	}
	if len(f.queued) == 0 {
		return nil, nil
	}
	n := limit
	if n > len(f.queued) {
		n = len(f.queued)
	}
	batch := make([]gcpfreshness.StoredTrigger, n)
	copy(batch, f.queued[:n])
	f.queued = f.queued[n:]
	return batch, nil
}

func (f *fakeRetiredGCPStore) MarkTriggersHandedOff(_ context.Context, triggers []gcpfreshness.StoredTrigger, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handedOff = append(f.handedOff, triggers...)
	return nil
}

func (f *fakeRetiredGCPStore) MarkTriggersFailed(_ context.Context, triggers []gcpfreshness.StoredTrigger, _ time.Time, failureClass, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failedClass = failureClass
	f.failed = append(f.failed, triggers...)
	return nil
}

type fakeRetiredIncidentStore struct {
	mu          sync.Mutex
	queued      []webhook.StoredIncidentFreshnessTrigger
	reapErr     error
	claimErr    error
	handedOff   []webhook.StoredIncidentFreshnessTrigger
	failed      []webhook.StoredIncidentFreshnessTrigger
	failedClass string
}

func (f *fakeRetiredIncidentStore) ReapExpiredTriggerClaims(_ context.Context, _ time.Time, _ int) ([]webhook.StoredIncidentFreshnessTrigger, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reapErr != nil {
		return nil, f.reapErr
	}
	return nil, nil
}

func (f *fakeRetiredIncidentStore) ClaimQueuedTriggers(_ context.Context, _ string, _ time.Time, limit int, _ time.Duration) ([]webhook.StoredIncidentFreshnessTrigger, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.claimErr != nil {
		return nil, f.claimErr
	}
	if len(f.queued) == 0 {
		return nil, nil
	}
	n := limit
	if n > len(f.queued) {
		n = len(f.queued)
	}
	batch := make([]webhook.StoredIncidentFreshnessTrigger, n)
	copy(batch, f.queued[:n])
	f.queued = f.queued[n:]
	return batch, nil
}

func (f *fakeRetiredIncidentStore) MarkTriggersHandedOff(_ context.Context, triggers []webhook.StoredIncidentFreshnessTrigger, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handedOff = append(f.handedOff, triggers...)
	return nil
}

func (f *fakeRetiredIncidentStore) MarkTriggersFailed(_ context.Context, triggers []webhook.StoredIncidentFreshnessTrigger, _ time.Time, failureClass, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failedClass = failureClass
	f.failed = append(f.failed, triggers...)
	return nil
}

type fakeRetiredActionsStore struct {
	mu          sync.Mutex
	queued      []webhook.StoredActionsTrigger
	reapErr     error
	claimErr    error
	acked       []webhook.StoredActionsTrigger
	failed      []webhook.StoredActionsTrigger
	failedClass string
}

func (f *fakeRetiredActionsStore) Reap(_ context.Context, _ time.Time, _ int) (webhook.ActionsReapResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reapErr != nil {
		return webhook.ActionsReapResult{}, f.reapErr
	}
	return webhook.ActionsReapResult{}, nil
}

func (f *fakeRetiredActionsStore) Claim(_ context.Context, _ string, _ time.Time, limit int, _ time.Duration) ([]webhook.StoredActionsTrigger, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.claimErr != nil {
		return nil, f.claimErr
	}
	if len(f.queued) == 0 {
		return nil, nil
	}
	n := limit
	if n > len(f.queued) {
		n = len(f.queued)
	}
	batch := make([]webhook.StoredActionsTrigger, n)
	copy(batch, f.queued[:n])
	f.queued = f.queued[n:]
	return batch, nil
}

func (f *fakeRetiredActionsStore) Ack(_ context.Context, claim webhook.StoredActionsTrigger, _ time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acked = append(f.acked, claim)
	return true, nil
}

func (f *fakeRetiredActionsStore) Fail(_ context.Context, claim webhook.StoredActionsTrigger, _ time.Time, class string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failedClass = class
	f.failed = append(f.failed, claim)
	return true, nil
}

type stubDrainSubmitter struct {
	awsFn      func(context.Context, awsfreshness.Trigger, time.Time) (awsfreshness.StoredTrigger, error)
	gcpFn      func(context.Context, gcpfreshness.Trigger, time.Time) (gcpfreshness.StoredTrigger, error)
	incidentFn func(context.Context, webhook.IncidentFreshnessTrigger, time.Time) (webhook.StoredIncidentFreshnessTrigger, error)
	actionsFn  func(context.Context, webhook.ActionsTrigger, time.Time) (webhook.StoredActionsTrigger, error)
}

func (s stubDrainSubmitter) SubmitAWS(ctx context.Context, trigger awsfreshness.Trigger, receivedAt time.Time) (awsfreshness.StoredTrigger, error) {
	if s.awsFn != nil {
		return s.awsFn(ctx, trigger, receivedAt)
	}
	return awsfreshness.StoredTrigger{Trigger: trigger, Status: awsfreshness.TriggerStatusHandedOff}, nil
}

func (s stubDrainSubmitter) SubmitGCP(ctx context.Context, trigger gcpfreshness.Trigger, receivedAt time.Time) (gcpfreshness.StoredTrigger, error) {
	if s.gcpFn != nil {
		return s.gcpFn(ctx, trigger, receivedAt)
	}
	return gcpfreshness.StoredTrigger{Trigger: trigger, Status: gcpfreshness.TriggerStatusHandedOff}, nil
}

func (s stubDrainSubmitter) SubmitIncident(ctx context.Context, trigger webhook.IncidentFreshnessTrigger, receivedAt time.Time) (webhook.StoredIncidentFreshnessTrigger, error) {
	if s.incidentFn != nil {
		return s.incidentFn(ctx, trigger, receivedAt)
	}
	return webhook.StoredIncidentFreshnessTrigger{IncidentFreshnessTrigger: trigger, Status: webhook.TriggerStatusHandedOff}, nil
}

func (s stubDrainSubmitter) SubmitActions(ctx context.Context, trigger webhook.ActionsTrigger, receivedAt time.Time) (webhook.StoredActionsTrigger, error) {
	if s.actionsFn != nil {
		return s.actionsFn(ctx, trigger, receivedAt)
	}
	return webhook.StoredActionsTrigger{ActionsTrigger: trigger, Status: webhook.TriggerStatusHandedOff}, nil
}

func TestRetiredTriggerDrainerForwardsAllFourTablesViaWorkflowSubmitter(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var createdRuns []string
	var enqueuedItems []string

	mux := http.NewServeMux()
	mux.HandleFunc("/workflow.v1/ListCollectorInstances", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"instances": []map[string]any{
				{
					"instance_id": "aws-1", "collector_kind": "aws", "mode": "scheduled",
					"enabled": true, "claims_enabled": true,
					"configuration": `{"target_scopes":[{"account_id":"123456789012","allowed_regions":["us-east-1"],"allowed_services":["ec2"]}]}`,
					"created_at":    now, "updated_at": now, "last_observed_at": now,
				},
				{
					"instance_id": "gcp-1", "collector_kind": "gcp", "mode": "scheduled",
					"enabled": true, "claims_enabled": true,
					"configuration": `{"live_collection_enabled":true,"scopes":[{"parent_scope_kind":"project","parent_scope_id":"p-1","asset_type_family":"compute","content_family":"resource","location_bucket":"us-central1","credential_ref":"cred-1","enabled":true}]}`,
					"created_at":    now, "updated_at": now, "last_observed_at": now,
				},
				{
					"instance_id": "pd-1", "collector_kind": "pagerduty", "mode": "scheduled",
					"enabled": true, "claims_enabled": true,
					"configuration": `{"targets":[{"provider":"pagerduty","scope_id":"pagerduty:account:example","account_id":"example","token_env":"PD_TOKEN"}]}`,
					"created_at":    now, "updated_at": now, "last_observed_at": now,
				},
				{
					"instance_id": "cicd-1", "collector_kind": "ci_cd_run", "mode": "scheduled",
					"enabled": true, "claims_enabled": true,
					"configuration": `{"targets":[{"provider":"github_actions","scope_id":"cicd:github:example/repo","repository":"example/repo","allowed_repositories":["example/repo"],"token_env":"GH_TOKEN","max_jobs":10,"max_artifacts":10,"api_base_url":"https://api.github.com"}]}`,
					"created_at":    now, "updated_at": now, "last_observed_at": now,
				},
			},
		})
	})
	mux.HandleFunc("/workflow.v1/ListRuns", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"runs": []any{}, "as_of": now})
	})
	mux.HandleFunc("/workflow.v1/CreateRun", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Run struct {
				RunID string `json:"run_id"`
			} `json:"run"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		createdRuns = append(createdRuns, req.Run.RunID)
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"run_id": req.Run.RunID})
	})
	mux.HandleFunc("/workflow.v1/EnqueueWorkItems", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Items []struct {
				WorkItemID string `json:"work_item_id"`
			} `json:"items"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		for _, item := range req.Items {
			enqueuedItems = append(enqueuedItems, item.WorkItemID)
		}
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"accepted": len(req.Items), "inserted_work_items": len(req.Items)})
	})
	claimPlane := httptest.NewServer(mux)
	t.Cleanup(claimPlane.Close)

	client := workflow.NewClaimPlaneClient(claimPlane.URL, claimPlane.Client())
	submitter, err := intake.NewWorkflowSubmitter(client, intake.WorkflowSubmitterConfig{})
	if err != nil {
		t.Fatalf("NewWorkflowSubmitter() error = %v", err)
	}

	awsStore := &fakeRetiredAWSStore{
		queued: []awsfreshness.StoredTrigger{
			{
				TriggerID: "aws-trig-1",
				Trigger: awsfreshness.Trigger{
					EventID:     "evt-aws-drain-1",
					Kind:        awsfreshness.EventKindConfigChange,
					AccountID:   "123456789012",
					Region:      "us-east-1",
					ServiceKind: "ec2",
					ObservedAt:  now,
				},
			},
			{
				TriggerID: "aws-trig-unauth",
				Trigger: awsfreshness.Trigger{
					EventID:     "evt-aws-unauth",
					Kind:        awsfreshness.EventKindConfigChange,
					AccountID:   "999999999999",
					Region:      "us-east-1",
					ServiceKind: "ec2",
					ObservedAt:  now,
				},
			},
		},
	}
	gcpStore := &fakeRetiredGCPStore{
		queued: []gcpfreshness.StoredTrigger{
			{
				TriggerID: "gcp-trig-1",
				Trigger: gcpfreshness.Trigger{
					EventID:         "evt-gcp-drain-1",
					Kind:            gcpfreshness.EventKindAssetChange,
					ParentScopeKind: gcp.ParentScopeProject,
					ParentScopeID:   "p-1",
					AssetType:       "compute.googleapis.com/Instance",
					Location:        "us-central1",
					ObservedAt:      now,
				},
			},
		},
	}
	incidentStore := &fakeRetiredIncidentStore{
		queued: []webhook.StoredIncidentFreshnessTrigger{
			{
				TriggerID: "inc-trig-1",
				IncidentFreshnessTrigger: webhook.IncidentFreshnessTrigger{
					Provider:   webhook.ProviderPagerDuty,
					EventKind:  "incident.triggered",
					EventID:    "evt-pd-drain-1",
					ScopeID:    "pagerduty:account:example",
					ObservedAt: now,
				},
			},
		},
	}
	actionsStore := &fakeRetiredActionsStore{
		queued: []webhook.StoredActionsTrigger{
			{
				ActionsTrigger: webhook.ActionsTrigger{
					DeliveryID:   "deliv-drain-1",
					EventKind:    "workflow_run",
					Action:       "completed",
					RepositoryID: "42",
					Repository:   "example/repo",
					RunID:        "123",
				},
				ClaimFencingToken: 1,
			},
			{
				ActionsTrigger: webhook.ActionsTrigger{
					DeliveryID:   "deliv-drain-unauth",
					EventKind:    "workflow_run",
					Action:       "completed",
					RepositoryID: "99",
					Repository:   "other/repo",
					RunID:        "456",
				},
				ClaimFencingToken: 2,
			},
		},
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	drainer := retiredTriggerDrainer{
		aws:       awsStore,
		gcp:       gcpStore,
		incident:  incidentStore,
		actions:   actionsStore,
		submitter: submitter,
		logger:    logger,
		now:       func() time.Time { return now },
	}
	counts, err := drainer.drain(context.Background())
	if err != nil {
		t.Fatalf("drain() error = %v", err)
	}
	if counts != (retiredDrainCounts{AWS: 2, GCP: 1, Incident: 1, Actions: 2}) {
		t.Fatalf("counts = %+v, want {AWS:2 GCP:1 Incident:1 Actions:2}", counts)
	}
	if len(awsStore.order) < 2 || awsStore.order[0] != "reap" || awsStore.order[1] != "claim" {
		t.Fatalf("aws store order = %v, want reap before claim", awsStore.order)
	}
	if len(awsStore.handedOff) != 1 || len(awsStore.failed) != 1 || awsStore.failedClass != retiredDrainUnauthorizedClass {
		t.Fatalf("aws completions: handedOff=%d failed=%d class=%q", len(awsStore.handedOff), len(awsStore.failed), awsStore.failedClass)
	}
	if len(gcpStore.handedOff) != 1 || len(incidentStore.handedOff) != 1 {
		t.Fatalf("gcp/incident handedOff = %d/%d, want 1/1", len(gcpStore.handedOff), len(incidentStore.handedOff))
	}
	if len(actionsStore.acked) != 1 || len(actionsStore.failed) != 1 || actionsStore.failedClass != retiredDrainUnauthorizedClass {
		t.Fatalf("actions completions: acked=%d failed=%d class=%q", len(actionsStore.acked), len(actionsStore.failed), actionsStore.failedClass)
	}

	mu.Lock()
	gotRuns := len(createdRuns)
	gotItems := len(enqueuedItems)
	mu.Unlock()
	if gotRuns != 4 || gotItems != 4 {
		t.Fatalf("workflow.v1 admitted runs=%d items=%d, want 4/4", gotRuns, gotItems)
	}

	logLine := logBuf.String()
	for _, want := range []string{
		`"aws_drained":2`,
		`"gcp_drained":1`,
		`"incident_drained":1`,
		`"actions_drained":2`,
	} {
		if !strings.Contains(logLine, want) {
			t.Fatalf("drain log missing %s: %s", want, logLine)
		}
	}
	for _, secret := range []string{"123456789012", "999999999999", "example/repo", "deliv-drain-1", "pagerduty:account:example"} {
		if strings.Contains(logLine, secret) {
			t.Fatalf("drain log leaked payload field %q: %s", secret, logLine)
		}
	}
}

func TestRetiredTriggerDrainerSkipsUndefinedTablesSQLState42P01(t *testing.T) {
	t.Parallel()

	undefinedErr := fmt.Errorf("query retired table: %w", &pgconn.PgError{Code: "42P01", Message: "relation does not exist"})
	calledSubmit := false
	drainer := retiredTriggerDrainer{
		aws:      &fakeRetiredAWSStore{reapErr: undefinedErr},
		gcp:      &fakeRetiredGCPStore{reapErr: undefinedErr},
		incident: &fakeRetiredIncidentStore{claimErr: undefinedErr},
		actions:  &fakeRetiredActionsStore{reapErr: undefinedErr},
		submitter: stubDrainSubmitter{
			awsFn: func(context.Context, awsfreshness.Trigger, time.Time) (awsfreshness.StoredTrigger, error) {
				calledSubmit = true
				return awsfreshness.StoredTrigger{}, nil
			},
		},
		now: func() time.Time { return time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC) },
	}
	counts, err := drainer.drain(context.Background())
	if err != nil {
		t.Fatalf("drain() on 42P01 error = %v, want nil", err)
	}
	if counts != (retiredDrainCounts{}) {
		t.Fatalf("counts = %+v, want all zeroes", counts)
	}
	if calledSubmit {
		t.Fatal("submitter called despite missing retired tables")
	}
}

func TestRetiredTriggerDrainerFailsClosedOnNon42P01DatabaseError(t *testing.T) {
	t.Parallel()

	permErr := fmt.Errorf("query retired table: %w", &pgconn.PgError{Code: "42501", Message: "permission denied"})
	drainer := retiredTriggerDrainer{
		aws:       &fakeRetiredAWSStore{reapErr: permErr},
		submitter: stubDrainSubmitter{},
		now:       func() time.Time { return time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC) },
	}
	if _, err := drainer.drain(context.Background()); err == nil {
		t.Fatal("drain() on 42501 error = nil, want fail-closed error")
	}
}

func TestRetiredTriggerDrainerFailsClosedOnClaimPlaneErrorAndMarksSubmittedRows(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	awsStore := &fakeRetiredAWSStore{
		queued: []awsfreshness.StoredTrigger{
			{TriggerID: "aws-1", Trigger: awsfreshness.Trigger{EventID: "e1", AccountID: "123456789012", Region: "us-east-1", ServiceKind: "ec2", Kind: awsfreshness.EventKindConfigChange, ObservedAt: now}},
			{TriggerID: "aws-2", Trigger: awsfreshness.Trigger{EventID: "e2", AccountID: "123456789012", Region: "us-west-2", ServiceKind: "s3", Kind: awsfreshness.EventKindConfigChange, ObservedAt: now}},
		},
	}
	calls := 0
	drainer := retiredTriggerDrainer{
		aws: awsStore,
		submitter: stubDrainSubmitter{
			awsFn: func(_ context.Context, trig awsfreshness.Trigger, _ time.Time) (awsfreshness.StoredTrigger, error) {
				calls++
				if calls == 2 {
					return awsfreshness.StoredTrigger{}, fmt.Errorf("%w: claim plane down", intake.ErrClaimPlaneUnavailable)
				}
				return awsfreshness.StoredTrigger{Trigger: trig, Status: awsfreshness.TriggerStatusHandedOff}, nil
			},
		},
		now: func() time.Time { return now },
	}
	_, err := drainer.drain(context.Background())
	if !errors.Is(err, intake.ErrClaimPlaneUnavailable) {
		t.Fatalf("drain() error = %v, want ErrClaimPlaneUnavailable", err)
	}
	if len(awsStore.handedOff) != 1 || awsStore.handedOff[0].TriggerID != "aws-1" {
		t.Fatalf("handedOff = %+v, want only already-submitted aws-1 marked handed off", awsStore.handedOff)
	}
}

func TestRetiredTriggerDrainerMultiBatchAndBatchCapFailClosed(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	makeRows := func(n int) []awsfreshness.StoredTrigger {
		out := make([]awsfreshness.StoredTrigger, n)
		for i := range out {
			out[i] = awsfreshness.StoredTrigger{
				TriggerID: fmt.Sprintf("aws-%d", i),
				Trigger: awsfreshness.Trigger{
					EventID:     fmt.Sprintf("e-%d", i),
					Kind:        awsfreshness.EventKindConfigChange,
					AccountID:   "123456789012",
					Region:      "us-east-1",
					ServiceKind: "ec2",
					ObservedAt:  now,
				},
			}
		}
		return out
	}

	t.Run("drains_across_multiple_batches", func(t *testing.T) {
		t.Parallel()
		store := &fakeRetiredAWSStore{queued: makeRows(3)}
		drainer := retiredTriggerDrainer{
			aws:        store,
			submitter:  stubDrainSubmitter{},
			now:        func() time.Time { return now },
			batchLimit: 2,
			maxBatches: 3,
		}
		counts, err := drainer.drain(context.Background())
		if err != nil {
			t.Fatalf("drain() error = %v", err)
		}
		if counts.AWS != 3 || len(store.handedOff) != 3 {
			t.Fatalf("drained=%d handedOff=%d, want 3/3", counts.AWS, len(store.handedOff))
		}
	})

	t.Run("fails_closed_when_batch_cap_exceeded", func(t *testing.T) {
		t.Parallel()
		store := &fakeRetiredAWSStore{queued: makeRows(5)}
		drainer := retiredTriggerDrainer{
			aws:        store,
			submitter:  stubDrainSubmitter{},
			now:        func() time.Time { return now },
			batchLimit: 2,
			maxBatches: 2,
		}
		if _, err := drainer.drain(context.Background()); err == nil {
			t.Fatal("drain() error = nil when rows exceed batch cap, want fail-closed error")
		}
	})
}

func TestDrainRetiredTriggerTablesFailsClosedOnClosedDatabase(t *testing.T) {
	t.Parallel()

	db, err := sql.Open("pgx", "host=127.0.0.1 port=1 user=closed dbname=closed")
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("db.Close() error = %v", err)
	}
	client := workflow.NewClaimPlaneClient("http://127.0.0.1:1", &http.Client{Timeout: time.Second})
	submitter, err := intake.NewWorkflowSubmitter(client, intake.WorkflowSubmitterConfig{})
	if err != nil {
		t.Fatalf("NewWorkflowSubmitter() error = %v", err)
	}
	if err := drainRetiredTriggerTables(context.Background(), db, submitter, nil, nil, nil); err == nil {
		t.Fatal("drainRetiredTriggerTables() on closed db = nil, want error")
	}
}
