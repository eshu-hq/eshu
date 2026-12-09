// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestCloudResourceNodeRowsCarrySourceScopeID pins that every canonical
// CloudResource row builder behind the shared owner-gated writer stamps the
// source fact's scope_id on the row (#12427). The owner gate writes only the
// winning contributor's own row, so carrying scope_id in the row is what makes
// the node's scope the deterministic winner's scope.
func TestCloudResourceNodeRowsCarrySourceScopeID(t *testing.T) {
	t.Parallel()

	withScope := func(env facts.Envelope, scopeID string) facts.Envelope {
		env.ScopeID = scopeID
		return env
	}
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
			const scopeID = "cloud-scope-1"
			rows, err := tc.extract([]facts.Envelope{withScope(tc.env, scopeID)})
			if err != nil {
				t.Fatalf("extract rows: %v", err)
			}
			if len(rows) != 1 {
				t.Fatalf("len(rows) = %d, want 1", len(rows))
			}
			if got := rows[0]["scope_id"]; got != scopeID {
				t.Fatalf("row scope_id = %#v, want %q", got, scopeID)
			}
		})
	}
}
