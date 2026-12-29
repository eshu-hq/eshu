// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intake

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/runtime/freshness/aws"
	"github.com/eshu-hq/eshu/go/internal/runtime/freshness/gcp"
	gcpfreshness "github.com/eshu-hq/eshu/go/internal/runtime/freshness/gcp/freshness"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/webhook"
)

func TestWorkflowSubmitterAWSAdmitsCoalescesAndIsolatesTargets(t *testing.T) {
	t.Parallel()

	plane := newFakeClaimPlane(
		awsCollectorInstance("aws-prod", "123456789012", []string{"us-east-1", "us-west-2"}, []string{"ec2", "s3"}),
	)
	submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{CoalesceWindow: 30 * time.Second})
	if err != nil {
		t.Fatalf("NewWorkflowSubmitter() error = %v", err)
	}

	t0 := time.Date(2026, 10, 31, 10, 0, 5, 0, time.UTC)
	first := awsfreshness.Trigger{
		EventID:     "evt-1",
		Kind:        awsfreshness.EventKindConfigChange,
		AccountID:   "123456789012",
		Region:      "us-east-1",
		ServiceKind: "ec2",
		ObservedAt:  t0,
	}
	stored, err := submitter.SubmitAWS(context.Background(), first, t0)
	if err != nil {
		t.Fatalf("first AWS SubmitAWS() error = %v", err)
	}
	if stored.Status != awsfreshness.TriggerStatusHandedOff || stored.DuplicateCount != 0 {
		t.Fatalf("first AWS stored = (%s, dup=%d), want (handed_off, dup=0)", stored.Status, stored.DuplicateCount)
	}
	if len(plane.createdOrder) != 1 || len(plane.enqueuedList) != 1 {
		t.Fatalf("created runs=%d items=%d, want 1/1", len(plane.createdOrder), len(plane.enqueuedList))
	}
	run := plane.createdOrder[0]
	item := plane.enqueuedList[0]
	if run.TriggerKind != workflow.TriggerKindWebhook {
		t.Fatalf("run.TriggerKind = %q, want %q", run.TriggerKind, workflow.TriggerKindWebhook)
	}
	if item.ClaimPriority != WebhookClaimPriority {
		t.Fatalf("item.ClaimPriority = %d, want %d", item.ClaimPriority, WebhookClaimPriority)
	}
	if item.ScopeID != "aws:123456789012:us-east-1:ec2" {
		t.Fatalf("item.ScopeID = %q, want aws:123456789012:us-east-1:ec2", item.ScopeID)
	}

	replay := first
	replay.EventID = "evt-2"
	storedReplay, err := submitter.SubmitAWS(context.Background(), replay, t0.Add(10*time.Second))
	if err != nil {
		t.Fatalf("replay AWS SubmitAWS() error = %v", err)
	}
	if storedReplay.DuplicateCount == 0 {
		t.Fatalf("replay DuplicateCount = %d, want > 0", storedReplay.DuplicateCount)
	}
	if len(plane.createdRuns) != 1 || len(plane.enqueued) != 1 {
		t.Fatalf("durable rows after replay: runs=%d items=%d, want 1/1", len(plane.createdRuns), len(plane.enqueued))
	}

	other := awsfreshness.Trigger{
		EventID:     "evt-3",
		Kind:        awsfreshness.EventKindConfigChange,
		AccountID:   "123456789012",
		Region:      "us-west-2",
		ServiceKind: "s3",
		ObservedAt:  t0.Add(12 * time.Second),
	}
	storedOther, err := submitter.SubmitAWS(context.Background(), other, t0.Add(12*time.Second))
	if err != nil {
		t.Fatalf("other target AWS SubmitAWS() error = %v", err)
	}
	if storedOther.DuplicateCount != 0 {
		t.Fatalf("other target DuplicateCount = %d, want 0", storedOther.DuplicateCount)
	}
	if len(plane.createdOrder) != 2 || len(plane.enqueuedList) != 2 {
		t.Fatalf("created runs=%d items=%d, want 2/2", len(plane.createdOrder), len(plane.enqueuedList))
	}
	if plane.createdOrder[0].RunID == plane.createdOrder[1].RunID {
		t.Fatalf("distinct targets collided on RunID %q", plane.createdOrder[0].RunID)
	}

	unauth := awsfreshness.Trigger{
		EventID:     "evt-4",
		Kind:        awsfreshness.EventKindConfigChange,
		AccountID:   "999999999999",
		Region:      "us-east-1",
		ServiceKind: "ec2",
		ObservedAt:  t0,
	}
	storedUnauth, err := submitter.SubmitAWS(context.Background(), unauth, t0)
	if err != nil {
		t.Fatalf("unauthorized AWS SubmitAWS() error = %v", err)
	}
	if string(storedUnauth.Status) != string(webhook.TriggerStatusIgnored) {
		t.Fatalf("unauthorized status = %q, want ignored", storedUnauth.Status)
	}
	if len(plane.createdOrder) != 2 {
		t.Fatalf("unauthorized target created run: count = %d, want 2", len(plane.createdOrder))
	}
}

func TestWorkflowSubmitterAWSComponentFallbackPicksNarrowest(t *testing.T) {
	t.Parallel()

	plane := newFakeClaimPlane(
		awsComponentInstance("aws-comp-broad", "123456789012", "us-east-1", []string{"us-east-1"}, []string{"ec2", "s3", "guardduty"}),
		awsComponentInstance("aws-comp-narrow", "123456789012", "us-east-1", []string{"us-east-1"}, []string{"guardduty"}),
	)
	submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{})
	if err != nil {
		t.Fatalf("NewWorkflowSubmitter() error = %v", err)
	}

	now := time.Date(2026, 10, 31, 10, 0, 5, 0, time.UTC)
	_, err = submitter.SubmitAWS(context.Background(), awsfreshness.Trigger{
		EventID:     "gd-1",
		Kind:        awsfreshness.EventKindConfigChange,
		AccountID:   "123456789012",
		Region:      "us-east-1",
		ServiceKind: "guardduty",
		ObservedAt:  now,
	}, now)
	if err != nil {
		t.Fatalf("SubmitAWS() error = %v", err)
	}
	if len(plane.enqueuedList) != 1 {
		t.Fatalf("enqueued items = %d, want 1", len(plane.enqueuedList))
	}
	if got := plane.enqueuedList[0].CollectorInstanceID; got != "aws-comp-narrow" {
		t.Fatalf("selected instance = %q, want aws-comp-narrow", got)
	}
	if got := plane.createdOrder[0].TriggerKind; got != workflow.TriggerKindWebhook {
		t.Fatalf("run TriggerKind = %q, want webhook", got)
	}
}

func TestWorkflowSubmitterGCPFanOutAndPartialOpenRunGuard(t *testing.T) {
	t.Parallel()

	inst1 := gcpCollectorInstance("gcp-1",
		map[string]any{
			"parent_scope_kind": "project",
			"parent_scope_id":   "demo-proj",
			"asset_type_family": "compute",
			"content_family":    "resource",
			"location_bucket":   "us-central1",
			"credential_ref":    "cred-1",
			"enabled":           true,
		},
		map[string]any{
			"parent_scope_kind": "project",
			"parent_scope_id":   "demo-proj",
			"asset_type_family": "compute",
			"content_family":    "iam_policy",
			"location_bucket":   "us-central1",
			"credential_ref":    "cred-1",
			"enabled":           true,
		},
	)
	inst2 := gcpCollectorInstance("gcp-2",
		map[string]any{
			"parent_scope_kind": "project",
			"parent_scope_id":   "demo-proj",
			"asset_type_family": "compute",
			"content_family":    "org_policy",
			"location_bucket":   "us-central1",
			"credential_ref":    "cred-2",
			"enabled":           true,
		},
	)
	plane := newFakeClaimPlane(inst1, inst2)
	openScope := gcp.DeriveScopeID(gcp.ParentScopeProject, "demo-proj", "compute", "resource", "us-central1")
	plane.runsByStatus[workflow.RunStatusCollectionActive] = []workflow.Run{
		{
			RunID:              "gcp:gcp-1:schedule:prior",
			TriggerKind:        workflow.TriggerKindSchedule,
			Status:             workflow.RunStatusCollectionActive,
			RequestedCollector: string(scope.CollectorGCP),
			RequestedScopeSet:  fmt.Sprintf(`{"collector_instance_id":"gcp-1","targets":[{"scope_id":%q}]}`, openScope),
		},
	}

	submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{})
	if err != nil {
		t.Fatalf("NewWorkflowSubmitter() error = %v", err)
	}
	now := time.Date(2026, 10, 31, 10, 0, 5, 0, time.UTC)
	trigger := gcpfreshness.Trigger{
		EventID:         "cai-1",
		Kind:            gcpfreshness.EventKindAssetChange,
		ParentScopeKind: gcp.ParentScopeProject,
		ParentScopeID:   "demo-proj",
		AssetType:       "compute.googleapis.com/Instance",
		Location:        "us-central1",
		ObservedAt:      now,
	}
	stored, err := submitter.SubmitGCP(context.Background(), trigger, now)
	if err != nil {
		t.Fatalf("GCP SubmitGCP() error = %v", err)
	}
	if stored.Status != gcpfreshness.TriggerStatusHandedOff || stored.DuplicateCount != 0 {
		t.Fatalf("stored = (%s, dup=%d), want (handed_off, dup=0)", stored.Status, stored.DuplicateCount)
	}
	if len(plane.enqueuedList) != 2 {
		t.Fatalf("enqueued items = %d, want 2 (iam_policy on gcp-1 + org_policy on gcp-2)", len(plane.enqueuedList))
	}
	wantScopes := map[string]bool{
		gcp.DeriveScopeID(gcp.ParentScopeProject, "demo-proj", "compute", "iam_policy", "us-central1"): false,
		gcp.DeriveScopeID(gcp.ParentScopeProject, "demo-proj", "compute", "org_policy", "us-central1"): false,
	}
	for _, item := range plane.enqueuedList {
		if _, ok := wantScopes[item.ScopeID]; !ok {
			t.Fatalf("unexpected enqueued scope %q", item.ScopeID)
		}
		wantScopes[item.ScopeID] = true
		if item.ClaimPriority != WebhookClaimPriority {
			t.Fatalf("item.ClaimPriority = %d, want %d", item.ClaimPriority, WebhookClaimPriority)
		}
	}
	for s, seen := range wantScopes {
		if !seen {
			t.Fatalf("expected scope %q to be enqueued", s)
		}
	}
	for _, run := range plane.createdOrder {
		if run.TriggerKind != workflow.TriggerKindWebhook {
			t.Fatalf("run %q TriggerKind = %q, want webhook", run.RunID, run.TriggerKind)
		}
	}

	stored2, err := submitter.SubmitGCP(context.Background(), trigger, now.Add(5*time.Second))
	if err != nil {
		t.Fatalf("second GCP SubmitGCP() error = %v", err)
	}
	if stored2.DuplicateCount == 0 {
		t.Fatalf("second GCP delivery DuplicateCount = %d, want > 0 (coalesced)", stored2.DuplicateCount)
	}
}

func TestWorkflowSubmitterIncidentPagerDutyAndJira(t *testing.T) {
	t.Parallel()

	plane := newFakeClaimPlane(
		pagerDutyCollectorInstance("pd-1", "pagerduty:account:acme", "acme"),
		jiraCollectorInstance("jira-1", "jira:site:acme", "acme-site"),
	)
	submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{})
	if err != nil {
		t.Fatalf("NewWorkflowSubmitter() error = %v", err)
	}
	now := time.Date(2026, 10, 31, 10, 0, 5, 0, time.UTC)

	pdStored, err := submitter.SubmitIncident(context.Background(), webhook.IncidentFreshnessTrigger{
		Provider:   webhook.ProviderPagerDuty,
		EventKind:  "incident.triggered",
		EventID:    "pd-evt-1",
		ScopeID:    "pagerduty:account:acme",
		ObservedAt: now,
	}, now)
	if err != nil {
		t.Fatalf("PagerDuty SubmitIncident() error = %v", err)
	}
	if pdStored.Status != webhook.TriggerStatusHandedOff || pdStored.DuplicateCount != 0 {
		t.Fatalf("PD stored = (%s, dup=%d), want (handed_off, 0)", pdStored.Status, pdStored.DuplicateCount)
	}

	jiraStored, err := submitter.SubmitIncident(context.Background(), webhook.IncidentFreshnessTrigger{
		Provider:   webhook.ProviderJira,
		EventKind:  "jira:issue_updated",
		EventID:    "jira-evt-1",
		ScopeID:    "jira:site:acme",
		ObservedAt: now,
	}, now)
	if err != nil {
		t.Fatalf("Jira SubmitIncident() error = %v", err)
	}
	if jiraStored.Status != webhook.TriggerStatusHandedOff || jiraStored.DuplicateCount != 0 {
		t.Fatalf("Jira stored = (%s, dup=%d), want (handed_off, 0)", jiraStored.Status, jiraStored.DuplicateCount)
	}

	if len(plane.enqueuedList) != 2 {
		t.Fatalf("enqueued items = %d, want 2", len(plane.enqueuedList))
	}
	for _, run := range plane.createdOrder {
		if run.TriggerKind != workflow.TriggerKindWebhook {
			t.Fatalf("run %q TriggerKind = %q, want webhook", run.RunID, run.TriggerKind)
		}
	}

	pdReplay, err := submitter.SubmitIncident(context.Background(), webhook.IncidentFreshnessTrigger{
		Provider:   webhook.ProviderPagerDuty,
		EventKind:  "incident.acknowledged",
		EventID:    "pd-evt-2",
		ScopeID:    "pagerduty:account:acme",
		ObservedAt: now.Add(2 * time.Second),
	}, now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("PagerDuty replay error = %v", err)
	}
	if pdReplay.DuplicateCount == 0 {
		t.Fatalf("PagerDuty replay DuplicateCount = %d, want > 0", pdReplay.DuplicateCount)
	}
}

func TestWorkflowSubmitterIncidentComponentFallback(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 10, 31, 10, 0, 5, 0, time.UTC)
	cfg, _ := json.Marshal(map[string]any{
		"schema_version":    "eshu.component.instance.v1",
		"component_id":      "eshu-hq/collector-pagerduty",
		"component_version": "0.1.0",
		"publisher":         "eshu-hq",
		"manifest_digest":   "sha256:2222222222222222222222222222222222222222222222222222222222222222",
		"config_handle":     "cfg-pd-comp",
		"host": map[string]any{
			"source_system": "pagerduty",
			"scope": map[string]any{
				"id":   "pagerduty:account:comp-acme",
				"kind": "incident_account",
			},
		},
		"runtime": map[string]any{
			"sdk_protocol": "collector-sdk/v1alpha3",
			"adapter":      "oci",
		},
	})
	plane := newFakeClaimPlane(workflow.CollectorInstance{
		InstanceID:     "pd-comp-1",
		CollectorKind:  scope.CollectorPagerDuty,
		Mode:           workflow.CollectorModeScheduled,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  string(cfg),
		LastObservedAt: now,
		CreatedAt:      now,
		UpdatedAt:      now,
	})
	submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{})
	if err != nil {
		t.Fatalf("NewWorkflowSubmitter() error = %v", err)
	}
	stored, err := submitter.SubmitIncident(context.Background(), webhook.IncidentFreshnessTrigger{
		Provider:   webhook.ProviderPagerDuty,
		EventKind:  "incident.triggered",
		EventID:    "pd-comp-evt-1",
		ScopeID:    "pagerduty:account:comp-acme",
		ObservedAt: now,
	}, now)
	if err != nil {
		t.Fatalf("SubmitIncident(component) error = %v", err)
	}
	if stored.Status != webhook.TriggerStatusHandedOff || len(plane.enqueuedList) != 1 {
		t.Fatalf("component incident = (%s, items=%d), want (handed_off, 1)", stored.Status, len(plane.enqueuedList))
	}
	if got := plane.enqueuedList[0].CollectorInstanceID; got != "pd-comp-1" {
		t.Fatalf("instance = %q, want pd-comp-1", got)
	}
	if got := plane.createdOrder[0].TriggerKind; got != workflow.TriggerKindWebhook {
		t.Fatalf("TriggerKind = %q, want webhook", got)
	}
}

func TestWorkflowSubmitterActionsSelectsOnlyGitHubTargets(t *testing.T) {
	t.Parallel()

	plane := newFakeClaimPlane(
		cicdCollectorInstance("cicd-1",
			map[string]any{
				"provider":             "github_actions",
				"scope_id":             "cicd:github:octo/repo",
				"repository":           "octo/repo",
				"allowed_repositories": []string{"octo/repo"},
				"token_env":            "GH_TOKEN",
				"max_jobs":             20,
				"max_artifacts":        20,
				"api_base_url":         "https://api.github.com",
			},
			map[string]any{
				"provider":             "gitlab_ci",
				"scope_id":             "cicd:gitlab:octo/repo",
				"repository":           "octo/repo",
				"allowed_repositories": []string{"octo/repo"},
				"token_env":            "GL_TOKEN",
				"max_jobs":             20,
				"api_base_url":         "https://gitlab.example.com",
			},
		),
	)
	submitter, err := NewWorkflowSubmitter(plane, WorkflowSubmitterConfig{})
	if err != nil {
		t.Fatalf("NewWorkflowSubmitter() error = %v", err)
	}
	now := time.Date(2026, 10, 31, 10, 0, 5, 0, time.UTC)

	stored, err := submitter.SubmitActions(context.Background(), webhook.ActionsTrigger{
		DeliveryID:   "gh-deliv-1",
		EventKind:    "workflow_run",
		Action:       "completed",
		RepositoryID: "42",
		Repository:   "octo/repo",
		RunID:        "9001",
	}, now)
	if err != nil {
		t.Fatalf("Actions SubmitActions() error = %v", err)
	}
	if stored.Status != webhook.TriggerStatusHandedOff {
		t.Fatalf("Actions status = %q, want handed_off", stored.Status)
	}
	if len(plane.enqueuedList) != 1 {
		t.Fatalf("enqueued items = %d, want 1 (github_actions only)", len(plane.enqueuedList))
	}
	if got := plane.enqueuedList[0].ScopeID; got != "cicd:github:octo/repo" {
		t.Fatalf("enqueued scope = %q, want cicd:github:octo/repo", got)
	}
	if got := plane.createdOrder[0].TriggerKind; got != workflow.TriggerKindWebhook {
		t.Fatalf("run TriggerKind = %q, want webhook", got)
	}

	storedReplay, err := submitter.SubmitActions(context.Background(), webhook.ActionsTrigger{
		DeliveryID:   "gh-deliv-2",
		EventKind:    "workflow_job",
		Action:       "completed",
		RepositoryID: "42",
		Repository:   "octo/repo",
		RunID:        "9001",
		JobID:        "77",
	}, now.Add(3*time.Second))
	if err != nil {
		t.Fatalf("Actions replay error = %v", err)
	}
	if storedReplay.Status != webhook.TriggerStatusHandedOff || len(plane.createdRuns) != 1 || len(plane.enqueued) != 1 {
		t.Fatalf("Actions replay = (%s, runs=%d, items=%d), want (handed_off, 1, 1)",
			storedReplay.Status, len(plane.createdRuns), len(plane.enqueued))
	}

	createsBeforeUnauth := plane.createRunCalls
	storedUnauth, err := submitter.SubmitActions(context.Background(), webhook.ActionsTrigger{
		DeliveryID:   "gh-deliv-3",
		EventKind:    "workflow_run",
		Action:       "completed",
		RepositoryID: "99",
		Repository:   "other/repo",
		RunID:        "9002",
	}, now)
	if err != nil {
		t.Fatalf("Actions unauthorized error = %v", err)
	}
	if storedUnauth.Status != webhook.TriggerStatusIgnored || plane.createRunCalls != createsBeforeUnauth {
		t.Fatalf("Actions unauthorized = (%s, creates=%d), want (ignored, %d)",
			storedUnauth.Status, plane.createRunCalls, createsBeforeUnauth)
	}
}
