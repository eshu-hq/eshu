// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// GCPIAMBindingHandleBinding declares this package's verified reducer
// consumption of GCP IAM policy observations into gcp_iam_bindings_current
// (#12262). gcp_collection_warning is read for presence only: a generation
// that carries one is partial and never prunes. Build-time metadata only.
var GCPIAMBindingHandleBinding = contract.Bind(contract.Binding{
	ID: "iam/iam_handle_gcp_bindings", FamilyID: "gcp",
	ReducerDir: "go/internal/reducer/gcp/iam", Symbol: "Handle",
	Kinds: []string{"gcp_collection_warning", "gcp_iam_policy_observation"},
})
