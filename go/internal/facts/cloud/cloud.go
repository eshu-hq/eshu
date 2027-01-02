// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"slices"

	"github.com/eshu-hq/eshu/go/internal/facts/contract"
)

const (
	// ResourceFactKind identifies one canonical provider-neutral cloud resource
	// observation emitted by cloud and edge collectors alongside legacy
	// provider-prefixed kinds during P0 cutover (#13821).
	ResourceFactKind = "cloud.resource"
	// RelationshipFactKind identifies one canonical provider-neutral
	// relationship observation between two cloud resources.
	RelationshipFactKind = "cloud.relationship"
	// DNSRecordFactKind identifies one canonical provider-neutral DNS record
	// observation across Route53, Azure DNS, Cloud DNS, and Cloudflare DNS.
	DNSRecordFactKind = "cloud.dns_record"
	// TagObservationFactKind identifies one redaction-safe canonical cloud tag
	// or label observation carrying value fingerprints rather than raw values.
	TagObservationFactKind = "cloud.tag_observation"
	// WarningFactKind identifies one explicit partial, stale, unavailable,
	// unsupported, or redacted cloud collection warning.
	WarningFactKind = "cloud.warning"

	// CanonicalSchemaVersion is the schema version accepted for the P0
	// canonical cloud.* family.
	CanonicalSchemaVersion = "1.0.0"
)

var canonicalFactKinds = []string{
	ResourceFactKind,
	RelationshipFactKind,
	DNSRecordFactKind,
	TagObservationFactKind,
	WarningFactKind,
}

var canonicalSchemaVersions = map[string]string{
	ResourceFactKind:       CanonicalSchemaVersion,
	RelationshipFactKind:   CanonicalSchemaVersion,
	DNSRecordFactKind:      CanonicalSchemaVersion,
	TagObservationFactKind: CanonicalSchemaVersion,
	WarningFactKind:        CanonicalSchemaVersion,
}

// FactKinds returns the canonical provider-neutral cloud.* fact kinds in
// emission order.
func FactKinds() []string {
	return slices.Clone(canonicalFactKinds)
}

// SchemaVersion returns the supported schema version for a canonical cloud.*
// fact kind.
func SchemaVersion(factKind string) (string, bool) {
	version, ok := canonicalSchemaVersions[factKind]
	return version, ok
}

// FamilyDeclaration is the typed fact-family contract declaration for the
// provider-neutral P0 canonical cloud family (#13821). It is build-time
// metadata: the fact-kind-registry generator discovers it statically and
// derives the registry, shards, and catalog from it.
//
// Core declares the family ahead of collector dual-emission and reducer cutover
// following the core -> producer grants -> collector rollout invariant.
var FamilyDeclaration = contract.Declare(contract.Family{
	ID:                     "cloud",
	FactDir:                "go/internal/facts/cloud",
	OwnerRepository:        "eshu-hq/eshu",
	LifecycleOwner:         "go/internal/facts",
	SchemaVersion:          "1.0.0",
	ReducerDomain:          "multi_cloud_runtime_drift",
	ProjectionHook:         "multi_cloud_runtime_drift",
	AdmissionHook:          "facts.ValidateSchemaVersion",
	ReadSurface:            "GET /api/v0/cloud/inventory",
	TruthProfile:           "provider_gated",
	ProviderKeyIndependent: false,
	Kinds: []contract.Kind{
		{
			Kind:              "cloud.dns_record",
			ReducerDomain:     "dns_record_materialization",
			ProjectionHook:    "dns_record_materialization",
			ReadSurface:       "GET /api/v0/cloud/dns-records",
			PayloadSchema:     "github.com/eshu-hq/eshu-sdk/factschema/schema/cloud.dns_record.v1.schema.json",
			Disposition:       contract.DispositionUnconsumed,
			NoReducerReason:   "Canonical P0 cloud.dns_record contract registered ahead of collector dual-emission and reducer cutover (#13821); reducers currently consume provider-prefixed *_dns_record kinds.",
			NoReducerEvidence: "go/internal/reducer/cloud/dns/fact_bindings.go; docs/internal/design/13821-canonical-cloud-and-incident-schema-alignment.md",
		},
		{
			Kind:              "cloud.relationship",
			PayloadSchema:     "github.com/eshu-hq/eshu-sdk/factschema/schema/cloud.relationship.v1.schema.json",
			Disposition:       contract.DispositionUnconsumed,
			NoReducerReason:   "Canonical P0 cloud.relationship contract registered ahead of collector dual-emission and reducer cutover (#13821); reducers currently consume provider-prefixed *_relationship kinds.",
			NoReducerEvidence: "go/internal/reducer/cloud/fact_bindings.go; docs/internal/design/13821-canonical-cloud-and-incident-schema-alignment.md",
		},
		{
			Kind:              "cloud.resource",
			PayloadSchema:     "github.com/eshu-hq/eshu-sdk/factschema/schema/cloud.resource.v1.schema.json",
			Disposition:       contract.DispositionUnconsumed,
			NoReducerReason:   "Canonical P0 cloud.resource contract registered ahead of collector dual-emission and reducer cutover (#13821); reducers currently consume provider-prefixed *_resource kinds.",
			NoReducerEvidence: "go/internal/reducer/cloud/fact_bindings.go; docs/internal/design/13821-canonical-cloud-and-incident-schema-alignment.md",
		},
		{
			Kind:              "cloud.tag_observation",
			PayloadSchema:     "github.com/eshu-hq/eshu-sdk/factschema/schema/cloud.tag_observation.v1.schema.json",
			Disposition:       contract.DispositionUnconsumed,
			NoReducerReason:   "Canonical P0 cloud.tag_observation contract registered ahead of collector dual-emission and read-surface cutover (#13821); no reducer decodes cloud.tag_observation yet.",
			NoReducerEvidence: "go/internal/facts/cloud/cloud.go; docs/internal/design/13821-canonical-cloud-and-incident-schema-alignment.md",
		},
		{
			Kind:              "cloud.warning",
			ReadSurface:       "none",
			PayloadSchema:     "github.com/eshu-hq/eshu-sdk/factschema/schema/cloud.warning.v1.schema.json",
			Disposition:       contract.DispositionUnconsumed,
			NoReducerReason:   "Canonical P0 cloud.warning contract registered ahead of collector dual-emission and warning-surface cutover (#13821); no reducer decodes cloud.warning yet.",
			NoReducerEvidence: "go/internal/facts/cloud/cloud.go; docs/internal/design/13821-canonical-cloud-and-incident-schema-alignment.md",
		},
	},
	Producers: []contract.Producer{
		{
			ID:            "collector-aws-cloud",
			Repository:    "eshu-hq/eshu-collector-aws-cloud",
			Path:          ".",
			AuthorityMode: contract.AuthorityCoreIssuedGrant,
			Kinds: []string{
				"cloud.dns_record",
				"cloud.relationship",
				"cloud.resource",
				"cloud.tag_observation",
				"cloud.warning",
			},
		},
		{
			ID:            "collector-azure-cloud",
			Repository:    "eshu-hq/eshu-collector-azure-cloud",
			Path:          ".",
			AuthorityMode: contract.AuthorityCoreIssuedGrant,
			Kinds: []string{
				"cloud.dns_record",
				"cloud.relationship",
				"cloud.resource",
				"cloud.tag_observation",
				"cloud.warning",
			},
		},
		{
			ID:            "collector-cloudflare",
			Repository:    "eshu-hq/eshu-collector-cloudflare",
			Path:          ".",
			AuthorityMode: contract.AuthorityCoreIssuedGrant,
			Kinds: []string{
				"cloud.dns_record",
				"cloud.resource",
				"cloud.warning",
			},
		},
		{
			ID:            "collector-gcp-cloud",
			Repository:    "eshu-hq/eshu-collector-gcp-cloud",
			Path:          ".",
			AuthorityMode: contract.AuthorityCoreIssuedGrant,
			Kinds: []string{
				"cloud.dns_record",
				"cloud.relationship",
				"cloud.resource",
				"cloud.tag_observation",
				"cloud.warning",
			},
		},
	},
})
