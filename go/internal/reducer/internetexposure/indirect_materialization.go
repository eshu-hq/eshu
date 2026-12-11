// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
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
	RetractScopeIndirectExposureEdges(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
	WriteIndirectExposureNodes(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractIndirectExposureNodes(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
	RetractScopeIndirectExposureNodes(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
}

// IndirectExposureInput supplies same-scope and sibling-scope facts needed to
// compose indirect exposure chains.
type IndirectExposureInput struct {
	ScopeID                 string
	GenerationID            string
	ResourceEnvelopes       []facts.Envelope
	SiblingResources        []facts.Envelope
	RelationshipEnvelopes   []facts.Envelope
	EC2PostureEnvelopes     []facts.Envelope
	CloudflareEnvelopes     []facts.Envelope
	CloudflareWAFTruncated  bool
	GlobalExposureTruncated bool
}

// IndirectExposureResult holds deterministic edge and node rows derived from
// IndirectExposureInput.
type IndirectExposureResult struct {
	EdgeRows                []map[string]any
	NodeRows                []map[string]any
	BypassRiskCount         int
	UnresolvedTargets       int
	SkippedUnhealthyTargets int
	TargetsEC2Instances     bool
	CloudflareWAFTruncated  bool
	GlobalExposureTruncated bool
	Quarantined             []factdecode.QuarantinedFact
}

// HasLiveEC2InstancePosture reports whether the batch contains at least one
// non-tombstoned, decodable ec2_instance_posture fact belonging to this scope.
func HasLiveEC2InstancePosture(envelopes []facts.Envelope) bool {
	for _, env := range envelopes {
		if env.FactKind != cloud.EC2InstancePostureFactKind || env.IsTombstone {
			continue
		}
		if _, err := schemadecode.DecodeEC2InstancePosture(env); err == nil {
			return true
		}
	}
	return false
}

// ExtractIndirectExposureFromMixed filters EC2 posture and Cloudflare WAF
// ruleset envelopes out of the loaded batch and delegates to
// ExtractIndirectExposureRows.
func ExtractIndirectExposureFromMixed(
	scopeID string,
	generationID string,
	resourceEnvelopes []facts.Envelope,
	siblingResources []facts.Envelope,
	relationshipEnvelopes []facts.Envelope,
	allEnvelopes []facts.Envelope,
) (IndirectExposureResult, error) {
	return extractIndirectExposureFromMixedWithTruncation(
		scopeID,
		generationID,
		resourceEnvelopes,
		siblingResources,
		relationshipEnvelopes,
		allEnvelopes,
		false,
		false,
	)
}

func extractIndirectExposureFromMixedWithTruncation(
	scopeID string,
	generationID string,
	resourceEnvelopes []facts.Envelope,
	siblingResources []facts.Envelope,
	relationshipEnvelopes []facts.Envelope,
	allEnvelopes []facts.Envelope,
	globalExposureTruncated bool,
	cloudflareWAFTruncated bool,
) (IndirectExposureResult, error) {
	var postures []facts.Envelope
	var cloudflare []facts.Envelope
	for _, env := range allEnvelopes {
		switch env.FactKind {
		case cloud.EC2InstancePostureFactKind:
			postures = append(postures, env)
		case factschema.FactKindCloudflareWAFRuleset:
			cloudflare = append(cloudflare, env)
		}
	}
	return ExtractIndirectExposureRows(IndirectExposureInput{
		ScopeID:                 scopeID,
		GenerationID:            generationID,
		ResourceEnvelopes:       resourceEnvelopes,
		SiblingResources:        siblingResources,
		RelationshipEnvelopes:   relationshipEnvelopes,
		EC2PostureEnvelopes:     postures,
		CloudflareEnvelopes:     cloudflare,
		CloudflareWAFTruncated:  cloudflareWAFTruncated,
		GlobalExposureTruncated: globalExposureTruncated,
	})
}

// CrossScopeIndirectExposureInput supplies typed same-scope, sibling-scope,
// and optional cross-region/Cloudflare loaders for Phase 2 indirect exposure
// evaluation.
type CrossScopeIndirectExposureInput struct {
	ScopeID               string
	GenerationID          string
	ResourceEnvelopes     []facts.Envelope
	SiblingResources      []facts.Envelope
	RelationshipEnvelopes []facts.Envelope
	AllEnvelopes          []facts.Envelope
	GlobalExposureTargets cloudjoin.GlobalExposureTargetLoader
	CloudflareWAF         cloudjoin.CloudflareWAFLoader
}

// ExtractIndirectExposureWithCrossScope augments Phase 2 indirect exposure inputs
// with optional cross-region aws-global CloudFront/WAFv2 targets and active
// Cloudflare WAF rulesets resolved from the typed cross-scope loaders.
func ExtractIndirectExposureWithCrossScope(
	ctx context.Context,
	input CrossScopeIndirectExposureInput,
) (IndirectExposureResult, error) {
	mergedSiblings := input.SiblingResources
	mergedRels := input.RelationshipEnvelopes
	mergedAll := input.AllEnvelopes
	globalTruncated := false
	cloudflareWAFTruncated := false

	if batchNeedsGlobalExposureTargets(input.ResourceEnvelopes, input.SiblingResources) {
		if input.GlobalExposureTargets == nil {
			slog.WarnContext(
				ctx,
				"indirect exposure global target loader not wired; skipping aws-global CloudFront/WAFv2 lookup",
				log.ScopeID(input.ScopeID),
				log.GenerationID(input.GenerationID),
			)
		} else if accountID, _, _, parsed := cloudjoin.ParseAWSScopeID(input.ScopeID); parsed {
			globalRes, err := input.GlobalExposureTargets.LoadGlobalExposureTargets(ctx, accountID, input.ScopeID)
			if err != nil {
				return IndirectExposureResult{}, fmt.Errorf("load global indirect exposure targets: %w", err)
			}
			if globalRes.Truncated {
				globalTruncated = true
				slog.WarnContext(
					ctx,
					"aws-global indirect exposure target lookup truncated at store limit",
					log.ScopeID(input.ScopeID),
					log.GenerationID(input.GenerationID),
					slog.Int("loaded_count", len(globalRes.Envelopes)),
				)
			}
			if len(globalRes.Envelopes) > 0 {
				mergedSiblings = append([]facts.Envelope(nil), input.SiblingResources...)
				mergedRels = append([]facts.Envelope(nil), input.RelationshipEnvelopes...)
				for _, env := range globalRes.Envelopes {
					switch env.FactKind {
					case cloud.AWSResourceFactKind:
						mergedSiblings = append(mergedSiblings, env)
					case cloud.AWSRelationshipFactKind:
						mergedRels = append(mergedRels, env)
					}
				}
			}
		}
	}

	if hasCloudFrontDistribution(input.ResourceEnvelopes, mergedSiblings) {
		if input.CloudflareWAF == nil {
			slog.WarnContext(
				ctx,
				"indirect exposure cloudflare waf loader not wired; skipping active cloudflare_waf_ruleset lookup",
				log.ScopeID(input.ScopeID),
				log.GenerationID(input.GenerationID),
			)
		} else {
			cfRes, err := input.CloudflareWAF.LoadCloudflareWAFRulesets(ctx)
			if err != nil {
				return IndirectExposureResult{}, fmt.Errorf("load cloudflare waf rulesets: %w", err)
			}
			if cfRes.Truncated {
				cloudflareWAFTruncated = true
				slog.WarnContext(
					ctx,
					"cloudflare waf ruleset lookup truncated at store limit; unmatched cloudfront waf_posture forced to unknown",
					log.ScopeID(input.ScopeID),
					log.GenerationID(input.GenerationID),
					slog.Int("loaded_count", len(cfRes.Envelopes)),
				)
			}
			if len(cfRes.Envelopes) > 0 {
				seen := make(map[string]struct{}, len(input.AllEnvelopes))
				mergedAll = append(make([]facts.Envelope, 0, len(input.AllEnvelopes)+len(cfRes.Envelopes)), input.AllEnvelopes...)
				for _, env := range input.AllEnvelopes {
					if env.FactID != "" {
						seen[env.FactID] = struct{}{}
					}
				}
				for _, env := range cfRes.Envelopes {
					if env.FactID != "" {
						if _, dup := seen[env.FactID]; dup {
							continue
						}
						seen[env.FactID] = struct{}{}
					}
					mergedAll = append(mergedAll, env)
				}
			}
		}
	}

	if span := trace.SpanFromContext(ctx); span.IsRecording() {
		span.SetAttributes(
			attribute.Bool("indirect_exposure.global_targets_truncated", globalTruncated),
			attribute.Bool("indirect_exposure.cloudflare_waf_truncated", cloudflareWAFTruncated),
		)
	}

	return extractIndirectExposureFromMixedWithTruncation(
		input.ScopeID,
		input.GenerationID,
		input.ResourceEnvelopes,
		mergedSiblings,
		mergedRels,
		mergedAll,
		globalTruncated,
		cloudflareWAFTruncated,
	)
}

func batchNeedsGlobalExposureTargets(resourceEnvelopes, siblingResources []facts.Envelope) bool {
	for _, list := range [][]facts.Envelope{resourceEnvelopes, siblingResources} {
		for _, env := range list {
			if env.FactKind != cloud.AWSResourceFactKind || env.IsTombstone {
				continue
			}
			res, err := schemadecode.DecodeAWSResource(env)
			if err != nil {
				continue
			}
			if len(res.CorrelationAnchors) > 0 {
				return true
			}
			switch strings.TrimSpace(res.ResourceType) {
			case awsv1.ResourceTypeELBv2LoadBalancer,
				awsv1.ResourceTypeELBv2Listener,
				awsv1.ResourceTypeELBv2TargetGroup,
				awsv1.ResourceTypeAutoScalingGroup,
				awsv1.ResourceTypeWAFv2WebACL,
				"aws_cloudfront_distribution",
				"aws_apigateway_rest_api",
				"aws_apigatewayv2_api",
				"aws_apigatewayv2_route",
				"aws_apigatewayv2_integration",
				"aws_apigatewayv2_vpc_link":
				return true
			}
		}
	}
	return false
}

func hasCloudFrontDistribution(resourceEnvelopes, siblingResources []facts.Envelope) bool {
	for _, list := range [][]facts.Envelope{resourceEnvelopes, siblingResources} {
		for _, env := range list {
			if env.FactKind != cloud.AWSResourceFactKind || env.IsTombstone {
				continue
			}
			res, err := schemadecode.DecodeAWSResource(env)
			if err != nil {
				continue
			}
			if strings.TrimSpace(res.ResourceType) == "aws_cloudfront_distribution" {
				return true
			}
		}
	}
	return false
}

// CommitIndirectExposure persists derived EXPOSED_VIA edges and disjoint
// indirect_exposure_* CloudResource node properties under reducer/indirect-exposure.
//
// For cross-generation commits (sameGenRefresh=false), it writes current rows
// before running generation-scoped retraction (generation_id <> $generation_id)
// when skipRetract is false so prior-generation visibility stays gap-free.
// For same-generation refreshes (sameGenRefresh=true), it runs scope-wide
// retraction BEFORE writing when skipRetract is false so shrunk same-generation
// edges and properties are cleared cleanly before rewriting.
func CommitIndirectExposure(
	ctx context.Context,
	writer IndirectExposureWriter,
	scopeID string,
	generationID string,
	skipRetract bool,
	sameGenRefresh bool,
	result IndirectExposureResult,
) error {
	if writer == nil {
		return nil
	}
	if sameGenRefresh && !skipRetract {
		if err := writer.RetractScopeIndirectExposureEdges(ctx, []string{scopeID}, generationID, IndirectExposureEvidenceSource); err != nil {
			return fmt.Errorf("retract scope indirect exposure edges before refresh: %w", err)
		}
		if err := writer.RetractScopeIndirectExposureNodes(ctx, []string{scopeID}, generationID, IndirectExposureEvidenceSource); err != nil {
			return fmt.Errorf("retract scope indirect exposure nodes before refresh: %w", err)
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
	if !sameGenRefresh && !skipRetract {
		if err := writer.RetractIndirectExposureEdges(ctx, []string{scopeID}, generationID, IndirectExposureEvidenceSource); err != nil {
			return fmt.Errorf("retract indirect exposure edges: %w", err)
		}
		if err := writer.RetractIndirectExposureNodes(ctx, []string{scopeID}, generationID, IndirectExposureEvidenceSource); err != nil {
			return fmt.Errorf("retract indirect exposure nodes: %w", err)
		}
	}
	if p, ok := writer.(postureExposureProjecting); ok {
		if err := projectPostureExposureForScope(ctx, p.postureExposureProjector(), "indirect_exposure", scopeID); err != nil {
			return err
		}
	}
	slog.InfoContext(
		ctx, "indirect exposure phase 2 completed",
		log.ScopeID(scopeID),
		log.GenerationID(generationID),
		slog.Int("edge_count", len(result.EdgeRows)),
		slog.Int("node_count", len(result.NodeRows)),
		slog.String("exposure_tiers", formatNodeRowExposureTiers(result.NodeRows)),
		slog.Int("bypass_risk_count", result.BypassRiskCount),
		slog.Int("unresolved_target_count", result.UnresolvedTargets),
		slog.Int("skipped_unhealthy_target_count", result.SkippedUnhealthyTargets),
		slog.Bool("skip_retract", skipRetract),
		slog.Bool("same_gen_refresh", sameGenRefresh),
		slog.Bool("global_exposure_truncated", result.GlobalExposureTruncated),
		slog.Bool("cloudflare_waf_truncated", result.CloudflareWAFTruncated),
	)
	return nil
}
