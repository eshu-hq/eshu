// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"slices"

	"github.com/eshu-hq/eshu/go/internal/facts/contract"
)

const (
	// SecurityFindingFactKind identifies one normalized cloud security, posture,
	// vulnerability, or health finding emitted by cloud security feeds such as
	// AWS GuardDuty, Security Hub, Inspector, Config, or Health
	// (eshu-hq/eshu#12404, eshu-hq/eshu#12405).
	SecurityFindingFactKind = "cloud_security_finding"

	// ResourceVulnerabilityPostureFactKind identifies per-resource vulnerability
	// scan coverage status and severity/remediation aggregate counts emitted by
	// cloud vulnerability scanners such as AWS Inspector v2
	// (eshu-hq/eshu#12453, eshu-hq/eshu#12454).
	ResourceVulnerabilityPostureFactKind = "cloud_resource_vulnerability_posture"

	// TrustedAdvisorCheckFactKind identifies check- or recommendation-level
	// Trusted Advisor posture status and resource counts
	// (eshu-hq/eshu#12453, eshu-hq/eshu#12454).
	TrustedAdvisorCheckFactKind = "cloud_trusted_advisor_check"

	// TrustedAdvisorResourceFactKind identifies one evaluated or flagged
	// resource under a Trusted Advisor check
	// (eshu-hq/eshu#12453, eshu-hq/eshu#12454).
	TrustedAdvisorResourceFactKind = "cloud_trusted_advisor_resource"

	// SecurityFindingSchemaVersionV1 is the first schema version for the cloud
	// security finding, vulnerability posture, and Trusted Advisor kinds.
	SecurityFindingSchemaVersionV1 = "1.0.0"
)

var securityFindingFactKinds = []string{
	SecurityFindingFactKind,
	ResourceVulnerabilityPostureFactKind,
	TrustedAdvisorCheckFactKind,
	TrustedAdvisorResourceFactKind,
}

var securityFindingSchemaVersions = map[string]string{
	SecurityFindingFactKind:              SecurityFindingSchemaVersionV1,
	ResourceVulnerabilityPostureFactKind: SecurityFindingSchemaVersionV1,
	TrustedAdvisorCheckFactKind:          SecurityFindingSchemaVersionV1,
	TrustedAdvisorResourceFactKind:       SecurityFindingSchemaVersionV1,
}

// SecurityFindingFactKinds returns the accepted cloud security finding fact
// kinds in source-contract order. The returned slice is a copy; mutating it
// does not change the registry.
func SecurityFindingFactKinds() []string {
	return slices.Clone(securityFindingFactKinds)
}

// SecurityFindingSchemaVersion returns the schema version for a cloud security
// finding fact kind, and reports whether the kind is registered.
func SecurityFindingSchemaVersion(factKind string) (string, bool) {
	version, ok := securityFindingSchemaVersions[factKind]
	return version, ok
}

// SecurityFindingFamilyDeclaration is the typed fact-family contract
// declaration for the cloud_security_finding family (eshu-hq/eshu#12405,
// eshu-hq/eshu#12454). It is build-time metadata: the fact-kind-registry
// generator discovers it statically and derives the registry, shards, and
// catalog from it.
//
// The three Wave 1D kinds (cloud_resource_vulnerability_posture,
// cloud_trusted_advisor_check, cloud_trusted_advisor_resource) carry
// DispositionUnconsumed until Wave 2 lands their reducer bindings.
var SecurityFindingFamilyDeclaration = contract.Declare(contract.Family{
	ID:                     "cloud_security_finding",
	FactDir:                "go/internal/facts/cloud",
	OwnerRepository:        "eshu-hq/eshu",
	LifecycleOwner:         "go/internal/facts",
	SchemaVersion:          "1.0.0",
	ReducerDomain:          "cloud_security_finding_materialization",
	ProjectionHook:         "cloud_security_finding_materialization",
	AdmissionHook:          "facts.ValidateSchemaVersion",
	ReadSurface:            "GET /api/v0/security/findings",
	TruthProfile:           "provider_gated",
	ProviderKeyIndependent: false,
	Kinds: []contract.Kind{
		{
			Kind:          "cloud_security_finding",
			PayloadSchema: "sdk/go/factschema/schema/cloud_security_finding.v1.schema.json",
		},
		{
			Kind:              "cloud_resource_vulnerability_posture",
			PayloadSchema:     "sdk/go/factschema/schema/cloud_resource_vulnerability_posture.v1.schema.json",
			ReadSurface:       "none",
			Disposition:       contract.DispositionUnconsumed,
			NoReducerReason:   "Wave 1D schema registration for eshu-hq/eshu#12454 (Refs #12453): reducer materialization bindings and query surfaces land in Wave 2/3 leaves, so no reducer domain consumes this kind yet.",
			NoReducerEvidence: "typed decode seam added in go/internal/reducer/schemadecode/factschema_decode_securityfinding.go; no reducer handler binding exists in go/internal/reducer yet",
		},
		{
			Kind:              "cloud_trusted_advisor_check",
			PayloadSchema:     "sdk/go/factschema/schema/cloud_trusted_advisor_check.v1.schema.json",
			ReadSurface:       "none",
			Disposition:       contract.DispositionUnconsumed,
			NoReducerReason:   "Wave 1D schema registration for eshu-hq/eshu#12454 (Refs #12453): reducer materialization bindings and query surfaces land in Wave 2/3 leaves, so no reducer domain consumes this kind yet.",
			NoReducerEvidence: "typed decode seam added in go/internal/reducer/schemadecode/factschema_decode_securityfinding.go; no reducer handler binding exists in go/internal/reducer yet",
		},
		{
			Kind:              "cloud_trusted_advisor_resource",
			PayloadSchema:     "sdk/go/factschema/schema/cloud_trusted_advisor_resource.v1.schema.json",
			ReadSurface:       "none",
			Disposition:       contract.DispositionUnconsumed,
			NoReducerReason:   "Wave 1D schema registration for eshu-hq/eshu#12454 (Refs #12453): reducer materialization bindings and query surfaces land in Wave 2/3 leaves, so no reducer domain consumes this kind yet.",
			NoReducerEvidence: "typed decode seam added in go/internal/reducer/schemadecode/factschema_decode_securityfinding.go; no reducer handler binding exists in go/internal/reducer yet",
		},
	},
	Producers: []contract.Producer{
		{
			ID:                "collector-aws-cloud",
			Repository:        "eshu-hq/eshu-collector-aws-cloud",
			Path:              ".",
			PlannedRepository: "",
			AuthorityMode:     contract.AuthorityCoreIssuedGrant,
			Kinds: []string{
				"cloud_security_finding",
				"cloud_resource_vulnerability_posture",
				"cloud_trusted_advisor_check",
				"cloud_trusted_advisor_resource",
			},
		},
	},
})
