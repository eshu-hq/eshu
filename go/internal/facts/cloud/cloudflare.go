// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"slices"

	"github.com/eshu-hq/eshu/go/internal/facts/contract"
)

const (
	// CloudflareZoneFactKind identifies one Cloudflare zone control-plane
	// observation reported by the Cloudflare collector (eshu-hq/eshu#12301).
	CloudflareZoneFactKind = "cloudflare_zone"
	// CloudflareDNSRecordFactKind identifies one Cloudflare DNS record
	// observation within an observed zone.
	CloudflareDNSRecordFactKind = "cloudflare_dns_record"
	// CloudflareWAFRulesetFactKind identifies one Cloudflare WAF ruleset
	// posture observation.
	CloudflareWAFRulesetFactKind = "cloudflare_waf_ruleset"
	// CloudflareEdgeRuleFactKind identifies one Cloudflare edge routing or
	// transform rule observation.
	CloudflareEdgeRuleFactKind = "cloudflare_edge_rule"
	// CloudflareZeroTrustTunnelFactKind identifies one Cloudflare Zero Trust
	// tunnel metadata observation.
	CloudflareZeroTrustTunnelFactKind = "cloudflare_zero_trust_tunnel"
	// CloudflareAccessAppFactKind identifies one Cloudflare Access application
	// posture observation.
	CloudflareAccessAppFactKind = "cloudflare_access_app"
	// CloudflareLogpushJobFactKind identifies one Cloudflare Logpush job
	// telemetry-destination metadata observation.
	CloudflareLogpushJobFactKind = "cloudflare_logpush_job"
	// CloudflareCollectionWarningFactKind identifies one explicit partial,
	// permission-hidden, quota, truncation, or redaction outcome from the
	// Cloudflare collector.
	CloudflareCollectionWarningFactKind = "cloudflare_collection_warning"

	// CloudflareZoneSchemaVersion is the first Cloudflare zone fact schema.
	CloudflareZoneSchemaVersion = "1.0.0"
	// CloudflareDNSRecordSchemaVersion is the first Cloudflare DNS record fact schema.
	CloudflareDNSRecordSchemaVersion = "1.0.0"
	// CloudflareWAFRulesetSchemaVersion is the first Cloudflare WAF ruleset fact schema.
	CloudflareWAFRulesetSchemaVersion = "1.0.0"
	// CloudflareEdgeRuleSchemaVersion is the first Cloudflare edge rule fact schema.
	CloudflareEdgeRuleSchemaVersion = "1.0.0"
	// CloudflareZeroTrustTunnelSchemaVersion is the first Cloudflare Zero Trust tunnel fact schema.
	CloudflareZeroTrustTunnelSchemaVersion = "1.0.0"
	// CloudflareAccessAppSchemaVersion is the first Cloudflare Access app fact schema.
	CloudflareAccessAppSchemaVersion = "1.0.0"
	// CloudflareLogpushJobSchemaVersion is the first Cloudflare Logpush job fact schema.
	CloudflareLogpushJobSchemaVersion = "1.0.0"
	// CloudflareCollectionWarningSchemaVersion is the first Cloudflare collection warning fact schema.
	CloudflareCollectionWarningSchemaVersion = "1.0.0"
)

var cloudflareFactKinds = []string{
	CloudflareZoneFactKind,
	CloudflareDNSRecordFactKind,
	CloudflareWAFRulesetFactKind,
	CloudflareEdgeRuleFactKind,
	CloudflareZeroTrustTunnelFactKind,
	CloudflareAccessAppFactKind,
	CloudflareLogpushJobFactKind,
	CloudflareCollectionWarningFactKind,
}

var cloudflareSchemaVersions = map[string]string{
	CloudflareZoneFactKind:              CloudflareZoneSchemaVersion,
	CloudflareDNSRecordFactKind:         CloudflareDNSRecordSchemaVersion,
	CloudflareWAFRulesetFactKind:        CloudflareWAFRulesetSchemaVersion,
	CloudflareEdgeRuleFactKind:          CloudflareEdgeRuleSchemaVersion,
	CloudflareZeroTrustTunnelFactKind:   CloudflareZeroTrustTunnelSchemaVersion,
	CloudflareAccessAppFactKind:         CloudflareAccessAppSchemaVersion,
	CloudflareLogpushJobFactKind:        CloudflareLogpushJobSchemaVersion,
	CloudflareCollectionWarningFactKind: CloudflareCollectionWarningSchemaVersion,
}

// CloudflareFactKinds returns the accepted Cloudflare fact kinds in their
// emission order. The returned slice is a copy; mutating it does not affect the
// package registry.
func CloudflareFactKinds() []string {
	return slices.Clone(cloudflareFactKinds)
}

// CloudflareSchemaVersion returns the schema version for a Cloudflare fact
// kind, and reports whether the kind is registered.
func CloudflareSchemaVersion(factKind string) (string, bool) {
	version, ok := cloudflareSchemaVersions[factKind]
	return version, ok
}

// CloudflareFamilyDeclaration is the typed fact-family contract declaration for
// the cloudflare family (eshu-hq/eshu#12301, materialized by #12303). It is
// build-time metadata: the fact-kind-registry generator discovers it statically
// and derives the registry, shards, and catalog from it.
//
// All eight kinds are consumed by Wave 2 reducer materialization (#12303),
// and cloudflare_waf_ruleset is also consumed by Phase 2 indirect public
// exposure (#12305) in go/internal/reducer/internetexposure. Canonical payload
// schemas are mirrored under github.com/eshu-hq/eshu-sdk/factschema/schema/ from the pinned
// github.com/eshu-hq/eshu-sdk/factschema module (eshu-hq/eshu-sdk#114) and are
// verified via factschema.SchemaBytes in cloudflare_test.go.
var CloudflareFamilyDeclaration = contract.Declare(contract.Family{
	ID:                     "cloudflare",
	FactDir:                "go/internal/facts/cloud",
	OwnerRepository:        "eshu-hq/eshu",
	LifecycleOwner:         "go/internal/facts",
	SchemaVersion:          "1.0.0",
	ReducerDomain:          "cloudflare_resource_materialization",
	ProjectionHook:         "cloudflare_resource_materialization",
	AdmissionHook:          "facts.ValidateSchemaVersion",
	ReadSurface:            "GET /api/v0/cloud/inventory",
	TruthProfile:           "provider_gated",
	ProviderKeyIndependent: false,
	Kinds: []contract.Kind{
		{
			Kind:          "cloudflare_access_app",
			PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/cloudflare_access_app.v1.schema.json",
		},
		{
			Kind:          "cloudflare_collection_warning",
			PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/cloudflare_collection_warning.v1.schema.json",
			ReadSurface:   "none",
		},
		{
			Kind:           "cloudflare_dns_record",
			ReducerDomain:  "dns_record_materialization",
			ProjectionHook: "dns_record_materialization",
			ReadSurface:    "GET /api/v0/cloud/dns-records",
			PayloadSchema:  "github.com/eshu-hq/eshu-sdk/factschema/schema/cloudflare_dns_record.v1.schema.json",
		},
		{
			Kind:          "cloudflare_edge_rule",
			PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/cloudflare_edge_rule.v1.schema.json",
			ReadSurface:   "none",
		},
		{
			Kind:          "cloudflare_logpush_job",
			PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/cloudflare_logpush_job.v1.schema.json",
		},
		{
			Kind:          "cloudflare_waf_ruleset",
			PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/cloudflare_waf_ruleset.v1.schema.json",
		},
		{
			Kind:          "cloudflare_zero_trust_tunnel",
			PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/cloudflare_zero_trust_tunnel.v1.schema.json",
		},
		{
			Kind:          "cloudflare_zone",
			PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/cloudflare_zone.v1.schema.json",
		},
	},
	Producers: []contract.Producer{
		{
			ID:                "collector-cloudflare",
			Repository:        "eshu-hq/eshu-collector-cloudflare",
			Path:              ".",
			PlannedRepository: "",
			AuthorityMode:     contract.AuthorityCoreIssuedGrant,
			Kinds: []string{
				"cloudflare_access_app",
				"cloudflare_collection_warning",
				"cloudflare_dns_record",
				"cloudflare_edge_rule",
				"cloudflare_logpush_job",
				"cloudflare_waf_ruleset",
				"cloudflare_zero_trust_tunnel",
				"cloudflare_zone",
			},
		},
	},
})
