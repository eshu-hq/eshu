// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package ansible extracts runtime binary versions, package dependencies, and
// metadata-only secret references from Ansible YAML files.
//
// It recognizes Ansible playbooks, role task lists, role defaults/vars,
// group_vars, host_vars, YAML inventories, and whole-file $ANSIBLE_VAULT
// payloads without altering Kubernetes, Helm, CloudFormation, Kustomize, Flux,
// Atlantis, or GitLab CI YAML handling.
//
// Security contract: literal secret values and Ansible Vault ciphertext hex are
// never emitted into variables, entity metadata, structured payload buckets, or
// runtime evidence. Every emitted secret_reference row sets
// source_cache_withheld=true and carries only provider, key_name, ref_path,
// config_key, source_format, and 1-based line_number metadata.
package ansible
