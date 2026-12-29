// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// AWSHandleBinding declares this package's verified reducer consumption of
// aws kinds (issue #6629). Build-time metadata only.
var AWSHandleBinding = contract.Bind(contract.Binding{
	ID: "cloud/reducer_handle_aws", FamilyID: "aws",
	ReducerDir: "go/internal/reducer/cloud", Symbol: "Handle",
	Kinds: []string{"aws_relationship", "aws_resource"},
})

// AzureHandleBinding declares this package's verified reducer consumption of
// azure kinds (issue #6629). Build-time metadata only.
var AzureHandleBinding = contract.Bind(contract.Binding{
	ID: "cloud/reducer_handle_azure", FamilyID: "azure",
	ReducerDir: "go/internal/reducer/cloud", Symbol: "Handle",
	Kinds: []string{"azure_cloud_relationship", "azure_cloud_resource"},
})

// GCPHandleBinding declares this package's verified reducer consumption of
// gcp kinds (issue #6629). Build-time metadata only.
var GCPHandleBinding = contract.Bind(contract.Binding{
	ID: "cloud/reducer_handle_gcp", FamilyID: "gcp",
	ReducerDir: "go/internal/reducer/cloud", Symbol: "Handle",
	Kinds: []string{"gcp_cloud_relationship", "gcp_cloud_resource"},
})
