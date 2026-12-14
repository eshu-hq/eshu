// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declarative

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/authbrand"
	"github.com/eshu-hq/eshu/go/internal/oidclogin"
	"github.com/eshu-hq/eshu/go/internal/query/admin/audit"
)

// TestIdentityHashMatchesLoginHashes pins the local hash helper to the two
// production hashes it must stay byte-identical with: the login grant
// resolver hash (oidclogin.SHA256Hash) and the admin write-path hash
// (audit.IdentityHash). If either drifts, declarative rows would dedupe or
// resolve grants under a different hash than admin-created rows.
func TestIdentityHashMatchesLoginHashes(t *testing.T) {
	for _, value := range []string{"Eshu Developers", "example-org/platform", "https://idp.example.com", "  padded  "} {
		if got, want := identityHash(value), oidclogin.SHA256Hash(value); got != want {
			t.Fatalf("identityHash(%q) = %q, want oidclogin.SHA256Hash %q", value, got, want)
		}
		if got, want := identityHash(value), audit.IdentityHash(value); got != want {
			t.Fatalf("identityHash(%q) = %q, want audit.IdentityHash %q", value, got, want)
		}
	}
	if got := identityHash("   "); got != "" {
		t.Fatalf("identityHash(blank) = %q, want empty", got)
	}
}

// TestBuildGitHubDesired proves the GitHub desired state mirrors the admin
// write path: lowercased deduped orgs, deterministic revision, and team
// handles lowercased before hashing exactly as githublogin does at login.
func TestBuildGitHubDesired(t *testing.T) {
	secretPath := writeTempFile(t, "github_secret", "gh-secret-value\n")
	p := Provider{
		ProviderConfigID: "pc_github_main",
		ProviderKind:     "github",
		TenantID:         "default",
		WorkspaceID:      "default",
		DisplayLabel:     "GitHub",
		BrandPreset:      "github",
		ClientID:         "Iv1.example",
		ClientSecretFile: secretPath,
		AllowedOrgs:      []string{"Example-Org", "example-org"},
		GroupRoleMappings: []Mapping{
			{ExternalGroup: "Example-Org/Platform", RoleID: "admin"},
			{ExternalGroup: "example-org/platform", RoleID: "admin"},
		},
	}

	desired, err := buildDesired(p, testRevisionMAC(t))
	if err != nil {
		t.Fatalf("buildDesired: %v", err)
	}
	if desired.kind != "external_github" {
		t.Fatalf("kind = %q, want external_github", desired.kind)
	}
	var cfg struct {
		ClientID    string   `json:"client_id"`
		AllowedOrgs []string `json:"allowed_orgs"`
	}
	if err := json.Unmarshal([]byte(desired.configurationJSON), &cfg); err != nil {
		t.Fatalf("decode configuration: %v", err)
	}
	if len(cfg.AllowedOrgs) != 1 || cfg.AllowedOrgs[0] != "example-org" {
		t.Fatalf("allowed_orgs = %v, want [example-org]", cfg.AllowedOrgs)
	}
	if strings.Contains(desired.secretJSON, "\n") {
		t.Fatalf("secret file trailing newline must be trimmed: %q", desired.secretJSON)
	}
	// Duplicate (group, role) after GitHub lowercasing collapses to one.
	if len(desired.mappings) != 1 {
		t.Fatalf("mappings = %+v, want one deduped mapping", desired.mappings)
	}
	wantHash := oidclogin.SHA256Hash("example-org/platform")
	if desired.mappings[0].externalGroupHash != wantHash {
		t.Fatalf("group hash = %q, want login hash %q", desired.mappings[0].externalGroupHash, wantHash)
	}
	if want := audit.IdentityHash("https://github.com|Iv1.example"); desired.keyHash != want {
		t.Fatalf("keyHash = %q, want admin-path %q", desired.keyHash, want)
	}

	again, err := buildDesired(p, testRevisionMAC(t))
	if err != nil {
		t.Fatalf("buildDesired again: %v", err)
	}
	if again.revisionID != desired.revisionID {
		t.Fatalf("revision id must be deterministic: %q vs %q", again.revisionID, desired.revisionID)
	}
	if !strings.HasPrefix(desired.revisionID, "rev_") {
		t.Fatalf("revision id = %q, want rev_ prefix", desired.revisionID)
	}
}

// TestBuildOIDCDesiredPreservesGroupCase proves OIDC group names are hashed
// with case preserved, matching oidclogin's claim handling.
func TestBuildOIDCDesiredPreservesGroupCase(t *testing.T) {
	secretPath := writeTempFile(t, "okta_secret", "okta-secret")
	p := Provider{
		ProviderConfigID: "pc_okta",
		ProviderKind:     "oidc",
		TenantID:         "default",
		WorkspaceID:      "default",
		BrandPreset:      "okta",
		Issuer:           "https://idp.example.com/oauth2/default",
		ClientID:         "okta-client",
		ClientSecretFile: secretPath,
		GroupClaim:       "groups",
		GroupRoleMappings: []Mapping{
			{ExternalGroup: "Eshu Admins", RoleID: "admin"},
		},
	}

	desired, err := buildDesired(p, testRevisionMAC(t))
	if err != nil {
		t.Fatalf("buildDesired: %v", err)
	}
	if want := oidclogin.SHA256Hash("Eshu Admins"); desired.mappings[0].externalGroupHash != want {
		t.Fatalf("group hash = %q, want %q", desired.mappings[0].externalGroupHash, want)
	}
	if want := audit.IdentityHash("https://idp.example.com/oauth2/default|okta-client"); desired.keyHash != want {
		t.Fatalf("keyHash = %q, want %q", desired.keyHash, want)
	}
}

// TestBuildSAMLDesired proves the SAML shape: metadata XML from file, SP
// fields, and both secret files sealed into the admin secret JSON shape.
func TestBuildSAMLDesired(t *testing.T) {
	keyPath := writeTempFile(t, "sp.key", "-----BEGIN PRIVATE KEY-----\nkeymaterial\n-----END PRIVATE KEY-----\n")
	certPath := writeTempFile(t, "sp.crt", "-----BEGIN CERTIFICATE-----\ncertmaterial\n-----END CERTIFICATE-----\n")
	xmlPath := writeTempFile(t, "idp.xml", "<EntityDescriptor entityID=\"https://idp.example.com\"/>\n")
	p := Provider{
		ProviderConfigID:        "pc_okta_saml",
		ProviderKind:            "saml",
		TenantID:                "default",
		WorkspaceID:             "default",
		BrandPreset:             "okta",
		EntityID:                "https://idp.example.com",
		MetadataXMLFile:         xmlPath,
		ServiceProviderEntityID: "https://eshu.example.com/saml/metadata",
		ServiceProviderACSURL:   "https://eshu.example.com/saml/acs",
		SPPrivateKeyFile:        keyPath,
		SPCertificateFile:       certPath,
	}

	desired, err := buildDesired(p, testRevisionMAC(t))
	if err != nil {
		t.Fatalf("buildDesired: %v", err)
	}
	if desired.kind != "external_saml" {
		t.Fatalf("kind = %q, want external_saml", desired.kind)
	}
	var cfg struct {
		MetadataXML string `json:"metadata_xml"`
		EntityID    string `json:"entity_id"`
	}
	if err := json.Unmarshal([]byte(desired.configurationJSON), &cfg); err != nil {
		t.Fatalf("decode configuration: %v", err)
	}
	if !strings.Contains(cfg.MetadataXML, "EntityDescriptor") {
		t.Fatalf("metadata_xml = %q, want file contents", cfg.MetadataXML)
	}
	var secret struct {
		SPPrivateKey  string `json:"sp_private_key"`
		SPCertificate string `json:"sp_certificate"`
	}
	if err := json.Unmarshal([]byte(desired.secretJSON), &secret); err != nil {
		t.Fatalf("decode secret: %v", err)
	}
	if !strings.Contains(secret.SPPrivateKey, "keymaterial") || !strings.Contains(secret.SPCertificate, "certmaterial") {
		t.Fatal("secret JSON must carry both SP key and certificate file contents")
	}
}

// TestBuildDesiredValidationErrors pins every fail-closed validation branch
// to its sentinel.
func TestBuildDesiredValidationErrors(t *testing.T) {
	secretPath := writeTempFile(t, "secret", "value")
	base := Provider{
		ProviderConfigID: "pc_x",
		ProviderKind:     "oidc",
		TenantID:         "default",
		WorkspaceID:      "default",
		Issuer:           "https://idp.example.com",
		ClientID:         "c",
		ClientSecretFile: secretPath,
	}

	tests := []struct {
		name   string
		mutate func(*Provider)
		want   error
	}{
		{"http issuer", func(p *Provider) { p.Issuer = "http://idp.example.com" }, ErrInvalidProvider},
		{"issuer userinfo", func(p *Provider) { p.Issuer = "https://user@idp.example.com" }, ErrInvalidProvider},
		{"issuer fragment", func(p *Provider) { p.Issuer = "https://idp.example.com#frag" }, ErrInvalidProvider},
		{"issuer no host", func(p *Provider) { p.Issuer = "https:///path-only" }, ErrInvalidProvider},
		{"missing client id", func(p *Provider) { p.ClientID = "" }, ErrInvalidProvider},
		{"missing secret file field", func(p *Provider) { p.ClientSecretFile = "" }, ErrInvalidProvider},
		{"bad display label", func(p *Provider) { p.DisplayLabel = "<script>" }, authbrand.ErrInvalidDisplayLabel},
		{"wrong brand preset", func(p *Provider) { p.BrandPreset = "github" }, authbrand.ErrInvalidBrandPreset},
		{"mapping missing role", func(p *Provider) {
			p.GroupRoleMappings = []Mapping{{ExternalGroup: "g"}}
		}, ErrInvalidProvider},
		{"mapping missing group", func(p *Provider) {
			p.GroupRoleMappings = []Mapping{{RoleID: "admin"}}
		}, ErrInvalidProvider},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := base
			tc.mutate(&p)
			_, err := buildDesired(p, testRevisionMAC(t))
			if !errors.Is(err, tc.want) {
				t.Fatalf("buildDesired error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestBuildGitHubRequiresAllowedOrgs(t *testing.T) {
	secretPath := writeTempFile(t, "secret", "value")
	_, err := buildDesired(Provider{
		ProviderConfigID: "pc_gh",
		ProviderKind:     "github",
		TenantID:         "default",
		WorkspaceID:      "default",
		ClientID:         "Iv1.example",
		ClientSecretFile: secretPath,
	}, testRevisionMAC(t))
	if !errors.Is(err, ErrInvalidProvider) {
		t.Fatalf("buildDesired error = %v, want ErrInvalidProvider", err)
	}
}

func TestBuildDesiredSecretFileUnreadable(t *testing.T) {
	_, err := buildDesired(Provider{
		ProviderConfigID: "pc_x",
		ProviderKind:     "oidc",
		TenantID:         "default",
		WorkspaceID:      "default",
		Issuer:           "https://idp.example.com",
		ClientID:         "c",
		ClientSecretFile: filepath.Join(t.TempDir(), "absent"),
	}, testRevisionMAC(t))
	if !errors.Is(err, ErrSecretFileUnreadable) {
		t.Fatalf("buildDesired error = %v, want ErrSecretFileUnreadable", err)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("buildDesired error = %v, want wrapped fs.ErrNotExist", err)
	}
}

func TestBuildSAMLRequiresMetadataSource(t *testing.T) {
	keyPath := writeTempFile(t, "sp.key", "k")
	certPath := writeTempFile(t, "sp.crt", "c")
	_, err := buildDesired(Provider{
		ProviderConfigID:  "pc_saml",
		ProviderKind:      "saml",
		TenantID:          "default",
		WorkspaceID:       "default",
		EntityID:          "https://idp.example.com",
		SPPrivateKeyFile:  keyPath,
		SPCertificateFile: certPath,
	}, testRevisionMAC(t))
	if !errors.Is(err, ErrInvalidProvider) {
		t.Fatalf("buildDesired error = %v, want ErrInvalidProvider", err)
	}
}

// TestMappingRefMatchesStoreFormula pins the locally computed mapping_ref to
// the SQL formula in identity_admin_mutations_sql.go:
// hex(sha256(provider:tenant:workspace:role:external_group_hash)).
func TestMappingRefMatchesStoreFormula(t *testing.T) {
	got := mappingRef("pc_a", "default", "default", "admin", "sha256:abc")
	want := sha256Hex("pc_a:default:default:admin:sha256:abc")
	if got != want {
		t.Fatalf("mappingRef = %q, want %q", got, want)
	}
	if len(got) != 64 {
		t.Fatalf("mappingRef len = %d, want 64 hex chars", len(got))
	}
}

// TestBuildSAMLRejectsGroupRoleMappings proves SAML entries cannot declare
// mappings SAML login would never consult.
func TestBuildSAMLRejectsGroupRoleMappings(t *testing.T) {
	keyPath := writeTempFile(t, "sp.key", "k")
	certPath := writeTempFile(t, "sp.crt", "c")
	_, err := buildDesired(Provider{
		ProviderConfigID:  "pc_saml",
		ProviderKind:      "saml",
		TenantID:          "default",
		WorkspaceID:       "default",
		EntityID:          "https://idp.example.com",
		MetadataURL:       "https://idp.example.com/metadata",
		SPPrivateKeyFile:  keyPath,
		SPCertificateFile: certPath,
		GroupRoleMappings: []Mapping{{ExternalGroup: "admins", RoleID: "admin"}},
	}, testRevisionMAC(t))
	if !errors.Is(err, ErrInvalidProvider) {
		t.Fatalf("buildDesired error = %v, want ErrInvalidProvider", err)
	}
	if !strings.Contains(err.Error(), "external subjects") {
		t.Fatalf("error must explain the SAML membership path: %v", err)
	}
}

// TestBuildGitHubMappingValidation proves GitHub mapping handles must be
// org/team shaped and their org must be allowed to sign in.
func TestBuildGitHubMappingValidation(t *testing.T) {
	secretPath := writeTempFile(t, "secret", "value")
	for name, group := range map[string]string{
		"no team":         "example-org",
		"empty team":      "example-org/",
		"extra segment":   "example-org/team/sub",
		"org not allowed": "other-org/platform",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := buildDesired(Provider{
				ProviderConfigID:  "pc_gh",
				ProviderKind:      "github",
				TenantID:          "default",
				WorkspaceID:       "default",
				ClientID:          "Iv1.example",
				ClientSecretFile:  secretPath,
				AllowedOrgs:       []string{"example-org"},
				GroupRoleMappings: []Mapping{{ExternalGroup: group, RoleID: "admin"}},
			}, testRevisionMAC(t))
			if !errors.Is(err, ErrInvalidProvider) {
				t.Fatalf("buildDesired error = %v, want ErrInvalidProvider", err)
			}
		})
	}
}

// TestRevisionIDExcludesBrandingAndIsKeyed proves a branding-only change
// keeps the same revision id (branding converges on the provider row) and
// the id is not the unkeyed SHA-256 an offline guesser could use.
func TestRevisionIDExcludesBrandingAndIsKeyed(t *testing.T) {
	secretPath := writeTempFile(t, "secret", "gh-secret")
	base := Provider{
		ProviderConfigID: "pc_gh",
		ProviderKind:     "github",
		TenantID:         "default",
		WorkspaceID:      "default",
		DisplayLabel:     "Label A",
		BrandPreset:      "github",
		ClientID:         "Iv1.example",
		ClientSecretFile: secretPath,
		AllowedOrgs:      []string{"example-org"},
	}
	a, err := buildDesired(base, testRevisionMAC(t))
	if err != nil {
		t.Fatalf("buildDesired A: %v", err)
	}
	base.DisplayLabel = "Label B"
	b, err := buildDesired(base, testRevisionMAC(t))
	if err != nil {
		t.Fatalf("buildDesired B: %v", err)
	}
	if a.revisionID != b.revisionID {
		t.Fatalf("branding-only change must keep revision id: %q vs %q", a.revisionID, b.revisionID)
	}
	unkeyed := "rev_" + sha256Hex(strings.Join([]string{
		a.providerConfigID, a.kind, a.tenantID, a.configurationJSON, a.secretJSON,
	}, "|"))
	if a.revisionID == unkeyed {
		t.Fatal("revision id must be keyed, not an unkeyed SHA-256 over the secret")
	}
}
