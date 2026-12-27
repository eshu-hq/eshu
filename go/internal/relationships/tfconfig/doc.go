// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package tfconfig reads the identity-relevant view of Terraform and OpenTofu
// configuration for schema-driven relationship evidence (issue #13418).
//
// Parse reads one .tf, .tofu, .tf.json, or .tofu.json file with the pure-Go
// github.com/hashicorp/hcl/v2 parser (native syntax, or HCL JSON for names
// ending in .json) and returns its resource blocks and same-file
// terraform { required_providers } entries. FromParsedFileData builds the same
// File from a file fact's parsed_file_data buckets (terraform_resources,
// terraform_blocks, terraform_lock_providers), so a raw content fact and a
// parsed file fact for one source yield equal File values.
//
// Resource.Literals holds only literal string values: top-level attributes and
// direct attributes of the metadata block. Comments never contribute,
// interpolations, references, and function calls are dynamic and absent, and
// the meta-arguments count, for_each, provider, and depends_on are skipped.
// File.PinFor picks the provider source and major a resource resolves
// against: an exact locked version first, then a single-major version
// constraint, else major 0 (a union lookup).
//
// The package holds no state, so every function is safe for concurrent use. It
// imports no CGO code and never evaluates expressions against variables.
package tfconfig
