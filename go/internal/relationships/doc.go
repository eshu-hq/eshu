// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package relationships extracts Terraform and OpenTofu, CloudFormation,
// Ansible, Helm, Kustomize, Argo CD, Flux, Crossplane package, GCP
// provider-resource, Terraform-provider schema, and related deployment
// evidence before reducer admission.
//
// The package describes evidence rather than inventing deployment truth:
// extractors emit candidate references, template parameters, and
// first-party reference signals that the reducer later admits or rejects.
// CloudFormation extraction is structured-only, consuming parser-emitted
// cloudformation_resources, cloudformation_cross_stack_imports, and
// cloudformation_cross_stack_exports (verified against eshu-parser v0.4.0).
// Cross-stack exports are indexed from the current discovery batch, so
// multi-repo deferred backfill resolves cross-repo Fn::ImportValue edges while
// single-repo streaming batches tally and log no_exporter outcomes.
// Kustomize and Argo CD are structured-preferred: when a file fact in the
// discovery batch carries structured parsed_file_data for a (repository, path),
// sibling content facts skip raw YAML fallback dispatch (preserving raw
// template rendering only for templated Argo CD ApplicationSets). Helm
// consumes structured helm_charts (dependencies, dependency_repositories) and
// helm_values, suppressing raw dependency re-parsing when covered while
// retaining raw Chart.yaml home/sources extraction until eshu-parser emits
// home/sources (v0.4.0 omits them). Ansible consumes structured
// ansible_role_references, ansible_roles, ansible_playbook_imports, and
// ansible_metadata when present (suppressing raw fallback for that path), and
// retains the raw yaml.NewDecoder fallback until eshu-parser emits those
// buckets (v0.4.0 emits variables and iac_runtime_evidence only).
// boundary_guard_test.go freezes the exact non-test .go file allowlist and raw
// YAML/HCL imports under this package; new format parsers belong in
// eshu-parser per docs/internal/design/iac-fact-schema-cutover-contract.md.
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
// Schema-driven Terraform evidence (issue #13418) resolves each resource by
// (provider source, major, type) through github.com/eshu-hq/eshu-sdk/terraformschema:
// the embedded multi-major bundles by default, or ESHU_TERRAFORM_SCHEMA_DIR
// when set, which fails closed (one slog.Error, no schema evidence, a
// DiscoveryStats.TerraformSchema.LoadFailures tally) rather than falling back.
// Resources come from parsed_file_data terraform_resources on a file fact, or
// from an hcl/v2 parse of a raw .tf, .tofu, .tf.json, or .tofu.json content
// fact (tfconfig); both feed one decision path, never use a sensitive or
// write-only attribute as identity, and record schema_resolution_mode.
// Malformed raw Terraform files and malformed legacy Packer JSON templates
// emit structured slog.Warn diagnostics and are tallied in DiscoveryStats
// (Packer HCL parsing lives in the parser).
// Ambiguous signals must remain ambiguous in the output of this package
// until a stronger contract admits them. Extractors should be
// deterministic over the same input bytes and schema inputs so repeated runs
// over a snapshot converge.
package relationships
