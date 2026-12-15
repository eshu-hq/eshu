// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"context"
	"errors"
	"time"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
)

var (
	// ErrLookupPermissionDenied indicates that cloudtrail:LookupEvents was
	// rejected by AWS IAM or SCP policy (AccessDenied / Unauthorized).
	ErrLookupPermissionDenied = errors.New("cloudtrail lookup permission denied")

	// ErrLookupThrottled indicates that cloudtrail:LookupEvents was throttled
	// by AWS CloudTrail (exceeding the non-adjustable 2 TPS per account/region
	// quota or transient service throttling).
	ErrLookupThrottled = errors.New("cloudtrail lookup throttled")
)

// ActivityLookupClient is the dedicated, opt-in CloudTrail LookupEvents read
// surface used ONLY by the bounded finding-anchored enricher.
//
// It is deliberately separate from the metadata-only Client interface in
// types.go so the metadata scanner cannot reach event lookup APIs, and it
// exposes no Lake query methods (StartQuery, GetQueryResults) and no mutation
// APIs. Adapters MUST parse raw CloudTrailEvent JSON in memory, drop it, and
// return only strictly redacted awsv1.CloudTrailActivityEvent tuples.
type ActivityLookupClient interface {
	LookupActivity(ctx context.Context, req ActivityLookupRequest) (ActivityLookupResult, error)
}

// ActivityLookupRequest names one bounded finding-anchored LookupEvents query.
type ActivityLookupRequest struct {
	// AnchorKind is awsv1.CloudTrailAnchorKindAccessKeyID or
	// awsv1.CloudTrailAnchorKindPrincipalARN.
	AnchorKind string
	// AnchorValue is the public access key ID or principal ARN to query.
	AnchorValue string
	// WindowStart is the inclusive UTC start timestamp of the lookup window.
	WindowStart time.Time
	// WindowEnd is the inclusive UTC end timestamp of the lookup window.
	WindowEnd time.Time
	// MaxEvents bounds the number of redacted events returned (clamped to
	// [1, awsv1.CloudTrailActivityMaxEvents]).
	MaxEvents int
}

// ActivityLookupResult carries the bounded, redacted event tuples returned for
// one finding-anchored LookupEvents query.
type ActivityLookupResult struct {
	Events    []awsv1.CloudTrailActivityEvent
	Truncated bool
}

// LookupRateLimiter paces CloudTrail LookupEvents calls strictly below AWS's
// documented non-adjustable 2 TPS per account per Region quota.
type LookupRateLimiter interface {
	Wait(ctx context.Context) error
}
