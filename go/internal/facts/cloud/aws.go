// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"slices"

	"github.com/eshu-hq/eshu/go/internal/facts/contract"
)

const (
	// AWSResourceFactKind identifies one resource reported by an AWS API.
	AWSResourceFactKind = "aws_resource"
	// AWSRelationshipFactKind identifies one relationship reported by AWS APIs.
	AWSRelationshipFactKind = "aws_relationship"
	// AWSTagObservationFactKind identifies one raw AWS tag observation.
	AWSTagObservationFactKind = "aws_tag_observation"
	// AWSDNSRecordFactKind identifies one Route53 DNS record observation.
	AWSDNSRecordFactKind = "aws_dns_record"
	// AWSImageReferenceFactKind identifies one ECR image reference observation.
	AWSImageReferenceFactKind = "aws_image_reference"
	// AWSSecurityGroupRuleFactKind identifies one normalized EC2 security-group
	// ingress or egress rule. It is a derived posture fact distinct from the raw
	// aws_resource security-group-rule observation: each fact carries the single
	// normalized reachability tuple (group, direction, protocol, port range,
	// source) that the reducer projects into network-reachability edges.
	AWSSecurityGroupRuleFactKind = "aws_security_group_rule"
	// AWSIAMPermissionFactKind identifies one derived IAM permission statement.
	//
	// It is the normalized, metadata-only projection of a single IAM policy
	// statement attached to a principal: effect, action set, resource pattern,
	// and a condition summary. It NEVER carries the raw policy JSON body or any
	// condition values. PR1 emits this fact; the reducer graph projection that
	// consumes it ships separately under principal review (issue #1134).
	AWSIAMPermissionFactKind = "aws_iam_permission"
	// AWSResourcePolicyPermissionFactKind identifies one derived
	// resource-based-policy permission statement.
	//
	// It is the resource-side analog of aws_iam_permission: the normalized,
	// metadata-only projection of a single statement from a resource policy
	// attached to an AWS resource (an S3 bucket policy or a KMS key policy). It
	// captures the attached resource identity, the statement effect, the
	// normalized action/resource patterns, a condition-key summary, and the
	// derived grantee principal facts (principal account ids, principal types,
	// public/anonymous, cross-account). It NEVER carries the raw policy JSON
	// body, statement Sid/bodies, or condition values. PR4b of #1134 emits this
	// fact; the resource-policy-aware CAN_PERFORM reducer follow-up consumes it.
	AWSResourcePolicyPermissionFactKind = "aws_resource_policy_permission"
	// AWSWarningFactKind identifies one non-fatal AWS scanner warning.
	AWSWarningFactKind = "aws_warning"
	// AWSServiceAttemptFactKind identifies one AWS service collection attempt
	// for an account and region with a closed outcome ("succeeded", "degraded",
	// or "failed"), distinguishing a clean empty collection from one that did
	// not run (eshu-hq/eshu#12522).
	AWSServiceAttemptFactKind = "aws_service_attempt"
	// AWSCloudTrailActivitySummaryFactKind identifies one bounded,
	// finding-anchored summary of redacted AWS CloudTrail LookupEvents tuples
	// retained for the active generation only (eshu-hq/eshu#12858).
	AWSCloudTrailActivitySummaryFactKind = "aws_cloudtrail_activity_summary"
	// AWSWarningEffectPostureTruncated is the aws_warning attributes.effect of a
	// resource vulnerability posture read the collector cut short (deadline,
	// record budget, or error) while keeping the rows it had read
	// (eshu-hq/eshu#12540). It shares warning_kind loader_failed with a
	// whole-service failure, so a consumer must read the effect: the service's
	// other reads completed.
	AWSWarningEffectPostureTruncated = "posture-truncated"

	// AWSResourceSchemaVersion is the first AWS resource fact schema.
	AWSResourceSchemaVersion = "1.0.0"
	// AWSRelationshipSchemaVersion is the first AWS relationship fact schema.
	AWSRelationshipSchemaVersion = "1.0.0"
	// AWSTagObservationSchemaVersion is the first AWS tag observation schema.
	AWSTagObservationSchemaVersion = "1.0.0"
	// AWSDNSRecordSchemaVersion is the first AWS DNS record schema.
	AWSDNSRecordSchemaVersion = "1.0.0"
	// AWSImageReferenceSchemaVersion is the first AWS image reference schema.
	AWSImageReferenceSchemaVersion = "1.0.0"
	// AWSSecurityGroupRuleSchemaVersion is the first AWS security-group-rule
	// posture fact schema.
	AWSSecurityGroupRuleSchemaVersion = "1.0.0"
	// AWSIAMPermissionSchemaVersion is the first derived IAM permission schema.
	AWSIAMPermissionSchemaVersion = "1.0.0"
	// AWSResourcePolicyPermissionSchemaVersion is the first derived
	// resource-policy permission schema.
	AWSResourcePolicyPermissionSchemaVersion = "1.0.0"
	// AWSWarningSchemaVersion is the first AWS warning fact schema.
	AWSWarningSchemaVersion = "1.0.0"
	// AWSServiceAttemptSchemaVersion is the first AWS service attempt fact schema.
	AWSServiceAttemptSchemaVersion = "1.0.0"
	// AWSCloudTrailActivitySummarySchemaVersion is the first AWS CloudTrail
	// activity summary fact schema.
	AWSCloudTrailActivitySummarySchemaVersion = "1.0.0"
)

var awsFactKinds = []string{
	AWSResourceFactKind,
	AWSRelationshipFactKind,
	AWSTagObservationFactKind,
	AWSDNSRecordFactKind,
	AWSImageReferenceFactKind,
	AWSSecurityGroupRuleFactKind,
	AWSIAMPermissionFactKind,
	AWSResourcePolicyPermissionFactKind,
	AWSWarningFactKind,
	AWSServiceAttemptFactKind,
	AWSCloudTrailActivitySummaryFactKind,
}

var awsSchemaVersions = map[string]string{
	AWSResourceFactKind:                  AWSResourceSchemaVersion,
	AWSRelationshipFactKind:              AWSRelationshipSchemaVersion,
	AWSTagObservationFactKind:            AWSTagObservationSchemaVersion,
	AWSDNSRecordFactKind:                 AWSDNSRecordSchemaVersion,
	AWSImageReferenceFactKind:            AWSImageReferenceSchemaVersion,
	AWSSecurityGroupRuleFactKind:         AWSSecurityGroupRuleSchemaVersion,
	AWSIAMPermissionFactKind:             AWSIAMPermissionSchemaVersion,
	AWSResourcePolicyPermissionFactKind:  AWSResourcePolicyPermissionSchemaVersion,
	AWSWarningFactKind:                   AWSWarningSchemaVersion,
	AWSServiceAttemptFactKind:            AWSServiceAttemptSchemaVersion,
	AWSCloudTrailActivitySummaryFactKind: AWSCloudTrailActivitySummarySchemaVersion,
}

// AWSFactKinds returns the accepted AWS fact kinds in their emission order.
func AWSFactKinds() []string {
	return slices.Clone(awsFactKinds)
}

// AWSSchemaVersion returns the schema version for an AWS fact kind.
func AWSSchemaVersion(factKind string) (string, bool) {
	version, ok := awsSchemaVersions[factKind]
	return version, ok
}

// AWSFamilyDeclaration is the typed fact-family contract declaration for the
// aws family (issue #6629). It is build-time metadata: the
// fact-kind-registry generator discovers it statically and derives
// the registry, shards, and catalog from it.
var AWSFamilyDeclaration = contract.Declare(contract.Family{
	ID:                     "aws",
	FactDir:                "go/internal/facts/cloud",
	OwnerRepository:        "eshu-hq/eshu",
	LifecycleOwner:         "go/internal/facts",
	SchemaVersion:          "1.0.0",
	ReducerDomain:          "aws_cloud_runtime_drift",
	ProjectionHook:         "cloud_asset_resolution",
	AdmissionHook:          "facts.ValidateSchemaVersion",
	ReadSurface:            "GET /api/v0/cloud/inventory",
	TruthProfile:           "provider_gated",
	ProviderKeyIndependent: false,
	Kinds: []contract.Kind{
		{Kind: "aws_cloudtrail_activity_summary", ReadSurface: "GET /api/v0/security/cloudtrail/activity", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/aws_cloudtrail_activity_summary.v1.schema.json", Disposition: "read_only", NoReducerReason: "Consumed by active-generation query read surfaces only; no reducer domain projects CloudTrail events into the graph (Arbiter Ruling 4, eshu-hq/eshu#12858).", NoReducerEvidence: "read-only query surface owned by eshu-api (in-tree security/cloudtrail leaf packages retired after API/collector extraction)"},
		{Kind: "aws_dns_record", ReducerDomain: "dns_record_materialization", ProjectionHook: "dns_record_materialization", ReadSurface: "GET /api/v0/cloud/dns-records", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/aws_dns_record.v1.schema.json"},
		{Kind: "aws_iam_permission", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/aws_iam_permission.v1.schema.json"},
		{Kind: "aws_image_reference", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/aws_image_reference.v1.schema.json"},
		{Kind: "aws_relationship", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/aws_relationship.v1.schema.json"},
		{Kind: "aws_resource", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/aws_resource.v1.schema.json"},
		{Kind: "aws_resource_policy_permission", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/aws_resource_policy_permission.v1.schema.json"},
		{Kind: "aws_security_group_rule", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/aws_security_group_rule.v1.schema.json"},
		{Kind: "aws_service_attempt", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/aws_service_attempt.v1.schema.json"},
		{Kind: "aws_tag_observation", PayloadSchemaDisposition: contract.PayloadSchemaPendingSDKBump, PayloadSchemaReason: "No schema file exists in pinned github.com/eshu-hq/eshu-sdk/factschema@v0.3.0; kind is unconsumed pending SDK schema addition or retirement.", Disposition: "unconsumed", NoReducerReason: "Round-2 verified no real consumer: searches for the kind constant and wire literal across reducer, projector, query, storage, and relationships trees returned no consumption.", NoReducerEvidence: "no-consumer search over reducer, projector, query, and storage trees; kind-disclosure ledger retired with internal/mcp (#13258)"},
		{Kind: "aws_warning", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/aws_warning.v1.schema.json"},
	},
	Producers: []contract.Producer{
		{ID: "collector-aws-cloud", Repository: "eshu-hq/eshu-collector-aws-cloud", Path: ".", PlannedRepository: "", AuthorityMode: "core_issued_grant", Kinds: []string{"aws_cloudtrail_activity_summary", "aws_dns_record", "aws_iam_permission", "aws_image_reference", "aws_relationship", "aws_resource", "aws_resource_policy_permission", "aws_security_group_rule", "aws_service_attempt", "aws_tag_observation", "aws_warning"}},
	},
})
