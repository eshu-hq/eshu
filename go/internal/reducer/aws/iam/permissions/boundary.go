// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package permissions

import (
	"strings"

	iamv1 "github.com/eshu-hq/eshu-sdk/factschema/iam/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/endpoint/join"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/iam/policy"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/schema"
)

type iamCanPerformBoundaryEvidence struct {
	policyARNs map[string]struct{}
	// statementsByPolicyARN maps a boundary policy ARN to the decoded
	// aws_iam_permission statements that make it up. The boundary policy ARNs
	// themselves come from the out-of-scope aws_iam_permission_boundary kind
	// (still read raw); the statements are the in-scope aws_iam_permission kind,
	// decoded through the seam.
	statementsByPolicyARN map[string][]iamv1.Permission
}

type iamCanPerformBoundaryDecision struct {
	evaluated  bool
	skipReason string
}

func groupIAMCanPerformBoundaryEvidence(
	index join.CloudResourceJoinIndex,
	envelopes []facts.Envelope,
) (map[string]iamCanPerformBoundaryEvidence, []decode.QuarantinedFact, error) {
	byPrincipalUID := make(map[string]iamCanPerformBoundaryEvidence)
	var quarantined []decode.QuarantinedFact
	for _, env := range envelopes {
		if env.IsTombstone {
			continue
		}
		switch env.FactKind {
		case factsidentity.AWSIAMPermissionBoundaryFactKind:
			// aws_iam_permission_boundary is a secrets/IAM-family kind outside this
			// issue's scope; it is read raw for its principal/boundary-policy ARNs.
			principalARN := payload.PayloadString(env.Payload, "principal_arn")
			policyARN := payload.PayloadString(env.Payload, "boundary_policy_arn")
			principalUID, ok := index.ByARN[principalARN]
			if !ok || policyARN == "" {
				continue
			}
			evidence := ensureIAMCanPerformBoundaryEvidence(byPrincipalUID, principalUID)
			evidence.policyARNs[policyARN] = struct{}{}
		case cloud.AWSIAMPermissionFactKind:
			permission, err := schema.DecodeAWSIAMPermission(env)
			if err != nil {
				q, ok, fatal := decode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return nil, nil, fatal
				}
				if ok {
					quarantined = append(quarantined, q)
				}
				continue
			}
			if permission.PolicySource != iamCanPerformPolicySourcePermissionBoundary {
				continue
			}
			policyARN := payload.DerefString(permission.PolicyARN)
			principalUID, ok := index.ByARN[permission.PrincipalARN]
			if !ok || policyARN == "" {
				continue
			}
			evidence := ensureIAMCanPerformBoundaryEvidence(byPrincipalUID, principalUID)
			evidence.statementsByPolicyARN[policyARN] = append(evidence.statementsByPolicyARN[policyARN], permission)
		}
	}
	return byPrincipalUID, quarantined, nil
}

func ensureIAMCanPerformBoundaryEvidence(
	byPrincipalUID map[string]iamCanPerformBoundaryEvidence,
	principalUID string,
) iamCanPerformBoundaryEvidence {
	evidence := byPrincipalUID[principalUID]
	if evidence.policyARNs == nil {
		evidence.policyARNs = make(map[string]struct{})
		evidence.statementsByPolicyARN = make(map[string][]iamv1.Permission)
		byPrincipalUID[principalUID] = evidence
	}
	return evidence
}

func evaluateIAMCanPerformPermissionBoundary(
	evidence iamCanPerformBoundaryEvidence,
	action string,
	resourceARN string,
	resourceType string,
) iamCanPerformBoundaryDecision {
	if len(evidence.policyARNs) == 0 {
		return iamCanPerformBoundaryDecision{}
	}
	for _, policyARN := range sortedCanPerformStringSet(evidence.policyARNs) {
		statements := evidence.statementsByPolicyARN[policyARN]
		if len(statements) == 0 {
			return iamCanPerformBoundaryDecision{evaluated: true, skipReason: iamCanPerformSkipUnresolved}
		}
		decision := evaluateIAMCanPerformBoundaryPolicy(statements, action, resourceARN, resourceType)
		if decision.skipReason != "" {
			return decision
		}
	}
	return iamCanPerformBoundaryDecision{evaluated: true}
}

func evaluateIAMCanPerformBoundaryPolicy(
	statements []iamv1.Permission,
	action string,
	resourceARN string,
	resourceType string,
) iamCanPerformBoundaryDecision {
	sawAllow := false
	sawConditionedDeny := false
	sawConditionedAllow := false
	sawNotActionResourceDeny := false
	sawNotActionResourceAllow := false

	for _, permission := range statements {
		effect := permission.Effect
		if effect != "Allow" && effect != "Deny" {
			continue
		}
		actions := permission.Actions
		hasNotActions := len(permission.NotActions) > 0
		hasNotResources := len(permission.NotResources) > 0
		actionTouched := policy.AllowStatementTouches(actions, action) || hasNotActions
		if !actionTouched {
			continue
		}
		if hasNotActions || hasNotResources {
			if effect == "Deny" {
				sawNotActionResourceDeny = true
			} else {
				sawNotActionResourceAllow = true
			}
			continue
		}
		if !iamCanPerformBoundaryCoversResource(permission.Resources, resourceARN, resourceType) {
			continue
		}
		if payload.DerefBool(permission.HasConditions) {
			if effect == "Deny" {
				sawConditionedDeny = true
			} else {
				sawConditionedAllow = true
			}
			continue
		}
		if effect == "Deny" {
			return iamCanPerformBoundaryDecision{evaluated: true, skipReason: iamCanPerformSkipDeny}
		}
		sawAllow = true
	}

	switch {
	case sawConditionedDeny:
		return iamCanPerformBoundaryDecision{evaluated: true, skipReason: iamCanPerformSkipConditioned}
	case sawNotActionResourceDeny:
		return iamCanPerformBoundaryDecision{evaluated: true, skipReason: iamCanPerformSkipNotActionResource}
	case sawAllow:
		return iamCanPerformBoundaryDecision{evaluated: true}
	case sawConditionedAllow:
		return iamCanPerformBoundaryDecision{evaluated: true, skipReason: iamCanPerformSkipConditioned}
	case sawNotActionResourceAllow:
		return iamCanPerformBoundaryDecision{evaluated: true, skipReason: iamCanPerformSkipNotActionResource}
	default:
		return iamCanPerformBoundaryDecision{evaluated: true, skipReason: iamCanPerformSkipPermissionBoundary}
	}
}

func iamCanPerformBoundaryCoversResource(patterns []string, resourceARN string, _ string) bool {
	if resourceARN == "" || len(patterns) == 0 {
		return false
	}
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		switch {
		case pattern == "*":
			return true
		case pattern == resourceARN:
			return true
		case strings.HasPrefix(pattern, resourceARN+"/"):
			return true
		case policy.GlobMatch(pattern, resourceARN):
			return true
		}
	}
	return false
}
