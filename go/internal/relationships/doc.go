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
// Terraform remote-state extraction (issue #12701) links a
// `data "terraform_remote_state"` read to the repository whose S3 backend
// owns the read state key, using tfstatebackend.MatchStateKeyOwners over the
// backend blocks present in the same DiscoverEvidence pass: exact literal
// (bucket, key) first, then the unique non-self owner of the key when either
// bucket is not a literal. A single-repository pass therefore emits no
// remote-state edge.
// Ambiguous signals must remain ambiguous in the output of this package
// until a stronger contract admits them. Extractors should be
// deterministic over the same input bytes and schema inputs so repeated runs
// over a snapshot converge.
package relationships
