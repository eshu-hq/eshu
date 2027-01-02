// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package plugin

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"
)

// ReducerGrant is the template-side shape of one core reducer grant row. Core
// stores grants and decides them; a plugin never mints one. A row binds one
// producer version to one surface (a core label, edge type, or finding kind),
// one claim domain, and one scope kind, until it expires or is revoked.
type ReducerGrant struct {
	ProducerID string    `json:"producer_id"`
	Version    string    `json:"version"`
	Surface    string    `json:"surface"`
	Name       string    `json:"name"`
	Domain     string    `json:"domain"`
	Scope      string    `json:"scope"`
	ExpiresAt  time.Time `json:"expires_at"`
	Revoked    bool      `json:"revoked"`
}

// TestGrantExampleMatchesThePlugin keeps grant.example.json in the registry's
// shape and bound to this plugin. The template itself emits only namespaced
// nodes, which need no grant; the example shows the row to add when the plugin
// declares a core surface.
func TestGrantExampleMatchesThePlugin(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("grant.example.json")
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var grants []ReducerGrant
	if err := dec.Decode(&grants); err != nil {
		t.Fatalf("grant.example.json: %v", err)
	}
	m := loadManifest(t)
	if len(grants) == 0 {
		t.Fatal("grant.example.json holds no rows")
	}
	for i, g := range grants {
		if g.ProducerID != m.Metadata.ID || g.Version != m.Metadata.Version || g.Domain != ClaimDomain || g.Scope != ScopeKind {
			t.Fatalf("grant %d = %+v, want producer %s@%s, domain %s, scope %s", i, g, m.Metadata.ID, m.Metadata.Version, ClaimDomain, ScopeKind)
		}
		if !slices.Contains([]string{"label", "edge_type", "finding_kind"}, g.Surface) || g.Name == "" || g.Revoked || g.ExpiresAt.IsZero() {
			t.Fatalf("grant %d = %+v, want a live row for a label, edge_type, or finding_kind", i, g)
		}
	}
}
