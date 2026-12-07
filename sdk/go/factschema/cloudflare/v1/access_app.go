// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// AccessApp is the schema-version-1 payload for the "cloudflare_access_app"
// fact kind. It captures Cloudflare Zero Trust Access application identity,
// protected domains, and authentication policy counts without storing identity
// provider secrets or service token values.
type AccessApp struct {
	// AccountID is the Cloudflare account identifier that owns this application.
	AccountID string `json:"account_id"`
	// AppID is the Cloudflare Access application identifier.
	AppID string `json:"app_id"`
	// Name is the Access application display name.
	Name string `json:"name"`
	// AppType is the Access application type (for example "self_hosted", "saas", "ssh").
	AppType string `json:"app_type"`

	// Domain is the optional primary domain protected by the application.
	Domain *string `json:"domain,omitempty"`
	// SelfHostedDomains lists normalized hostnames/paths protected by a
	// self-hosted Access application.
	SelfHostedDomains []string `json:"self_hosted_domains,omitempty"`
	// SessionDuration is the optional configured Access session lifetime
	// (for example "24h").
	SessionDuration *string `json:"session_duration,omitempty"`
	// AllowedIDPCount is the count of identity providers permitted on this app.
	AllowedIDPCount *int32 `json:"allowed_idp_count,omitempty"`
	// PolicyCount is the count of Access policies attached to this app.
	PolicyCount *int32 `json:"policy_count,omitempty"`
	// ServiceAuthEnabled reports whether non-identity service-auth policies are
	// enabled on the application.
	ServiceAuthEnabled *bool `json:"service_auth_enabled,omitempty"`
	// AutoRedirectToIdentity reports whether unauthenticated users are
	// automatically redirected to a single identity provider.
	AutoRedirectToIdentity *bool `json:"auto_redirect_to_identity,omitempty"`
	// CorrelationAnchors lists normalized external identifiers used to link
	// this Access application to zones, tunnels, or protected services.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`
}
