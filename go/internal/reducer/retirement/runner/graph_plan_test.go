// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/retirement"
	runner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestGraphRetractPlanCoversEveryRetractByRepoDomain pins the S3 step
// plan against plan.go: a domain newly classified
// RetireDomainRetractByRepo fails here until it is wired into a named
// graph-retract step, instead of silently surviving retirement.
func TestGraphRetractPlanCoversEveryRetractByRepoDomain(t *testing.T) {
	t.Parallel()

	covered := map[reducercontract.Domain]string{}
	for _, step := range runner.GraphRetractSteps() {
		for _, domain := range step.Domains {
			if prev, dup := covered[domain]; dup {
				t.Errorf("domain %s covered by both %s and %s", domain, prev, step.Name)
			}
			covered[domain] = step.Name
		}
	}
	for _, domain := range reducercontract.KnownDomains() {
		plan, ok := retirement.RetirementDomainPlanFor(domain)
		if !ok || plan.Class != retirement.RetireDomainRetractByRepo {
			continue
		}
		if _, ok := covered[domain]; !ok {
			t.Errorf("domain %s is RetireDomainRetractByRepo in plan.go but no graph-retract step covers it", domain)
		}
	}
	// Reverse direction: a step must not claim a domain plan.go does not
	// classify for repo retract (that would hide a stale step).
	for domain, step := range covered {
		plan, ok := retirement.RetirementDomainPlanFor(domain)
		if !ok {
			t.Errorf("step %s claims unclassified domain %s", step, domain)
			continue
		}
		if plan.Class != retirement.RetireDomainRetractByRepo {
			t.Errorf("step %s claims domain %s classified %s, want retract_by_repo", step, domain, plan.Class)
		}
	}
}

func TestGraphRetractPlanShape(t *testing.T) {
	t.Parallel()

	steps := runner.GraphRetractSteps()
	if len(steps) == 0 {
		t.Fatal("GraphRetractSteps is empty")
	}
	seen := map[string]bool{}
	for i, step := range steps {
		if step.Name == "" {
			t.Fatalf("step %d has no name", i)
		}
		if seen[step.Name] {
			t.Fatalf("duplicate step name %q", step.Name)
		}
		seen[step.Name] = true
		switch step.Kind {
		case runner.GraphStepDomain:
			if step.Domain == "" {
				t.Errorf("domain step %s carries no domain", step.Name)
			}
		case runner.GraphStepDedicated, runner.GraphStepStatements, runner.GraphStepParameter:
		default:
			t.Errorf("step %s has unknown kind %q", step.Name, step.Kind)
		}
	}
	// G5R immediately before G6, covering advisory + package domains.
	if got := steps[len(steps)-2].Name; got != runner.StepG5RepoOutgoingEdges {
		t.Fatalf("second-last step = %s, want %s", got, runner.StepG5RepoOutgoingEdges)
	}
	if steps[len(steps)-2].Kind != runner.GraphStepStatements {
		t.Fatalf("G5R kind = %s, want statements", steps[len(steps)-2].Kind)
	}
	// Order is load-bearing: edges before the nodes they touch, G6 last.
	if got := steps[len(steps)-1].Name; got != runner.StepG6Demote {
		t.Fatalf("last step = %s, want %s", got, runner.StepG6Demote)
	}
	names := runner.GraphPlanStepNames()
	if len(names) != len(steps)+1 || names[len(names)-1] != "census" {
		t.Fatalf("plan step names = %v, want the retract steps plus census", names)
	}
	// The shared statement-timeout ceiling is the exact bound S4's
	// takeover window reuses; pin its value, not just its existence.
	if runner.DefaultMaxGraphStatementTimeout != 30*time.Second {
		t.Fatalf("DefaultMaxGraphStatementTimeout = %s, want 30s", runner.DefaultMaxGraphStatementTimeout)
	}
	hash := runner.GraphPlanHash()
	if hash == "" || hash != runner.GraphPlanHash() {
		t.Fatalf("GraphPlanHash not deterministic: %q", hash)
	}
	if len(hash) != 64 || strings.ToLower(hash) != hash {
		t.Fatalf("GraphPlanHash = %q, want lowercase sha256 hex", hash)
	}
}

// TestGraphStatementHasNoRetiredDrainFields pins that runner.GraphStatement
// carries no retired NornicDB Drain/DrainVar fields.
func TestGraphStatementHasNoRetiredDrainFields(t *testing.T) {
	t.Parallel()
	typ := reflect.TypeFor[runner.GraphStatement]()
	for _, retired := range []string{"Drain", "DrainVar"} {
		if _, ok := typ.FieldByName(retired); ok {
			t.Fatalf("runner.GraphStatement still has retired field %s", retired)
		}
	}
}
