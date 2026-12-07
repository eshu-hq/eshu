// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// ResourceWAFv2WebACLAttributes is the typed shape of the nested
// Attributes["attributes"] posture and logging metadata fields read off an
// aws_wafv2_web_acl aws_resource fact.
type ResourceWAFv2WebACLAttributes struct {
	Scope              string
	DefaultAction      string
	RuleCount          *int64
	ManagedRuleGroups  []string
	HasL7ManagedRules  *bool
	HasRateLimitRule   *bool
	CustomRuleCount    *int64
	IPSetRuleCount     *int64
	LoggingEnabled     *bool
	LogDestinationARNs []string
}

// DecodeResourceWAFv2WebACLAttributes decodes the nested
// Attributes["attributes"] fields off an already-decoded aws_wafv2_web_acl
// aws_resource Resource.
func DecodeResourceWAFv2WebACLAttributes(resource Resource) (ResourceWAFv2WebACLAttributes, error) {
	nested := nestedAttributes(resource.Attributes)
	scope, err := attributeString(nested, "attributes.scope", "scope")
	if err != nil {
		return ResourceWAFv2WebACLAttributes{}, err
	}
	defaultAction, err := attributeString(nested, "attributes.default_action", "default_action")
	if err != nil {
		return ResourceWAFv2WebACLAttributes{}, err
	}
	ruleCount, err := attributeInt64(nested, "attributes.rule_count", "rule_count")
	if err != nil {
		return ResourceWAFv2WebACLAttributes{}, err
	}
	managedRuleGroups, err := attributeStringSlice(nested, "attributes.managed_rule_groups", "managed_rule_groups")
	if err != nil {
		return ResourceWAFv2WebACLAttributes{}, err
	}
	hasL7, err := attributeBool(nested, "attributes.has_l7_managed_rules", "has_l7_managed_rules")
	if err != nil {
		return ResourceWAFv2WebACLAttributes{}, err
	}
	hasRateLimit, err := attributeBool(nested, "attributes.has_rate_limit_rule", "has_rate_limit_rule")
	if err != nil {
		return ResourceWAFv2WebACLAttributes{}, err
	}
	customRuleCount, err := attributeInt64(nested, "attributes.custom_rule_count", "custom_rule_count")
	if err != nil {
		return ResourceWAFv2WebACLAttributes{}, err
	}
	ipSetRuleCount, err := attributeInt64(nested, "attributes.ip_set_rule_count", "ip_set_rule_count")
	if err != nil {
		return ResourceWAFv2WebACLAttributes{}, err
	}
	loggingEnabled, err := attributeBool(nested, "attributes.logging_enabled", "logging_enabled")
	if err != nil {
		return ResourceWAFv2WebACLAttributes{}, err
	}
	logDestinations, err := attributeStringSlice(nested, "attributes.log_destination_arns", "log_destination_arns")
	if err != nil {
		return ResourceWAFv2WebACLAttributes{}, err
	}
	return ResourceWAFv2WebACLAttributes{
		Scope:              scope,
		DefaultAction:      defaultAction,
		RuleCount:          ruleCount,
		ManagedRuleGroups:  managedRuleGroups,
		HasL7ManagedRules:  hasL7,
		HasRateLimitRule:   hasRateLimit,
		CustomRuleCount:    customRuleCount,
		IPSetRuleCount:     ipSetRuleCount,
		LoggingEnabled:     loggingEnabled,
		LogDestinationARNs: logDestinations,
	}, nil
}

// ResourceOpenSearchDomainAttributes is the typed shape of the nested
// Attributes["attributes"] posture and networking metadata fields read off an
// aws_opensearch_domain aws_resource fact. Master credentials and raw policy
// secrets are intentionally omitted.
type ResourceOpenSearchDomainAttributes struct {
	EngineVersion                   string
	VPCID                           string
	SubnetIDs                       []string
	SecurityGroupIDs                []string
	EndpointType                    string
	FineGrainedAccessControlEnabled *bool
	EnforceHTTPS                    *bool
	NodeToNodeEncryptionEnabled     *bool
	EncryptionAtRestEnabled         *bool
	PublicAccessPossible            *bool
}

// DecodeResourceOpenSearchDomainAttributes decodes the nested
// Attributes["attributes"] fields off an already-decoded aws_opensearch_domain
// aws_resource Resource.
func DecodeResourceOpenSearchDomainAttributes(resource Resource) (ResourceOpenSearchDomainAttributes, error) {
	nested := nestedAttributes(resource.Attributes)
	engineVersion, err := attributeString(nested, "attributes.engine_version", "engine_version")
	if err != nil {
		return ResourceOpenSearchDomainAttributes{}, err
	}
	vpcID, err := attributeString(nested, "attributes.vpc_id", "vpc_id")
	if err != nil {
		return ResourceOpenSearchDomainAttributes{}, err
	}
	subnetIDs, err := attributeStringSlice(nested, "attributes.subnet_ids", "subnet_ids")
	if err != nil {
		return ResourceOpenSearchDomainAttributes{}, err
	}
	sgIDs, err := attributeStringSlice(nested, "attributes.security_group_ids", "security_group_ids")
	if err != nil {
		return ResourceOpenSearchDomainAttributes{}, err
	}
	endpointType, err := attributeString(nested, "attributes.endpoint_type", "endpoint_type")
	if err != nil {
		return ResourceOpenSearchDomainAttributes{}, err
	}
	fgacEnabled, err := attributeBool(nested, "attributes.advanced_security_enabled", "advanced_security_enabled")
	if err != nil {
		return ResourceOpenSearchDomainAttributes{}, err
	}
	enforceHTTPS, err := attributeBool(nested, "attributes.enforce_https", "enforce_https")
	if err != nil {
		return ResourceOpenSearchDomainAttributes{}, err
	}
	nodeToNode, err := attributeBool(nested, "attributes.node_to_node_encryption_on", "node_to_node_encryption_on")
	if err != nil {
		return ResourceOpenSearchDomainAttributes{}, err
	}
	atRest, err := attributeBool(nested, "attributes.encryption_at_rest_enabled", "encryption_at_rest_enabled")
	if err != nil {
		return ResourceOpenSearchDomainAttributes{}, err
	}
	publicAccess, err := attributeBool(nested, "attributes.public_access_possible", "public_access_possible")
	if err != nil {
		return ResourceOpenSearchDomainAttributes{}, err
	}
	return ResourceOpenSearchDomainAttributes{
		EngineVersion:                   engineVersion,
		VPCID:                           vpcID,
		SubnetIDs:                       subnetIDs,
		SecurityGroupIDs:                sgIDs,
		EndpointType:                    endpointType,
		FineGrainedAccessControlEnabled: fgacEnabled,
		EnforceHTTPS:                    enforceHTTPS,
		NodeToNodeEncryptionEnabled:     nodeToNode,
		EncryptionAtRestEnabled:         atRest,
		PublicAccessPossible:            publicAccess,
	}, nil
}

// ResourceVPCFlowLogAttributes is the typed shape of the nested
// Attributes["attributes"] configuration metadata fields read off an
// aws_vpc_flow_log aws_resource fact. Raw flow log payloads are never carried.
type ResourceVPCFlowLogAttributes struct {
	ResourceID         string
	TrafficType        string
	LogDestinationType string
	LogDestination     string
	LogGroupName       string
	FlowLogStatus      string
}

// DecodeResourceVPCFlowLogAttributes decodes the nested
// Attributes["attributes"] fields off an already-decoded aws_vpc_flow_log
// aws_resource Resource.
func DecodeResourceVPCFlowLogAttributes(resource Resource) (ResourceVPCFlowLogAttributes, error) {
	nested := nestedAttributes(resource.Attributes)
	resourceID, err := attributeString(nested, "attributes.resource_id", "resource_id")
	if err != nil {
		return ResourceVPCFlowLogAttributes{}, err
	}
	trafficType, err := attributeString(nested, "attributes.traffic_type", "traffic_type")
	if err != nil {
		return ResourceVPCFlowLogAttributes{}, err
	}
	destType, err := attributeString(nested, "attributes.log_destination_type", "log_destination_type")
	if err != nil {
		return ResourceVPCFlowLogAttributes{}, err
	}
	dest, err := attributeString(nested, "attributes.log_destination", "log_destination")
	if err != nil {
		return ResourceVPCFlowLogAttributes{}, err
	}
	logGroup, err := attributeString(nested, "attributes.log_group_name", "log_group_name")
	if err != nil {
		return ResourceVPCFlowLogAttributes{}, err
	}
	status, err := attributeString(nested, "attributes.flow_log_status", "flow_log_status")
	if err != nil {
		return ResourceVPCFlowLogAttributes{}, err
	}
	return ResourceVPCFlowLogAttributes{
		ResourceID:         resourceID,
		TrafficType:        trafficType,
		LogDestinationType: destType,
		LogDestination:     dest,
		LogGroupName:       logGroup,
		FlowLogStatus:      status,
	}, nil
}

// ResourceCloudTrailTrailAttributes is the typed shape of the nested
// Attributes["attributes"] configuration metadata fields read off an
// aws_cloudtrail_trail aws_resource fact. Raw audit events are never carried.
type ResourceCloudTrailTrailAttributes struct {
	IsMultiRegionTrail        *bool
	IsOrganizationTrail       *bool
	HomeRegion                string
	S3BucketName              string
	S3KeyPrefix               string
	CloudWatchLogsLogGroupARN string
	IsLogging                 *bool
}

// DecodeResourceCloudTrailTrailAttributes decodes the nested
// Attributes["attributes"] fields off an already-decoded aws_cloudtrail_trail
// aws_resource Resource.
func DecodeResourceCloudTrailTrailAttributes(resource Resource) (ResourceCloudTrailTrailAttributes, error) {
	nested := nestedAttributes(resource.Attributes)
	multiRegion, err := attributeBool(nested, "attributes.is_multi_region_trail", "is_multi_region_trail")
	if err != nil {
		return ResourceCloudTrailTrailAttributes{}, err
	}
	orgTrail, err := attributeBool(nested, "attributes.is_organization_trail", "is_organization_trail")
	if err != nil {
		return ResourceCloudTrailTrailAttributes{}, err
	}
	homeRegion, err := attributeString(nested, "attributes.home_region", "home_region")
	if err != nil {
		return ResourceCloudTrailTrailAttributes{}, err
	}
	s3Bucket, err := attributeString(nested, "attributes.s3_bucket_name", "s3_bucket_name")
	if err != nil {
		return ResourceCloudTrailTrailAttributes{}, err
	}
	s3Prefix, err := attributeString(nested, "attributes.s3_key_prefix", "s3_key_prefix")
	if err != nil {
		return ResourceCloudTrailTrailAttributes{}, err
	}
	cwLogGroupARN, err := attributeString(nested, "attributes.cloudwatch_logs_log_group_arn", "cloudwatch_logs_log_group_arn")
	if err != nil {
		return ResourceCloudTrailTrailAttributes{}, err
	}
	isLogging, err := attributeBool(nested, "attributes.logging_enabled", "logging_enabled")
	if err != nil {
		return ResourceCloudTrailTrailAttributes{}, err
	}
	return ResourceCloudTrailTrailAttributes{
		IsMultiRegionTrail:        multiRegion,
		IsOrganizationTrail:       orgTrail,
		HomeRegion:                homeRegion,
		S3BucketName:              s3Bucket,
		S3KeyPrefix:               s3Prefix,
		CloudWatchLogsLogGroupARN: cwLogGroupARN,
		IsLogging:                 isLogging,
	}, nil
}

// ResourceGuardDutyDetectorAttributes is the typed shape of the nested
// Attributes["attributes"] detector configuration metadata fields read off an
// aws_guardduty_detector aws_resource fact. Raw finding bodies are never
// carried.
type ResourceGuardDutyDetectorAttributes struct {
	Status                     string
	FindingPublishingFrequency string
	PublishingDestinationARNs  []string
	PublishingDestinationTypes []string
}

// DecodeResourceGuardDutyDetectorAttributes decodes the nested
// Attributes["attributes"] fields off an already-decoded
// aws_guardduty_detector aws_resource Resource.
func DecodeResourceGuardDutyDetectorAttributes(resource Resource) (ResourceGuardDutyDetectorAttributes, error) {
	nested := nestedAttributes(resource.Attributes)
	status, err := attributeString(nested, "attributes.status", "status")
	if err != nil {
		return ResourceGuardDutyDetectorAttributes{}, err
	}
	frequency, err := attributeString(nested, "attributes.finding_publishing_frequency", "finding_publishing_frequency")
	if err != nil {
		return ResourceGuardDutyDetectorAttributes{}, err
	}
	destARNs, err := attributeStringSlice(nested, "attributes.publishing_destination_arns", "publishing_destination_arns")
	if err != nil {
		return ResourceGuardDutyDetectorAttributes{}, err
	}
	destTypes, err := attributeStringSlice(nested, "attributes.publishing_destination_types", "publishing_destination_types")
	if err != nil {
		return ResourceGuardDutyDetectorAttributes{}, err
	}
	return ResourceGuardDutyDetectorAttributes{
		Status:                     status,
		FindingPublishingFrequency: frequency,
		PublishingDestinationARNs:  destARNs,
		PublishingDestinationTypes: destTypes,
	}, nil
}
