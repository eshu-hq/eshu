// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates/dorny"
)

// RequiredGate is one deduplicated GitHub Actions job that must succeed for
// the changed paths. GateIDs records every blocking registry entry represented
// by the workflow/job pair.
type RequiredGate struct {
	Workflow   string
	Job        string
	CheckNames []string
	GateIDs    []string
}

// RequiredGates returns every path-selected blocking CI gate, deduplicated by
// workflow and job in registry order. Unlike local Select, it deliberately
// includes CI-only, ci-heavy, and manual-tier entries: Blocking describes merge
// enforcement, not whether a gate can run in a local preflight.
func (r *Registry) RequiredGates(changed []string) ([]RequiredGate, error) {
	return r.requiredGates(changed, false)
}

// AllBlockingGates returns every blocking CI gate, deduplicated by workflow
// and job in registry order. Used when the changed-path listing is truncated
// (giant PRs past the pull-files endpoint cap): selecting the full blocking
// set fails closed in the safe direction (extra gates run) instead of
// silently under-selecting from a partial path list. Boundary: a selected
// gate whose workflow is path-filtered out of the PR never produces a check
// and stays pending like any other missing gate, so a giant PR confined to
// filtered-out paths still strands on the await timeout; tree-wide giant PRs
// (the observed truncation class) trigger every workflow and are unaffected.
func (r *Registry) AllBlockingGates() ([]RequiredGate, error) {
	return r.requiredGates(nil, true)
}

func (r *Registry) requiredGates(changed []string, matchAll bool) ([]RequiredGate, error) {
	required := make([]RequiredGate, 0)
	indexes := make(map[string]int)
	for _, gate := range r.Gates {
		if !gate.Blocking || (!matchAll && !gateMatchesAnyPath(gate, changed)) {
			continue
		}
		if gate.CI.Workflow == "" || gate.CI.Job == "" {
			return nil, fmt.Errorf(
				"blocking gate %q has no ci.workflow/ci.job reachability",
				gate.ID,
			)
		}
		key := gate.CI.Workflow + "\x00" + gate.CI.Job
		if index, ok := indexes[key]; ok {
			if !slices.Equal(required[index].CheckNames, gate.CI.CheckNames) {
				return nil, fmt.Errorf(
					"blocking gates %q and %q share ci workflow/job %q/%q but declare different check_names",
					required[index].GateIDs[0],
					gate.ID,
					gate.CI.Workflow,
					gate.CI.Job,
				)
			}
			required[index].GateIDs = append(required[index].GateIDs, gate.ID)
			continue
		}
		indexes[key] = len(required)
		required = append(required, RequiredGate{
			Workflow:   gate.CI.Workflow,
			Job:        gate.CI.Job,
			CheckNames: append([]string(nil), gate.CI.CheckNames...),
			GateIDs:    []string{gate.ID},
		})
	}
	return required, nil
}

func gateMatchesAnyPath(gate Gate, changed []string) bool {
	// A docs-only PR never runs code-gated lanes: selecting them strands the
	// aggregate on checks that are never produced.
	if dorny.DocsSetSkipsGate(gate.CI.Workflow, gate.CI.Job, changed) {
		return false
	}
	for _, trigger := range gate.Triggers {
		for _, path := range changed {
			if dorny.TriggerMatchesChangedPath(trigger, path) {
				return true
			}
		}
	}
	return false
}

// ValidateRequiredStatusChecks verifies the repository-owned required-context
// manifest and the structural reachability of every blocking registry gate.
// An absent manifest remains valid for small third-party or hermetic registries;
// once a manifest is declared, at most one context may aggregate blockers (a
// manifest with no aggregator enforces its ruleset-required contexts directly)
// and at least one context must be required by the live ruleset
// (ruleset_required).
func (r *Registry) ValidateRequiredStatusChecks() []error {
	if len(r.RequiredStatusChecks) == 0 {
		return nil
	}

	var errs []error
	seen := make(map[string]struct{}, len(r.RequiredStatusChecks))
	aggregators := 0
	rulesetRequired := 0
	for _, check := range r.RequiredStatusChecks {
		if check.RulesetRequired {
			rulesetRequired++
		}
		if strings.TrimSpace(check.Context) == "" {
			errs = append(errs, fmt.Errorf("required status context must not be blank"))
		}
		if _, duplicate := seen[check.Context]; duplicate {
			errs = append(errs, fmt.Errorf("required status context %q is duplicated", check.Context))
		}
		seen[check.Context] = struct{}{}
		if check.External {
			if strings.TrimSpace(check.Workflow) != "" || strings.TrimSpace(check.Job) != "" || strings.TrimSpace(check.SourceWorkflow) != "" {
				errs = append(errs, fmt.Errorf(
					"external required status context %q must not declare workflow, job, or source_workflow",
					check.Context,
				))
			}
			if check.AggregatesBlockingGates {
				errs = append(errs, fmt.Errorf(
					"external required status context %q must not set aggregates_blocking_gates",
					check.Context,
				))
			}
			if check.IntegrationID != nil && *check.IntegrationID <= 0 {
				errs = append(errs, fmt.Errorf(
					"external required status context %q integration_id must be positive when set",
					check.Context,
				))
			}
			continue
		}
		if strings.TrimSpace(check.Workflow) == "" || strings.TrimSpace(check.Job) == "" {
			errs = append(errs, fmt.Errorf(
				"required status context %q must declare workflow and job",
				check.Context,
			))
		}
		if check.Workflow != "" && filepath.Base(check.Workflow) != check.Workflow {
			errs = append(errs, fmt.Errorf(
				"required status context %q workflow %q must be a filename under .github/workflows",
				check.Context,
				check.Workflow,
			))
		}
		if check.IntegrationID == nil || *check.IntegrationID <= 0 {
			errs = append(errs, fmt.Errorf(
				"required status context %q must declare a positive integration_id",
				check.Context,
			))
		}
		if check.AggregatesBlockingGates {
			aggregators++
			if strings.TrimSpace(check.SourceWorkflow) == "" {
				errs = append(errs, fmt.Errorf(
					"required status context %q aggregates blocking gates but has no source_workflow",
					check.Context,
				))
			}
		} else if strings.TrimSpace(check.SourceWorkflow) != "" {
			errs = append(errs, fmt.Errorf(
				"required status context %q does not aggregate blocking gates but declares source_workflow",
				check.Context,
			))
		}
	}
	if aggregators > 1 {
		errs = append(errs, fmt.Errorf(
			"required_status_checks must contain at most one aggregates_blocking_gates entry; got %d",
			aggregators,
		))
	}
	if rulesetRequired == 0 {
		errs = append(errs, fmt.Errorf(
			"required_status_checks must contain at least one entry with ruleset_required true",
		))
	}
	for _, gate := range r.Gates {
		if gate.Blocking && (gate.CI.Workflow == "" || gate.CI.Job == "") {
			errs = append(errs, fmt.Errorf(
				"blocking gate %q has no ci.workflow/ci.job and cannot reach a required status context",
				gate.ID,
			))
		}
	}
	return errs
}
