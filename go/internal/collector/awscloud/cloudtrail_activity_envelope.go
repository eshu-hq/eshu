// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscloud

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// CloudTrailActivitySummaryObservation describes one bounded, finding-anchored
// summary of redacted CloudTrail LookupEvents tuples for a single GuardDuty
// finding actor and time window (Arbiter Ruling 4, eshu-hq/eshu#12858).
type CloudTrailActivitySummaryObservation struct {
	Boundary               Boundary
	AnchorFindingUID       string
	AnchorFindingUpdatedAt string
	AnchorKind             string
	AnchorValue            string
	WindowStart            string
	WindowEnd              string
	Events                 []awsv1.CloudTrailActivityEvent
	Truncated              bool
	SourceService          string
	SourceURI              string
	SourceRecordID         string
}

// NewCloudTrailActivitySummaryEnvelope builds the durable
// aws_cloudtrail_activity_summary fact envelope for one finding-anchored
// bounded CloudTrail lookup. It encodes through factschema and validates the
// resulting payload against DecodeAWSCloudTrailActivitySummary so invalid
// bounds or non-ARN resource values fail closed before emission.
func NewCloudTrailActivitySummaryEnvelope(
	observation CloudTrailActivitySummaryObservation,
) (facts.Envelope, error) {
	if err := validateBoundary(observation.Boundary); err != nil {
		return facts.Envelope{}, err
	}
	findingUID := strings.TrimSpace(observation.AnchorFindingUID)
	updatedAt := strings.TrimSpace(observation.AnchorFindingUpdatedAt)
	anchorKind := strings.TrimSpace(observation.AnchorKind)
	anchorValue := strings.TrimSpace(observation.AnchorValue)
	windowStart := strings.TrimSpace(observation.WindowStart)
	windowEnd := strings.TrimSpace(observation.WindowEnd)

	events := observation.Events
	if events == nil {
		events = []awsv1.CloudTrailActivityEvent{}
	}

	summary := awsv1.CloudTrailActivitySummary{
		AccountID:              observation.Boundary.AccountID,
		Region:                 observation.Boundary.Region,
		AnchorFindingUID:       findingUID,
		AnchorFindingUpdatedAt: updatedAt,
		AnchorKind:             anchorKind,
		AnchorValue:            anchorValue,
		WindowStart:            windowStart,
		WindowEnd:              windowEnd,
		Events:                 events,
		Truncated:              observation.Truncated,
		CollectorInstanceID:    boundaryValue(observation.Boundary.CollectorInstanceID),
		SourceService:          stringValuePtr(strings.TrimSpace(observation.SourceService)),
	}

	payload, err := factschema.EncodeAWSCloudTrailActivitySummary(summary)
	if err != nil {
		return facts.Envelope{}, fmt.Errorf("encode aws_cloudtrail_activity_summary payload: %w", err)
	}

	stableKey := facts.StableID(cloud.AWSCloudTrailActivitySummaryFactKind, map[string]any{
		"account_id":                observation.Boundary.AccountID,
		"anchor_finding_uid":        findingUID,
		"anchor_finding_updated_at": updatedAt,
		"anchor_kind":               anchorKind,
		"anchor_value":              anchorValue,
		"region":                    observation.Boundary.Region,
	})

	env := newEnvelope(
		observation.Boundary,
		cloud.AWSCloudTrailActivitySummaryFactKind,
		cloud.AWSCloudTrailActivitySummarySchemaVersion,
		stableKey,
		sourceRecordID(observation.SourceRecordID, findingUID+"@"+updatedAt),
		observation.SourceURI,
		payload,
	)

	if _, err := factschema.DecodeAWSCloudTrailActivitySummary(factschema.Envelope{
		FactKind:      env.FactKind,
		SchemaVersion: env.SchemaVersion,
		Payload:       env.Payload,
	}); err != nil {
		return facts.Envelope{}, fmt.Errorf("validate aws_cloudtrail_activity_summary payload: %w", err)
	}

	return env, nil
}
