// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates"
)

func int64Ptr(v int64) *int64 { return &v }

func TestValidateRequiredStatusChecks_ZeroAggregatorsStillRequiresRulesetEntry(t *testing.T) {
	t.Parallel()

	reg := &cigates.Registry{
		Gates: []cigates.Gate{{
			ID:       "contract",
			Blocking: true,
			CI:       cigates.CI{Workflow: "test.yml", Job: "contract"},
		}},
		RequiredStatusChecks: []cigates.RequiredStatusCheck{{
			Context:       "go-core-complete",
			Workflow:      "test.yml",
			Job:           "go-core-complete",
			IntegrationID: int64Ptr(15368),
		}},
	}

	errs := reg.ValidateRequiredStatusChecks()
	if len(errs) == 0 {
		t.Fatal("expected a manifest with no ruleset_required entry to fail validation")
	}
	for _, err := range errs {
		if strings.Contains(err.Error(), "aggregates_blocking_gates") {
			t.Fatalf("zero aggregators must not error once the fan-in is deleted: %v", errs)
		}
	}
	if !strings.Contains(errs[0].Error(), "ruleset_required") {
		t.Fatalf("error %q should name ruleset_required", errs[0])
	}
}

func TestValidateRequiredStatusChecks_RejectsBlockingGateWithoutCIReachability(t *testing.T) {
	t.Parallel()

	reg := &cigates.Registry{
		Gates: []cigates.Gate{{ID: "local-only", Blocking: true}},
		RequiredStatusChecks: []cigates.RequiredStatusCheck{{
			Context:                 "required-gates-complete",
			Workflow:                "required-gates.yml",
			Job:                     "aggregate",
			SourceWorkflow:          "Build Test",
			IntegrationID:           int64Ptr(15368),
			AggregatesBlockingGates: true,
			RulesetRequired:         true,
		}},
	}

	errs := reg.ValidateRequiredStatusChecks()
	if len(errs) == 0 {
		t.Fatal("expected blocking gate without ci.workflow/ci.job to fail validation")
	}
	if !strings.Contains(errs[0].Error(), "local-only") {
		t.Fatalf("error %q should name the unreachable blocking gate", errs[0])
	}
}

func TestValidateRequiredStatusChecks_RejectsWorkflowPathTraversal(t *testing.T) {
	t.Parallel()

	reg := &cigates.Registry{RequiredStatusChecks: []cigates.RequiredStatusCheck{{
		Context:                 "required-gates-complete",
		Workflow:                "../required-gates.yml",
		Job:                     "aggregate",
		SourceWorkflow:          "Build Test",
		IntegrationID:           int64Ptr(15368),
		AggregatesBlockingGates: true,
	}}}

	errs := reg.ValidateRequiredStatusChecks()
	if len(errs) == 0 {
		t.Fatal("required status workflow must be confined to .github/workflows")
	}
	if !strings.Contains(errs[0].Error(), "filename") {
		t.Fatalf("workflow path error should require a filename: %v", errs)
	}
}

func TestLoad_RequiredStatusChecks(t *testing.T) {
	t.Parallel()

	path := writeYAML(t, minimalValidYAML+`required_status_checks:
  - context: required-gates-complete
    workflow: required-gates.yml
    job: aggregate
    source_workflow: Build Test
    integration_id: 15368
    aggregates_blocking_gates: true
`)
	reg, err := cigates.Load(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if len(reg.RequiredStatusChecks) != 1 {
		t.Fatalf("required status checks = %d; want 1", len(reg.RequiredStatusChecks))
	}
	got := reg.RequiredStatusChecks[0]
	if got.Context != "required-gates-complete" || got.SourceWorkflow != "Build Test" || !got.AggregatesBlockingGates {
		t.Fatalf("required status check = %#v", got)
	}
}

func TestValidate_RequiredStatusWorkflowExists(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	reg := &cigates.Registry{RequiredStatusChecks: []cigates.RequiredStatusCheck{{
		Context:                 "required-gates-complete",
		Workflow:                "required-gates.yml",
		Job:                     "aggregate",
		SourceWorkflow:          "Build Test",
		IntegrationID:           int64Ptr(15368),
		AggregatesBlockingGates: true,
		RulesetRequired:         true,
	}}}

	errs := reg.Validate(root)
	if len(errs) == 0 {
		t.Fatal("expected missing required-status workflow to fail validation")
	}
	if !strings.Contains(errs[0].Error(), "required-gates.yml") {
		t.Fatalf("error %q should name the missing required-status workflow", errs[0])
	}
}

func TestLoad_RulesetRequiredDefaultsToTrueWhenOmitted(t *testing.T) {
	t.Parallel()

	path := writeYAML(t, minimalValidYAML+`required_status_checks:
  - context: go-core-complete
    workflow: test.yml
    job: go-core-complete
    integration_id: 15368
  - context: required-gates-complete
    workflow: required-gates.yml
    job: aggregate
    source_workflow: Build Test
    integration_id: 15368
    aggregates_blocking_gates: true
    ruleset_required: false
`)
	reg, err := cigates.Load(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if len(reg.RequiredStatusChecks) != 2 {
		t.Fatalf("required status checks = %d; want 2", len(reg.RequiredStatusChecks))
	}
	if !reg.RequiredStatusChecks[0].RulesetRequired {
		t.Errorf("omitted ruleset_required must default to true: %#v", reg.RequiredStatusChecks[0])
	}
	if reg.RequiredStatusChecks[1].RulesetRequired {
		t.Errorf("explicit ruleset_required: false must be kept: %#v", reg.RequiredStatusChecks[1])
	}
}

func TestValidateRequiredStatusChecks_RequiresAtLeastOneRulesetRequiredEntry(t *testing.T) {
	t.Parallel()

	reg := &cigates.Registry{RequiredStatusChecks: []cigates.RequiredStatusCheck{{
		Context:                 "required-gates-complete",
		Workflow:                "required-gates.yml",
		Job:                     "aggregate",
		SourceWorkflow:          "Build Test",
		IntegrationID:           int64Ptr(15368),
		AggregatesBlockingGates: true,
		RulesetRequired:         false,
	}}}

	errs := reg.ValidateRequiredStatusChecks()
	if len(errs) == 0 {
		t.Fatal("expected a manifest with no ruleset_required entry to fail validation")
	}
	if !strings.Contains(errs[0].Error(), "ruleset_required") {
		t.Fatalf("error %q should name ruleset_required", errs[0])
	}
}

func TestValidateRequiredStatusChecks_AllowsZeroAggregators(t *testing.T) {
	t.Parallel()

	reg := &cigates.Registry{
		Gates: []cigates.Gate{{
			ID:       "contract",
			Blocking: true,
			CI:       cigates.CI{Workflow: "test.yml", Job: "contract"},
		}},
		RequiredStatusChecks: []cigates.RequiredStatusCheck{{
			Context:         "go-core-complete",
			Workflow:        "test.yml",
			Job:             "go-core-complete",
			IntegrationID:   int64Ptr(15368),
			RulesetRequired: true,
		}},
	}

	if errs := reg.ValidateRequiredStatusChecks(); len(errs) != 0 {
		t.Fatalf("zero-aggregator manifest must validate clean: %v", errs)
	}
}

func TestValidateRequiredStatusChecks_RejectsTwoAggregators(t *testing.T) {
	t.Parallel()

	reg := &cigates.Registry{
		Gates: []cigates.Gate{{
			ID:       "contract",
			Blocking: true,
			CI:       cigates.CI{Workflow: "test.yml", Job: "contract"},
		}},
		RequiredStatusChecks: []cigates.RequiredStatusCheck{
			{
				Context:                 "required-gates-complete",
				Workflow:                "required-gates.yml",
				Job:                     "aggregate",
				SourceWorkflow:          "Build Test",
				IntegrationID:           int64Ptr(15368),
				AggregatesBlockingGates: true,
			},
			{
				Context:                 "second-aggregate",
				Workflow:                "required-gates.yml",
				Job:                     "aggregate",
				SourceWorkflow:          "Build Test",
				IntegrationID:           int64Ptr(15368),
				AggregatesBlockingGates: true,
			},
		},
	}

	errs := reg.ValidateRequiredStatusChecks()
	if len(errs) == 0 {
		t.Fatal("expected two blocking-gate aggregators to fail validation")
	}
	if !strings.Contains(errs[0].Error(), "aggregates_blocking_gates") {
		t.Fatalf("error %q should explain the duplicate aggregator", errs[0])
	}
}

func TestLoad_ExternalRequiredStatusCheck(t *testing.T) {
	t.Parallel()

	path := writeYAML(t, minimalValidYAML+`required_status_checks:
  - context: go-core-complete
    workflow: test.yml
    job: go-core-complete
    integration_id: 15368
  - context: reviewd
    external: true
    aggregates_blocking_gates: false
  - context: external-app
    external: true
    integration_id: 4242
`)
	reg, err := cigates.Load(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if len(reg.RequiredStatusChecks) != 3 {
		t.Fatalf("required status checks = %d; want 3", len(reg.RequiredStatusChecks))
	}
	if reg.RequiredStatusChecks[0].External || reg.RequiredStatusChecks[0].IntegrationID == nil || *reg.RequiredStatusChecks[0].IntegrationID != 15368 {
		t.Fatalf("entry 0 = %#v; want non-external integration_id=15368", reg.RequiredStatusChecks[0])
	}
	if !reg.RequiredStatusChecks[1].External || reg.RequiredStatusChecks[1].IntegrationID != nil || !reg.RequiredStatusChecks[1].RulesetRequired {
		t.Fatalf("entry 1 = %#v; want external=true integration_id=nil ruleset_required=true", reg.RequiredStatusChecks[1])
	}
	if !reg.RequiredStatusChecks[2].External || reg.RequiredStatusChecks[2].IntegrationID == nil || *reg.RequiredStatusChecks[2].IntegrationID != 4242 {
		t.Fatalf("entry 2 = %#v; want external=true integration_id=4242", reg.RequiredStatusChecks[2])
	}
	if errs := reg.ValidateRequiredStatusChecks(); len(errs) != 0 {
		t.Fatalf("valid external required status checks failed validation: %v", errs)
	}
}

func TestValidateRequiredStatusChecks_ExternalAndIntegrationIDConstraints(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		check   cigates.RequiredStatusCheck
		wantErr string
	}{
		{
			name: "external with workflow",
			check: cigates.RequiredStatusCheck{
				Context:         "reviewd",
				External:        true,
				Workflow:        "test.yml",
				RulesetRequired: true,
			},
			wantErr: "must not declare workflow, job, or source_workflow",
		},
		{
			name: "external with job",
			check: cigates.RequiredStatusCheck{
				Context:         "reviewd",
				External:        true,
				Job:             "review",
				RulesetRequired: true,
			},
			wantErr: "must not declare workflow, job, or source_workflow",
		},
		{
			name: "external with source_workflow",
			check: cigates.RequiredStatusCheck{
				Context:         "reviewd",
				External:        true,
				SourceWorkflow:  "Build Test",
				RulesetRequired: true,
			},
			wantErr: "must not declare workflow, job, or source_workflow",
		},
		{
			name: "external with aggregates_blocking_gates",
			check: cigates.RequiredStatusCheck{
				Context:                 "reviewd",
				External:                true,
				AggregatesBlockingGates: true,
				RulesetRequired:         true,
			},
			wantErr: "must not set aggregates_blocking_gates",
		},
		{
			name: "external with zero integration_id",
			check: cigates.RequiredStatusCheck{
				Context:         "reviewd",
				External:        true,
				IntegrationID:   int64Ptr(0),
				RulesetRequired: true,
			},
			wantErr: "integration_id must be positive when set",
		},
		{
			name: "external with negative integration_id",
			check: cigates.RequiredStatusCheck{
				Context:         "reviewd",
				External:        true,
				IntegrationID:   int64Ptr(-5),
				RulesetRequired: true,
			},
			wantErr: "integration_id must be positive when set",
		},
		{
			name: "non-external with nil integration_id",
			check: cigates.RequiredStatusCheck{
				Context:         "go-core-complete",
				Workflow:        "test.yml",
				Job:             "go-core-complete",
				RulesetRequired: true,
			},
			wantErr: "must declare a positive integration_id",
		},
		{
			name: "non-external with zero integration_id",
			check: cigates.RequiredStatusCheck{
				Context:         "go-core-complete",
				Workflow:        "test.yml",
				Job:             "go-core-complete",
				IntegrationID:   int64Ptr(0),
				RulesetRequired: true,
			},
			wantErr: "must declare a positive integration_id",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reg := &cigates.Registry{RequiredStatusChecks: []cigates.RequiredStatusCheck{tc.check}}
			errs := reg.ValidateRequiredStatusChecks()
			if len(errs) == 0 {
				t.Fatalf("expected validation error containing %q, got none", tc.wantErr)
			}
			matched := false
			for _, err := range errs {
				if strings.Contains(err.Error(), tc.wantErr) {
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("errors %v do not contain %q", errs, tc.wantErr)
			}
		})
	}
}
