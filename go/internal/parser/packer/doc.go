// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package packer extracts base AMI metadata, invoked Ansible playbooks,
// baked runtime versions, OS/archive dependencies, and metadata-only secret
// references from Packer HCL2 (*.pkr.hcl, *.pkrvars.hcl) and legacy Packer
// JSON (*.pkr.json or builder/provisioner JSON templates).
//
// Security contract: Packer HCL2 parsing never falls through to Terraform
// variable/local extraction, and neither HCL2 nor legacy JSON parsing emits
// literal secret variable defaults, sensitive values, or unredacted snippets.
// Every secret_reference row sets source_cache_withheld=true and carries only
// provider, key_name, ref_path, config_key, source_format, and 1-based
// line_number metadata.
package packer
