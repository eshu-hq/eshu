// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	awsv1 "github.com/eshu-hq/eshu/sdk/go/factschema/aws/v1"
	"github.com/eshu-hq/eshu/sdk/go/factschema/fixturepack"
)

func TestAWSCloudTrailActivitySummarySchemaPinsShapeAndRedaction(t *testing.T) {
	t.Parallel()

	raw, ok := SchemaBytes(FactKindAWSCloudTrailActivitySummary)
	if !ok {
		t.Fatal("SchemaBytes(aws_cloudtrail_activity_summary) ok = false, want true")
	}
	packed, ok := fixturepack.SchemaFor(FactKindAWSCloudTrailActivitySummary)
	if !ok {
		t.Fatal("fixturepack.SchemaFor(aws_cloudtrail_activity_summary) ok = false, want true")
	}
	if !bytes.Equal(raw, packed) {
		t.Fatal("SchemaBytes differs from fixturepack.SchemaFor")
	}

	var schema struct {
		Required   []string `json:"required"`
		Properties map[string]struct {
			Enum   []any  `json:"enum"`
			Format string `json:"format"`
			Items  *struct {
				Required   []string `json:"required"`
				Properties map[string]struct {
					Format string `json:"format"`
				} `json:"properties"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("json.Unmarshal(schema): %v", err)
	}

	wantEnum := []any{
		awsv1.CloudTrailAnchorKindAccessKeyID,
		awsv1.CloudTrailAnchorKindPrincipalARN,
	}
	if got := schema.Properties["anchor_kind"].Enum; !reflect.DeepEqual(got, wantEnum) {
		t.Fatalf("anchor_kind enum = %#v, want %#v", got, wantEnum)
	}
	for _, ts := range []string{"window_start", "window_end"} {
		if got := schema.Properties[ts].Format; got != "date-time" {
			t.Fatalf("%s format = %q, want date-time", ts, got)
		}
	}
	wantTopProps := []string{
		"account_id",
		"anchor_finding_uid",
		"anchor_finding_updated_at",
		"anchor_kind",
		"anchor_value",
		"collector_instance_id",
		"events",
		"region",
		"source_service",
		"truncated",
		"window_end",
		"window_start",
	}
	if got := slices.Sorted(maps.Keys(schema.Properties)); !reflect.DeepEqual(got, wantTopProps) {
		t.Fatalf("top-level properties = %v, want %v", got, wantTopProps)
	}
	wantTopReq := []string{
		"account_id",
		"anchor_finding_uid",
		"anchor_finding_updated_at",
		"anchor_kind",
		"anchor_value",
		"events",
		"region",
		"truncated",
		"window_end",
		"window_start",
	}
	if got := slices.Sorted(slices.Values(schema.Required)); !reflect.DeepEqual(got, wantTopReq) {
		t.Fatalf("top-level required = %v, want %v", got, wantTopReq)
	}

	items := schema.Properties["events"].Items
	if items == nil {
		t.Fatal("events.items is nil")
	}
	if got := items.Properties["event_time"].Format; got != "date-time" {
		t.Fatalf("events.items.event_time format = %q, want date-time", got)
	}
	wantEventProps := []string{
		"access_key_id",
		"aws_region",
		"error_code",
		"event_id",
		"event_name",
		"event_source",
		"event_time",
		"principal_id",
		"read_only",
		"resource_arns",
		"source_ip_address",
		"user_agent",
		"user_identity_arn",
		"user_identity_type",
	}
	if got := slices.Sorted(maps.Keys(items.Properties)); !reflect.DeepEqual(got, wantEventProps) {
		t.Fatalf("events.items properties = %v, want %v", got, wantEventProps)
	}
	wantEventReq := []string{"aws_region", "event_id", "event_name", "event_source", "event_time"}
	if got := slices.Sorted(slices.Values(items.Required)); !reflect.DeepEqual(got, wantEventReq) {
		t.Fatalf("events.items required = %v, want %v", got, wantEventReq)
	}

	lowerRaw := strings.ToLower(string(raw))
	for _, banned := range []string{
		"request_parameters",
		"requestparameters",
		"response_elements",
		"responseelements",
		"additional_event_data",
		"additionaleventdata",
		"error_message",
		"errormessage",
		"cloud_trail_event",
		"cloudtrailevent",
	} {
		if strings.Contains(lowerRaw, banned) {
			t.Fatalf("generated schema contains forbidden identifier %q", banned)
		}
	}
}
