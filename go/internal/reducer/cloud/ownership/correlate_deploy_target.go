// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"strconv"
	"strings"

	pgownership "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/ownership"
)

// maxDeployTargetEvidenceRefs bounds the workflow file/line references stamped
// on one DERIVED_OWNED_BY edge.
const maxDeployTargetEvidenceRefs = 5

// LambdaFunctionName returns the bare Lambda function name for a target: the
// `:function:<name>` ARN segment when present (dropping any qualifier),
// otherwise the resource name.
func LambdaFunctionName(target TargetResource) string {
	if idx := strings.Index(target.ARN, ":function:"); idx >= 0 {
		fn := strings.TrimSpace(target.ARN[idx+len(":function:"):])
		if colon := strings.Index(fn, ":"); colon >= 0 {
			fn = fn[:colon]
		}
		if fn != "" {
			return fn
		}
	}
	return strings.TrimSpace(target.Name)
}

// LambdaDeployTargetLookupNames returns the sorted distinct Lambda function
// names a deploy-target lookup must cover for targets.
func LambdaDeployTargetLookupNames(targets []TargetResource) []string {
	var names []string
	for _, target := range targets {
		if target.ResourceType != ResourceTypeLambdaFunction {
			continue
		}
		if name := LambdaFunctionName(target); name != "" {
			names = append(names, name)
		}
	}
	return uniqueSortedStrings(names)
}

// IndexLambdaDeployTargets groups deploy-target rows by function name.
func IndexLambdaDeployTargets(records []pgownership.WorkflowDeployTargetRecord) map[string][]pgownership.WorkflowDeployTargetRecord {
	if len(records) == 0 {
		return nil
	}
	out := make(map[string][]pgownership.WorkflowDeployTargetRecord, len(records))
	for _, rec := range records {
		name := strings.TrimSpace(rec.FunctionName)
		if name == "" || strings.TrimSpace(rec.RepositoryID) == "" {
			continue
		}
		out[name] = append(out[name], rec)
	}
	return out
}

// evaluateWorkflowLambdaDeployTarget admits a derived owner from workflow
// `aws lambda update-function-code` evidence. A row matches a Lambda when its
// function name equals the Lambda's name and, when the workflow named an ARN
// account or a static --region, those equal the Lambda's account and region.
// A bare-name row carries no account, so two repositories deploying the same
// name (for example into different accounts) both match and the decision
// fails closed as ambiguous rather than guessing.
func evaluateWorkflowLambdaDeployTarget(target TargetResource, evidence GraphEvidenceSnapshot) (Decision, bool) {
	name := LambdaFunctionName(target)
	if name == "" {
		return Decision{}, false
	}
	if evidence.Truncated.LambdaDeployTargets {
		return truncatedDecision(target), true
	}
	repoSet := map[string]struct{}{}
	refSet := map[string]struct{}{}
	for _, rec := range evidence.LambdaDeployTargets[name] {
		if !deployTargetMatchesLambda(rec, target) {
			continue
		}
		repoSet[strings.TrimSpace(rec.RepositoryID)] = struct{}{}
		if ref := deployTargetEvidenceRef(rec); ref != "" {
			refSet[ref] = struct{}{}
		}
	}
	repos := sortedMapKeys(repoSet)
	if len(repos) == 0 {
		return Decision{}, false
	}
	if len(repos) > 1 {
		return Decision{
			Resource: target,
			Outcome:  OutcomeAmbiguous,
			Reason:   "tier2b_multiple_workflow_lambda_deploy_repos",
		}, true
	}
	refs := sortedMapKeys(refSet)
	if len(refs) > maxDeployTargetEvidenceRefs {
		refs = refs[:maxDeployTargetEvidenceRefs]
	}
	return Decision{
		Resource:      target,
		Outcome:       OutcomeAdmitted,
		MatchBasis:    MatchBasisWorkflowLambdaDeployTarget,
		MatchKey:      name,
		Confidence:    MatchBasisWorkflowLambdaDeployTarget.Confidence(),
		RepositoryID:  repos[0],
		EvidenceKinds: []string{string(MatchBasisWorkflowLambdaDeployTarget)},
		EvidenceRefs:  refs,
	}, true
}

func deployTargetMatchesLambda(rec pgownership.WorkflowDeployTargetRecord, target TargetResource) bool {
	if strings.TrimSpace(rec.RepositoryID) == "" {
		return false
	}
	if account := strings.TrimSpace(rec.AccountID); account != "" && account != strings.TrimSpace(target.AccountID) {
		return false
	}
	if region := strings.TrimSpace(rec.Region); region != "" && region != strings.TrimSpace(target.Region) {
		return false
	}
	return true
}

func deployTargetEvidenceRef(rec pgownership.WorkflowDeployTargetRecord) string {
	path := strings.TrimSpace(rec.WorkflowPath)
	if path == "" {
		return ""
	}
	if rec.LineNumber > 0 {
		return path + ":" + strconv.Itoa(rec.LineNumber)
	}
	return path
}
