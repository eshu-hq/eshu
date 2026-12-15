// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awssdk

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscloudtrail "github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	cttypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/smithy-go"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/collector/awscloud"
	cloudtrailservice "github.com/eshu-hq/eshu/go/internal/collector/awscloud/service/cloudtrail"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// maxLookupPagesPerAnchor bounds pagination calls for a single anchor even
// when in-memory principal_arn filtering drops unrelated events returned under
// a shared CloudTrail Username.
const maxLookupPagesPerAnchor = 5

// lookupEventsAPIClient is the dedicated, single-method AWS CloudTrail SDK
// surface used ONLY by the opt-in bounded finding-anchored enricher
// (Arbiter Ruling 4, eshu-hq/eshu#12858).
//
// It intentionally exposes ONLY LookupEvents: no Lake query APIs (StartQuery,
// GetQueryResults, CancelQuery, DescribeQuery, GenerateQuery, ListQueries) and
// no mutation APIs. The existing metadata-only apiClient in client.go stays
// completely separate and excludes LookupEvents.
type lookupEventsAPIClient interface {
	LookupEvents(context.Context, *awscloudtrail.LookupEventsInput, ...func(*awscloudtrail.Options)) (*awscloudtrail.LookupEventsOutput, error)
}

// LookupClient adapts AWS SDK v2 CloudTrail LookupEvents calls into strictly
// redacted awsv1.CloudTrailActivityEvent tuples. Raw CloudTrailEvent JSON is
// parsed in memory inside the adapter and dropped before returning.
type LookupClient struct {
	client      lookupEventsAPIClient
	boundary    awscloud.Boundary
	limiter     cloudtrailservice.LookupRateLimiter
	tracer      trace.Tracer
	instruments *telemetry.Instruments
}

// NewLookupClient builds a dedicated LookupEvents-only CloudTrail SDK adapter
// for one claimed AWS boundary.
func NewLookupClient(
	config aws.Config,
	boundary awscloud.Boundary,
	limiter cloudtrailservice.LookupRateLimiter,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
) *LookupClient {
	return &LookupClient{
		client:      awscloudtrail.NewFromConfig(config),
		boundary:    boundary,
		limiter:     limiter,
		tracer:      tracer,
		instruments: instruments,
	}
}

// LookupActivity executes a bounded CloudTrail LookupEvents query for one
// finding anchor, pacing each AWS SDK call through the configured limiter,
// parsing raw CloudTrailEvent JSON strictly in memory, dropping all sensitive
// payload fields, and capping the returned events to at most
// awsv1.CloudTrailActivityMaxEvents.
func (c *LookupClient) LookupActivity(
	ctx context.Context,
	req cloudtrailservice.ActivityLookupRequest,
) (cloudtrailservice.ActivityLookupResult, error) {
	if c == nil || c.client == nil {
		return cloudtrailservice.ActivityLookupResult{}, fmt.Errorf("cloudtrail lookup client is required")
	}
	attr, err := lookupAttributeForRequest(req)
	if err != nil {
		return cloudtrailservice.ActivityLookupResult{}, err
	}
	if req.WindowStart.IsZero() || req.WindowEnd.IsZero() || req.WindowEnd.Before(req.WindowStart) {
		return cloudtrailservice.ActivityLookupResult{}, fmt.Errorf("invalid cloudtrail lookup window")
	}
	if req.WindowEnd.Sub(req.WindowStart) > awsv1.CloudTrailActivityMaxWindow {
		return cloudtrailservice.ActivityLookupResult{}, fmt.Errorf("cloudtrail lookup window exceeds maximum %s", awsv1.CloudTrailActivityMaxWindow)
	}

	maxEvents := req.MaxEvents
	if maxEvents <= 0 || maxEvents > awsv1.CloudTrailActivityMaxEvents {
		maxEvents = awsv1.CloudTrailActivityMaxEvents
	}

	startUTC := req.WindowStart.UTC()
	endUTC := req.WindowEnd.UTC()
	events := make([]awsv1.CloudTrailActivityEvent, 0, maxEvents)
	var nextToken *string
	truncated := false

	for pageNum := 0; pageNum < maxLookupPagesPerAnchor; pageNum++ {
		if c.limiter != nil {
			if err := c.limiter.Wait(ctx); err != nil {
				return cloudtrailservice.ActivityLookupResult{}, fmt.Errorf("wait cloudtrail lookup rate limiter: %w", err)
			}
		}

		remaining := int32(awsv1.CloudTrailActivityMaxEvents)
		if req.AnchorKind == awsv1.CloudTrailAnchorKindAccessKeyID {
			if rem := maxEvents - len(events); rem > 0 && rem < int(remaining) {
				remaining = int32(rem)
			}
		}

		var page *awscloudtrail.LookupEventsOutput
		err := c.recordLookupCall(ctx, func(callCtx context.Context) error {
			var callErr error
			page, callErr = c.client.LookupEvents(callCtx, &awscloudtrail.LookupEventsInput{
				LookupAttributes: []cttypes.LookupAttribute{attr},
				StartTime:        aws.Time(startUTC),
				EndTime:          aws.Time(endUTC),
				MaxResults:       aws.Int32(remaining),
				NextToken:        nextToken,
			})
			return callErr
		})
		if err != nil {
			return cloudtrailservice.ActivityLookupResult{}, classifyLookupError(err)
		}
		if page == nil {
			break
		}

		for i, rawEv := range page.Events {
			ev, matched, ok := redactCloudTrailEvent(rawEv, c.boundary.Region, req)
			if !ok || !matched {
				continue
			}
			if len(events) >= maxEvents {
				truncated = true
				break
			}
			events = append(events, ev)
			if len(events) >= maxEvents && (i+1 < len(page.Events) || strings.TrimSpace(aws.ToString(page.NextToken)) != "") {
				truncated = true
				break
			}
		}

		if truncated || len(events) >= maxEvents {
			if strings.TrimSpace(aws.ToString(page.NextToken)) != "" {
				truncated = true
			}
			break
		}

		nextToken = page.NextToken
		if strings.TrimSpace(aws.ToString(nextToken)) == "" {
			break
		}
		if pageNum+1 == maxLookupPagesPerAnchor {
			truncated = true
		}
	}

	return cloudtrailservice.ActivityLookupResult{
		Events:    events,
		Truncated: truncated,
	}, nil
}

func (c *LookupClient) recordLookupCall(ctx context.Context, call func(context.Context) error) error {
	const operation = "LookupEvents"
	if c.tracer != nil {
		var span trace.Span
		ctx, span = c.tracer.Start(ctx, telemetry.SpanAWSServicePaginationPage)
		span.SetAttributes(
			telemetry.AttrService(c.boundary.ServiceKind),
			telemetry.AttrAccount(c.boundary.AccountID),
			telemetry.AttrRegion(c.boundary.Region),
			telemetry.AttrOperation(operation),
		)
		defer span.End()
	}
	err := call(ctx)
	result := "success"
	if err != nil {
		result = "error"
	}
	throttled := isLookupThrottleError(err)
	awscloud.RecordAPICall(ctx, awscloud.APICallEvent{
		Boundary:  c.boundary,
		Operation: operation,
		Result:    result,
		Throttled: throttled,
	})
	if c.instruments != nil {
		c.instruments.AWSAPICalls.Add(ctx, 1, metric.WithAttributes(
			telemetry.AttrService(c.boundary.ServiceKind),
			telemetry.AttrAccount(c.boundary.AccountID),
			telemetry.AttrRegion(c.boundary.Region),
			telemetry.AttrOperation(operation),
			telemetry.AttrResult(result),
		))
		if throttled {
			c.instruments.AWSThrottles.Add(ctx, 1, metric.WithAttributes(
				telemetry.AttrService(c.boundary.ServiceKind),
				telemetry.AttrAccount(c.boundary.AccountID),
				telemetry.AttrRegion(c.boundary.Region),
			))
		}
	}
	return err
}

func lookupAttributeForRequest(req cloudtrailservice.ActivityLookupRequest) (cttypes.LookupAttribute, error) {
	val := strings.TrimSpace(req.AnchorValue)
	if val == "" {
		return cttypes.LookupAttribute{}, fmt.Errorf("cloudtrail lookup anchor_value is required")
	}
	switch req.AnchorKind {
	case awsv1.CloudTrailAnchorKindAccessKeyID:
		return cttypes.LookupAttribute{
			AttributeKey:   cttypes.LookupAttributeKeyAccessKeyId,
			AttributeValue: aws.String(val),
		}, nil
	case awsv1.CloudTrailAnchorKindPrincipalARN:
		username := extractLookupUsername(val)
		if username == "" {
			return cttypes.LookupAttribute{}, fmt.Errorf("cloudtrail lookup principal_arn %q yields empty username", val)
		}
		return cttypes.LookupAttribute{
			AttributeKey:   cttypes.LookupAttributeKeyUsername,
			AttributeValue: aws.String(username),
		}, nil
	default:
		return cttypes.LookupAttribute{}, fmt.Errorf("unsupported cloudtrail lookup anchor_kind %q", req.AnchorKind)
	}
}

// extractLookupUsername maps an AWS IAM or STS principal ARN to the Username
// lookup key CloudTrail indexes on LookupEvents.
func extractLookupUsername(principalARN string) string {
	trimmed := strings.TrimSpace(principalARN)
	if !strings.HasPrefix(trimmed, "arn:") {
		return trimmed
	}
	parts := strings.SplitN(trimmed, ":", 6)
	if len(parts) < 6 {
		return trimmed
	}
	resource := strings.TrimSpace(parts[5])
	if resource == "root" {
		return "root"
	}
	if idx := strings.LastIndex(resource, "/"); idx >= 0 && idx+1 < len(resource) {
		return strings.TrimSpace(resource[idx+1:])
	}
	return resource
}

func classifyLookupError(err error) error {
	if err == nil {
		return nil
	}
	if isLookupPermissionDeniedError(err) {
		return fmt.Errorf("cloudtrail LookupEvents: %w: %w", cloudtrailservice.ErrLookupPermissionDenied, err)
	}
	if isLookupThrottleError(err) {
		return fmt.Errorf("cloudtrail LookupEvents: %w: %w", cloudtrailservice.ErrLookupThrottled, err)
	}
	return fmt.Errorf("cloudtrail LookupEvents: %w", err)
}

func isLookupPermissionDeniedError(err error) bool {
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	code := strings.ToLower(strings.TrimSpace(apiErr.ErrorCode()))
	return code == "accessdenied" ||
		code == "accessdeniedexception" ||
		code == "unauthorizedoperation" ||
		code == "unauthorizedexception"
}

func isLookupThrottleError(err error) bool {
	if isThrottleError(err) {
		return true
	}
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(apiErr.ErrorCode()), "SlowDown")
}

// Compile-time guards: LookupClient satisfies ActivityLookupClient, and the
// real AWS SDK CloudTrail client satisfies the single-method lookup interface.
var _ cloudtrailservice.ActivityLookupClient = (*LookupClient)(nil)

var _ lookupEventsAPIClient = (*awscloudtrail.Client)(nil)
