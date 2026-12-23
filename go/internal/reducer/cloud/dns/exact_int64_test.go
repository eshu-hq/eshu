// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"context"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
)

// TestBuildDNSJoinIndexPreservesExactInt64ProjectNumber proves a numeric
// GCP project_number above 2^53 in an account-resource payload is
// discovered as an exact alias account. Through a plain json.Unmarshal the
// number became a float64 and the alias rendered as the rounded value, so
// the secondary account load targeted the wrong project number.
func TestBuildDNSJoinIndexPreservesExactInt64ProjectNumber(t *testing.T) {
	t.Parallel()

	const (
		projectID     = "demo-proj"
		projectNumber = "9007199254740993"
		bucketName    = "//storage.googleapis.com/projects/_/buckets/demo-bucket"
	)
	zonePayload := []byte(`{
		"full_resource_name":"` + gcpPlaintextZone + `",
		"asset_type":"dns.googleapis.com/ManagedZone",
		"project_id":"` + projectID + `",
		"location":"global",
		"attributes":{"project_number":9007199254740993}
	}`)
	bucketPayload := []byte(`{
		"full_resource_name":"` + bucketName + `",
		"asset_type":"` + gcpAssetStorageBucket + `",
		"project_id":"_",
		"location":"global",
		"attributes":{"ancestors":["projects/` + projectNumber + `"]}
	}`)
	store := &recordingAccountResourceStore{
		stubDNSStore: stubDNSStore{
			accountResources: map[string][]clouddns.AccountResourceFact{
				"gcp:" + projectID: {{
					ScopeID:      "scope:gcp-zones",
					GenerationID: "gen-zones-1",
					FactKind:     cloud.GCPCloudResourceFactKind,
					Payload:      zonePayload,
				}},
				"gcp:" + projectNumber: {{
					ScopeID:      "scope:gcp-buckets",
					GenerationID: "gen-buckets-1",
					FactKind:     cloud.GCPCloudResourceFactKind,
					Payload:      bucketPayload,
				}},
			},
		},
	}
	handler := Handler{Store: store}
	if _, err := handler.buildDNSJoinIndex(
		context.Background(),
		gcpPlaintextScope,
		nil,
		[]providerAccountKey{{provider: providerGCP, accountID: projectID}},
	); err != nil {
		t.Fatalf("buildDNSJoinIndex() error = %v", err)
	}
	wantLoaded := []providerAccountKey{
		{provider: providerGCP, accountID: projectID},
		{provider: providerGCP, accountID: projectNumber},
	}
	if !reflect.DeepEqual(store.loaded, wantLoaded) {
		t.Fatalf("loaded accounts = %#v, want %#v", store.loaded, wantLoaded)
	}
}
