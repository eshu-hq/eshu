// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/admin/audit"
)

// validateProviderEndpointURL validates a URL the server itself later
// fetches (OIDC issuer discovery, SAML metadata_url, GitHub base/api base —
// issue #11862): it must parse, use https, carry a host, and carry no
// userinfo and no fragment. Query strings are allowed. The value is only
// validated, never canonicalized or rewritten, so hash inputs stay the
// trimmed originals. The error names the field and the rule only and never
// interpolates the raw value (the 400 body echoes err.Error(), and userinfo
// must not leak); the url.Parse error is deliberately not wrapped for the
// same reason.
func validateProviderEndpointURL(field, raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" || strings.Contains(raw, "#") {
		return fmt.Errorf("%s must be an https URL with a host and no userinfo or fragment", field)
	}
	return nil
}

// builtProviderConfigWrite is the normalized, validated form of an admin
// provider-config write request: a non-secret Configuration JSON blob, a
// secret JSON blob (sealed by the store, never logged here), and the
// dedup/correlation hashes CreateProviderConfig needs. secretJSON and every
// field it was built from are held only in local variables for the duration
// of one request; nothing here persists them.
type builtProviderConfigWrite struct {
	kind              string // "external_oidc" | "external_saml" | "external_github"
	keyHash           string
	issuerHash        string
	clientIDHash      string
	metadataURLHash   string
	entityIDHash      string
	configurationJSON string
	secretJSON        string
	metadataForHash   string
	// displayLabel and brandPreset are the validated branding edits (#12774):
	// nil when the request omitted the field, a pointer to "" when it asked
	// to clear it.
	displayLabel *string
	brandPreset  *string
}

// oidcConfigurationFields is the non-secret OIDC configuration JSON shape.
type oidcConfigurationFields struct {
	Issuer      string   `json:"issuer"`
	ClientID    string   `json:"client_id"`
	Scopes      []string `json:"scopes,omitempty"`
	GroupClaim  string   `json:"group_claim,omitempty"`
	RedirectURL string   `json:"redirect_url,omitempty"`
}

// oidcSecretFields is the OIDC secret JSON shape sealed by the store.
type oidcSecretFields struct {
	ClientSecret string `json:"client_secret"` // #nosec G101 -- JSON field name, not a credential
}

// samlConfigurationFields is the non-secret SAML configuration JSON shape.
// ServiceProviderEntityID/ServiceProviderACSURL are Eshu's own SP endpoints
// for this provider (#4966 follow-up #4978) — mirrored by samlauth's
// dbSAMLConfiguration, which decodes this same JSON shape at login-resolution
// time; both sides are documented to keep them in sync.
type samlConfigurationFields struct {
	MetadataURL             string `json:"metadata_url,omitempty"`
	MetadataXML             string `json:"metadata_xml,omitempty"`
	EntityID                string `json:"entity_id"`
	GroupAttribute          string `json:"group_attribute,omitempty"`
	ServiceProviderEntityID string `json:"service_provider_entity_id,omitempty"`
	ServiceProviderACSURL   string `json:"service_provider_acs_url,omitempty"`
}

// samlSecretFields is the SAML secret JSON shape sealed by the store.
type samlSecretFields struct {
	SPPrivateKey  string `json:"sp_private_key"` // #nosec G101 -- JSON field name, not a credential
	SPCertificate string `json:"sp_certificate"`
}

// buildKindProviderConfigWrite validates the kind-specific part of an admin
// write request and assembles the configuration/secret JSON and hashes
// CreateProviderConfig/UpdateProviderConfig need; buildProviderConfigWrite
// (branding.go) layers the kind-independent branding on top. It returns a
// plain error (not a sentinel) for every validation failure — the caller maps
// any error from this function to 400.
func buildKindProviderConfigWrite(body providerConfigWriteRequest) (builtProviderConfigWrite, error) {
	switch strings.TrimSpace(strings.ToLower(body.ProviderKind)) {
	case "oidc":
		return buildOIDCProviderConfigWrite(body)
	case "saml":
		return buildSAMLProviderConfigWrite(body)
	case "github":
		return buildGitHubProviderConfigWrite(body)
	default:
		return builtProviderConfigWrite{}, fmt.Errorf("provider_kind must be %q, %q, or %q", "oidc", "saml", "github")
	}
}

func buildOIDCProviderConfigWrite(body providerConfigWriteRequest) (builtProviderConfigWrite, error) {
	issuer := strings.TrimSpace(body.Issuer)
	clientID := strings.TrimSpace(body.ClientID)
	clientSecret := body.ClientSecret
	if issuer == "" || clientID == "" {
		return builtProviderConfigWrite{}, fmt.Errorf("issuer and client_id are required for an oidc provider config")
	}
	if err := validateProviderEndpointURL("issuer", issuer); err != nil {
		return builtProviderConfigWrite{}, err
	}
	if strings.TrimSpace(clientSecret) == "" {
		return builtProviderConfigWrite{}, fmt.Errorf("client_secret is required: write-only secrets must be resupplied on every create or update")
	}

	scopes := append([]string(nil), body.Scopes...)
	sort.Strings(scopes) // deterministic configuration_hash regardless of request field order
	configJSON, err := json.Marshal(oidcConfigurationFields{
		Issuer:      issuer,
		ClientID:    clientID,
		Scopes:      scopes,
		GroupClaim:  strings.TrimSpace(body.GroupClaim),
		RedirectURL: strings.TrimSpace(body.RedirectURL),
	})
	if err != nil {
		return builtProviderConfigWrite{}, fmt.Errorf("encode oidc configuration: %w", err)
	}
	secretJSON, err := json.Marshal(oidcSecretFields{ClientSecret: clientSecret}) // #nosec G117 -- write-only secret payload marshaled solely to be sealed by secretcrypto.Seal; never emitted to any read surface.
	if err != nil {
		return builtProviderConfigWrite{}, fmt.Errorf("encode oidc secret: %w", err)
	}

	return builtProviderConfigWrite{
		kind:              "external_oidc",
		keyHash:           audit.IdentityHash(issuer + "|" + clientID),
		issuerHash:        audit.IdentityHash(issuer),
		clientIDHash:      audit.IdentityHash(clientID),
		configurationJSON: string(configJSON),
		secretJSON:        string(secretJSON),
	}, nil
}

func buildSAMLProviderConfigWrite(body providerConfigWriteRequest) (builtProviderConfigWrite, error) {
	entityID := strings.TrimSpace(body.EntityID)
	metadataURL := strings.TrimSpace(body.MetadataURL)
	metadataXML := strings.TrimSpace(body.MetadataXML)
	privateKey := body.SPPrivateKey
	cert := body.SPCertificate
	if entityID == "" {
		return builtProviderConfigWrite{}, fmt.Errorf("entity_id is required for a saml provider config")
	}
	if metadataURL == "" && metadataXML == "" {
		return builtProviderConfigWrite{}, fmt.Errorf("metadata_url or metadata_xml is required for a saml provider config")
	}
	if metadataURL != "" {
		if err := validateProviderEndpointURL("metadata_url", metadataURL); err != nil {
			return builtProviderConfigWrite{}, err
		}
	}
	if strings.TrimSpace(privateKey) == "" || strings.TrimSpace(cert) == "" {
		return builtProviderConfigWrite{}, fmt.Errorf("sp_private_key and sp_certificate are required: write-only secrets must be resupplied on every create or update")
	}

	configJSON, err := json.Marshal(samlConfigurationFields{
		MetadataURL:             metadataURL,
		MetadataXML:             metadataXML,
		EntityID:                entityID,
		GroupAttribute:          strings.TrimSpace(body.GroupAttribute),
		ServiceProviderEntityID: strings.TrimSpace(body.ServiceProviderEntityID),
		ServiceProviderACSURL:   strings.TrimSpace(body.ServiceProviderACSURL),
	})
	if err != nil {
		return builtProviderConfigWrite{}, fmt.Errorf("encode saml configuration: %w", err)
	}
	// Write-only secret payload marshaled solely to be sealed by
	// secretcrypto.Seal; never emitted to any read surface — same intent as
	// oidcSecretFields above. No #nosec G117 annotation here: verified with
	// the pinned gosec (v2.30.1-0.20261026162949-ff25931a2edd) that this line genuinely reports 0 findings,
	// because G117's hardcoded-credential regex is word-boundary-anchored and
	// the "SP" prefix on SPPrivateKey/SPCertificate defeats that match. Adding
	// an unneeded #nosec directive would be dead and could mask a real future
	// finding on this line.
	secretJSON, err := json.Marshal(samlSecretFields{SPPrivateKey: privateKey, SPCertificate: cert})
	if err != nil {
		return builtProviderConfigWrite{}, fmt.Errorf("encode saml secret: %w", err)
	}

	metadataForHash := metadataXML
	if metadataForHash == "" {
		metadataForHash = metadataURL
	}

	return builtProviderConfigWrite{
		kind:              "external_saml",
		keyHash:           audit.IdentityHash(entityID),
		entityIDHash:      audit.IdentityHash(entityID),
		metadataURLHash:   audit.IdentityHash(metadataURL),
		configurationJSON: string(configJSON),
		secretJSON:        string(secretJSON),
		metadataForHash:   metadataForHash,
	}, nil
}

// githubConfigurationFields mirrors githublogin.dbProviderConfiguration
// (that package cannot import this one without a cycle — see its own
// documented duplication note).
type githubConfigurationFields struct {
	ClientID    string   `json:"client_id"`
	BaseURL     string   `json:"base_url,omitempty"`
	APIBaseURL  string   `json:"api_base_url,omitempty"`
	RedirectURL string   `json:"redirect_url,omitempty"`
	Scopes      []string `json:"scopes,omitempty"`
	AllowedOrgs []string `json:"allowed_orgs"`
}

// githubSecretFields mirrors githublogin.dbProviderSecret.
type githubSecretFields struct {
	ClientSecret string `json:"client_secret"` // #nosec G101 -- JSON field name, not a credential
}

func buildGitHubProviderConfigWrite(body providerConfigWriteRequest) (builtProviderConfigWrite, error) {
	clientID := strings.TrimSpace(body.ClientID)
	clientSecret := body.ClientSecret
	baseURL := strings.TrimSpace(body.BaseURL)
	apiBaseURL := strings.TrimSpace(body.APIBaseURL)
	if clientID == "" {
		return builtProviderConfigWrite{}, fmt.Errorf("client_id is required for a github provider config")
	}
	// Empty base/api URLs are accepted: they select the github.com /
	// api.github.com defaults (githublogin.EffectiveAPIBaseURL).
	if baseURL != "" {
		if err := validateProviderEndpointURL("base_url", baseURL); err != nil {
			return builtProviderConfigWrite{}, err
		}
	}
	if apiBaseURL != "" {
		if err := validateProviderEndpointURL("api_base_url", apiBaseURL); err != nil {
			return builtProviderConfigWrite{}, err
		}
	}
	if strings.TrimSpace(clientSecret) == "" {
		return builtProviderConfigWrite{}, fmt.Errorf("client_secret is required: write-only secrets must be resupplied on every create or update")
	}
	allowedOrgs := make([]string, 0, len(body.AllowedOrgs))
	seenOrgs := map[string]struct{}{}
	for _, org := range body.AllowedOrgs {
		org = strings.ToLower(strings.TrimSpace(org))
		if org == "" {
			continue
		}
		if _, exists := seenOrgs[org]; exists {
			continue
		}
		seenOrgs[org] = struct{}{}
		allowedOrgs = append(allowedOrgs, org)
	}
	sort.Strings(allowedOrgs)
	if len(allowedOrgs) == 0 {
		return builtProviderConfigWrite{}, fmt.Errorf("allowed_orgs is required and must be non-empty for a github provider config: a github provider with no org allow-list would let any github account sign in")
	}

	scopes := append([]string(nil), body.Scopes...)
	sort.Strings(scopes) // deterministic configuration_hash regardless of request field order
	configJSON, err := json.Marshal(githubConfigurationFields{
		ClientID:    clientID,
		BaseURL:     baseURL,
		APIBaseURL:  apiBaseURL,
		RedirectURL: strings.TrimSpace(body.RedirectURL),
		Scopes:      scopes,
		AllowedOrgs: allowedOrgs,
	})
	if err != nil {
		return builtProviderConfigWrite{}, fmt.Errorf("encode github configuration: %w", err)
	}
	secretJSON, err := json.Marshal(githubSecretFields{ClientSecret: clientSecret}) // #nosec G117 -- write-only secret payload marshaled solely to be sealed by secretcrypto.Seal; never emitted to any read surface.
	if err != nil {
		return builtProviderConfigWrite{}, fmt.Errorf("encode github secret: %w", err)
	}

	keySeed := baseURL
	if keySeed == "" {
		keySeed = "https://github.com"
	}
	return builtProviderConfigWrite{
		kind:              "external_github",
		keyHash:           audit.IdentityHash(keySeed + "|" + clientID),
		issuerHash:        audit.IdentityHash(keySeed),
		clientIDHash:      audit.IdentityHash(clientID),
		configurationJSON: string(configJSON),
		secretJSON:        string(secretJSON),
	}, nil
}
