// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package v1 defines the schema-version-1 typed payload structs for the
// "cloudflare" fact family (Contract System v1 §3.1, eshu-hq/eshu#12301).
//
// The family carries eight underscore-separated fact kinds describing
// Cloudflare edge and Zero Trust infrastructure:
//
//   - Zone ("cloudflare_zone")
//   - DNSRecord ("cloudflare_dns_record")
//   - WAFRuleset ("cloudflare_waf_ruleset")
//   - EdgeRule ("cloudflare_edge_rule")
//   - ZeroTrustTunnel ("cloudflare_zero_trust_tunnel")
//   - AccessApp ("cloudflare_access_app")
//   - LogpushJob ("cloudflare_logpush_job")
//   - CollectionWarning ("cloudflare_collection_warning")
//
// Each kind is decoded through the parent factschema package's kind-keyed seam
// (factschema.DecodeCloudflare*, decode_cloudflare.go) and encoded through
// factschema.EncodeCloudflare*.
//
// Required fields are non-pointer fields without an omitempty json tag.
// DecodeCloudflare* enforces top-level required fields: an absent or
// explicitly null top-level required key decodes to a classified
// ClassificationInputInvalid *DecodeError naming the field, never a zero-value
// struct. Nested WAFRuleSummary required fields (rule_id, action, enabled) are
// enforced by the checked-in JSON Schema and collector/conformance rather than
// DecodeCloudflareWAFRuleset, matching sibling families with nested structs.
// Optional scalar fields are pointers carrying omitempty, and optional slices
// and maps carry omitempty.
//
// Privacy and security hygiene: these contracts model metadata, normalized
// hostnames/targets, counts, and opaque fingerprints only. They intentionally
// omit secret values, API credentials, raw WAF or edge rule expressions, raw
// header values, and raw Logpush log payloads.
//
// The reducer decodes only the latest struct for each kind. Version shims for
// an older schema major live in the parent factschema package's decode seam
// (decodeLatestMajor in decode.go), never in this package.
package v1
