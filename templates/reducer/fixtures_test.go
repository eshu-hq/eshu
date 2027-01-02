// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package plugin

import (
	"os"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/conformance"
)

var testObserved = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func loadManifest(t testing.TB) conformance.Manifest {
	t.Helper()
	raw, err := os.ReadFile("manifest.yaml")
	if err != nil {
		t.Fatalf("read manifest.yaml: %v", err)
	}
	var m conformance.Manifest
	if err := yaml.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode manifest.yaml: %v", err)
	}
	return m
}

// resource is one aws_resource fact with the given stable key.
func resource(key, resourceType string) reducer.Fact {
	return reducer.Fact{
		Kind: FactKind, SchemaVersion: "1.0.0", StableKey: key, ObservedAt: testObserved,
		Payload: map[string]any{"account_id": "123456789012", "region": "us-east-1", "resource_type": resourceType},
	}
}

func tombstone(f reducer.Fact) reducer.Fact {
	f.Tombstone = true
	return f
}

func testRequest(t testing.TB, facts ...reducer.Fact) reducer.Request {
	t.Helper()
	m := loadManifest(t)
	return reducer.Request{
		ProtocolVersion: reducer.ProtocolVersionV1Alpha1,
		GrantID:         m.Metadata.ID + "@" + m.Metadata.Version,
		Claim: reducer.Claim{
			ComponentID: m.Metadata.ID, InstanceID: "inst-1", Domain: ClaimDomain,
			Scope: reducer.Scope{ID: "aws:123456789012", Kind: ScopeKind}, GenerationID: "gen-1",
			WorkItemID: "work-1", FencingToken: "fence-1", Attempt: 1, Deadline: time.Now().Add(time.Hour),
		},
		Facts:    facts,
		Quotas:   m.Quotas(),
		Contract: m.Contract(),
	}
}
