// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package s3logsto

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/factenvelope"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/metric"
)

const unifiedLogsToEvidenceSource = "reducer/unified-logs-to"

// UnifiedLogsToEvidenceSource returns the distinct evidence_source stamp
// emitted by Phase 2 unified forensic LOGS_TO projection.
func UnifiedLogsToEvidenceSource() string {
	return unifiedLogsToEvidenceSource
}

// UnifiedLogsToWriter persists Phase 2 metadata-only LOGS_TO edges across
// ELBv2, WAFv2, VPC Flow Logs, CloudTrail, and Cloudflare Logpush.
type UnifiedLogsToWriter interface {
	WriteUnifiedLogsToEdges(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractUnifiedLogsToEdges(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
}

type unifiedLogsToResult struct {
	Rows        []map[string]any
	Quarantined []factdecode.QuarantinedFact
	Skipped     int
}

type unifiedEdgeKey struct {
	sourceUID string
	targetUID string
}

type unifiedEdgeAccumulator struct {
	sourceUID         string
	targetUID         string
	targetServiceType string
	resolutionMode    string
	resolutionPrio    int
	sourceTypes       map[string]struct{}
	factIDs           map[string]struct{}
}

type unifiedLogsToStats struct {
	edges       int
	skipped     int
	quarantined int
}

func (h S3LogsToMaterializationHandler) handleUnifiedLogsTo(
	ctx context.Context,
	intent reducercontract.Intent,
	envelopes []facts.Envelope,
	skipRetract bool,
) (unifiedLogsToStats, error) {
	if h.UnifiedWriter == nil {
		return unifiedLogsToStats{}, nil
	}
	res, err := ExtractUnifiedLogsToEdgeRows(envelopes)
	if err != nil {
		return unifiedLogsToStats{}, err
	}
	stats := unifiedLogsToStats{
		edges:       len(res.Rows),
		skipped:     res.Skipped,
		quarantined: len(res.Quarantined),
	}
	if len(res.Quarantined) > 0 {
		factdecode.RecordQuarantinedFacts(
			ctx, h.Instruments,
			reducercontract.DomainS3LogsToMaterialization,
			intent.ScopeID, intent.GenerationID, res.Quarantined,
		)
	}
	if !skipRetract {
		if err := h.UnifiedWriter.RetractUnifiedLogsToEdges(
			ctx, []string{intent.ScopeID}, intent.GenerationID, unifiedLogsToEvidenceSource,
		); err != nil {
			return unifiedLogsToStats{}, fmt.Errorf("retract unified logs-to edges: %w", err)
		}
	}
	if len(res.Rows) > 0 {
		if err := h.UnifiedWriter.WriteUnifiedLogsToEdges(
			ctx, res.Rows, intent.ScopeID, intent.GenerationID, unifiedLogsToEvidenceSource,
		); err != nil {
			return unifiedLogsToStats{}, fmt.Errorf("write unified logs-to edges: %w", err)
		}
		h.recordEdgeCounter(ctx, res.Rows)
	}
	if res.Skipped > 0 && h.Instruments != nil && h.Instruments.S3LogsToSkipped != nil {
		h.Instruments.S3LogsToSkipped.Add(ctx, int64(res.Skipped), metric.WithAttributes(
			telemetry.AttrSkipReason("target_unresolved"),
		))
	}
	return stats, nil
}

// ExtractUnifiedLogsToEdgeRows derives bounded metadata-only LOGS_TO edge
// rows from ELBv2, WAFv2, VPC Flow Logs, CloudTrail, and Cloudflare Logpush
// without fabricating missing S3 bucket or CloudWatch log group nodes.
// Note: Cloudflare Logpush projector triggering is deferred until Cloudflare
// canonical node materialization exists; pure extraction remains covered here.
func ExtractUnifiedLogsToEdgeRows(envelopes []facts.Envelope) (unifiedLogsToResult, error) {
	ctx := newUnifiedExtractionContext()
	for _, env := range envelopes {
		if env.IsTombstone {
			continue
		}
		switch env.FactKind {
		case cloud.AWSResourceFactKind:
			res, err := schemadecode.DecodeAWSResource(env)
			if err != nil {
				q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return unifiedLogsToResult{}, fatal
				}
				if ok {
					ctx.quarantined = append(ctx.quarantined, q)
				}
				continue
			}
			ctx.idx.addResource(env.FactID, res)
			ctx.resources = append(ctx.resources, parsedUnifiedResource{env: env, res: res})
		case cloud.AWSRelationshipFactKind:
			ctx.relEnvs = append(ctx.relEnvs, env)
		case factschema.FactKindCloudflareLogpushJob:
			ctx.cfEnvs = append(ctx.cfEnvs, env)
		}
	}

	if err := ctx.processResources(); err != nil {
		return unifiedLogsToResult{}, err
	}
	if err := ctx.processCloudTrailRelationships(); err != nil {
		return unifiedLogsToResult{}, err
	}
	if err := ctx.processCloudflareLogpush(); err != nil {
		return unifiedLogsToResult{}, err
	}

	return unifiedLogsToResult{
		Rows:        buildSortedUnifiedRows(ctx.acc),
		Quarantined: ctx.quarantined,
		Skipped:     ctx.skipped,
	}, nil
}

type unifiedExtractionContext struct {
	idx              *unifiedLogIndex
	resources        []parsedUnifiedResource
	relEnvs          []facts.Envelope
	cfEnvs           []facts.Envelope
	acc              map[unifiedEdgeKey]*unifiedEdgeAccumulator
	disabledTrails   map[string]bool
	activeTrailsByID map[string]parsedUnifiedResource
	quarantined      []factdecode.QuarantinedFact
	skipped          int
}

func newUnifiedExtractionContext() *unifiedExtractionContext {
	return &unifiedExtractionContext{
		idx:              newUnifiedLogIndex(),
		acc:              map[unifiedEdgeKey]*unifiedEdgeAccumulator{},
		disabledTrails:   map[string]bool{},
		activeTrailsByID: map[string]parsedUnifiedResource{},
	}
}

func (c *unifiedExtractionContext) record(srcUID, dstUID, sourceType, targetService, mode, factID string) {
	key := unifiedEdgeKey{sourceUID: srcUID, targetUID: dstUID}
	entry, ok := c.acc[key]
	if !ok {
		entry = &unifiedEdgeAccumulator{
			sourceUID:         srcUID,
			targetUID:         dstUID,
			targetServiceType: targetService,
			resolutionPrio:    99,
			sourceTypes:       map[string]struct{}{},
			factIDs:           map[string]struct{}{},
		}
		c.acc[key] = entry
	}
	entry.sourceTypes[sourceType] = struct{}{}
	if factID != "" {
		entry.factIDs[factID] = struct{}{}
	}
	if p := unifiedResolutionPriority(mode); p < entry.resolutionPrio {
		entry.resolutionPrio = p
		entry.resolutionMode = mode
	}
}

func (c *unifiedExtractionContext) quarantineOrFatal(env facts.Envelope, err error) error {
	q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
	if fatal != nil {
		return fatal
	}
	if ok {
		c.quarantined = append(c.quarantined, q)
	}
	return nil
}

func (c *unifiedExtractionContext) processResources() error {
	for _, item := range c.resources {
		res := item.res
		resID := payloadcore.FirstNonBlank(res.ResourceID, payloadcore.DerefString(res.ARN))
		if resID == "" {
			continue
		}
		srcUID := cloudjoin.CloudResourceUID(res.AccountID, res.Region, res.ResourceType, resID)
		switch res.ResourceType {
		case awsv1.ResourceTypeELBv2LoadBalancer:
			if err := c.processELBv2(item, srcUID); err != nil {
				return err
			}
		case awsv1.ResourceTypeWAFv2WebACL:
			if err := c.processWAFv2(item, srcUID); err != nil {
				return err
			}
		case awsv1.ResourceTypeVPCFlowLog:
			if err := c.processVPCFlowLog(item); err != nil {
				return err
			}
		case awsv1.ResourceTypeCloudTrailTrail:
			if err := c.processCloudTrail(item, resID, srcUID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *unifiedExtractionContext) processELBv2(item parsedUnifiedResource, srcUID string) error {
	attr, err := awsv1.DecodeResourceELBv2LoadBalancerAttributes(item.res)
	if err != nil {
		return c.quarantineOrFatal(item.env, err)
	}
	if attr.AccessLogsS3Enabled == nil || !*attr.AccessLogsS3Enabled || strings.TrimSpace(attr.AccessLogsS3Bucket) == "" {
		return nil
	}
	sourceType, ok := elbv2LogSourceType(attr.LoadBalancerType)
	if !ok {
		c.skipped++
		return nil
	}
	dstUID, mode, resolved := c.idx.resolveS3Target(attr.AccessLogsS3Bucket)
	if !resolved {
		c.skipped++
		return nil
	}
	c.record(srcUID, dstUID, sourceType, "aws_s3_bucket", mode, item.env.FactID)
	return nil
}

func (c *unifiedExtractionContext) processWAFv2(item parsedUnifiedResource, srcUID string) error {
	res := item.res
	attr, err := awsv1.DecodeResourceWAFv2WebACLAttributes(res)
	if err != nil {
		return c.quarantineOrFatal(item.env, err)
	}
	if attr.LoggingEnabled != nil && !*attr.LoggingEnabled {
		return nil
	}
	for _, destARN := range attr.LogDestinationARNs {
		dstUID, targetSvc, mode, resolved := c.idx.resolveAnyDestination(destARN, res.AccountID, res.Region)
		if !resolved {
			c.skipped++
			continue
		}
		c.record(srcUID, dstUID, "waf_logs", targetSvc, mode, item.env.FactID)
	}
	return nil
}

func (c *unifiedExtractionContext) processVPCFlowLog(item parsedUnifiedResource) error {
	res := item.res
	attr, err := awsv1.DecodeResourceVPCFlowLogAttributes(res)
	if err != nil {
		return c.quarantineOrFatal(item.env, err)
	}
	status := strings.ToUpper(strings.TrimSpace(attr.FlowLogStatus))
	if status == "INACTIVE" || status == "DISABLED" {
		return nil
	}
	vpcUID, vpcOK := c.idx.resolveVPC(res.AccountID, res.Region, attr.ResourceID)
	if !vpcOK {
		c.skipped++
		return nil
	}
	rawDest := payloadcore.FirstNonBlank(attr.LogDestination, attr.LogGroupName)
	if rawDest == "" {
		return nil
	}
	dstUID, targetSvc, mode, resolved := c.idx.resolveAnyDestination(rawDest, res.AccountID, res.Region)
	if !resolved {
		c.skipped++
		return nil
	}
	c.record(vpcUID, dstUID, "vpc_flow_logs", targetSvc, mode, item.env.FactID)
	return nil
}

func (c *unifiedExtractionContext) processCloudTrail(item parsedUnifiedResource, resID, srcUID string) error {
	res := item.res
	attr, err := awsv1.DecodeResourceCloudTrailTrailAttributes(res)
	if err != nil {
		return c.quarantineOrFatal(item.env, err)
	}
	trailState := strings.ToLower(strings.TrimSpace(payloadcore.DerefString(res.State)))
	if (attr.IsLogging != nil && !*attr.IsLogging) || trailState == "inactive" || trailState == "stopped" {
		c.disabledTrails[resID] = true
		if arn := payloadcore.DerefStringTrimmed(res.ARN); arn != "" {
			c.disabledTrails[arn] = true
		}
		return nil
	}
	c.activeTrailsByID[resID] = item
	if arn := payloadcore.DerefStringTrimmed(res.ARN); arn != "" {
		c.activeTrailsByID[arn] = item
	}
	if strings.TrimSpace(attr.S3BucketName) != "" {
		if dstUID, mode, ok := c.idx.resolveS3Target(attr.S3BucketName); ok {
			c.record(srcUID, dstUID, "cloudtrail", "aws_s3_bucket", mode, item.env.FactID)
		} else {
			c.skipped++
		}
	}
	if strings.TrimSpace(attr.CloudWatchLogsLogGroupARN) != "" {
		if dstUID, mode, ok := c.idx.resolveCWTarget(attr.CloudWatchLogsLogGroupARN, res.AccountID, res.Region); ok {
			c.record(srcUID, dstUID, "cloudtrail", "aws_cloudwatch_logs_log_group", mode, item.env.FactID)
		} else {
			c.skipped++
		}
	}
	return nil
}

func (c *unifiedExtractionContext) processCloudTrailRelationships() error {
	for _, env := range c.relEnvs {
		rel, err := schemadecode.DecodeAWSRelationship(env)
		if err != nil {
			if fatal := c.quarantineOrFatal(env, err); fatal != nil {
				return fatal
			}
			continue
		}
		if rel.RelationshipType != "cloudtrail_trail_logs_to_s3_bucket" &&
			rel.RelationshipType != "cloudtrail_trail_logs_to_cloudwatch_logs" {
			continue
		}
		srcKey := payloadcore.FirstNonBlank(payloadcore.DerefStringTrimmed(rel.SourceARN), strings.TrimSpace(rel.SourceResourceID))
		if srcKey == "" || c.disabledTrails[srcKey] {
			continue
		}
		trailItem, ok := c.activeTrailsByID[srcKey]
		if !ok {
			c.skipped++
			continue
		}
		trailResID := payloadcore.FirstNonBlank(trailItem.res.ResourceID, payloadcore.DerefString(trailItem.res.ARN))
		srcUID := cloudjoin.CloudResourceUID(trailItem.res.AccountID, trailItem.res.Region, awsv1.ResourceTypeCloudTrailTrail, trailResID)
		targetRef := payloadcore.FirstNonBlank(payloadcore.DerefStringTrimmed(rel.TargetARN), strings.TrimSpace(rel.TargetResourceID))
		if rel.RelationshipType == "cloudtrail_trail_logs_to_s3_bucket" {
			if dstUID, mode, resolved := c.idx.resolveS3Target(targetRef); resolved {
				c.record(srcUID, dstUID, "cloudtrail", "aws_s3_bucket", mode, env.FactID)
			} else {
				c.skipped++
			}
		} else {
			if dstUID, mode, resolved := c.idx.resolveCWTarget(targetRef, rel.AccountID, rel.Region); resolved {
				c.record(srcUID, dstUID, "cloudtrail", "aws_cloudwatch_logs_log_group", mode, env.FactID)
			} else {
				c.skipped++
			}
		}
	}
	return nil
}

func (c *unifiedExtractionContext) processCloudflareLogpush() error {
	for _, env := range c.cfEnvs {
		job, err := factschema.DecodeCloudflareLogpushJob(factenvelope.FactSchemaFromInternal(env))
		if err != nil {
			if fatal := c.quarantineOrFatal(env, err); fatal != nil {
				return fatal
			}
			continue
		}
		if !job.Enabled || !strings.EqualFold(strings.TrimSpace(job.DestinationScheme), "s3") {
			continue
		}
		bucket := payloadcore.DerefStringTrimmed(job.DestinationBucket)
		if bucket == "" {
			continue
		}
		dstUID, mode, resolved := c.idx.resolveS3Target(bucket)
		if !resolved {
			c.skipped++
			continue
		}
		srcUID := c.idx.resolveCloudflareLogpushUID(job)
		c.record(srcUID, dstUID, "cloudflare_logpush", "aws_s3_bucket", mode, env.FactID)
	}
	return nil
}

type parsedUnifiedResource struct {
	env facts.Envelope
	res awsv1.Resource
}
