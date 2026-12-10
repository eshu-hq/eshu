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
	exclusionWarning      = "warning facts describe the new generation's own failures and are never carried"
	exclusionNoServiceKey = "payload schema declares no service key, so a row cannot be tied to the failed service without guessing"
	exclusionNoSchema     = "no payload schema is registered, so no service key or region is declared"
	// exclusionGlobalOptionalRegion covers the account-global Trusted
	// Advisor kinds. Their payload has no loader service field (aws_service
	// names the service a check is about, not the trustedadvisor loader) and
	// region is optional and nullable, so a row can be tied neither to the
	// failed loader nor to the warning's region or aws-global.
	exclusionGlobalOptionalRegion = "account-global kind with no loader service field and an optional, nullable region, so a row cannot be tied to the failed service and region"
)

// kindRule classifies one fact kind. key is empty for an excluded kind,
// which then carries its exclusion reason.
type kindRule struct {
	key       ServiceKey
	exclusion string
}

// kindRules is the explicit carry classification. Every kind the fact-kind
// registry lists collector-aws-cloud as a producer of must appear here
// (TestEveryAWSRegistryKindIsClassified), and every carried kind's schema
// must require a non-null service key and region
// (TestCarryableKindsDeclareServiceKeyAndRegion). Kinds absent from this map
// are never carried.
var kindRules = map[string]kindRule{
	cloud.AWSResourceFactKind:                  {key: ServiceKeyServiceKind},
	cloud.AWSDNSRecordFactKind:                 {key: ServiceKeyServiceKind},
	cloud.AWSImageReferenceFactKind:            {key: ServiceKeyServiceKind},
	cloud.AWSSecurityGroupRuleFactKind:         {key: ServiceKeyServiceKind},
	cloud.AWSIAMPermissionFactKind:             {key: ServiceKeyServiceKind},
	cloud.AWSResourcePolicyPermissionFactKind:  {key: ServiceKeyServiceKind},
	cloud.EC2InstancePostureFactKind:           {key: ServiceKeyServiceKind},
	cloud.RDSInstancePostureFactKind:           {key: ServiceKeyServiceKind},
	cloud.S3BucketPostureFactKind:              {key: ServiceKeyServiceKind},
	cloud.S3ExternalPrincipalGrantFactKind:     {key: ServiceKeyServiceKind},
	cloud.SecurityFindingFactKind:              {key: ServiceKeySourceService},
	cloud.ResourceVulnerabilityPostureFactKind: {key: ServiceKeySourceService},

	cloud.AWSWarningFactKind:             {exclusion: exclusionWarning},
	cloud.AWSRelationshipFactKind:        {exclusion: exclusionNoServiceKey},
	cloud.SSMHostApplicationFactKind:     {exclusion: exclusionNoServiceKey},
	cloud.SSMHostPlatformFactKind:        {exclusion: exclusionNoServiceKey},
	cloud.AWSTagObservationFactKind:      {exclusion: exclusionNoSchema},
	cloud.TrustedAdvisorCheckFactKind:    {exclusion: exclusionGlobalOptionalRegion},
	cloud.TrustedAdvisorResourceFactKind: {exclusion: exclusionGlobalOptionalRegion},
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
