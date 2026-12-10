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

// cloudResourceVulnerabilityPostureKind is the satellite's inspector2
// vulnerability-posture kind. The factschema module core pins does not ship
// it yet, so it has no constant to reference.
const cloudResourceVulnerabilityPostureKind = "cloud_resource_vulnerability_posture"

// Exclusion reasons for kinds that are never carried.
const (
	exclusionWarning      = "warning facts describe the new generation's own failures and are never carried"
	exclusionNoServiceKey = "payload schema declares no service key, so a row cannot be tied to the failed service without guessing"
	exclusionNoSchema     = "no payload schema is registered, so no service key or region is declared"
)

// kindRule classifies one fact kind. key is empty for an excluded kind,
// which then carries its exclusion reason.
type kindRule struct {
	key       ServiceKey
	exclusion string
	// outsideCoreRegistry marks a carried kind that the AWS satellite emits
	// but the core fact-kind registry and pinned factschema module do not
	// list yet. The pin test fails once the schema ships, so the schema pin
	// takes over.
	outsideCoreRegistry bool
}

// kindRules is the explicit carry classification. Every kind the fact-kind
// registry lists collector-aws-cloud as a producer of must appear here
// (TestEveryAWSRegistryKindIsClassified), and every carried kind's schema
// must declare its service key and region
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
	cloud.SecurityFindingFactKind:             {key: ServiceKeySourceService},
	cloudResourceVulnerabilityPostureKind:     {key: ServiceKeySourceService, outsideCoreRegistry: true},

	cloud.AWSWarningFactKind:         {exclusion: exclusionWarning},
	cloud.AWSRelationshipFactKind:    {exclusion: exclusionNoServiceKey},
	cloud.SSMHostApplicationFactKind: {exclusion: exclusionNoServiceKey},
	cloud.SSMHostPlatformFactKind:    {exclusion: exclusionNoServiceKey},
	cloud.AWSTagObservationFactKind:  {exclusion: exclusionNoSchema},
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
