// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestExtractCloudResourceNodeRowsAMIRogueAttributesNameStaysBareID settles
// #9525 decision 7d: the claimed graph-node Name bypass does not exist. The
// admission writer copies the attributes map verbatim into the canonical
// payload (cloud_inventory_admission_writer.go), but the CloudResource node
// Name comes from the typed top-level Name field only
// (cloudResourceNodeRow: payloadcore.DerefString(resource.Name)), never from
// attributes["name"]. Even a rogue source payload carrying a fancy name and
// a description inside attributes still materializes with the bare AMI id,
// which is what the producer sets as top-level Name. Negative case per the
// correlation proof matrix: rogue evidence stays non-materialized.
func TestExtractCloudResourceNodeRowsAMIRogueAttributesNameStaysBareID(t *testing.T) {
	t.Parallel()

	const amiID = "ami-0000000000000000a"
	envelopes := []facts.Envelope{
		awsResourceEnvelope(map[string]any{
			"account_id":    "111122223333",
			"region":        "us-east-1",
			"resource_type": "aws_ec2_ami",
			"resource_id":   amiID,
			"arn":           "",
			"name":          amiID,
			"attributes": map[string]any{
				"name":        "rogue-fancy-name (prod)",
				"description": "must-not-surface",
			},
		}),
	}
	rows, _, err := ExtractCloudResourceNodeRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractCloudResourceNodeRows() error = %v, want nil", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1 AMI node", len(rows))
	}
	if got := rows[0]["name"]; got != amiID {
		t.Fatalf("node name = %#v, want bare AMI id %q", got, amiID)
	}
	if _, present := rows[0]["description"]; present {
		t.Fatalf("node carries description: %#v", rows[0])
	}
}

func TestExtractCloudResourceNodeRowsPersistsAllowlistedAttributesAndStripsSecrets(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		awsResourceEnvelope(map[string]any{
			"account_id":    "123456789012",
			"region":        "us-east-1",
			"resource_type": "aws_lambda_function",
			"service_kind":  "lambda",
			"resource_id":   "arn:aws:lambda:us-east-1:123456789012:function:payments",
			"arn":           "arn:aws:lambda:us-east-1:123456789012:function:payments",
			"name":          "payments",
			"attributes": map[string]any{
				"runtime":      "nodejs26.x",
				"package_type": "Zip",
				"vpc_config":   map[string]any{"vpc_id": "vpc-prod"},
				"environment":  map[string]any{"API_SECRET": "must-not-persist"},
				"tags":         map[string]any{"env": "prod"},
				"role_arn":     "arn:aws:iam::123456789012:role/payments",
				"kms_key_arn":  "arn:aws:kms:us-east-1:123456789012:key/abc",
			},
		}),
	}
	rows, quarantined, err := ExtractCloudResourceNodeRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractCloudResourceNodeRows() error = %v", err)
	}
	if len(quarantined) != 0 || len(rows) != 1 {
		t.Fatalf("rows=%d quarantined=%d, want 1/0", len(rows), len(quarantined))
	}
	wantAttrs := map[string]any{
		"runtime":      "nodejs26.x",
		"package_type": "Zip",
		"vpc_id":       "vpc-prod",
	}
	if got := rows[0]["attributes"]; !reflect.DeepEqual(got, wantAttrs) {
		t.Fatalf("row[attributes] = %#v, want %#v", got, wantAttrs)
	}
}
