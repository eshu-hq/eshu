// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudcatalog

import (
	"sort"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// Closed provider values served by the catalog and the grouped endpoints.
const (
	// ProviderAWS identifies Amazon Web Services catalog entries composed
	// from the collector awscloud/catalog registry.
	ProviderAWS = "aws"
	// ProviderCloudflare identifies Cloudflare catalog entries composed from
	// the reducer/cloudflare *NodeRow builders.
	ProviderCloudflare = "cloudflare"
)

// Entry is one supported cloud resource type: its provider, collector
// service kind, and fact-schema resource-type token.
type Entry struct {
	// Provider is the closed collector provider, e.g. "aws".
	Provider string
	// ServiceKind is the collector service kind, e.g. "ec2" or "dns".
	ServiceKind string
	// ResourceType is the fact-schema resource-type token, e.g.
	// "aws_ec2_instance" or "cloudflare_zone".
	ResourceType string
}

// cloudflareEntries lists the six CloudResource-projected Cloudflare kinds
// with the service_kind each reducer/cloudflare *NodeRow builder stamps.
// The resource types reference the facts/cloud constants by compiler-checked
// reference; the service kinds must match baseCloudflareNodeRow call sites,
// enforced by TestCloudflareCatalogMatchesNodeRowBuilders.
var cloudflareEntries = []Entry{
	{Provider: ProviderCloudflare, ServiceKind: "dns", ResourceType: cloud.CloudflareZoneFactKind},
	{Provider: ProviderCloudflare, ServiceKind: "dns", ResourceType: cloud.CloudflareDNSRecordFactKind},
	{Provider: ProviderCloudflare, ServiceKind: "waf", ResourceType: cloud.CloudflareWAFRulesetFactKind},
	{Provider: ProviderCloudflare, ServiceKind: "zero_trust", ResourceType: cloud.CloudflareZeroTrustTunnelFactKind},
	{Provider: ProviderCloudflare, ServiceKind: "access", ResourceType: cloud.CloudflareAccessAppFactKind},
	{Provider: ProviderCloudflare, ServiceKind: "logpush", ResourceType: cloud.CloudflareLogpushJobFactKind},
}

// AllEntries returns the full canonical catalog: the AWS snapshot pairs
// plus the six Cloudflare kinds, in deterministic (provider, service_kind,
// resource_type) order. The slice is freshly built on each call so callers
// cannot mutate the registry.
func AllEntries() []Entry {
	out := make([]Entry, 0, len(awsSnapshotEntriesA)+len(awsSnapshotEntriesB)+len(cloudflareEntries))
	out = append(out, awsSnapshotEntriesA...)
	out = append(out, awsSnapshotEntriesB...)
	out = append(out, cloudflareEntries...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		if out[i].ServiceKind != out[j].ServiceKind {
			return out[i].ServiceKind < out[j].ServiceKind
		}
		return out[i].ResourceType < out[j].ResourceType
	})
	return out
}

// EntriesForProvider returns the catalog entries for one provider in
// canonical order, or all entries when provider is empty. Unknown providers
// yield no entries rather than an error, so filter validation stays with the
// HTTP and MCP layers that own the 400 contract.
func EntriesForProvider(provider string) []Entry {
	if provider == "" {
		return AllEntries()
	}
	var out []Entry
	for _, entry := range AllEntries() {
		if entry.Provider == provider {
			out = append(out, entry)
		}
	}
	if out == nil {
		return []Entry{}
	}
	return out
}
