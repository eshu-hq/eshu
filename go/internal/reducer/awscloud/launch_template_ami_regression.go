// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscloud

import (
	"context"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/correlation/engine"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

func evaluateAWSCloudRuntimeDriftRulePack(
	pack rules.RulePack,
	rows []cloudruntime.AddressedRow,
	scopeID string,
) (engine.Evaluation, int, launchTemplateAMIRegressionEvalSummary, error) {
	candidates := cloudruntime.BuildCandidates(rows, scopeID)
	ltCandidates, ltSummary := evaluateLaunchTemplateAMIRegressions(rows, scopeID)
	var combined engine.Evaluation
	for _, batch := range [][]model.Candidate{candidates, ltCandidates} {
		eval, err := engine.Evaluate(pack, batch)
		if err != nil {
			return engine.Evaluation{}, 0, launchTemplateAMIRegressionEvalSummary{}, err
		}
		combined.OrderedRuleNames = eval.OrderedRuleNames
		combined.Results = append(combined.Results, eval.Results...)
	}
	return combined, len(candidates) + len(ltCandidates), ltSummary, nil
}

type launchTemplateAMIRegressionEvalSummary struct {
	evaluated           int
	regressionsDetected int
	ambiguousCount      int
	verifiedIaCLinked   int
}

func evaluateLaunchTemplateAMIRegressions(
	rows []cloudruntime.AddressedRow,
	scopeID string,
) ([]model.Candidate, launchTemplateAMIRegressionEvalSummary) {
	var inputs []cloudruntime.LaunchTemplateAMIRegressionInput
	for _, row := range rows {
		in, matched := cloudruntime.ExtractLaunchTemplateAMIRegressionInputFromAddressedRow(row)
		if !matched {
			continue
		}
		inputs = append(inputs, in)
	}
	if len(inputs) == 0 {
		return nil, launchTemplateAMIRegressionEvalSummary{}
	}

	findings := cloudruntime.DetectLaunchTemplateAMIRegressions(inputs)
	var candidates []model.Candidate
	summary := launchTemplateAMIRegressionEvalSummary{
		evaluated: len(findings),
	}
	for _, finding := range findings {
		switch finding.Status {
		case cloudruntime.AMIRegressionStatusRegression:
			summary.regressionsDetected++
			if finding.OwnershipStatus == cloudruntime.AMIRegressionOwnershipVerified {
				summary.verifiedIaCLinked++
			}
			if cand, ok := cloudruntime.BuildLaunchTemplateAMIRegressionCandidate(finding, scopeID); ok {
				candidates = append(candidates, cand)
			}
		case cloudruntime.AMIRegressionStatusAmbiguous:
			summary.ambiguousCount++
		case cloudruntime.AMIRegressionStatusNoRegression:
		}
	}
	return candidates, summary
}

func (h AWSCloudRuntimeDriftHandler) logLaunchTemplateAMIRegressionEvaluation(
	ctx context.Context,
	intent reducercontract.Intent,
	evalSummary launchTemplateAMIRegressionEvalSummary,
) {
	if evalSummary.evaluated == 0 {
		return
	}
	args := []any{
		log.Domain(string(intent.Domain)),
		log.ScopeID(intent.ScopeID),
		log.GenerationID(intent.GenerationID),
		slog.Int("evaluated", evalSummary.evaluated),
		slog.Int("regressions_detected", evalSummary.regressionsDetected),
		slog.Int("ambiguous_count", evalSummary.ambiguousCount),
		slog.Int("verified_iac_linked_count", evalSummary.verifiedIaCLinked),
	}
	if h.Logger != nil {
		h.Logger.InfoContext(ctx, "launch template ami regression evaluation completed", args...)
		return
	}
	slog.InfoContext(ctx, "launch template ami regression evaluation completed", args...)
}
