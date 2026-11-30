// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"strings"
	"testing"
)

// TestBuildProviderConfigWriteValidatesServerFetchedURLs proves write-time
// validation of the URLs the server later fetches (OIDC issuer, SAML
// metadata_url, GitHub base/api base): https only, host required, no
// userinfo, no fragment; error text never echoes the submitted value
// (issue #11862).
func TestBuildProviderConfigWriteValidatesServerFetchedURLs(t *testing.T) {
	t.Parallel()

	const password = "sup3rsecretpw"
	accept := []string{
		"https://idp.example.test",
		"https://idp.example.test:8443",
		"https://idp.example.test/path?query=1",
	}
	reject := []string{
		"http://idp.example.test",
		"//idp.example.test",
		"idp.example.test",
		"https://",
		"https://user@idp.example.test",
		"https://user:" + password + "@idp.example.test",
		"https://idp.example.test#frag",
		"https://idp.example.test#",
		"https:foo",
	}

	kinds := []struct {
		name  string
		build func(url string) providerConfigWriteRequest
	}{
		{
			name: "oidc issuer",
			build: func(url string) providerConfigWriteRequest {
				return providerConfigWriteRequest{ProviderKind: "oidc", Issuer: url, ClientID: "client-1", ClientSecret: "write-secret"}
			},
		},
		{
			name: "saml metadata_url",
			build: func(url string) providerConfigWriteRequest {
				return providerConfigWriteRequest{ProviderKind: "saml", EntityID: "https://idp.example.test/saml", MetadataURL: url, SPPrivateKey: "key", SPCertificate: "cert"}
			},
		},
		{
			name: "github base_url",
			build: func(url string) providerConfigWriteRequest {
				return providerConfigWriteRequest{ProviderKind: "github", ClientID: "client-1", ClientSecret: "write-secret", AllowedOrgs: []string{"org-a"}, BaseURL: url}
			},
		},
		{
			name: "github api_base_url",
			build: func(url string) providerConfigWriteRequest {
				return providerConfigWriteRequest{ProviderKind: "github", ClientID: "client-1", ClientSecret: "write-secret", AllowedOrgs: []string{"org-a"}, APIBaseURL: url}
			},
		},
	}

	for _, kind := range kinds {
		for _, raw := range accept {
			t.Run(kind.name+" accepts "+raw, func(t *testing.T) {
				t.Parallel()
				if _, err := buildProviderConfigWrite(kind.build(raw)); err != nil {
					t.Fatalf("buildProviderConfigWrite() error = %v, want accept", err)
				}
			})
		}
		for _, raw := range reject {
			t.Run(kind.name+" rejects "+raw, func(t *testing.T) {
				t.Parallel()
				_, err := buildProviderConfigWrite(kind.build(raw))
				if err == nil {
					t.Fatal("buildProviderConfigWrite() error = nil, want rejection")
				}
				if strings.Contains(err.Error(), password) {
					t.Fatalf("error leaked submitted password: %v", err)
				}
				if strings.Contains(err.Error(), raw) {
					t.Fatalf("error echoed raw URL: %v", err)
				}
			})
		}
	}
}

// TestBuildProviderConfigWriteAllowsEmptyOptionalProbeURLs proves the
// fields whose empty value means a built-in default stay accepted: GitHub
// base/api base (github.com defaults) and SAML metadata_url when inline
// metadata_xml is supplied.
func TestBuildProviderConfigWriteAllowsEmptyOptionalProbeURLs(t *testing.T) {
	t.Parallel()

	if _, err := buildProviderConfigWrite(providerConfigWriteRequest{
		ProviderKind: "github", ClientID: "client-1", ClientSecret: "write-secret", AllowedOrgs: []string{"org-a"},
	}); err != nil {
		t.Fatalf("github with empty base/api URLs error = %v, want accept", err)
	}
	if _, err := buildProviderConfigWrite(providerConfigWriteRequest{
		ProviderKind: "saml", EntityID: "https://idp.example.test/saml", MetadataXML: "<md/>", SPPrivateKey: "key", SPCertificate: "cert",
	}); err != nil {
		t.Fatalf("saml with empty metadata_url and inline xml error = %v, want accept", err)
	}
}
