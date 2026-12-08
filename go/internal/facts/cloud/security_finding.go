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

	// SecurityFindingSchemaVersionV1 is the first cloud security finding fact
	// schema.
	SecurityFindingSchemaVersionV1 = "1.0.0"
)

var securityFindingFactKinds = []string{
	SecurityFindingFactKind,
}

var securityFindingSchemaVersions = map[string]string{
	SecurityFindingFactKind: SecurityFindingSchemaVersionV1,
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
// declaration for the cloud_security_finding family (eshu-hq/eshu#12405). It
// is build-time metadata: the fact-kind-registry generator discovers it
// statically and derives the registry, shards, and catalog from it.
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
	},
	Producers: []contract.Producer{
		{
			ID:                "collector-aws-cloud",
			Repository:        "eshu-hq/eshu-collector-aws-cloud",
			Path:              ".",
			PlannedRepository: "",
			AuthorityMode:     contract.AuthorityCoreIssuedGrant,
			Kinds:             []string{"cloud_security_finding"},
		},
	},
})
