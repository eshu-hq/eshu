// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func TestCloudflareFactKindRegistryMatchesFactSchema(t *testing.T) {
	t.Parallel()

	kinds := cloud.CloudflareFactKinds()
	want := []struct {
		local  string
		schema string
	}{
		{cloud.CloudflareZoneFactKind, factschema.FactKindCloudflareZone},
		{cloud.CloudflareDNSRecordFactKind, factschema.FactKindCloudflareDNSRecord},
		{cloud.CloudflareWAFRulesetFactKind, factschema.FactKindCloudflareWAFRuleset},
		{cloud.CloudflareEdgeRuleFactKind, factschema.FactKindCloudflareEdgeRule},
		{cloud.CloudflareZeroTrustTunnelFactKind, factschema.FactKindCloudflareZeroTrustTunnel},
		{cloud.CloudflareAccessAppFactKind, factschema.FactKindCloudflareAccessApp},
		{cloud.CloudflareLogpushJobFactKind, factschema.FactKindCloudflareLogpushJob},
		{cloud.CloudflareCollectionWarningFactKind, factschema.FactKindCloudflareCollectionWarning},
	}

	if len(kinds) != len(want) {
		t.Fatalf("len(cloud.CloudflareFactKinds()) = %d, want %d", len(kinds), len(want))
	}

	for i, tc := range want {
		if kinds[i] != tc.local {
			t.Fatalf("cloud.CloudflareFactKinds()[%d] = %q, want %q", i, kinds[i], tc.local)
		}
		if tc.local != tc.schema {
			t.Fatalf("cloud constant %q != factschema constant %q", tc.local, tc.schema)
		}
		version, ok := cloud.CloudflareSchemaVersion(kinds[i])
		if !ok {
			t.Fatalf("cloud.CloudflareSchemaVersion(%q) ok = false, want true", kinds[i])
		}
		if version != "1.0.0" {
			t.Fatalf("cloud.CloudflareSchemaVersion(%q) = %q, want 1.0.0", kinds[i], version)
		}

		raw, ok := factschema.SchemaBytes(kinds[i])
		if !ok {
			t.Fatalf("factschema.SchemaBytes(%q) ok = false, want true", kinds[i])
		}
		if len(raw) == 0 {
			t.Fatalf("factschema.SchemaBytes(%q) returned empty bytes", kinds[i])
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("factschema.SchemaBytes(%q) invalid JSON: %v", kinds[i], err)
		}
		if len(doc) == 0 {
			t.Fatalf("factschema.SchemaBytes(%q) decoded to empty JSON object", kinds[i])
		}
	}

	kinds[0] = "mutated"
	if got := cloud.CloudflareFactKinds()[0]; got != cloud.CloudflareZoneFactKind {
		t.Fatalf("cloud.CloudflareFactKinds returned mutable backing slice, got first kind %q", got)
	}
}

func TestCloudflareSchemaVersionUnknownKind(t *testing.T) {
	t.Parallel()

	if _, ok := cloud.CloudflareSchemaVersion("cloudflare_not_a_kind"); ok {
		t.Fatal("cloud.CloudflareSchemaVersion(unknown) ok = true, want false")
	}
}

func TestCloudflareFactKindsAreCore(t *testing.T) {
	t.Parallel()

	core := facts.CoreFactKinds()
	for _, kind := range cloud.CloudflareFactKinds() {
		if !slices.Contains(core, kind) {
			t.Fatalf("facts.CoreFactKinds() missing Cloudflare kind %q", kind)
		}
		if !facts.IsCoreFactKind(kind) {
			t.Fatalf("facts.IsCoreFactKind(%q) = false, want true", kind)
		}
	}
}

func TestCloudflareFamilyDeclarationRegistersPayloadSchemas(t *testing.T) {
	t.Parallel()

	if len(cloud.CloudflareFamilyDeclaration.Kinds) != len(cloud.CloudflareFactKinds()) {
		t.Fatalf("CloudflareFamilyDeclaration.Kinds count = %d, want %d", len(cloud.CloudflareFamilyDeclaration.Kinds), len(cloud.CloudflareFactKinds()))
	}
	for _, k := range cloud.CloudflareFamilyDeclaration.Kinds {
		want := "github.com/eshu-hq/eshu-sdk/factschema/schema/" + k.Kind + ".v1.schema.json"
		if k.PayloadSchema != want {
			t.Fatalf("CloudflareFamilyDeclaration kind %q PayloadSchema = %q, want %q", k.Kind, k.PayloadSchema, want)
		}
		if k.Disposition != "" || k.NoReducerReason != "" || k.NoReducerEvidence != "" {
			t.Fatalf("CloudflareFamilyDeclaration kind %q must have no unconsumed disclosure: %+v", k.Kind, k)
		}
		switch k.Kind {
		case cloud.CloudflareDNSRecordFactKind:
			if k.ReducerDomain != "dns_record_materialization" || k.ProjectionHook != "dns_record_materialization" || k.ReadSurface != "GET /api/v0/cloud/dns-records" {
				t.Fatalf("CloudflareFamilyDeclaration cloudflare_dns_record = %+v", k)
			}
		case cloud.CloudflareEdgeRuleFactKind, cloud.CloudflareCollectionWarningFactKind:
			if k.ReadSurface != "none" {
				t.Fatalf("CloudflareFamilyDeclaration %s ReadSurface = %q, want \"none\"", k.Kind, k.ReadSurface)
			}
		default:
			if k.ReadSurface != "" {
				t.Fatalf("CloudflareFamilyDeclaration %s ReadSurface = %q, want empty (inherits inventory surface)", k.Kind, k.ReadSurface)
			}
		}
	}
	if cloud.CloudflareFamilyDeclaration.ReadSurface != "GET /api/v0/cloud/inventory" {
		t.Fatalf("CloudflareFamilyDeclaration.ReadSurface = %q, want GET /api/v0/cloud/inventory", cloud.CloudflareFamilyDeclaration.ReadSurface)
	}
}
