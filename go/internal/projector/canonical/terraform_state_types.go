// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import contractcanonical "github.com/eshu-hq/eshu/go/internal/contract/canonical"

// TerraformStateResourceRow carries one Terraform state resource instance for
// canonical graph projection.
type TerraformStateResourceRow = contractcanonical.TerraformStateResourceRow

// TerraformStateModuleRow carries one Terraform module observed in state.
type TerraformStateModuleRow = contractcanonical.TerraformStateModuleRow

// TerraformStateOutputRow carries one Terraform output observed in state.
type TerraformStateOutputRow = contractcanonical.TerraformStateOutputRow

// terraformStateSnapshotContext carries the lineage/serial/backend identity
// of the most recent terraform_state_snapshot fact in a materialization
// batch, threaded through the resource/module/output row builders in
// tfstate_canonical.go so every row from one state file shares the same
// snapshot-level fields.
type terraformStateSnapshotContext struct {
	Lineage          string
	Serial           int64
	BackendKind      string
	LocatorHash      string
	ScopeLocatorHash string
	StatePath        string
}

// terraformStateProviderBindingInfo carries the parsed provider-binding
// fields terraformStateProviderBindingsByResource joins onto a resource row
// by ResourceAddress (#5446). Only the three fields the graph writer
// promotes onto TerraformStateResource are carried here (ProviderHostname
// and ProviderNamespace, also present on the decoded tfstatev1.ProviderBinding,
// are substrings of ProviderSourceAddress and are not separately persisted).
type terraformStateProviderBindingInfo struct {
	Provider              string
	ProviderSourceAddress string
	ProviderAlias         string
}
