// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"sort"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// ServiceKey names the payload field that holds the AWS service a carried
// fact belongs to.
type ServiceKey string

const (
	// ServiceKeyServiceKind is the service field of aws_* and posture kinds.
	ServiceKeyServiceKind ServiceKey = "service_kind"
	// ServiceKeySourceService is the service field of the security-finding
	// and vulnerability-posture kinds.
	ServiceKeySourceService ServiceKey = "source_service"
)

// regionField is the payload field every carried kind must declare; the
// reader matches it against the failed region and GlobalRegion.
const regionField = "region"

// Exclusion reasons for kinds that are never carried.
const (
	exclusionWarning  = "warning facts describe the new generation's own failures and are never carried"
	exclusionNoSchema = "no payload schema is registered, so no service key or region is declared"
	// exclusionSSMHostLifecycle covers the SSM host inventory kinds
	// (eshu-hq/eshu#12469 ruling K2). The live claim path does not emit them;
	// they come from a per-host capture with its own lifecycle, so a loader
	// failure in a claim says nothing about them.
	exclusionSSMHostLifecycle = "not emitted by the live claim path; per-host capture lifecycle"
	// exclusionTrustedAdvisorRegion covers the account-global Trusted
	// Advisor kinds (ruling K2). Their payload region is the flagged
	// resource's region or null, never the region the trustedadvisor loader
	// ran in, so a row cannot be matched to the failed loader's slice.
	exclusionTrustedAdvisorRegion = "payload region is the flagged resource's region or null, never the loader region"
)

// kindRule classifies one fact kind. key is empty for an excluded kind,
// which then carries its exclusion reason.
type kindRule struct {
	key       ServiceKey
	exclusion string
}

// kindRules is the explicit carry classification. Every kind the fact-kind
// registry lists collector-aws-cloud as a producer of must appear here
// (TestEveryAWSRegistryKindIsClassified). Every carried kind's schema must
// declare its service key, except the named aws_relationship exception, and
// must require a non-null region
// (TestCarryableKindsDeclareServiceKeyAndRegion). Kinds absent from this map
// are never carried.
var kindRules = map[string]kindRule{
	cloud.AWSResourceFactKind:                 {key: ServiceKeyServiceKind},
	cloud.AWSDNSRecordFactKind:                {key: ServiceKeyServiceKind},
	cloud.AWSImageReferenceFactKind:           {key: ServiceKeyServiceKind},
	cloud.AWSSecurityGroupRuleFactKind:        {key: ServiceKeyServiceKind},
	cloud.AWSIAMPermissionFactKind:            {key: ServiceKeyServiceKind},
	cloud.AWSResourcePolicyPermissionFactKind: {key: ServiceKeyServiceKind},
	cloud.EC2InstancePostureFactKind:          {key: ServiceKeyServiceKind},
	cloud.RDSInstancePostureFactKind:          {key: ServiceKeyServiceKind},
	cloud.S3BucketPostureFactKind:             {key: ServiceKeyServiceKind},
	cloud.S3ExternalPrincipalGrantFactKind:    {key: ServiceKeyServiceKind},
	// aws_relationship keeps service_kind at the top level as an additional
	// property: factschema.EncodeAWSRelationship flattens
	// Relationship.Attributes there, and the collector stamps service_kind in
	// Attributes. Its schema does not declare the key, so it is the one named
	// exception in TestCarryableKindsDeclareServiceKeyAndRegion.
	cloud.AWSRelationshipFactKind:              {key: ServiceKeyServiceKind},
	cloud.SecurityFindingFactKind:              {key: ServiceKeySourceService},
	cloud.ResourceVulnerabilityPostureFactKind: {key: ServiceKeySourceService},

	cloud.AWSWarningFactKind:             {exclusion: exclusionWarning},
	cloud.SSMHostApplicationFactKind:     {exclusion: exclusionSSMHostLifecycle},
	cloud.SSMHostPlatformFactKind:        {exclusion: exclusionSSMHostLifecycle},
	cloud.AWSTagObservationFactKind:      {exclusion: exclusionNoSchema},
	cloud.TrustedAdvisorCheckFactKind:    {exclusion: exclusionTrustedAdvisorRegion},
	cloud.TrustedAdvisorResourceFactKind: {exclusion: exclusionTrustedAdvisorRegion},
}

// KindSelector names one carried fact kind and the payload field holding its
// service, for the source reader's predicate.
type KindSelector struct {
	FactKind        string
	ServiceKeyField string
}

// Selectors returns the carried kinds and their service fields, sorted by
// kind so the reader query is deterministic.
func Selectors() []KindSelector {
	selectors := make([]KindSelector, 0, len(kindRules))
	for kind, rule := range kindRules {
		if rule.key == "" {
			continue
		}
		selectors = append(selectors, KindSelector{FactKind: kind, ServiceKeyField: string(rule.key)})
	}
	sort.Slice(selectors, func(i, j int) bool { return selectors[i].FactKind < selectors[j].FactKind })
	return selectors
}

// serviceKeyFor returns the service field of a carried kind.
func serviceKeyFor(kind string) (ServiceKey, bool) {
	rule, ok := kindRules[kind]
	if !ok || rule.key == "" {
		return "", false
	}
	return rule.key, true
}
