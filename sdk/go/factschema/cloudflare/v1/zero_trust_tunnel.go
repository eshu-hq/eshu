// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// ZeroTrustTunnel is the schema-version-1 payload for the
// "cloudflare_zero_trust_tunnel" fact kind. It captures Cloudflare Tunnel
// identity, health posture, ingress hostnames, and backend origin service
// targets without storing tunnel credentials or tokens.
type ZeroTrustTunnel struct {
	// AccountID is the Cloudflare account identifier that owns this tunnel.
	AccountID string `json:"account_id"`
	// TunnelID is the Cloudflare Zero Trust tunnel identifier.
	TunnelID string `json:"tunnel_id"`
	// Name is the tunnel display name.
	Name string `json:"name"`
	// Status is the tunnel status (for example "healthy", "degraded", "inactive").
	Status string `json:"status"`

	// TunnelType is the optional tunnel flavor (for example "cfd_tunnel", "warp_connector").
	TunnelType *string `json:"tunnel_type,omitempty"`
	// RemoteConfig reports whether the tunnel uses Cloudflare-managed remote
	// ingress configuration.
	RemoteConfig *bool `json:"remote_config,omitempty"`
	// ConnectionCount is the number of active cloudflared connector connections.
	ConnectionCount *int32 `json:"connection_count,omitempty"`
	// IngressHostnames lists normalized public hostnames routed through the tunnel.
	IngressHostnames []string `json:"ingress_hostnames,omitempty"`
	// OriginServices lists sanitized backend origin service URLs or endpoints
	// configured on tunnel ingress rules (credentials stripped).
	OriginServices []string `json:"origin_services,omitempty"`
	// ConnectorVersions lists observed cloudflared connector client versions.
	ConnectorVersions []string `json:"connector_versions,omitempty"`
	// CreatedAt is the optional RFC3339 creation timestamp reported by Cloudflare.
	CreatedAt *string `json:"created_at,omitempty"`
	// CorrelationAnchors lists normalized external identifiers used to link
	// this tunnel to hostnames, DNS records, or internal services.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}
