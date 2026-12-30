// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	cloudjoin "github.com/eshu-hq/eshu/go/internal/reducer/aws/endpoint/join"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

// BuildCloudSecurityFindingMaterializationReducerIntent builds the single
// scope-generation work item that materializes normalized cloud security
// findings, per-resource vulnerability posture, Trusted Advisor checks and
// resources, and their verified AFFECTS edges whenever at least one
// cloud_security_finding, cloud_resource_vulnerability_posture,
// cloud_trusted_advisor_check, cloud_trusted_advisor_resource, security /
// organization control-plane resource (GuardDuty detector, Security Hub hub,
// Inspector v2 account, Organizations account, Trusted Advisor account),
// aws_warning naming a covered service (a finding service or trustedadvisor),
// or succeeded aws_service_attempt naming a finding service (guardduty,
// securityhub, or inspector2) is present in the generation.
// Triggering on control-plane facts ensures a zero-finding generation still
// runs lifecycle retraction and preserves detector archived counts and account
// metadata; triggering on a warning retracts a service that was denied,
// skipped, or expired past the transient carry bound; triggering on a
// succeeded finding-service attempt retracts a service that completed cleanly
// with zero findings and no control-plane resource (for example GuardDuty with
// zero detectors, eshu-hq/eshu#12522).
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
	account, _, slice, _ := cloudjoin.ParseAWSScopeID(scopeID)
	coversScope := func(env facts.Envelope) bool { return isFindingServiceWarningFact(env, account, slice) }
	if envelope, ok := lookup.FirstOfKindMatching(cloud.AWSWarningFactKind, coversScope); ok {
		return projectorintent.ReducerIntent{
			ScopeID:      scopeID,
			GenerationID: generationID,
			Domain:       reducer.DomainCloudSecurityFindingMaterialization,
			EntityKey:    string(reducer.DomainCloudSecurityFindingMaterialization) + ":" + scopeID,
			Reason:       "cloud security finding service warning observed",
			FactID:       envelope.FactID,
			SourceSystem: projectorintent.SourceSystem(envelope),
		}, true
	}
	attemptCoversScope := func(env facts.Envelope) bool { return isFindingServiceAttemptFact(env, account, slice) }
	if envelope, ok := lookup.FirstOfKindMatching(cloud.AWSServiceAttemptFactKind, attemptCoversScope); ok {
		return projectorintent.ReducerIntent{
			ScopeID:      scopeID,
			GenerationID: generationID,
			Domain:       reducer.DomainCloudSecurityFindingMaterialization,
			EntityKey:    string(reducer.DomainCloudSecurityFindingMaterialization) + ":" + scopeID,
			Reason:       "cloud security finding service attempt succeeded",
			FactID:       envelope.FactID,
			SourceSystem: projectorintent.SourceSystem(envelope),
		}, true
	}
	return projectorintent.ReducerIntent{}, false
}

// isFindingServiceAttemptFact accepts a live, decodable aws_service_attempt
// for the scope's account whose outcome is succeeded and whose service_kind
// names a finding service covered by the scope's slice. Failed, degraded,
// non-finding, foreign-account, slice-mismatched, tombstoned, and undecodable
// attempts never schedule a pass.
func isFindingServiceAttemptFact(env facts.Envelope, account, slice string) bool {
	if env.IsTombstone {
		return false
	}
	attempt, err := decodeSecurityFindingAWSServiceAttempt(env)
	if err != nil || attempt.Outcome != awsv1.AttemptOutcomeSucceeded ||
		!secfinding.WarningAccountMatches(attempt.AccountID, account) {
		return false
	}
	service, ok := secfinding.FindingAttemptCoverageService(attempt.ServiceKind)
	return ok && secfinding.WarningCoversSlice(service, slice)
}

// isFindingServiceWarningFact accepts a warning the finding reducer will read
// on a scope with the given account and service slice: live, decodable, for
// the scope's account, and naming a covered service (a finding service or
// trustedadvisor) the slice covers. The
// reducer counts it as that service's coverage, except an Inspector2
// posture-truncated warning, which covers no finding service but still makes
// the pass replace the posture set, and a transient trustedadvisor warning,
// which covers nothing and so schedules no pass. Both sides share
// IsTransientTrustedAdvisorErrorClass, so a warning that schedules a pass
// is a warning the pass counts. A warning that does not decode must not
// schedule a pass, because the reducer would not count it, see an empty
// generation, and retract every finding service.
func isFindingServiceWarningFact(env facts.Envelope, account, slice string) bool {
	if env.IsTombstone {
		return false
	}
	warning, err := decodeSecurityFindingAWSWarning(env)
	if err != nil || warning.ServiceKind == nil || !secfinding.WarningAccountMatches(warning.AccountID, account) {
		return false
	}
	service, ok := secfinding.WarningCoverageService(*warning.ServiceKind)
	if !ok || !secfinding.WarningCoversSlice(service, slice) {
		return false
	}
	// A transient TA warning is not coverage (eshu-hq/eshu#12523), so it
	// must not schedule a pass the reducer would read as empty. Single-region
	// sole-loader claims (#12482) carry prior TA facts under the carry age
	// bound (triggering via TA facts above), while multi-region/unattributed
	// claims still do not carry TA, so this exclusion remains in place.
	if service == "trustedadvisor" && warning.ErrorClass != nil &&
		secfinding.IsTransientTrustedAdvisorErrorClass(*warning.ErrorClass) {
		return false
	}
	return true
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
