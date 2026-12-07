// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const (
	// IndirectExposureEvidenceSource stamps indirect public exposure edges and nodes.
	IndirectExposureEvidenceSource = "reducer/indirect-exposure"

	// IndirectExposureStateExposed reports confirmed indirect exposure behind an edge/LB entry point.
	IndirectExposureStateExposed = "indirectly_exposed"
	// IndirectExposureStateNotExposed reports observed-negative exposure (e.g. internal-only LB).
	IndirectExposureStateNotExposed = "not_exposed"
	// IndirectExposureStateUnknown reports unresolved or ambiguous exposure evidence.
	IndirectExposureStateUnknown = "unknown"

	// ExposureModeALBTarget identifies an internet-facing Application Load Balancer backend path.
	ExposureModeALBTarget = "alb_target"
	// ExposureModeNLBTarget identifies an internet-facing Network Load Balancer backend path.
	ExposureModeNLBTarget = "nlb_target"
	// ExposureModeCloudFrontOrigin identifies a CloudFront distribution origin exposure path.
	ExposureModeCloudFrontOrigin = "cloudfront_origin"
	// ExposureModeAPIGWLambda identifies an API Gateway to Lambda exposure path.
	ExposureModeAPIGWLambda = "apigw_lambda"
	// ExposureModeAPIGWVPCLink identifies an API Gateway VPC link exposure path.
	ExposureModeAPIGWVPCLink = "apigw_vpc_link"

	// WAFPostureProtectedL7 reports L7 managed rules active on the protecting WAF ACL.
	WAFPostureProtectedL7 = "protected_l7"
	// WAFPostureWAFNoL7Rules reports a protecting WAF ACL attached without L7 managed rules.
	WAFPostureWAFNoL7Rules = "waf_no_l7_rules"
	// WAFPostureNoWAF reports no WAF ACL protecting the internet-facing entry point.
	WAFPostureNoWAF = "no_waf"
	// WAFPostureUnknown reports an unresolved WAF attachment whose rules could not be read.
	WAFPostureUnknown = "unknown"

	indirectExposureResolutionMode = "relationship_chain"
)

// IndirectExposureWriter persists and retracts reducer-owned indirect public
// exposure EXPOSED_VIA edges and disjoint indirect_exposure_* node properties.
type IndirectExposureWriter interface {
	WriteIndirectExposureEdges(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractIndirectExposureEdges(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
	WriteIndirectExposureNodes(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractIndirectExposureNodes(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
}

// IndirectExposureInput supplies same-scope and sibling-scope facts needed to
// compose indirect exposure chains.
type IndirectExposureInput struct {
	ScopeID               string
	GenerationID          string
	ResourceEnvelopes     []facts.Envelope
	SiblingResources      []facts.Envelope
	RelationshipEnvelopes []facts.Envelope
	EC2PostureEnvelopes   []facts.Envelope
	CloudflareEnvelopes   []facts.Envelope
}

// IndirectExposureResult holds deterministic edge and node rows derived from
// IndirectExposureInput.
type IndirectExposureResult struct {
	EdgeRows            []map[string]any
	NodeRows            []map[string]any
	BypassRiskCount     int
	UnresolvedTargets   int
	TargetsEC2Instances bool
	Quarantined         []factdecode.QuarantinedFact
}

// ExtractIndirectExposureFromMixed filters EC2 posture envelopes out of the
// loaded batch and delegates to ExtractIndirectExposureRows.
func ExtractIndirectExposureFromMixed(
	scopeID string,
	generationID string,
	resourceEnvelopes []facts.Envelope,
	siblingResources []facts.Envelope,
	relationshipEnvelopes []facts.Envelope,
	allEnvelopes []facts.Envelope,
) (IndirectExposureResult, error) {
	var postures []facts.Envelope
	for _, env := range allEnvelopes {
		if env.FactKind == cloud.EC2InstancePostureFactKind {
			postures = append(postures, env)
		}
	}
	return ExtractIndirectExposureRows(IndirectExposureInput{
		ScopeID:               scopeID,
		GenerationID:          generationID,
		ResourceEnvelopes:     resourceEnvelopes,
		SiblingResources:      siblingResources,
		RelationshipEnvelopes: relationshipEnvelopes,
		EC2PostureEnvelopes:   postures,
	})
}

// CommitIndirectExposure retracts prior-generation indirect exposure state (when
// skipRetract is false) and writes newly derived EXPOSED_VIA edges and disjoint
// indirect_exposure_* CloudResource node properties under reducer/indirect-exposure.
func CommitIndirectExposure(
	ctx context.Context,
	writer IndirectExposureWriter,
	scopeID string,
	generationID string,
	skipRetract bool,
	result IndirectExposureResult,
) error {
	if writer == nil {
		return nil
	}
	if !skipRetract {
		if err := writer.RetractIndirectExposureEdges(ctx, []string{scopeID}, generationID, IndirectExposureEvidenceSource); err != nil {
			return fmt.Errorf("retract indirect exposure edges: %w", err)
		}
		if err := writer.RetractIndirectExposureNodes(ctx, []string{scopeID}, generationID, IndirectExposureEvidenceSource); err != nil {
			return fmt.Errorf("retract indirect exposure nodes: %w", err)
		}
	}
	if len(result.EdgeRows) > 0 {
		if err := writer.WriteIndirectExposureEdges(ctx, result.EdgeRows, scopeID, generationID, IndirectExposureEvidenceSource); err != nil {
			return fmt.Errorf("write indirect exposure edges: %w", err)
		}
	}
	if len(result.NodeRows) > 0 {
		if err := writer.WriteIndirectExposureNodes(ctx, result.NodeRows, scopeID, generationID, IndirectExposureEvidenceSource); err != nil {
			return fmt.Errorf("write indirect exposure nodes: %w", err)
		}
	}
	slog.InfoContext(
		ctx, "indirect exposure phase 2 completed",
		log.ScopeID(scopeID),
		log.GenerationID(generationID),
		slog.Int("edge_count", len(result.EdgeRows)),
		slog.Int("node_count", len(result.NodeRows)),
		slog.Int("bypass_risk_count", result.BypassRiskCount),
		slog.Int("unresolved_target_count", result.UnresolvedTargets),
		slog.Bool("skip_retract", skipRetract),
	)
	return nil
}
