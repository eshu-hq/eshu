// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package relationships extracts Terraform, Helm, Kustomize, Argo CD, Flux,
// Crossplane package, GCP provider-resource, Terraform-provider schema, and
// related deployment evidence before reducer admission.
//
// The package describes evidence rather than inventing deployment truth:
// extractors emit candidate references, template parameters, and
// first-party reference signals that the reducer later admits or rejects.
// Argo CD extraction treats Application source_repos as independent deployment
// source evidence while preserving singular source_repo compatibility and
// positional source tuple details for path, root, and revision metadata.
// GCP provider relationship extraction is deliberately narrow: it emits
// evidence only when supported resource endpoints each match one distinct
// catalog repository.
// Crossplane package extraction (issue #12641) links a package install or a
// package dependsOn entry to the repository that builds the package only
// through an exact owner/name slug or repository-name match against exactly
// one other catalog repository, never the fuzzy alias matcher.
// Terraform remote-state evidence (issue #12701) is not part of
// DiscoverEvidence: a discovery pass sees a partial owner set and evaluates no
// variables. ExtractTerraformRemoteStateReads turns parsed
// terraform_data_sources rows into reads, and
// ResolveTerraformRemoteStateEvidence links each read to the repository whose
// S3 backend owns its state key with tfstatebackend.MatchStateKeyOwners over
// the canonical, full owner set the caller supplies: exact literal
// (bucket, key) first, then the unique non-self owner of the key when either
// bucket is not an exact literal.
// Schema-driven Terraform extractors load provider schemas from disk via
// RegisterSchemaDrivenTerraformExtractors and fall back to
// RegisterSchemaDrivenTerraformExtractorsFromFS(terraformschema.EmbeddedSchemasFS())
// when the on-disk schema directory is absent or empty. Malformed provider
// schemas and malformed legacy Packer JSON templates emit structured slog.Warn
// diagnostics, and malformed legacy Packer JSON templates are also tallied in
// DiscoveryStats.PackerParseErrors.JSON (Packer HCL parsing lives in the parser).
// Ambiguous signals must remain ambiguous in the output of this package
// until a stronger contract admits them. Extractors should be
// deterministic over the same input bytes and schema inputs so repeated runs
// over a snapshot converge.
package relationships
