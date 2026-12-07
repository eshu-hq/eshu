// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	cloudflarev1 "github.com/eshu-hq/eshu/sdk/go/factschema/cloudflare/v1"
)

// DecodeCloudflareZone decodes env.Payload into the latest cloudflarev1.Zone
// struct for the "cloudflare_zone" fact kind, dispatching on env.SchemaVersion
// major per Contract System v1 §3.2. Callers receive either the decoded struct
// or a classified *DecodeError; they must never substitute a zero-value struct
// on error.
func DecodeCloudflareZone(env Envelope) (cloudflarev1.Zone, error) {
	return decodeLatestMajor[cloudflarev1.Zone](FactKindCloudflareZone, env)
}

// EncodeCloudflareZone marshals a cloudflarev1.Zone into the map[string]any
// payload shape an Envelope carries. It is the inverse of DecodeCloudflareZone
// for schema-version-1 payloads.
func EncodeCloudflareZone(zone cloudflarev1.Zone) (map[string]any, error) {
	return encodeDirectPayload(zone)
}

// DecodeCloudflareDNSRecord decodes env.Payload into the latest
// cloudflarev1.DNSRecord struct for the "cloudflare_dns_record" fact kind. See
// DecodeCloudflareZone for the dispatch and error contract.
func DecodeCloudflareDNSRecord(env Envelope) (cloudflarev1.DNSRecord, error) {
	return decodeLatestMajor[cloudflarev1.DNSRecord](FactKindCloudflareDNSRecord, env)
}

// EncodeCloudflareDNSRecord marshals a cloudflarev1.DNSRecord into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeCloudflareDNSRecord for schema-version-1 payloads.
func EncodeCloudflareDNSRecord(record cloudflarev1.DNSRecord) (map[string]any, error) {
	return encodeDirectPayload(record)
}

// DecodeCloudflareWAFRuleset decodes env.Payload into the latest
// cloudflarev1.WAFRuleset struct for the "cloudflare_waf_ruleset" fact kind.
// See DecodeCloudflareZone for the dispatch and error contract.
func DecodeCloudflareWAFRuleset(env Envelope) (cloudflarev1.WAFRuleset, error) {
	return decodeLatestMajor[cloudflarev1.WAFRuleset](FactKindCloudflareWAFRuleset, env)
}

// EncodeCloudflareWAFRuleset marshals a cloudflarev1.WAFRuleset into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeCloudflareWAFRuleset for schema-version-1 payloads.
func EncodeCloudflareWAFRuleset(ruleset cloudflarev1.WAFRuleset) (map[string]any, error) {
	return encodeDirectPayload(ruleset)
}

// DecodeCloudflareEdgeRule decodes env.Payload into the latest
// cloudflarev1.EdgeRule struct for the "cloudflare_edge_rule" fact kind. See
// DecodeCloudflareZone for the dispatch and error contract.
func DecodeCloudflareEdgeRule(env Envelope) (cloudflarev1.EdgeRule, error) {
	return decodeLatestMajor[cloudflarev1.EdgeRule](FactKindCloudflareEdgeRule, env)
}

// EncodeCloudflareEdgeRule marshals a cloudflarev1.EdgeRule into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeCloudflareEdgeRule for schema-version-1 payloads.
func EncodeCloudflareEdgeRule(rule cloudflarev1.EdgeRule) (map[string]any, error) {
	return encodeDirectPayload(rule)
}

// DecodeCloudflareZeroTrustTunnel decodes env.Payload into the latest
// cloudflarev1.ZeroTrustTunnel struct for the "cloudflare_zero_trust_tunnel"
// fact kind. See DecodeCloudflareZone for the dispatch and error contract.
func DecodeCloudflareZeroTrustTunnel(env Envelope) (cloudflarev1.ZeroTrustTunnel, error) {
	return decodeLatestMajor[cloudflarev1.ZeroTrustTunnel](FactKindCloudflareZeroTrustTunnel, env)
}

// EncodeCloudflareZeroTrustTunnel marshals a cloudflarev1.ZeroTrustTunnel into
// the map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeCloudflareZeroTrustTunnel for schema-version-1 payloads.
func EncodeCloudflareZeroTrustTunnel(tunnel cloudflarev1.ZeroTrustTunnel) (map[string]any, error) {
	return encodeDirectPayload(tunnel)
}

// DecodeCloudflareAccessApp decodes env.Payload into the latest
// cloudflarev1.AccessApp struct for the "cloudflare_access_app" fact kind. See
// DecodeCloudflareZone for the dispatch and error contract.
func DecodeCloudflareAccessApp(env Envelope) (cloudflarev1.AccessApp, error) {
	return decodeLatestMajor[cloudflarev1.AccessApp](FactKindCloudflareAccessApp, env)
}

// EncodeCloudflareAccessApp marshals a cloudflarev1.AccessApp into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeCloudflareAccessApp for schema-version-1 payloads.
func EncodeCloudflareAccessApp(app cloudflarev1.AccessApp) (map[string]any, error) {
	return encodeDirectPayload(app)
}

// DecodeCloudflareLogpushJob decodes env.Payload into the latest
// cloudflarev1.LogpushJob struct for the "cloudflare_logpush_job" fact kind.
// See DecodeCloudflareZone for the dispatch and error contract.
func DecodeCloudflareLogpushJob(env Envelope) (cloudflarev1.LogpushJob, error) {
	return decodeLatestMajor[cloudflarev1.LogpushJob](FactKindCloudflareLogpushJob, env)
}

// EncodeCloudflareLogpushJob marshals a cloudflarev1.LogpushJob into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeCloudflareLogpushJob for schema-version-1 payloads.
func EncodeCloudflareLogpushJob(job cloudflarev1.LogpushJob) (map[string]any, error) {
	return encodeDirectPayload(job)
}

// DecodeCloudflareCollectionWarning decodes env.Payload into the latest
// cloudflarev1.CollectionWarning struct for the "cloudflare_collection_warning"
// fact kind. See DecodeCloudflareZone for the dispatch and error contract.
func DecodeCloudflareCollectionWarning(env Envelope) (cloudflarev1.CollectionWarning, error) {
	return decodeLatestMajor[cloudflarev1.CollectionWarning](FactKindCloudflareCollectionWarning, env)
}

// EncodeCloudflareCollectionWarning marshals a cloudflarev1.CollectionWarning
// into the map[string]any payload shape an Envelope carries. It is the inverse
// of DecodeCloudflareCollectionWarning for schema-version-1 payloads.
func EncodeCloudflareCollectionWarning(warning cloudflarev1.CollectionWarning) (map[string]any, error) {
	return encodeDirectPayload(warning)
}
