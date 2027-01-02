// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package facts

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// CodeFamilyDeclaration is the typed fact-family contract declaration for the
// code family (issue #6629). It is build-time metadata: the
// fact-kind-registry generator discovers it statically and derives
// the registry, shards, and catalog from it.
var CodeFamilyDeclaration = contract.Declare(contract.Family{
	ID:                     "code",
	FactDir:                "go/internal/facts",
	OwnerRepository:        "eshu-hq/eshu",
	LifecycleOwner:         "go/internal/facts",
	AdmissionExempt:        true,
	ReducerDomain:          "code_graph_projection",
	ProjectionHook:         "canonical_code_graph",
	AdmissionHook:          "none",
	ReadSurface:            "GET /api/v0/repositories",
	TruthProfile:           "deterministic",
	ProviderKeyIndependent: true,
	Kinds: []contract.Kind{
		{
			Kind:                     "content",
			PayloadSchemaDisposition: contract.PayloadSchemaInternalExempt,
			PayloadSchemaReason:      "Admission-exempt internal git snapshot content envelope consumed by projector content materialization and delta-union planning, not external schema-admitted contracts.",
			Disposition:              contract.DispositionProjectorOnly,
			NoReducerReason:          "Consumed by projector content materialization and delta-union planning; no reducer domain decodes raw content envelopes.",
			NoReducerEvidence:        "go/internal/facts/delta_union.go; go/internal/projector/runtime/projection.go",
		},
		{
			Kind:                     "content_entity",
			PayloadSchemaDisposition: contract.PayloadSchemaInternalExempt,
			PayloadSchemaReason:      "Admission-exempt parser-emitted code entity envelope shared between git parser/collector and code-graph reducers; carries language-polymorphic metadata without a single JSON Schema.",
		},
		{Kind: "file", ReadSurface: "list_repository_files", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/file.v1.schema.json"},
		{Kind: "repository", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/repository.v1.schema.json"},
		{
			Kind:                     "shared_followup",
			PayloadSchemaDisposition: contract.PayloadSchemaInternalExempt,
			PayloadSchemaReason:      "Admission-exempt internal projector follow-up marker emitted by eshu-collector-git to trigger repository-scoped reducer intents.",
			Disposition:              contract.DispositionProjectorOnly,
			NoReducerReason:          "Projector-only orchestration marker emitted by eshu-collector-git to enqueue follow-up reducer domains; reducers read domain facts rather than decoding shared_followup.",
			NoReducerEvidence:        "go/internal/collector/gitsatellite/contract.go; go/internal/projector/runtime/scope_generation_intents.go",
		},
	},
	Producers: []contract.Producer{
		{ID: "collector-git", Repository: "eshu-hq/eshu-collector-git", Path: ".", AuthorityMode: contract.AuthorityCoreIssuedGrant, Kinds: []string{"content", "content_entity", "file", "repository", "shared_followup"}},
		{ID: "git-parser-core", Repository: "eshu-hq/eshu", Path: "go/internal/parser", AuthorityMode: contract.AuthorityCoreOwned, Kinds: []string{"content", "content_entity", "file", "repository", "shared_followup"}},
	},
})
