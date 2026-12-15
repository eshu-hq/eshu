// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package awssdk adapts AWS SDK CloudTrail responses into the
// scanner-owned metadata records consumed by
// internal/collector/awscloud/service/cloudtrail.
//
// The adapter is the only place that talks to the AWS SDK. It is metadata
// only by construction: the apiClient interface does not expose
// `LookupEvents`, Lake query APIs, or any mutation API. Selector bodies and
// dashboard widget query bodies are reduced to bounded count summaries
// before they reach the scanner contract.
//
// For the opt-in bounded finding-anchored enrichment exception (Arbiter Ruling
// 4, eshu-hq/eshu#12858), LookupClient wraps a separate single-method
// lookupEventsAPIClient interface exposing ONLY LookupEvents (no Lake query or
// mutation APIs), parses raw CloudTrailEvent JSON strictly in memory, drops
// requestParameters/responseElements/additionalEventData/errorMessage, and
// returns only redacted awsv1.CloudTrailActivityEvent tuples.
package awssdk
