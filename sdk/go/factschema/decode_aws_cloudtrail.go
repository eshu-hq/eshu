// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	awsv1 "github.com/eshu-hq/eshu/sdk/go/factschema/aws/v1"
)

// DecodeAWSCloudTrailActivitySummary decodes env.Payload into the latest
// awsv1.CloudTrailActivitySummary struct for the
// "aws_cloudtrail_activity_summary" fact kind, dispatching on
// env.SchemaVersion major per Contract System v1 §3.2 and strictly validating
// required non-blank identity fields, the closed anchor_kind enum, RFC3339
// timestamps, and the event/user-agent/resource-ARN caps. Callers receive
// either the validated struct or a classified *DecodeError; they must never
// substitute a zero-value struct on error.
func DecodeAWSCloudTrailActivitySummary(env Envelope) (awsv1.CloudTrailActivitySummary, error) {
	summary, err := decodeLatestMajor[awsv1.CloudTrailActivitySummary](FactKindAWSCloudTrailActivitySummary, env)
	if err != nil {
		return awsv1.CloudTrailActivitySummary{}, err
	}
	if err := validateAWSCloudTrailActivitySummary(summary); err != nil {
		return awsv1.CloudTrailActivitySummary{}, err
	}
	return summary, nil
}

// EncodeAWSCloudTrailActivitySummary marshals an
// awsv1.CloudTrailActivitySummary into the map[string]any payload shape an
// Envelope carries. It is the inverse of DecodeAWSCloudTrailActivitySummary
// for schema-version-1 payloads. A nil Events slice is normalized to an empty
// slice so the required "events" key always encodes as [] rather than null.
func EncodeAWSCloudTrailActivitySummary(summary awsv1.CloudTrailActivitySummary) (map[string]any, error) {
	if summary.Events == nil {
		summary.Events = []awsv1.CloudTrailActivityEvent{}
	}
	return encodeDirectPayload(summary)
}

func validateAWSCloudTrailActivitySummary(summary awsv1.CloudTrailActivitySummary) error {
	const kind = FactKindAWSCloudTrailActivitySummary
	for _, req := range []struct{ field, value string }{
		{"account_id", summary.AccountID},
		{"region", summary.Region},
		{"anchor_finding_uid", summary.AnchorFindingUID},
		{"anchor_finding_updated_at", summary.AnchorFindingUpdatedAt},
		{"anchor_value", summary.AnchorValue},
	} {
		if err := validateRequiredNonBlank(kind, req.field, req.value); err != nil {
			return err
		}
	}

	switch summary.AnchorKind {
	case awsv1.CloudTrailAnchorKindAccessKeyID, awsv1.CloudTrailAnchorKindPrincipalARN:
	default:
		return invalidFieldDecodeError(kind, "anchor_kind", fmt.Errorf("invalid value %q", summary.AnchorKind))
	}

	windowStart, err := parseRequiredRFC3339(kind, "window_start", summary.WindowStart)
	if err != nil {
		return err
	}
	windowEnd, err := parseRequiredRFC3339(kind, "window_end", summary.WindowEnd)
	if err != nil {
		return err
	}
	if windowEnd.Before(windowStart) {
		return invalidFieldDecodeError(kind, "window_end", errors.New("must not precede window_start"))
	}
	if windowEnd.Sub(windowStart) > awsv1.CloudTrailActivityMaxWindow {
		return invalidFieldDecodeError(
			kind,
			"window_end",
			fmt.Errorf("window exceeds maximum of %s", awsv1.CloudTrailActivityMaxWindow),
		)
	}

	if len(summary.Events) > awsv1.CloudTrailActivityMaxEvents {
		return invalidFieldDecodeError(
			kind,
			"events",
			fmt.Errorf("exceeds maximum of %d events (got %d)", awsv1.CloudTrailActivityMaxEvents, len(summary.Events)),
		)
	}

	for i, ev := range summary.Events {
		if err := validateAWSCloudTrailActivityEvent(kind, i, ev); err != nil {
			return err
		}
	}
	return nil
}

func validateAWSCloudTrailActivityEvent(kind string, index int, ev awsv1.CloudTrailActivityEvent) error {
	prefix := fmt.Sprintf("events[%d].", index)
	for _, req := range []struct{ field, value string }{
		{prefix + "event_id", ev.EventID},
		{prefix + "event_source", ev.EventSource},
		{prefix + "event_name", ev.EventName},
		{prefix + "aws_region", ev.AWSRegion},
	} {
		if err := validateRequiredNonBlank(kind, req.field, req.value); err != nil {
			return err
		}
	}
	if _, err := parseRequiredRFC3339(kind, prefix+"event_time", ev.EventTime); err != nil {
		return err
	}
	if ev.UserAgent != nil {
		if runes := utf8.RuneCountInString(*ev.UserAgent); runes > awsv1.CloudTrailActivityMaxUserAgentRunes {
			return invalidFieldDecodeError(
				kind,
				prefix+"user_agent",
				fmt.Errorf("exceeds maximum of %d runes (got %d)", awsv1.CloudTrailActivityMaxUserAgentRunes, runes),
			)
		}
	}
	if len(ev.ResourceARNs) > awsv1.CloudTrailActivityMaxResourceARNs {
		return invalidFieldDecodeError(
			kind,
			prefix+"resource_arns",
			fmt.Errorf("exceeds maximum of %d resource ARNs (got %d)", awsv1.CloudTrailActivityMaxResourceARNs, len(ev.ResourceARNs)),
		)
	}
	for j, arn := range ev.ResourceARNs {
		trimmed := strings.TrimSpace(arn)
		if trimmed == "" {
			return invalidFieldDecodeError(kind, fmt.Sprintf("%sresource_arns[%d]", prefix, j), errors.New("must be non-empty"))
		}
		if !strings.HasPrefix(trimmed, "arn:") {
			return invalidFieldDecodeError(kind, fmt.Sprintf("%sresource_arns[%d]", prefix, j), errors.New(`must be an AWS ARN with "arn:" prefix`))
		}
	}
	return nil
}

func parseRequiredRFC3339(factKind, field, raw string) (time.Time, error) {
	if strings.TrimSpace(raw) == "" {
		return time.Time{}, invalidFieldDecodeError(factKind, field, errors.New("must be non-empty"))
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, invalidFieldDecodeError(factKind, field, fmt.Errorf("must be RFC3339 timestamp: %w", err))
	}
	return parsed, nil
}
