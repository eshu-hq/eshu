// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"compress/flate"
	"crypto/x509"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/crewjam/saml"
	dsig "github.com/russellhaering/goxmldsig"
)

// IdentityConfig is the synthetic example.test identity this mock IdP hands
// back for every login. It is intentionally single-identity, mirroring
// mock-oidc-idp: the E2E suites this binary supports (issue #11889) drive one
// scripted login per container, choosing the identity through MOCK_SAML_* env
// vars at startup rather than through a login form.
type IdentityConfig struct {
	Subject string
	Email   string
	Groups  []string
}

// ServerConfig configures one mock SAML IdP instance.
type ServerConfig struct {
	// EntityID is this IdP's SAML entity ID. It is independent of BaseURL:
	// it is echoed verbatim into the metadata EntityID and the response
	// Issuer, both of which Eshu's SP validates against the sealed provider
	// config, so it must be the exact string the provider config expects.
	EntityID string
	// BaseURL is this IdP's own reachable base address. The SSO endpoint is
	// BaseURL + "/sso"; Eshu's SP validates the response Destination against
	// it, so it must be the exact URL callers reach this container at.
	BaseURL string
	// Identity is the synthetic user returned for every login.
	Identity IdentityConfig
}

// Server is a minimal SAML 2.0 Identity Provider built on crewjam's
// IdentityProvider. It signs with an ephemeral RSA key minted at boot (see
// keys.go) and returns one configured example.test identity for every
// AuthnRequest, with no credential prompt. It exists only to give local and
// CI browser-auth E2E suites a deterministic SAML counterparty (issue
// #11889); nothing outside a test SP should ever point at it.
type Server struct {
	idp *saml.IdentityProvider
	// certificate is the active signing certificate. Production code never
	// reads it; tests use it to pin per-boot key rotation.
	certificate *x509.Certificate
}

// NewServer builds a Server ready to mount with Mux.
func NewServer(cfg ServerConfig) (*Server, error) {
	entityID := strings.TrimSpace(cfg.EntityID)
	if entityID == "" {
		return nil, fmt.Errorf("mock-saml-idp: entity ID is required")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		return nil, fmt.Errorf("mock-saml-idp: base URL is required")
	}
	parsedBase, err := url.Parse(baseURL)
	if err != nil || !parsedBase.IsAbs() {
		return nil, fmt.Errorf("mock-saml-idp: base URL must be absolute: %q", cfg.BaseURL)
	}
	if strings.TrimSpace(cfg.Identity.Subject) == "" {
		return nil, fmt.Errorf("mock-saml-idp: identity subject is required")
	}
	key, cert, err := newEphemeralKeyPair(time.Now())
	if err != nil {
		return nil, err
	}
	metadataURL, err := url.Parse(entityID)
	if err != nil || !metadataURL.IsAbs() {
		return nil, fmt.Errorf("mock-saml-idp: entity ID must be an absolute URI: %q", cfg.EntityID)
	}
	ssoURL, err := url.Parse(baseURL + "/sso")
	if err != nil {
		return nil, fmt.Errorf("mock-saml-idp: SSO URL must parse: %w", err)
	}
	validDuration := ephemeralCertLifetime
	fixed := fixedSession(cfg.Identity)
	return &Server{
		idp: &saml.IdentityProvider{
			Key:         key,
			Certificate: cert,
			// crewjam logs request failures through this logger; a nil
			// Interface panics on the first malformed request.
			Logger:                  log.New(os.Stderr, "mock-saml-idp: ", log.LstdFlags),
			MetadataURL:             *metadataURL,
			SSOURL:                  *ssoURL,
			SignatureMethod:         dsig.RSASHA256SignatureMethod,
			ValidDuration:           &validDuration,
			SessionProvider:         fixed,
			ServiceProviderProvider: synthesizedSPProvider{},
		},
		certificate: cert,
	}, nil
}

// Mux returns an http.Handler serving the two endpoints this mock IdP
// implements: the SAML metadata document and the SSO endpoint. The SSO route
// carries no method qualifier so both HTTP-Redirect (GET) and HTTP-POST
// AuthnRequests reach crewjam's ServeSSO, which rejects anything else.
func (s *Server) Mux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metadata", s.idp.ServeMetadata)
	mux.HandleFunc("/sso", s.idp.ServeSSO)
	return mux
}

// fixedSessionProvider returns the configured identity for every request,
// with no credential prompt: this mock has exactly one identity.
type fixedSessionProvider struct {
	identity IdentityConfig
}

// fixedSession builds the session provider for an identity.
func fixedSession(identity IdentityConfig) fixedSessionProvider {
	return fixedSessionProvider{identity: identity}
}

// GetSession implements saml.SessionProvider. It never writes a login form
// and never returns nil: every AuthnRequest is answered as the configured
// identity.
func (p fixedSessionProvider) GetSession(_ http.ResponseWriter, _ *http.Request, _ *saml.IdpAuthnRequest) *saml.Session {
	groups := append([]string(nil), p.identity.Groups...)
	values := func(items []string) []saml.AttributeValue {
		out := make([]saml.AttributeValue, 0, len(items))
		for _, item := range items {
			out = append(out, saml.AttributeValue{Type: "xs:string", Value: item})
		}
		return out
	}
	custom := []saml.Attribute{
		{
			// FriendlyName stays empty on purpose: the production verifier
			// (saml_verifier.go) indexes Attribute.Name and
			// Attribute.FriendlyName separately, so a FriendlyName equal to
			// Name would double-count every value.
			Name:         "groups",
			FriendlyName: "",
			Values:       values(groups),
		},
		{
			Name:         "email",
			FriendlyName: "",
			Values:       values([]string{p.identity.Email}),
		},
	}
	return &saml.Session{
		NameID:           p.identity.Subject,
		NameIDFormat:     string(saml.PersistentNameIDFormat),
		UserName:         p.identity.Subject,
		UserEmail:        p.identity.Email,
		Groups:           groups,
		CustomAttributes: custom,
	}
}

// maxAuthnRequestBytes caps the raw AuthnRequest this mock parses while
// resolving the synthesized SP, matching the 1 MiB cap the production ACS
// handler applies to inbound responses.
const maxAuthnRequestBytes = 1 << 20

// synthesizedSPProvider implements saml.ServiceProviderProvider without a
// registry: it trusts the Issuer and AssertionConsumerServiceURL the
// AuthnRequest itself carries and synthesizes one HTTP-POST ACS endpoint for
// them, mirroring mock-oidc-idp accepting any test client_id. It is stateless
// and safe for concurrent use.
type synthesizedSPProvider struct{}

// GetServiceProvider resolves the SP metadata for serviceProviderID from the
// inbound AuthnRequest. It returns os.ErrNotExist (which crewjam turns into a
// 400) when the request carries no usable Issuer or no ACS URL.
func (synthesizedSPProvider) GetServiceProvider(r *http.Request, serviceProviderID string) (*saml.EntityDescriptor, error) {
	issuer, acsURL, err := authnRequestEndpoints(r)
	if err != nil {
		return nil, err
	}
	if issuer == "" || issuer != serviceProviderID {
		return nil, os.ErrNotExist
	}
	if acsURL == "" {
		return nil, os.ErrNotExist
	}
	isDefault := true
	return &saml.EntityDescriptor{
		EntityID: issuer,
		SPSSODescriptors: []saml.SPSSODescriptor{
			{
				AssertionConsumerServices: []saml.IndexedEndpoint{
					{
						Binding:   saml.HTTPPostBinding,
						Location:  acsURL,
						Index:     0,
						IsDefault: &isDefault,
					},
				},
			},
		},
	}, nil
}

// authnRequestEndpoints extracts the Issuer entity ID and ACS URL from the
// inbound AuthnRequest: raw-deflated base64 on the query string for
// HTTP-Redirect (GET), plain base64 in the parsed form for HTTP-POST. The
// POST branch reads r.PostForm, never r.Body: crewjam's NewIdpAuthnRequest
// already drained and parsed the body before this provider runs, so reading
// the body here would hit EOF.
func authnRequestEndpoints(r *http.Request) (issuer, acsURL string, err error) {
	var raw []byte
	switch r.Method {
	case http.MethodGet:
		compressed, err := base64.StdEncoding.DecodeString(r.URL.Query().Get("SAMLRequest"))
		if err != nil {
			return "", "", fmt.Errorf("mock-saml-idp: decode redirect request: %w", err)
		}
		raw, err = io.ReadAll(io.LimitReader(flate.NewReader(bytes.NewReader(compressed)), maxAuthnRequestBytes+1))
		if err != nil {
			return "", "", fmt.Errorf("mock-saml-idp: inflate redirect request: %w", err)
		}
	case http.MethodPost:
		encoded := r.PostForm.Get("SAMLRequest")
		if encoded == "" {
			return "", "", fmt.Errorf("mock-saml-idp: missing POST SAMLRequest")
		}
		raw, err = base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return "", "", fmt.Errorf("mock-saml-idp: decode POST request: %w", err)
		}
		if len(raw) > maxAuthnRequestBytes {
			return "", "", fmt.Errorf("mock-saml-idp: POST request exceeds %d bytes", maxAuthnRequestBytes)
		}
	default:
		return "", "", fmt.Errorf("mock-saml-idp: unsupported method %s", r.Method)
	}
	var request saml.AuthnRequest
	// #nosec G709 -- parses only the Issuer/ACS routing attributes of the inbound test request to synthesize SP metadata; encoding/xml resolves no DTD/external entities
	if err := xml.Unmarshal(raw, &request); err != nil {
		return "", "", fmt.Errorf("mock-saml-idp: parse AuthnRequest: %w", err)
	}
	if request.Issuer != nil {
		issuer = strings.TrimSpace(request.Issuer.Value)
	}
	acsURL = strings.TrimSpace(request.AssertionConsumerServiceURL)
	if acsURL == "" && request.AssertionConsumerServiceIndex != "" {
		return "", "", os.ErrNotExist
	}
	return issuer, acsURL, nil
}
