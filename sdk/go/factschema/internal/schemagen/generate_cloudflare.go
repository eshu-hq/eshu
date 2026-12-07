// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemagen

import (
	cloudflarev1 "github.com/eshu-hq/eshu/sdk/go/factschema/cloudflare/v1"
)

// CloudflareZoneSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "cloudflare_zone" payload.
const CloudflareZoneSchemaID = schemaBaseID + "cloudflare/v1/zone.schema.json"

// CloudflareZoneSchema returns the JSON Schema bytes for cloudflarev1.Zone.
func CloudflareZoneSchema() ([]byte, error) {
	return reflectSchema(CloudflareZoneSchemaID, "Eshu cloudflare_zone Payload (schema version 1)", &cloudflarev1.Zone{})
}

// CloudflareDNSRecordSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "cloudflare_dns_record" payload.
const CloudflareDNSRecordSchemaID = schemaBaseID + "cloudflare/v1/dns_record.schema.json"

// CloudflareDNSRecordSchema returns the JSON Schema bytes for
// cloudflarev1.DNSRecord.
func CloudflareDNSRecordSchema() ([]byte, error) {
	return reflectSchema(CloudflareDNSRecordSchemaID, "Eshu cloudflare_dns_record Payload (schema version 1)", &cloudflarev1.DNSRecord{})
}

// CloudflareWAFRulesetSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "cloudflare_waf_ruleset" payload.
const CloudflareWAFRulesetSchemaID = schemaBaseID + "cloudflare/v1/waf_ruleset.schema.json"

// CloudflareWAFRulesetSchema returns the JSON Schema bytes for
// cloudflarev1.WAFRuleset.
func CloudflareWAFRulesetSchema() ([]byte, error) {
	return reflectSchema(CloudflareWAFRulesetSchemaID, "Eshu cloudflare_waf_ruleset Payload (schema version 1)", &cloudflarev1.WAFRuleset{})
}

// CloudflareEdgeRuleSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "cloudflare_edge_rule" payload.
const CloudflareEdgeRuleSchemaID = schemaBaseID + "cloudflare/v1/edge_rule.schema.json"

// CloudflareEdgeRuleSchema returns the JSON Schema bytes for
// cloudflarev1.EdgeRule.
func CloudflareEdgeRuleSchema() ([]byte, error) {
	return reflectSchema(CloudflareEdgeRuleSchemaID, "Eshu cloudflare_edge_rule Payload (schema version 1)", &cloudflarev1.EdgeRule{})
}

// CloudflareZeroTrustTunnelSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "cloudflare_zero_trust_tunnel" payload.
const CloudflareZeroTrustTunnelSchemaID = schemaBaseID + "cloudflare/v1/zero_trust_tunnel.schema.json"

// CloudflareZeroTrustTunnelSchema returns the JSON Schema bytes for
// cloudflarev1.ZeroTrustTunnel.
func CloudflareZeroTrustTunnelSchema() ([]byte, error) {
	return reflectSchema(CloudflareZeroTrustTunnelSchemaID, "Eshu cloudflare_zero_trust_tunnel Payload (schema version 1)", &cloudflarev1.ZeroTrustTunnel{})
}

// CloudflareAccessAppSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "cloudflare_access_app" payload.
const CloudflareAccessAppSchemaID = schemaBaseID + "cloudflare/v1/access_app.schema.json"

// CloudflareAccessAppSchema returns the JSON Schema bytes for
// cloudflarev1.AccessApp.
func CloudflareAccessAppSchema() ([]byte, error) {
	return reflectSchema(CloudflareAccessAppSchemaID, "Eshu cloudflare_access_app Payload (schema version 1)", &cloudflarev1.AccessApp{})
}

// CloudflareLogpushJobSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "cloudflare_logpush_job" payload.
const CloudflareLogpushJobSchemaID = schemaBaseID + "cloudflare/v1/logpush_job.schema.json"

// CloudflareLogpushJobSchema returns the JSON Schema bytes for
// cloudflarev1.LogpushJob.
func CloudflareLogpushJobSchema() ([]byte, error) {
	return reflectSchema(CloudflareLogpushJobSchemaID, "Eshu cloudflare_logpush_job Payload (schema version 1)", &cloudflarev1.LogpushJob{})
}

// CloudflareCollectionWarningSchemaID is the checked-in JSON Schema $id for the
// schema-version-1 "cloudflare_collection_warning" payload.
const CloudflareCollectionWarningSchemaID = schemaBaseID + "cloudflare/v1/collection_warning.schema.json"

// CloudflareCollectionWarningSchema returns the JSON Schema bytes for
// cloudflarev1.CollectionWarning.
func CloudflareCollectionWarningSchema() ([]byte, error) {
	return reflectSchema(CloudflareCollectionWarningSchemaID, "Eshu cloudflare_collection_warning Payload (schema version 1)", &cloudflarev1.CollectionWarning{})
}
