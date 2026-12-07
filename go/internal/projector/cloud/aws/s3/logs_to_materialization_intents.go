// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package s3

import (
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/factenvelope"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// BuildLogsToMaterializationReducerIntent enqueues one reducer intent that
// projects the scope generation's s3_bucket_posture logging_target_bucket fields
// into canonical LOGS_TO graph edges (issue #1144 PR2). The intent is anchored
// to the first posture fact that has a non-blank logging_target_bucket so the
// reducer claim is stable across reprojections of the same generation, and is
// only enqueued when at least one bucket has access logging enabled
// (logging-disabled-only generations enqueue nothing).
//
// The entity key intentionally matches the AWS resource materialization intent
// ("aws_resource_materialization:<scope>") so the edge handler's readiness gate
// resolves the exact GraphProjectionPhaseCanonicalNodesCommitted row that #805
// PR1 publishes on the cloud_resource_uid keyspace for the same acceptance unit
// — LOGS_TO edges never project before the S3 bucket nodes commit.
func BuildLogsToMaterializationReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstOfKindMatching(cloud.S3BucketPostureFactKind, func(envelope facts.Envelope) bool {
		posture, err := decodeS3BucketPosture(envelope)
		if err != nil {
			return false
		}
		return strings.TrimSpace(derefString(posture.LoggingTargetBucket)) != ""
	})
	if ok {
		return projectorintent.ReducerIntent{
			ScopeID:      scopeID,
			GenerationID: generationID,
			Domain:       reducer.DomainS3LogsToMaterialization,
			EntityKey:    "aws_resource_materialization:" + scopeID,
			Reason:       "s3 bucket access logging observed",
			FactID:       envelope.FactID,
			SourceSystem: projectorintent.SourceSystem(envelope),
		}, true
	}

	unifiedEnv, unifiedOK := firstUnifiedLogSourceEnvelope(lookup)
	if !unifiedOK {
		return projectorintent.ReducerIntent{}, false
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainS3LogsToMaterialization,
		EntityKey:    "aws_resource_materialization:" + scopeID,
		Reason:       "unified forensic logging source observed",
		FactID:       unifiedEnv.FactID,
		SourceSystem: projectorintent.SourceSystem(unifiedEnv),
	}, true
}

func firstUnifiedLogSourceEnvelope(lookup projectorintent.FactLookup) (facts.Envelope, bool) {
	if env, ok := lookup.FirstOfKindMatching(cloud.AWSResourceFactKind, func(envelope facts.Envelope) bool {
		res, err := decodeS3LogsToAWSResource(envelope)
		if err != nil {
			return false
		}
		switch res.ResourceType {
		case awsv1.ResourceTypeELBv2LoadBalancer:
			attr, err := awsv1.DecodeResourceELBv2LoadBalancerAttributes(res)
			return err == nil && attr.AccessLogsS3Enabled != nil && *attr.AccessLogsS3Enabled && strings.TrimSpace(attr.AccessLogsS3Bucket) != ""
		case awsv1.ResourceTypeWAFv2WebACL:
			attr, err := awsv1.DecodeResourceWAFv2WebACLAttributes(res)
			return err == nil && (attr.LoggingEnabled == nil || *attr.LoggingEnabled) && len(attr.LogDestinationARNs) > 0
		case awsv1.ResourceTypeVPCFlowLog:
			attr, err := awsv1.DecodeResourceVPCFlowLogAttributes(res)
			return err == nil && strings.TrimSpace(attr.ResourceID) != "" && (strings.TrimSpace(attr.LogDestination) != "" || strings.TrimSpace(attr.LogGroupName) != "")
		case awsv1.ResourceTypeCloudTrailTrail:
			attr, err := awsv1.DecodeResourceCloudTrailTrailAttributes(res)
			return err == nil && (attr.IsLogging == nil || *attr.IsLogging) && (strings.TrimSpace(attr.S3BucketName) != "" || strings.TrimSpace(attr.CloudWatchLogsLogGroupARN) != "")
		default:
			return false
		}
	}); ok {
		return env, true
	}
	if env, ok := lookup.FirstOfKindMatching(cloud.AWSRelationshipFactKind, func(envelope facts.Envelope) bool {
		rel, err := decodeS3LogsToAWSRelationship(envelope)
		if err != nil {
			return false
		}
		return rel.RelationshipType == "cloudtrail_trail_logs_to_s3_bucket" ||
			rel.RelationshipType == "cloudtrail_trail_logs_to_cloudwatch_logs"
	}); ok {
		return env, true
	}
	return lookup.FirstOfKindMatching(factschema.FactKindCloudflareLogpushJob, func(envelope facts.Envelope) bool {
		job, err := factschema.DecodeCloudflareLogpushJob(factenvelope.FactSchemaFromInternal(envelope))
		return err == nil && job.Enabled && strings.EqualFold(strings.TrimSpace(job.DestinationScheme), "s3") && strings.TrimSpace(derefString(job.DestinationBucket)) != ""
	})
}

// derefString returns the value a *string points at, or "" when it is nil.
// Local per-package copy matching the repo convention of a small
// family-scoped deref helper (e.g. projector root's codegraphDerefString,
// ociDerefString, tfstateDerefString, ec2's derefString) rather than a shared
// one.
func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
