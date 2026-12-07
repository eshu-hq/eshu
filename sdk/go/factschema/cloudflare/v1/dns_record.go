// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// DNSRecord is the schema-version-1 payload for the "cloudflare_dns_record"
// fact kind. It captures normalized DNS record metadata, proxy status, and
// optional redacted/fingerprinted targets without storing sensitive record
// content in plaintext.
type DNSRecord struct {
	// AccountID is the Cloudflare account identifier that owns the parent zone.
	AccountID string `json:"account_id"`
	// ZoneID is the Cloudflare zone identifier that owns this DNS record.
	ZoneID string `json:"zone_id"`
	// RecordID is the Cloudflare DNS record identifier.
	RecordID string `json:"record_id"`
	// RecordName is the DNS record name as returned by Cloudflare.
	RecordName string `json:"record_name"`
	// NormalizedRecordName is the lowercased, trailing-dot-trimmed record name.
	NormalizedRecordName string `json:"normalized_record_name"`
	// RecordType is the DNS record type (for example "A", "AAAA", "CNAME", "TXT").
	RecordType string `json:"record_type"`
	// Proxied reports whether traffic for this record flows through Cloudflare.
	Proxied bool `json:"proxied"`

	// ZoneName is the optional parent zone's canonical domain name.
	ZoneName *string `json:"zone_name,omitempty"`
	// Proxiable reports whether Cloudflare allows proxying for this record.
	Proxiable *bool `json:"proxiable,omitempty"`
	// Target is the optional record target value when safe to retain verbatim
	// (omitted when redacted).
	Target *string `json:"target,omitempty"`
	// NormalizedTarget is the lowercased, normalized target hostname or address
	// when safe to retain verbatim.
	NormalizedTarget *string `json:"normalized_target,omitempty"`
	// TargetFingerprint is a deterministic hash of the target value so redacted
	// records remain correlatable without exposing raw content.
	TargetFingerprint *string `json:"target_fingerprint,omitempty"`
	// TargetRedacted reports whether the raw target content was redacted prior
	// to emission.
	TargetRedacted *bool `json:"target_redacted,omitempty"`
	// TTLSeconds is the DNS record TTL in seconds (1 indicates Cloudflare auto).
	TTLSeconds *int64 `json:"ttl_seconds,omitempty"`
	// Priority is the optional MX/SRV record priority.
	Priority *int32 `json:"priority,omitempty"`
	// Comment is the optional operator comment attached to the DNS record.
	Comment *string `json:"comment,omitempty"`
	// Tags lists optional Cloudflare DNS record tags.
	Tags []string `json:"tags,omitempty"`
	// CorrelationAnchors lists normalized external identifiers used to link
	// this record to downstream origins, services, or cloud resources.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}
