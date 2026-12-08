// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// AWSHandleBinding declares this package's verified reducer consumption of
// aws_dns_record and aws_resource facts. Build-time metadata only.
var AWSHandleBinding = contract.Bind(contract.Binding{
	ID:         "dns/dns_handle_aws",
	FamilyID:   "aws",
	ReducerDir: "go/internal/reducer/cloud/dns",
	Symbol:     "Handle",
	Kinds:      []string{"aws_dns_record", "aws_resource"},
})

// GCPHandleBinding declares this package's verified reducer consumption of
// gcp_dns_record and gcp_cloud_resource facts. Build-time metadata only.
var GCPHandleBinding = contract.Bind(contract.Binding{
	ID:         "dns/dns_handle_gcp",
	FamilyID:   "gcp",
	ReducerDir: "go/internal/reducer/cloud/dns",
	Symbol:     "Handle",
	Kinds:      []string{"gcp_dns_record", "gcp_cloud_resource"},
})

// AzureHandleBinding declares this package's verified reducer consumption of
// azure_dns_record and azure_cloud_resource facts. Build-time metadata only.
var AzureHandleBinding = contract.Bind(contract.Binding{
	ID:         "dns/dns_handle_azure",
	FamilyID:   "azure",
	ReducerDir: "go/internal/reducer/cloud/dns",
	Symbol:     "Handle",
	Kinds:      []string{"azure_dns_record", "azure_cloud_resource"},
})

// CloudflareHandleBinding declares this package's verified reducer consumption
// of cloudflare_dns_record and cloudflare_zone facts. Build-time metadata only.
var CloudflareHandleBinding = contract.Bind(contract.Binding{
	ID:         "dns/dns_handle_cloudflare",
	FamilyID:   "cloudflare",
	ReducerDir: "go/internal/reducer/cloud/dns",
	Symbol:     "Handle",
	Kinds:      []string{"cloudflare_dns_record", "cloudflare_zone"},
})
