// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestCloudResourceNodeRowsCarryOwnerLivenessStamps pins #12438 shape A':
// every CloudResource row builder behind the shared owner-gated writer stamps
// the winning fact's generation_id plus the build-time tombstone and
// AppSync-key payload verdicts into the row, so the owner ledger's
// winning_row carries everything the count_cloud_resources liveness join
// needs without re-reading fact_records at query time. The order-key guard in
// the owner upsert keeps a losing retry from moving these keys (proved in
// graphowner/ownerstore tests).
func TestCloudResourceNodeRowsCarryOwnerLivenessStamps(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		extract func([]facts.Envelope) ([]map[string]any, error)
		env     facts.Envelope
	}{
		"aws": {
			extract: func(e []facts.Envelope) ([]map[string]any, error) {
				rows, _, err := ExtractCloudResourceNodeRows(e)
				return rows, err
			},
			env: awsResourceEnvelope(map[string]any{
				"account_id": "111122223333", "region": "us-east-1",
				"resource_type": "aws_ec2_vpc", "resource_id": "vpc-123",
			}),
		},
		"gcp": {
			extract: func(e []facts.Envelope) ([]map[string]any, error) {
				rows, _, err := ExtractGCPCloudResourceNodeRows(e)
				return rows, err
			},
			env: gcpResourceEnvelope(map[string]any{
				"full_resource_name": "//compute.googleapis.com/projects/demo-proj/zones/us-central1-a/instances/app",
				"asset_type":         "compute.googleapis.com/Instance",
				"project_id":         "demo-proj",
				"location":           "us-central1-a",
			}),
		},
		"azure": {
			extract: func(e []facts.Envelope) ([]map[string]any, error) {
				rows, _, err := ExtractAzureCloudResourceNodeRows(e)
				return rows, err
			},
			env: azureVMResource(),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := tc.env
			env.ScopeID = "cloud-scope-1"
			env.GenerationID = "gen-42"
			rows, err := tc.extract([]facts.Envelope{env})
			if err != nil {
				t.Fatalf("extract rows: %v", err)
			}
			if len(rows) != 1 {
				t.Fatalf("len(rows) = %d, want 1", len(rows))
			}
			assertOwnerLivenessStamps(t, rows[0], "cloud-scope-1", "gen-42", false, false)
		})
	}
}

// TestAWSCloudResourceNodeRowStampsTombstoneAndAppSyncVerdicts proves the
// verdict stamps record the winning fact's own state rather than a constant:
// a tombstoned envelope stamps source_is_tombstone=true, and a payload that
// names aws_appsync_api_key in data_type (with a normalized winning
// resource_type, the #12438 direction-1 divergence) stamps
// source_payload_appsync_key=true even though the owner-side resource_type
// guard alone would admit the row.
func TestAWSCloudResourceNodeRowStampsTombstoneAndAppSyncVerdicts(t *testing.T) {
	t.Parallel()

	tombstoned := awsResourceEnvelope(map[string]any{
		"account_id": "111122223333", "region": "us-east-1",
		"resource_type": "aws_s3_bucket", "resource_id": "bucket-1",
	})
	tombstoned.ScopeID = "aws-scope"
	tombstoned.GenerationID = "gen-1"
	tombstoned.IsTombstone = true
	rows, _, err := ExtractCloudResourceNodeRows([]facts.Envelope{tombstoned})
	if err != nil {
		t.Fatalf("extract tombstoned rows: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1 (AWS builder does not pre-filter tombstones)", len(rows))
	}
	assertOwnerLivenessStamps(t, rows[0], "aws-scope", "gen-1", true, false)

	appsync := awsResourceEnvelope(map[string]any{
		"account_id": "111122223333", "region": "us-east-1",
		"resource_type": "aws_appsync_graphql_api", "resource_id": "api-1",
		"data_type": "aws_appsync_api_key",
	})
	appsync.ScopeID = "aws-scope"
	appsync.GenerationID = "gen-1"
	rows, _, err = ExtractCloudResourceNodeRows([]facts.Envelope{appsync})
	if err != nil {
		t.Fatalf("extract appsync rows: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	assertOwnerLivenessStamps(t, rows[0], "aws-scope", "gen-1", false, true)
}

// assertOwnerLivenessStamps checks the four #12438 winning_row stamp keys.
func assertOwnerLivenessStamps(t *testing.T, row map[string]any, scopeID, generationID string, tombstone, appsync bool) {
	t.Helper()
	if got := row["scope_id"]; got != scopeID {
		t.Fatalf("row scope_id = %#v, want %q", got, scopeID)
	}
	if got := row["generation_id"]; got != generationID {
		t.Fatalf("row generation_id = %#v, want %q", got, generationID)
	}
	if got := row["source_is_tombstone"]; got != tombstone {
		t.Fatalf("row source_is_tombstone = %#v, want %v", got, tombstone)
	}
	if got := row["source_payload_appsync_key"]; got != appsync {
		t.Fatalf("row source_payload_appsync_key = %#v, want %v", got, appsync)
	}
}
