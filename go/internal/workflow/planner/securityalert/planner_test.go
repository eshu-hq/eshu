// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
	derivedplanner "github.com/eshu-hq/eshu/go/internal/workflow/planner"
	"github.com/eshu-hq/eshu/go/internal/workflow/planner/alert"
)

type fakeShardScopeReader struct {
	candidates []string
	err        error
	calls      int
	lastExcl   []string
}

func (f *fakeShardScopeReader) RetirementCandidates(
	_ context.Context,
	_ string,
	_ []string,
	plannedScopeIDs []string,
	_ int,
) ([]string, error) {
	f.calls++
	f.lastExcl = append([]string(nil), plannedScopeIDs...)
	return f.candidates, f.err
}

func secAlertInstance(id, cfg string) workflow.CollectorInstance {
	ts := time.Date(2026, time.December, 25, 11, 0, 0, 0, time.UTC)
	return workflow.CollectorInstance{
		InstanceID:     id,
		CollectorKind:  scope.CollectorSecurityAlert,
		Mode:           workflow.CollectorModeScheduled,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  cfg,
		LastObservedAt: ts,
		CreatedAt:      ts,
		UpdatedAt:      ts,
	}
}

const (
	repoOnlySecAlertCfg = `{"targets":[{"provider":"github_dependabot","scope":"repository","scope_id":"security-alert:github:acme/repo-a","repository":"acme/repo-a","token_env":"GITHUB_TOKEN","allowed_repositories":["acme/repo-a"]}]}`
	mixedOrgSecAlertCfg = `{"targets":[` +
		`{"provider":"github_dependabot","scope":"org","scope_id":"security-alert:github:org/acme","organization":"acme","token_env":"GITHUB_TOKEN","allowed_repositories":["acme/repo-a"]},` +
		`{"provider":"github_dependabot","scope":"repository","scope_id":"security-alert:github:acme/repo-b","repository":"acme/repo-b","token_env":"GITHUB_TOKEN","allowed_repositories":["acme/repo-b"]}` +
		`]}`
)

func TestPlannerSkipsRepoOnlyAndComponentActivations(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	reader := &fakeShardScopeReader{}
	p := &Planner{WorkPlanner: alert.WorkPlanner{ShardScopes: reader}}

	activationCfg := `{"schema_version":"eshu.component.instance.v1","component_id":"dev.eshu.collector.sec","component_version":"0.1.0","manifest_digest":"sha256:abc","config_handle":"cfg-1","runtime":{"sdk_protocol":"` + component.CollectorSDKProtocolV1Alpha3 + `","adapter":"process"}}`

	for name, cfg := range map[string]string{
		"repository-only (owned by TargetPlanner)": repoOnlySecAlertCfg,
		"component activation":                     activationCfg,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			plans, err := p.Plan(t.Context(), derivedplanner.PlanInput{
				Instance:          secAlertInstance("sa-1", cfg),
				ObservedAt:        now,
				ReconcileInterval: 30 * time.Second,
			})
			if err != nil {
				t.Fatalf("Plan(%s) error = %v", name, err)
			}
			if len(plans) != 0 || reader.calls != 0 {
				t.Fatalf("Plan(%s) = (%d plans, %d reads), want (0, 0)", name, len(plans), reader.calls)
			}
		})
	}
}

func TestPlannerOwnsWholeMixedOrgInstanceAndComputesCrossInstanceUnion(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 25, 12, 0, 0, 0, time.UTC)
	reader := &fakeShardScopeReader{
		candidates: []string{"security-alert:github:org/acme#shard-old"},
	}
	var logBuf bytes.Buffer
	p := &Planner{
		WorkPlanner: alert.WorkPlanner{ShardScopes: reader},
		Logger:      slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})),
	}

	orgInst := secAlertInstance("sa-org-1", mixedOrgSecAlertCfg)
	repoSibling := secAlertInstance("sa-repo-2", repoOnlySecAlertCfg)
	plans, err := p.Plan(t.Context(), derivedplanner.PlanInput{
		Instance:          orgInst,
		SiblingInstances:  []workflow.CollectorInstance{orgInst, repoSibling},
		ObservedAt:        now,
		ReconcileInterval: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	// Whole mixed instance: 1 org target + 1 sibling repo target + 1 retirement = 3 items.
	if len(plans) != 1 || len(plans[0].Items) != 3 {
		t.Fatalf("plans = %+v, want 1 plan with 3 items (org + repo + retirement)", plans)
	}
	// Sibling instance's planned scope must be in the retirement exclusion union.
	foundSibling := false
	for _, s := range reader.lastExcl {
		if s == "security-alert:github:acme/repo-a" {
			foundSibling = true
		}
	}
	if !foundSibling {
		t.Fatalf("retirement exclusion union = %v, missing sibling scope", reader.lastExcl)
	}
	if err := plans[0].OnAdmitted(t.Context(), derivedplanner.AdmissionOutcome{InsertedWorkItems: 3}); err != nil {
		t.Fatalf("OnAdmitted() error = %v", err)
	}
	if !strings.Contains(logBuf.String(), "enqueued_work_items=3") {
		t.Fatalf("expected admission log, got %q", logBuf.String())
	}

	// Broken sibling disables retirements (never falsely retires) while still planning healthy org items.
	badSibling := secAlertInstance("sa-bad", `{"targets":[{"scope":"invalid"}]}`)
	readerCallsBefore := reader.calls
	safePlans, err := p.Plan(t.Context(), derivedplanner.PlanInput{
		Instance:          orgInst,
		SiblingInstances:  []workflow.CollectorInstance{orgInst, badSibling},
		ObservedAt:        now,
		ReconcileInterval: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("Plan(broken sibling) error = %v", err)
	}
	if len(safePlans) != 1 || len(safePlans[0].Items) != 2 {
		t.Fatalf("Plan(broken sibling) items = %d, want 2 (no retirements)", len(safePlans[0].Items))
	}
	if reader.calls != readerCallsBefore {
		t.Fatalf("retirement reader should not be called when SkipRetirements=true")
	}

	// Reader error propagates wrapped.
	boom := errors.New("retirement query failed")
	pErr := &Planner{WorkPlanner: alert.WorkPlanner{ShardScopes: &fakeShardScopeReader{err: boom}}}
	if _, err := pErr.Plan(t.Context(), derivedplanner.PlanInput{
		Instance:          orgInst,
		ObservedAt:        now,
		ReconcileInterval: 30 * time.Second,
	}); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped %v", err, boom)
	}
}

func TestHasOrgTargetValidatesConfigViaVulnconfig(t *testing.T) {
	t.Parallel()
	if _, err := HasOrgTarget(`{"targets":[]}`); err == nil {
		t.Fatal("HasOrgTarget(empty targets) = nil, want validation error from vulnconfig")
	}
}
