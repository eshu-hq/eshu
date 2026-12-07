// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

// The cloudflare family fact-kind strings are underscore-separated, matching
// the cloud-provider families (aws, gcp, azure). Each constant MUST stay
// byte-equal to its corresponding wire fact-kind string emitted by the
// Cloudflare collector and admitted by the reducer (eshu-hq/eshu#12301).
const (
	// FactKindCloudflareZone is the "cloudflare_zone" fact kind.
	FactKindCloudflareZone = "cloudflare_zone"
	// FactKindCloudflareDNSRecord is the "cloudflare_dns_record" fact kind.
	FactKindCloudflareDNSRecord = "cloudflare_dns_record"
	// FactKindCloudflareWAFRuleset is the "cloudflare_waf_ruleset" fact kind.
	FactKindCloudflareWAFRuleset = "cloudflare_waf_ruleset"
	// FactKindCloudflareEdgeRule is the "cloudflare_edge_rule" fact kind.
	FactKindCloudflareEdgeRule = "cloudflare_edge_rule"
	// FactKindCloudflareZeroTrustTunnel is the "cloudflare_zero_trust_tunnel"
	// fact kind.
	FactKindCloudflareZeroTrustTunnel = "cloudflare_zero_trust_tunnel"
	// FactKindCloudflareAccessApp is the "cloudflare_access_app" fact kind.
	FactKindCloudflareAccessApp = "cloudflare_access_app"
	// FactKindCloudflareLogpushJob is the "cloudflare_logpush_job" fact kind.
	FactKindCloudflareLogpushJob = "cloudflare_logpush_job"
	// FactKindCloudflareCollectionWarning is the "cloudflare_collection_warning"
	// fact kind.
	FactKindCloudflareCollectionWarning = "cloudflare_collection_warning"
)
