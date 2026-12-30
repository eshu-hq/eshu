// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package terraform builds the DomainTerraformCatalogProjection reducer intent
// from one immutable scope generation whenever the generation contains an
// active file fact carrying Terraform provider/module declarations or an active
// terraform_state_provider_binding fact (#12225).
package terraform
