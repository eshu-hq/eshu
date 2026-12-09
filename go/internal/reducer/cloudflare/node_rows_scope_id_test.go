// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"testing"

	cloudflarev1 "github.com/eshu-hq/eshu-sdk/factschema/cloudflare/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestCloudflareNodeRowsCarrySourceScopeID pins that the Cloudflare
// CloudResource base row carries the source fact's scope_id (#12427), so the
// owner-gated shared CloudResource writer stamps it on the node.
func TestCloudflareNodeRowsCarrySourceScopeID(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{FactID: "cf-zone-fact", ScopeID: "cloudflare:acct-1", GenerationID: "gen-cf-1"}
	row, uid := zoneNodeRow(env, cloudflarev1.Zone{AccountID: "acct-1", ZoneID: "zone-1", ZoneName: "example.com"})
	if uid == "" || row == nil {
		t.Fatalf("zoneNodeRow returned no row (uid=%q)", uid)
	}
	if got := row["scope_id"]; got != env.ScopeID {
		t.Fatalf("row scope_id = %#v, want %q", got, env.ScopeID)
	}
	// #12438 shape A': the row also stamps the winning generation and the
	// build-time tombstone/AppSync verdicts for the stamped summary join.
	if got := row["generation_id"]; got != env.GenerationID {
		t.Fatalf("row generation_id = %#v, want %q", got, env.GenerationID)
	}
	if got := row["source_is_tombstone"]; got != false {
		t.Fatalf("row source_is_tombstone = %#v, want false", got)
	}
	if got := row["source_payload_appsync_key"]; got != false {
		t.Fatalf("row source_payload_appsync_key = %#v, want false", got)
	}
}
