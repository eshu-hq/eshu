// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

func TestRegionNormalizationAWS(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"US-EAST-1":   "us-east-1",
		" US-EAST-1 ": "us-east-1",
		"us-east-1":   "us-east-1",
		"":            "",
	}
	for in, want := range cases {
		rows, _, err := ExtractCloudResourceNodeRows([]facts.Envelope{
			awsResourceEnvelope(map[string]any{
				"account_id": "111122223333", "region": in,
				"resource_type": "aws_iam_role", "resource_id": "arn:aws:iam::111122223333:role/app",
				"arn": "arn:aws:iam::111122223333:role/app",
			}),
		})
		if err != nil || len(rows) != 1 {
			t.Fatalf("aws region %q: rows=%v err=%v", in, rows, err)
		}
		if got := payloadcore.AnyToString(rows[0]["region"]); got != want {
			t.Fatalf("aws region %q = %q, want %q", in, got, want)
		}
	}
}

func TestRegionNormalizationGCP(t *testing.T) {
	t.Parallel()
	cases := map[string]string{"US": "us", "EU": "eu", " ASIA ": "asia", "us-central1": "us-central1", "": ""}
	for in, want := range cases {
		rows, _, err := ExtractGCPCloudResourceNodeRows([]facts.Envelope{
			gcpResourceEnvelope(map[string]any{
				"full_resource_name": "//storage.googleapis.com/projects/_/buckets/b",
				"asset_type":         "storage.googleapis.com/Bucket",
				"project_id":         "demo-proj", "location": in,
			}),
		})
		if err != nil || len(rows) != 1 {
			t.Fatalf("gcp location %q: rows=%v err=%v", in, rows, err)
		}
		if got := payloadcore.AnyToString(rows[0]["region"]); got != want {
			t.Fatalf("gcp region %q = %q, want %q", in, got, want)
		}
	}
}

func TestRegionNormalizationAzure(t *testing.T) {
	t.Parallel()
	cases := map[string]string{"East US": "east us", " EASTUS ": "eastus", "eastus": "eastus", "": ""}
	for in, want := range cases {
		rows, _, err := ExtractAzureCloudResourceNodeRows([]facts.Envelope{
			azureResourceEnvelope(map[string]any{
				"arm_resource_id": "/subscriptions/sub-1/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm",
				"subscription_id": "sub-1", "resource_type": "microsoft.compute/virtualmachines",
				"resource_name": "vm", "location": in,
			}),
		})
		if err != nil || len(rows) != 1 {
			t.Fatalf("azure location %q: rows=%v err=%v", in, rows, err)
		}
		if got := payloadcore.AnyToString(rows[0]["region"]); got != want {
			t.Fatalf("azure region %q = %q, want %q", in, got, want)
		}
	}
}
