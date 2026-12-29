// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
	derivedplanner "github.com/eshu-hq/eshu/go/internal/workflow/planner"
)

type fakeGitReadiness struct {
	ready bool
	err   error
	calls int
}

func (f *fakeGitReadiness) GitGenerationCommitted(_ context.Context, _ string) (bool, error) {
	f.calls++
	return f.ready, f.err
}

type fakeBackendFacts struct {
	candidates []coretfstate.DiscoveryCandidate
	err        error
}

func (f *fakeBackendFacts) TerraformStateCandidates(
	_ context.Context,
	_ coretfstate.DiscoveryQuery,
) ([]coretfstate.DiscoveryCandidate, error) {
	return f.candidates, f.err
}

func tfstateInstance(cfg string) workflow.CollectorInstance {
	ts := time.Date(2026, time.December, 25, 11, 0, 0, 0, time.UTC)
	return workflow.CollectorInstance{
		InstanceID:     "tfstate-1",
		CollectorKind:  scope.CollectorTerraformState,
		Mode:           workflow.CollectorModeContinuous,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  cfg,
		LastObservedAt: ts,
		CreatedAt:      ts,
		UpdatedAt:      ts,
	}
}

const sampleDiscoveryCfg = `{
  "target_scopes": [{
    "target_scope_id": "aws-e2e",
    "provider": "aws",
    "deployment_mode": "account_local",
    "credential_mode": "local_workload_identity",
    "allowed_regions": ["us-east-1"],
    "allowed_backends": ["s3"],
    "redaction_policy_ref": "remote-e2e"
  }],
  "discovery": {
    "graph": true,
    "seeds": [{
      "kind": "s3",
      "target_scope_id": "aws-e2e",
      "bucket": "acme-tfstate",
      "key": "prod/terraform.tfstate",
      "region": "us-east-1"
    }],
    "backend_filters": [{
      "target_scope_id": "aws-e2e",
      "backend_kind": "s3",
      "bucket": "acme-tfstate",
      "key": "prod/terraform.tfstate",
      "region": "us-east-1"
    }]
  }
}`

func TestPlannerSkipsComponentActivationsAndStaticTargetsOnly(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	activationCfg := `{"schema_version":"eshu.component.instance.v1","component_id":"dev.eshu.collector.terraform-state","component_version":"0.1.0","manifest_digest":"sha256:abc","config_handle":"cfg-1","runtime":{"sdk_protocol":"` + component.CollectorSDKProtocolV1Alpha3 + `","adapter":"process"}}`
	staticCfg := `{"targets":[{"scope_id":"state_snapshot:s3:abc"}]}`

	for name, cfg := range map[string]string{
		"component activation": activationCfg,
		"static targets only":  staticCfg,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &Planner{
				GitReadiness: &fakeGitReadiness{ready: true},
				BackendFacts: &fakeBackendFacts{},
			}
			plans, err := p.Plan(t.Context(), derivedplanner.PlanInput{
				Instance:          tfstateInstance(cfg),
				ObservedAt:        now,
				ReconcileInterval: 30 * time.Second,
			})
			if err != nil {
				t.Fatalf("Plan(%s) error = %v", name, err)
			}
			if len(plans) != 0 {
				t.Fatalf("Plan(%s) returned %d plans, want 0", name, len(plans))
			}
		})
	}
}

func TestPlannerResolvesSeedAndHonorsGitReadinessWait(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	var logBuf bytes.Buffer
	p := &Planner{
		GitReadiness: &fakeGitReadiness{ready: true},
		BackendFacts: &fakeBackendFacts{},
		Logger:       slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})),
	}
	plans, err := p.Plan(t.Context(), derivedplanner.PlanInput{
		Instance:          tfstateInstance(sampleDiscoveryCfg),
		ObservedAt:        now,
		ReconcileInterval: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	if len(plans) != 1 || len(plans[0].Items) != 1 {
		t.Fatalf("plans = %+v, want 1 plan with 1 candidate item", plans)
	}
	if !strings.Contains(plans[0].Run.RequestedScopeSet, `"candidates"`) {
		t.Fatalf("RequestedScopeSet = %s, want candidates array", plans[0].Run.RequestedScopeSet)
	}
	if err := plans[0].OnAdmitted(t.Context(), derivedplanner.AdmissionOutcome{InsertedWorkItems: 1}); err != nil {
		t.Fatalf("OnAdmitted() error = %v", err)
	}
	if !strings.Contains(logBuf.String(), "enqueued_work_items=1") {
		t.Fatalf("expected admission log, got %q", logBuf.String())
	}

	// Graph candidate with uncommitted Git generation waits cleanly on GitReadiness.
	graphOnlyCfg := `{
		"target_scopes": [{
			"target_scope_id": "aws-e2e",
			"provider": "aws",
			"deployment_mode": "account_local",
			"credential_mode": "local_workload_identity",
			"allowed_regions": ["us-east-1"],
			"allowed_backends": ["s3"],
			"redaction_policy_ref": "remote-e2e"
		}],
		"discovery": {
			"graph": true,
			"local_repos": ["repository:r_1234"]
		}
	}`
	var waitLog bytes.Buffer
	readiness := &fakeGitReadiness{ready: false}
	pWait := &Planner{
		GitReadiness: readiness,
		BackendFacts: &fakeBackendFacts{
			candidates: []coretfstate.DiscoveryCandidate{{
				RepoID:        "repository:r_1234",
				TargetScopeID: "aws-e2e",
				Source:        coretfstate.DiscoveryCandidateSourceGraph,
				State: coretfstate.StateKey{
					BackendKind: coretfstate.BackendS3,
					Locator:     "s3://acme-tfstate/prod/terraform.tfstate?region=us-east-1",
				},
			}},
		},
		Logger: slog.New(slog.NewTextHandler(&waitLog, &slog.HandlerOptions{Level: slog.LevelInfo})),
	}
	waitPlans, err := pWait.Plan(t.Context(), derivedplanner.PlanInput{
		Instance:          tfstateInstance(graphOnlyCfg),
		ObservedAt:        now,
		ReconcileInterval: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("Plan(git wait) error = %v", err)
	}
	if len(waitPlans) != 0 || readiness.calls == 0 {
		t.Fatalf("git wait plans=%d readinessCalls=%d, want 0 and >0", len(waitPlans), readiness.calls)
	}
	if !strings.Contains(waitLog.String(), "waiting_on_git_generation") {
		t.Fatalf("expected waiting_on_git_generation log, got %q", waitLog.String())
	}
}

func TestPlannerFailsClosedOnMissingDepsOrErrors(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	if _, err := (&Planner{BackendFacts: &fakeBackendFacts{}}).Plan(t.Context(), derivedplanner.PlanInput{
		Instance:   tfstateInstance(sampleDiscoveryCfg),
		ObservedAt: now,
	}); err == nil {
		t.Fatal("expected error when GitReadiness is nil")
	}
	if _, err := (&Planner{GitReadiness: &fakeGitReadiness{ready: true}}).Plan(t.Context(), derivedplanner.PlanInput{
		Instance:   tfstateInstance(sampleDiscoveryCfg),
		ObservedAt: now,
	}); err == nil {
		t.Fatal("expected error when BackendFacts is nil")
	}
	boom := errors.New("backend facts unavailable")
	_, err := (&Planner{
		GitReadiness: &fakeGitReadiness{ready: true},
		BackendFacts: &fakeBackendFacts{err: boom},
	}).Plan(t.Context(), derivedplanner.PlanInput{
		Instance:   tfstateInstance(sampleDiscoveryCfg),
		ObservedAt: now,
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped %v", err, boom)
	}
}

// Static-only classification is the gate that keeps the discovery
// planner away from instances the static target planner owns: only a
// targets-only document (no target_scopes, no discovery block) is
// static-only, and malformed or empty documents fail toward discovery
// validation instead of being silently skipped.
func TestIsStaticOnlyTargetsConfigClassification(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		raw  string
		want bool
	}{
		{name: "empty", raw: "", want: false},
		{name: "empty object", raw: `{}`, want: false},
		{name: "targets only", raw: `{"targets":[{"bucket":"b"}]}`, want: true},
		{name: "targets with null discovery", raw: `{"targets":[{"bucket":"b"}],"discovery":null}`, want: true},
		{name: "targets with target scopes", raw: `{"targets":[{"bucket":"b"}],"target_scopes":[{"target_scope_id":"s"}]}`, want: false},
		{name: "targets with discovery", raw: `{"targets":[{"bucket":"b"}],"discovery":{"graph":true}}`, want: false},
		{name: "target scopes only", raw: `{"target_scopes":[{"target_scope_id":"s"}]}`, want: false},
		{name: "malformed", raw: `{"targets":`, want: false},
	} {
		if got := isStaticOnlyTargetsConfig(tc.raw); got != tc.want {
			t.Fatalf("isStaticOnlyTargetsConfig(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Run identity is deterministic per instance, trigger kind, and plan
// key, and bootstrap instances keep the bootstrap trigger so replays
// address the same run the first plan created.
func TestTerraformStateRunIDAndTriggerKind(t *testing.T) {
	t.Parallel()

	scheduled := tfstateInstance(sampleDiscoveryCfg)
	if got := terraformStateTriggerKind(scheduled); got != workflow.TriggerKindSchedule {
		t.Fatalf("scheduled trigger kind = %q, want schedule", got)
	}
	if got, want := terraformStateRunID(scheduled, "scheduled-1"), "terraform_state:tfstate-1:schedule:scheduled-1"; got != want {
		t.Fatalf("run ID = %q, want %q", got, want)
	}

	bootstrap := scheduled
	bootstrap.Bootstrap = true
	if got := terraformStateTriggerKind(bootstrap); got != workflow.TriggerKindBootstrap {
		t.Fatalf("bootstrap trigger kind = %q, want bootstrap", got)
	}
	if got, want := terraformStateRunID(bootstrap, "bootstrap"), "terraform_state:tfstate-1:bootstrap:bootstrap"; got != want {
		t.Fatalf("bootstrap run ID = %q, want %q", got, want)
	}
}
