// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// Zone is the schema-version-1 payload for the "cloudflare_zone" fact kind. It
// captures a Cloudflare DNS zone's identity, lifecycle posture, nameservers,
// TLS settings, and correlation anchors.
type Zone struct {
	// AccountID is the Cloudflare account identifier that owns this zone.
	AccountID string `json:"account_id"`
	// ZoneID is the Cloudflare zone identifier.
	ZoneID string `json:"zone_id"`
	// ZoneName is the zone's canonical domain name (for example "example.com").
	ZoneName string `json:"zone_name"`
	// Status is the zone lifecycle status (for example "active", "pending").
	Status string `json:"status"`

	// AccountName is the optional human-readable Cloudflare account name.
	AccountName *string `json:"account_name,omitempty"`
	// Paused reports whether proxying is paused for the zone.
	Paused *bool `json:"paused,omitempty"`
	// Type is the Cloudflare zone setup type (for example "full", "partial").
	Type *string `json:"type,omitempty"`
	// PlanName is the optional Cloudflare plan name attached to the zone.
	PlanName *string `json:"plan_name,omitempty"`
	// DevelopmentMode reports whether development mode is active on the zone.
	DevelopmentMode *bool `json:"development_mode,omitempty"`
	// NameServers lists the Cloudflare-assigned authoritative nameservers.
	NameServers []string `json:"name_servers,omitempty"`
	// OriginalNameServers lists the pre-migration nameservers observed on the
	// zone, when present.
	OriginalNameServers []string `json:"original_name_servers,omitempty"`
	// TLSMode is the zone SSL/TLS encryption mode (for example "strict").
	TLSMode *string `json:"tls_mode,omitempty"`
	// MinTLSVersion is the minimum TLS protocol version enforced on the zone.
	MinTLSVersion *string `json:"min_tls_version,omitempty"`
	// AlwaysUseHTTPS reports whether HTTP requests redirect to HTTPS.
	AlwaysUseHTTPS *bool `json:"always_use_https,omitempty"`
	// CorrelationAnchors lists normalized external identifiers used to link
	// this zone to downstream cloud, DNS, or repository entities.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}
