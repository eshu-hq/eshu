// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/base64"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	dsig "github.com/russellhaering/goxmldsig"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/samlauth"
)

// testEntityID is deliberately independent of any server's base URL: the
// mock's MetadataURL honors MOCK_SAML_ENTITY_ID verbatim, so the entity ID
// must not be derived from the reachable address.
const testEntityID = "https://mock-saml-idp.example.test/metadata"

// newTestServer starts an httptest.Server wrapping a Server built from cfg,
// defaulting the base URL (and entity ID, when empty) to values anchored at
// the server's own ephemeral address. Callers get both the running server and
// the Server it wraps so tests can assert on unexported fields.
func newTestServer(t *testing.T, cfg ServerConfig) (*httptest.Server, *Server) {
	t.Helper()
	ts := httptest.NewUnstartedServer(http.NotFoundHandler())
	addr := "http://" + ts.Listener.Addr().String()
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = addr
	}
	if strings.TrimSpace(cfg.EntityID) == "" {
		cfg.EntityID = testEntityID
	}
	if cfg.Identity.Subject == "" {
		cfg.Identity = IdentityConfig{
			Subject: "member-user-1",
			Email:   "member.user@example.test",
			Groups:  []string{"member"},
		}
	}
	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts.Config.Handler = srv.Mux()
	ts.Start()
	t.Cleanup(ts.Close)
	return ts, srv
}

// fetchMetadata fetches the mock's /metadata document.
func fetchMetadata(t *testing.T, ts *httptest.Server) []byte {
	t.Helper()
	resp, err := http.Get(ts.URL + "/metadata") //nolint:noctx // test-only synchronous fetch
	if err != nil {
		t.Fatalf("metadata request: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("metadata status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read metadata: %v", err)
	}
	return body
}

// spFixture builds a production SP provider config pointed at the mock's
// freshly fetched metadata, mirroring how samlauth.ResolveSealedProviderConfig
// seals provider metadata for query.SAMLProviderConfig.
func spFixture(metadataXML []byte, entityID string) query.SAMLProviderConfig {
	return query.SAMLProviderConfig{
		ProviderConfigID: "test-saml-provider",
		ServiceProvider: samlauth.ServiceProviderConfig{
			EntityID: "https://sp.example.test/saml/metadata",
			ACSURL:   "https://sp.example.test/saml/acs",
		},
		IdentityProviderMetadataXML:      metadataXML,
		ExpectedIdentityProviderEntityID: entityID,
		GroupMapping: samlauth.ClaimMapping{
			GroupAttributeNames: []string{"groups"},
		},
		ClockSkew: time.Minute,
	}
}

var samlResponsePattern = regexp.MustCompile(`name="SAMLResponse" value="([^"]+)"`)

// extractSAMLResponse pulls the base64 response out of crewjam's auto-post
// form, unescaping the HTML-escaped base64 first.
func extractSAMLResponse(t *testing.T, form string) string {
	t.Helper()
	match := samlResponsePattern.FindStringSubmatch(form)
	if match == nil {
		t.Fatalf("auto-post form carries no SAMLResponse")
	}
	return html.UnescapeString(match[1])
}

// readFormBody reads a response body fully and fails the test on error.
func readFormBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return string(body)
}

func TestMockSAMLMetadataPassesProductionValidation(t *testing.T) {
	t.Parallel()

	ts, _ := newTestServer(t, ServerConfig{})
	metadataXML := fetchMetadata(t, ts)

	validated, err := samlauth.ValidateIdentityProviderMetadata(samlauth.MetadataValidationInput{
		MetadataXML:      metadataXML,
		ExpectedEntityID: testEntityID,
	})
	if err != nil {
		t.Fatalf("ValidateIdentityProviderMetadata: %v", err)
	}
	if validated.EntityID != testEntityID {
		t.Fatalf("entityID = %q, want %q", validated.EntityID, testEntityID)
	}
	if validated.SigningCertificateCount != 1 {
		t.Fatalf("signing certs = %d, want 1", validated.SigningCertificateCount)
	}
	if validated.SingleSignOnURL != ts.URL+"/sso" {
		t.Fatalf("SSO URL = %q, want %q", validated.SingleSignOnURL, ts.URL+"/sso")
	}

	if _, err := samlauth.ValidateIdentityProviderMetadata(samlauth.MetadataValidationInput{
		MetadataXML:      metadataXML,
		ExpectedEntityID: "https://someone-else.example.test/metadata",
	}); err != samlauth.ErrMetadataIssuerMismatch {
		t.Fatalf("issuer mismatch err = %v, want ErrMetadataIssuerMismatch", err)
	}
}

// driveLoginToResponse carries one SP-initiated login from the redirect
// AuthnRequest the production builder emits to the signed response the mock
// returns, over either the HTTP-Redirect or the HTTP-POST request binding.
func driveLoginToResponse(t *testing.T, ctx context.Context, ts *httptest.Server, provider query.SAMLProviderConfig, usePOST bool) (requestID, samlResponse string) {
	t.Helper()
	builder := query.CrewjamSAMLRequestBuilder{}
	authReq, err := builder.BuildSAMLRedirect(ctx, provider, "relay-state-123")
	if err != nil {
		t.Fatalf("BuildSAMLRedirect: %v", err)
	}

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	if !usePOST {
		resp, err := noRedirect.Get(authReq.RedirectURL) //nolint:noctx // test-only synchronous fetch
		if err != nil {
			t.Fatalf("GET SSO: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET SSO status = %d, want %d", resp.StatusCode, http.StatusOK)
		}
		return authReq.RequestID, extractSAMLResponse(t, readFormBody(t, resp))
	}

	parsed, err := url.Parse(authReq.RedirectURL)
	if err != nil {
		t.Fatalf("parse redirect URL: %v", err)
	}
	posted, err := http.PostForm(parsed.Scheme+"://"+parsed.Host+"/sso", url.Values{ //nolint:noctx // test-only synchronous fetch
		"SAMLRequest": {reencodeRequestPOST(t, parsed.Query().Get("SAMLRequest"))},
		"RelayState":  {parsed.Query().Get("RelayState")},
	})
	if err != nil {
		t.Fatalf("POST SSO: %v", err)
	}
	if posted.StatusCode != http.StatusOK {
		t.Fatalf("POST SSO status = %d, want %d", posted.StatusCode, http.StatusOK)
	}
	return authReq.RequestID, extractSAMLResponse(t, readFormBody(t, posted))
}

// reencodeRequestPOST converts the Redirect-binding (raw-deflated) SAMLRequest
// the production builder emits into the plain-base64 form a POST-binding
// AuthnRequest carries, mirroring what a POST-capable SP would send.
func reencodeRequestPOST(t *testing.T, redirectValue string) string {
	t.Helper()
	compressed, err := base64.StdEncoding.DecodeString(redirectValue)
	if err != nil {
		t.Fatalf("decode redirect SAMLRequest: %v", err)
	}
	raw, err := io.ReadAll(flate.NewReader(bytes.NewReader(compressed)))
	if err != nil {
		t.Fatalf("inflate redirect SAMLRequest: %v", err)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func TestMockSAMLSPAcceptance(t *testing.T) {
	t.Parallel()

	for _, usePOST := range []bool{false, true} {
		binding := "redirect"
		if usePOST {
			binding = "post"
		}
		t.Run("authn-request-binding="+binding, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			ts, _ := newTestServer(t, ServerConfig{})
			provider := spFixture(fetchMetadata(t, ts), testEntityID)

			requestID, samlResponse := driveLoginToResponse(t, ctx, ts, provider, usePOST)

			assertion, err := query.CrewjamSAMLVerifier{}.VerifySAMLResponse(
				ctx, provider, samlResponse, []string{query.BrowserSessionSecretHash(requestID)},
			)
			if err != nil {
				t.Fatalf("VerifySAMLResponse: %v", err)
			}
			if err := samlauth.ValidateAssertionWindow(time.Now(), assertion.Window); err != nil {
				t.Fatalf("ValidateAssertionWindow: %v", err)
			}
			principal, err := samlauth.NormalizeClaims(assertion.Claims, provider.GroupMapping)
			if err != nil {
				t.Fatalf("NormalizeClaims: %v", err)
			}
			if len(principal.GroupKeys) != 1 || principal.GroupKeys[0] != "member" {
				t.Fatalf("groups = %q, want [member]", principal.GroupKeys)
			}
			if principal.ExternalSubjectHash == "" {
				t.Fatal("external subject hash is empty")
			}
			if got := assertion.Claims.NameID; got != "member-user-1" {
				t.Fatalf("NameID = %q, want member-user-1", got)
			}
			// The email attribute carries FriendlyName "" so the production
			// verifier indexes it exactly once under "email"
			// (saml_verifier.go indexes Name and FriendlyName separately).
			if got := assertion.Claims.Attributes["email"]; len(got) != 1 || got[0] != "member.user@example.test" {
				t.Fatalf("email attrs = %q, want exactly [member.user@example.test]", got)
			}
			if got := assertion.Claims.Attributes["groups"]; len(got) != 1 || got[0] != "member" {
				t.Fatalf("group attrs = %q, want exactly [member]", got)
			}
		})
	}
}

func TestMockSAMLRejectsMalformedRequests(t *testing.T) {
	t.Parallel()

	ts, _ := newTestServer(t, ServerConfig{})
	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	for _, tc := range []struct {
		name   string
		method string
		target string
		form   url.Values
	}{
		{name: "get-missing-request", method: http.MethodGet, target: "/sso"},
		{name: "get-garbage-request", method: http.MethodGet, target: "/sso?SAMLRequest=!!!not-base64!!!"},
		{name: "post-missing-request", method: http.MethodPost, target: "/sso", form: url.Values{}},
		{name: "post-garbage-request", method: http.MethodPost, target: "/sso", form: url.Values{"SAMLRequest": {"!!!not-base64!!!"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var resp *http.Response
			var err error
			if tc.method == http.MethodPost {
				resp, err = noRedirect.PostForm(ts.URL+tc.target, tc.form) //nolint:noctx // test-only synchronous fetch
			} else {
				resp, err = noRedirect.Get(ts.URL + tc.target) //nolint:noctx // test-only synchronous fetch
			}
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusBadRequest)
			}
		})
	}
}

func TestMockSAMLAcceptsAnyCallerServiceProvider(t *testing.T) {
	t.Parallel()

	// The mock keeps no SP registry: the synthesized provider trusts the
	// Issuer and ACS URL the request itself carries, mirroring mock-oidc-idp
	// accepting any test client_id. A second, never-before-seen SP entity
	// completes login against the same mock process.
	ts, _ := newTestServer(t, ServerConfig{})
	ctx := context.Background()
	provider := spFixture(fetchMetadata(t, ts), testEntityID)
	provider.ServiceProvider.EntityID = "https://other-sp.example.test/saml/metadata"
	provider.ServiceProvider.ACSURL = "https://other-sp.example.test/saml/acs"

	requestID, samlResponse := driveLoginToResponse(t, ctx, ts, provider, false)

	assertion, err := query.CrewjamSAMLVerifier{}.VerifySAMLResponse(
		ctx, provider, samlResponse, []string{query.BrowserSessionSecretHash(requestID)},
	)
	if err != nil {
		t.Fatalf("VerifySAMLResponse: %v", err)
	}
	if got := assertion.Claims.NameID; got != "member-user-1" {
		t.Fatalf("NameID = %q, want member-user-1", got)
	}
}

func TestConfigFromEnv(t *testing.T) {
	t.Parallel()

	t.Run("missing-entity-id", func(t *testing.T) {
		t.Parallel()
		_, err := configFromEnv(func(key string) string {
			if key == envBaseURL {
				return "http://idp.example.test:8080"
			}
			return ""
		})
		if err == nil || !strings.Contains(err.Error(), envEntityID) {
			t.Fatalf("err = %v, want error naming %s", err, envEntityID)
		}
	})

	t.Run("missing-base-url", func(t *testing.T) {
		t.Parallel()
		_, err := configFromEnv(func(key string) string {
			if key == envEntityID {
				return testEntityID
			}
			return ""
		})
		if err == nil || !strings.Contains(err.Error(), envBaseURL) {
			t.Fatalf("err = %v, want error naming %s", err, envBaseURL)
		}
	})

	t.Run("defaults", func(t *testing.T) {
		t.Parallel()
		cfg, err := configFromEnv(func(key string) string {
			switch key {
			case envEntityID:
				return testEntityID
			case envBaseURL:
				return "http://idp.example.test:8080/"
			}
			return ""
		})
		if err != nil {
			t.Fatalf("configFromEnv: %v", err)
		}
		if cfg.listenAddr != defaultListenAddr {
			t.Fatalf("listenAddr = %q, want %q", cfg.listenAddr, defaultListenAddr)
		}
		if cfg.server.Identity.Subject != "member-user-1" {
			t.Fatalf("subject = %q", cfg.server.Identity.Subject)
		}
		if cfg.server.Identity.Email != "member.user@example.test" {
			t.Fatalf("email = %q", cfg.server.Identity.Email)
		}
		if len(cfg.server.Identity.Groups) != 1 || cfg.server.Identity.Groups[0] != "member" {
			t.Fatalf("groups = %q", cfg.server.Identity.Groups)
		}
		// The trailing slash is trimmed so SSOURL construction never emits
		// a double slash.
		if cfg.server.BaseURL != "http://idp.example.test:8080" {
			t.Fatalf("baseURL = %q", cfg.server.BaseURL)
		}
	})
}

func TestMockSAMLEphemeralKeyRotatesPerBoot(t *testing.T) {
	t.Parallel()

	_, first := newTestServer(t, ServerConfig{})
	_, second := newTestServer(t, ServerConfig{})
	if bytes.Equal(first.certificate.Raw, second.certificate.Raw) {
		t.Fatal("two boots share one signing certificate; the key must be ephemeral per boot")
	}
}

// TestMockSAMLRejectsRelativeEntityID pins the entity-ID absoluteness check
// to the same bar as the base URL: a relative entity ID would render
// metadata no SP can match, so NewServer must refuse it at boot.
func TestMockSAMLRejectsRelativeEntityID(t *testing.T) {
	t.Parallel()

	cfg := ServerConfig{
		EntityID: "relative/metadata",
		BaseURL:  "http://mock-saml-idp.example.test:8080",
		Identity: IdentityConfig{
			Subject: "member-user-1",
			Email:   "member.user@example.test",
			Groups:  []string{"member"},
		},
	}
	if _, err := NewServer(cfg); err == nil {
		t.Fatal("NewServer accepted a relative entity ID, want an absolute-URI refusal")
	}
}

// TestMockSAMLSignatureMethodPinnedToRSASHA256 pins the explicit RSA-SHA256
// override: crewjam defaults to RSA-SHA1, and the production verifier sets
// no minimum-algorithm floor, so dropping the override would keep every
// other test green while reintroducing a weak algorithm.
func TestMockSAMLSignatureMethodPinnedToRSASHA256(t *testing.T) {
	t.Parallel()

	_, srv := newTestServer(t, ServerConfig{})
	if srv.idp.SignatureMethod != dsig.RSASHA256SignatureMethod {
		t.Fatalf("SignatureMethod = %q, want the RSA-SHA256 override (crewjam defaults to RSA-SHA1)", srv.idp.SignatureMethod)
	}
}
