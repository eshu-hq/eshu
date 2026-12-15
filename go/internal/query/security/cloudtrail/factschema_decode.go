// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
)

// decodeAWSCloudTrailActivitySummary decodes one active-generation
// aws_cloudtrail_activity_summary payload through the typed factschema seam.
func decodeAWSCloudTrailActivitySummary(payload map[string]any) (awsv1.CloudTrailActivitySummary, error) {
	return factschema.DecodeAWSCloudTrailActivitySummary(factschema.Envelope{
		FactKind:      factschema.FactKindAWSCloudTrailActivitySummary,
		SchemaVersion: "1.0.0",
		Payload:       payload,
	})
}
