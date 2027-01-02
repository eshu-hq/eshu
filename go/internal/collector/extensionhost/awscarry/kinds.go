// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"sort"

	carrycontract "github.com/eshu-hq/eshu/go/internal/contract/aws/carry"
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
	exclusionWarning        = "warning facts describe the new generation's own failures and are never carried"
	exclusionServiceAttempt = "service attempt facts record the new generation's own collection outcomes and are never carried"
	// exclusionCloudTrailActivityRetention covers aws_cloudtrail_activity_summary
	// (Arbiter Ruling 4, eshu-hq/eshu#12858): summaries carry personal data
	// (source_ip_address, user_agent, assumed-role session names) retained for
	// the active generation only with no history or carry-forward.
	exclusionCloudTrailActivityRetention = "finding-anchored CloudTrail activity summaries carry personal data retained for the active generation only with no history or carry-forward"
	exclusionNoSchema                    = "no payload schema is registered, so no service key or region is declared"
	// exclusionSSMHostSupersession covers the SSM host inventory kinds
	// (accepted record eshu-hq/eshu#9302, ruling on eshu-hq/eshu#12586). The
	// live claim path emits them under the opt-in ssm_host_inventory service,
	// and a throttled DescribeInstanceInformation discovery call is an
	// ordinary loader failure with its own slice. They are still not carried.
	// reducer/ssmhost supersedes per host and type: only a fresh complete
	// capture newer than the committed one replaces it, so committed graph
	// truth stands through a generation with no host rows, and the host read
	// model reports that host as unknown, or stale once the committed capture
	// is older than its age bound. A carried row would restate a host the
	// claim did not admit and make the read model report a capture this claim
	// never read. Per-host denied, partial, and stale verdicts emit no rows
	// either and never mark a loader failure, so carrying would cover only
	// the discovery case. The fact readers that
	// need these rows in such a generation resolve each host's last complete
	// capture instead (storage/postgres/facts/ssmhost, eshu-hq/eshu#12589).
	// The schemas declare no service key, but that is not the ground: adding
	// one does not make these kinds carryable.
	exclusionSSMHostSupersession = "per-host supersession in reducer/ssmhost keeps committed truth through a generation with no host rows; a carried row would restate a host the claim did not admit"
	// exclusionTrustedAdvisorRegion covers the account-global Trusted
	// Advisor kinds when a claim is not sole-loader (eshu-hq/eshu#12469 ruling
	// K2/K3, eshu-hq/eshu#12482). Their payload region is the flagged
	// resource's region or null, never the region the trustedadvisor loader ran
	// in, so a row can only be carried when attributes.claim_regions proves
	// the failing loader was the sole loader in the claim.
	exclusionTrustedAdvisorRegion = "payload region is the flagged resource's region or null, never the loader region"
	// exclusionCanonicalCloudMirror covers canonical cloud/v1 dual-emitted
	// mirror kinds whose payload schemas make region optional and whose
	// provider-specific aws_* counterparts are carried independently (#13821).
	exclusionCanonicalCloudMirror = "canonical cloud/v1 dual-emitted mirrors make region optional and duplicate provider-specific aws_* kinds carried independently"
)

// kindRule classifies one fact kind:
//   - Standard carried kind: key != "" (matched by payload[key] == slice.service,
//     and payload.region in {slice.region, GlobalRegion} unless slice.SoleLoader).
//   - Sole-loader-only fixed-service kind: soleLoaderService != "" (carries only
//     when slice.SoleLoader && slice.service == soleLoaderService, ignoring
//     payload region; exclusion explains why non-sole-loader claims exclude it).
//   - Permanently excluded kind: key == "" && soleLoaderService == "" &&
//     exclusion != "".
type kindRule struct {
	key               ServiceKey
	soleLoaderService string
	exclusion         string
}

// kindRules is the explicit carry classification. Every kind the fact-kind
// registry lists collector-aws-cloud as a producer of must appear here
// (TestEveryAWSRegistryKindIsClassified). Every carried kind's schema must
// declare its service key and must require a non-null region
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
	cloud.AWSRelationshipFactKind:              {key: ServiceKeyServiceKind},
	cloud.SecurityFindingFactKind:              {key: ServiceKeySourceService},
	cloud.ResourceVulnerabilityPostureFactKind: {key: ServiceKeySourceService},

	cloud.AWSWarningFactKind:                   {exclusion: exclusionWarning},
	cloud.AWSServiceAttemptFactKind:            {exclusion: exclusionServiceAttempt},
	cloud.AWSCloudTrailActivitySummaryFactKind: {exclusion: exclusionCloudTrailActivityRetention},
	cloud.SSMHostApplicationFactKind:           {exclusion: exclusionSSMHostSupersession},
	cloud.SSMHostPlatformFactKind:              {exclusion: exclusionSSMHostSupersession},
	cloud.AWSTagObservationFactKind:            {exclusion: exclusionNoSchema},
	cloud.ResourceFactKind:                     {exclusion: exclusionCanonicalCloudMirror},
	cloud.RelationshipFactKind:                 {exclusion: exclusionCanonicalCloudMirror},
	cloud.DNSRecordFactKind:                    {exclusion: exclusionCanonicalCloudMirror},
	cloud.TagObservationFactKind:               {exclusion: exclusionCanonicalCloudMirror},
	cloud.WarningFactKind:                      {exclusion: exclusionWarning},
	cloud.TrustedAdvisorCheckFactKind:          {soleLoaderService: ServiceTrustedAdvisor, exclusion: exclusionTrustedAdvisorRegion},
	cloud.TrustedAdvisorResourceFactKind:       {soleLoaderService: ServiceTrustedAdvisor, exclusion: exclusionTrustedAdvisorRegion},
}

// KindSelector aliases the Layer 0 carried fact kind selector.
type KindSelector = carrycontract.KindSelector

// Selectors returns the carried kinds (standard and sole-loader-only) and
// their service matchers, sorted by kind so the reader query is deterministic.
func Selectors() []KindSelector {
	selectors := make([]KindSelector, 0, len(kindRules))
	for kind, rule := range kindRules {
		if rule.key == "" && rule.soleLoaderService == "" {
			continue
		}
		selectors = append(selectors, KindSelector{
			FactKind:        kind,
			ServiceKeyField: string(rule.key),
			FixedService:    rule.soleLoaderService,
		})
	}
	sort.Slice(selectors, func(i, j int) bool { return selectors[i].FactKind < selectors[j].FactKind })
	return selectors
}

// serviceKeyFor returns the payload service field of a standard carried kind.
func serviceKeyFor(kind string) (ServiceKey, bool) {
	rule, ok := kindRules[kind]
	if !ok || rule.key == "" {
		return "", false
	}
	return rule.key, true
}

// isSoleLoaderCarriedService reports whether service has fact kinds that carry
// under the sole-loader rule while staying excluded for non-sole-loader claims.
func isSoleLoaderCarriedService(service string) bool {
	if service == "" {
		return false
	}
	for _, rule := range kindRules {
		if rule.soleLoaderService == service {
			return true
		}
	}
	return false
}
