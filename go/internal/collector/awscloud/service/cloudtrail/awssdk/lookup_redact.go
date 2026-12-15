// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awssdk

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	cttypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	cloudtrailservice "github.com/eshu-hq/eshu/go/internal/collector/awscloud/service/cloudtrail"
)

// rawCloudTrailEvent intentionally declares ONLY the strictly redacted subset
// of CloudTrail event fields allowed by Arbiter Ruling 4 (#12858).
// requestParameters, responseElements, additionalEventData, and errorMessage
// have no struct fields and are discarded during json.Unmarshal in memory.
type rawCloudTrailEvent struct {
	EventID         string               `json:"eventID"`
	EventTime       string               `json:"eventTime"`
	EventSource     string               `json:"eventSource"`
	EventName       string               `json:"eventName"`
	AWSRegion       string               `json:"awsRegion"`
	SourceIPAddress string               `json:"sourceIPAddress"`
	UserAgent       string               `json:"userAgent"`
	ErrorCode       string               `json:"errorCode"`
	ReadOnly        *bool                `json:"readOnly"`
	UserIdentity    *rawCloudTrailUserID `json:"userIdentity"`
	Resources       []rawCloudTrailRes   `json:"resources"`
}

type rawCloudTrailUserID struct {
	Type           string                   `json:"type"`
	ARN            string                   `json:"arn"`
	PrincipalID    string                   `json:"principalId"`
	AccessKeyID    string                   `json:"accessKeyId"`
	SessionContext *rawCloudTrailSessionCtx `json:"sessionContext"`
}

type rawCloudTrailSessionCtx struct {
	SessionIssuer *rawCloudTrailSessionIssuer `json:"sessionIssuer"`
}

type rawCloudTrailSessionIssuer struct {
	ARN string `json:"arn"`
}

type rawCloudTrailRes struct {
	ARN string `json:"ARN"`
}

func redactCloudTrailEvent(
	raw cttypes.Event,
	fallbackRegion string,
	req cloudtrailservice.ActivityLookupRequest,
) (awsv1.CloudTrailActivityEvent, bool, bool) {
	var parsed rawCloudTrailEvent
	if body := strings.TrimSpace(aws.ToString(raw.CloudTrailEvent)); body != "" {
		// Unmarshal only the redacted allowlist; drop raw JSON immediately.
		// Fail closed on malformed CloudTrailEvent JSON so principal_arn
		// anchors and redacted fields never silently pass through unverified.
		if err := json.Unmarshal([]byte(body), &parsed); err != nil {
			return awsv1.CloudTrailActivityEvent{}, false, false
		}
	}

	if req.AnchorKind == awsv1.CloudTrailAnchorKindPrincipalARN {
		if !matchesPrincipalARNAnchor(req.AnchorValue, parsed.UserIdentity) {
			return awsv1.CloudTrailActivityEvent{}, false, true
		}
	}

	eventID := firstNonEmpty(aws.ToString(raw.EventId), parsed.EventID)
	eventSource := firstNonEmpty(aws.ToString(raw.EventSource), parsed.EventSource)
	eventName := firstNonEmpty(aws.ToString(raw.EventName), parsed.EventName)
	awsRegion := firstNonEmpty(parsed.AWSRegion, fallbackRegion)
	eventTime := resolveEventTime(raw.EventTime, parsed.EventTime)
	if eventID == "" || eventTime == "" || eventSource == "" || eventName == "" || awsRegion == "" {
		return awsv1.CloudTrailActivityEvent{}, false, false
	}

	var (
		userType    *string
		userARN     *string
		principalID *string
		accessKeyID string
	)
	if parsed.UserIdentity != nil {
		userType = optionalString(parsed.UserIdentity.Type)
		userARN = optionalString(parsed.UserIdentity.ARN)
		principalID = optionalString(parsed.UserIdentity.PrincipalID)
		accessKeyID = strings.TrimSpace(parsed.UserIdentity.AccessKeyID)
	}
	accessKeyID = firstNonEmpty(aws.ToString(raw.AccessKeyId), accessKeyID)

	ev := awsv1.CloudTrailActivityEvent{
		EventID:          eventID,
		EventTime:        eventTime,
		EventSource:      eventSource,
		EventName:        eventName,
		AWSRegion:        awsRegion,
		SourceIPAddress:  optionalString(parsed.SourceIPAddress),
		UserAgent:        optionalTruncatedRunes(parsed.UserAgent, awsv1.CloudTrailActivityMaxUserAgentRunes),
		ErrorCode:        optionalString(parsed.ErrorCode),
		ReadOnly:         resolveReadOnly(raw.ReadOnly, parsed.ReadOnly),
		UserIdentityType: userType,
		UserIdentityARN:  userARN,
		PrincipalID:      principalID,
		AccessKeyID:      optionalString(accessKeyID),
		ResourceARNs:     collectRedactedResourceARNs(raw.Resources, parsed.Resources),
	}
	return ev, true, true
}

func matchesPrincipalARNAnchor(anchorARN string, id *rawCloudTrailUserID) bool {
	if id == nil {
		return false
	}
	target := strings.TrimSpace(anchorARN)
	if target == "" {
		return false
	}
	evARN := strings.TrimSpace(id.ARN)
	if evARN != "" && evARN == target {
		return true
	}
	if id.SessionContext != nil && id.SessionContext.SessionIssuer != nil {
		issuerARN := strings.TrimSpace(id.SessionContext.SessionIssuer.ARN)
		return issuerARN != "" && issuerARN == target
	}
	return false
}

func resolveEventTime(sdkTime *time.Time, rawTime string) string {
	if sdkTime != nil && !sdkTime.IsZero() {
		return sdkTime.UTC().Format(time.RFC3339)
	}
	trimmed := strings.TrimSpace(rawTime)
	if trimmed == "" {
		return ""
	}
	if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return parsed.UTC().Format(time.RFC3339)
	}
	return ""
}

func resolveReadOnly(sdkReadOnly *string, parsedReadOnly *bool) *bool {
	if sdkReadOnly != nil {
		if b, err := strconv.ParseBool(strings.TrimSpace(*sdkReadOnly)); err == nil {
			return &b
		}
	}
	if parsedReadOnly != nil {
		b := *parsedReadOnly
		return &b
	}
	return nil
}

func collectRedactedResourceARNs(sdkResources []cttypes.Resource, parsedResources []rawCloudTrailRes) []string {
	seen := make(map[string]struct{}, awsv1.CloudTrailActivityMaxResourceARNs)
	arns := make([]string, 0, awsv1.CloudTrailActivityMaxResourceARNs)
	add := func(candidate string) {
		if len(arns) >= awsv1.CloudTrailActivityMaxResourceARNs {
			return
		}
		trimmed := strings.TrimSpace(candidate)
		if !strings.HasPrefix(trimmed, "arn:") {
			return
		}
		if _, dup := seen[trimmed]; dup {
			return
		}
		seen[trimmed] = struct{}{}
		arns = append(arns, trimmed)
	}
	for _, r := range sdkResources {
		add(aws.ToString(r.ResourceName))
	}
	for _, r := range parsedResources {
		add(r.ARN)
	}
	if len(arns) == 0 {
		return nil
	}
	return arns
}

func optionalString(raw string) *string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func optionalTruncatedRunes(raw string, maxRunes int) *string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	runes := []rune(trimmed)
	if len(runes) > maxRunes {
		trimmed = string(runes[:maxRunes])
	}
	return &trimmed
}
