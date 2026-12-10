// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package multicloudruntimedrift

import (
	"context"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/cloudruntime"
	"github.com/eshu-hq/eshu/go/internal/correlation/drift/multicloud"
	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

func evaluateLaunchTemplateAMIRegressions(
	ctx context.Context,
	logger *slog.Logger,
	intent reducercontract.Intent,
	rows []multicloud.Row,
) []model.Candidate {
	var inputs []cloudruntime.LaunchTemplateAMIRegressionInput
	for _, row := range rows {
		uid, ok := row.ResolveUID()
		if !ok {
			continue
		}
		in, matched := cloudruntime.ExtractLaunchTemplateAMIRegressionInputFromRow(row.Cloud, row.State, row.Config, uid)
		if !matched {
			continue
		}
		inputs = append(inputs, in)
	}
	if len(inputs) == 0 {
		return nil
	}

	findings := cloudruntime.DetectLaunchTemplateAMIRegressions(inputs)
	var candidates []model.Candidate
	var detectedCount, ambiguousCount, verifiedLinkedCount int
	for _, finding := range findings {
		switch finding.Status {
		case cloudruntime.AMIRegressionStatusRegression:
			detectedCount++
			if finding.OwnershipStatus == cloudruntime.AMIRegressionOwnershipVerified {
				verifiedLinkedCount++
			}
			if cand, ok := cloudruntime.BuildLaunchTemplateAMIRegressionCandidate(finding, intent.ScopeID); ok {
				candidates = append(candidates, cand)
			}
		case cloudruntime.AMIRegressionStatusAmbiguous:
			ambiguousCount++
		case cloudruntime.AMIRegressionStatusNoRegression:
		}
	}

	if logger != nil {
		logger.LogAttrs(ctx, slog.LevelInfo, "launch template ami regression evaluation completed",
			log.Domain(string(intent.Domain)),
			log.ScopeID(intent.ScopeID),
			log.GenerationID(intent.GenerationID),
			slog.Int("evaluated", len(findings)),
			slog.Int("regressions_detected", detectedCount),
			slog.Int("ambiguous_count", ambiguousCount),
			slog.Int("verified_iac_linked_count", verifiedLinkedCount),
		)
	}
	return candidates
}
