// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package terraformschema loads packaged Terraform provider schemas and
// classifies resource types into ESHU-facing service and category labels.
//
// LoadProviderSchema and LoadProviderSchemaFromFS read gzipped or plain JSON
// produced by `terraform providers schema -json`, merge metadata-nested
// attributes, and return a normalized ProviderSchemaInfo. Missing files return
// (nil, nil); unreadable or malformed gzip/JSON schemas return a wrapped error.
// InferIdentityKeys walks known identity attribute patterns to pick stable
// name keys per resource.
// ClassifyResourceCategory and ClassifyResourceService map raw resource
// types onto exact resource classifications and the curated category and
// service tables in categories.go.
// DefaultSchemaDir resolves the packaged schemas directory from the source
// file location and lets ESHU_TERRAFORM_SCHEMA_DIR override that path for
// focused schema tests. EmbeddedSchemasFS returns the same bundle through
// Go embed so containerized runtime binaries (e.g.,
// collector-terraform-state) can resolve provider attribute coverage
// without a source-tree path; the disk lookup remains canonical for
// build-time tooling and tests.
package terraformschema
