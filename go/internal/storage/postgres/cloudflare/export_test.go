// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

const (
	// LoadOriginCandidateWatermarkSQL exposes the committed-origin watermark SQL for live EXPLAIN tests.
	LoadOriginCandidateWatermarkSQL = loadOriginCandidateWatermarkSQL
	// LoadOriginEndpointCandidatesSQL exposes Step 1 SQL for live EXPLAIN tests.
	LoadOriginEndpointCandidatesSQL = loadOriginEndpointCandidatesSQL
	// LoadMatchedOriginListenersAndSGSQL exposes Step 2a SQL for live EXPLAIN tests.
	LoadMatchedOriginListenersAndSGSQL = loadMatchedOriginListenersAndSGSQL
	// LoadMatchedALBListenerRulesSQL exposes Step 2b SQL for live EXPLAIN tests.
	LoadMatchedALBListenerRulesSQL = loadMatchedALBListenerRulesSQL
)

var (
	// AWSOriginEndpointResourceTypes exposes Step 1 AWS resource filter for live EXPLAIN tests.
	AWSOriginEndpointResourceTypes = append([]string(nil), awsOriginEndpointResourceTypes...)
	// GCPOriginAssetTypes exposes Step 1 GCP asset filter for live EXPLAIN tests.
	GCPOriginAssetTypes = append([]string(nil), gcpOriginAssetTypes...)
)
