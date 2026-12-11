// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// BuildCloudSecurityFindingMaterializationReducerIntent builds the single
// scope-generation work item that materializes normalized cloud security
// findings, per-resource vulnerability posture, Trusted Advisor checks and
// resources, and their verified AFFECTS edges whenever at least one
// cloud_security_finding, cloud_resource_vulnerability_posture,
// cloud_trusted_advisor_check, cloud_trusted_advisor_resource, or security /
// organization control-plane resource (GuardDuty detector, Security Hub hub,
// Inspector v2 account, Organizations account, Trusted Advisor account) is
// present in the generation. Triggering on those control-plane facts ensures a
// zero-finding generation still runs lifecycle retraction and preserves
// detector archived counts and account metadata.
func BuildCloudSecurityFindingMaterializationReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	if envelope, ok := lookup.FirstAcrossKinds(
		alwaysTriggerSecurityFindingFact,
		cloud.SecurityFindingFactKind,
		cloud.ResourceVulnerabilityPostureFactKind,
		cloud.TrustedAdvisorCheckFactKind,
		cloud.TrustedAdvisorResourceFactKind,
	); ok {
		return projectorintent.ReducerIntent{
			ScopeID:      scopeID,
			GenerationID: generationID,
			Domain:       reducer.DomainCloudSecurityFindingMaterialization,
			EntityKey:    string(reducer.DomainCloudSecurityFindingMaterialization) + ":" + scopeID,
			Reason:       "cloud security finding facts observed",
			FactID:       envelope.FactID,
			SourceSystem: projectorintent.SourceSystem(envelope),
		}, true
	}
	if envelope, ok := lookup.FirstAcrossKinds(isSecurityFindingCollectorResourceFact, cloud.AWSResourceFactKind); ok {
		return projectorintent.ReducerIntent{
			ScopeID:      scopeID,
			GenerationID: generationID,
			Domain:       reducer.DomainCloudSecurityFindingMaterialization,
			EntityKey:    string(reducer.DomainCloudSecurityFindingMaterialization) + ":" + scopeID,
			Reason:       "cloud security collector or account metadata observed",
			FactID:       envelope.FactID,
			SourceSystem: projectorintent.SourceSystem(envelope),
		}, true
	}
	return projectorintent.ReducerIntent{}, false
}

func alwaysTriggerSecurityFindingFact(facts.Envelope) bool {
	return true
}

func isSecurityFindingCollectorResourceFact(env facts.Envelope) bool {
	if env.Payload == nil {
		return false
	}
	rt, _ := env.Payload["resource_type"].(string)
	switch strings.ToLower(strings.TrimSpace(rt)) {
	case "aws_guardduty_detector",
		"aws_securityhub_hub",
		"aws_inspector2_account",
		"aws_organizations_account",
		"aws_trusted_advisor_account":
		return true
	default:
		return false
	}
}
