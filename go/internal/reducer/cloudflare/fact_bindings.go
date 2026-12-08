// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// CloudflareHandleBinding declares DomainCloudflareResourceMaterialization's
// verified reducer consumption of all eight Cloudflare collector fact kinds.
// Build-time metadata only (validated by cmd/fact-kind-registry).
var CloudflareHandleBinding = contract.Bind(contract.Binding{
	ID:         "cloudflare/cloudflare_handle",
	FamilyID:   "cloudflare",
	ReducerDir: "go/internal/reducer/cloudflare",
	Symbol:     "Handle",
	Kinds: []string{
		"cloudflare_zone",
		"cloudflare_dns_record",
		"cloudflare_waf_ruleset",
		"cloudflare_edge_rule",
		"cloudflare_zero_trust_tunnel",
		"cloudflare_access_app",
		"cloudflare_logpush_job",
		"cloudflare_collection_warning",
	},
})
