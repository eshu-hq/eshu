// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package terraform owns Terraform state canonical rows, resolver contracts,
// Cypher templates, and statement-free write parts (including broadened
// MATCHES_STATE resolution with resolution_method provenance and
// TerraformBackend -> TerraformStateResource TRACKS_STATE projection and
// scoped delta retraction). The parent cypher package owns Statement
// construction and phase dispatch.
package terraform
