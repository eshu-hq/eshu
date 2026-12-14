// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declarative

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// writeTempFile writes one test fixture file and returns its path.
func writeTempFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func TestLoadFileJSON(t *testing.T) {
	path := writeTempFile(t, "providers.json", `{
  "providers": [
    {
      "provider_config_id": "pc_github_main",
      "provider_kind": "github",
      "display_label": "GitHub",
      "brand_preset": "github",
      "client_id": "Iv1.example",
      "client_secret_file": "/run/secrets/github_secret",
      "allowed_orgs": ["example-org"],
      "group_role_mappings": [
        {"external_group": "example-org/platform", "role_id": "admin"}
      ]
    }
  ]
}`)

	file, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if len(file.Providers) != 1 {
		t.Fatalf("providers = %d, want 1", len(file.Providers))
	}
	p := file.Providers[0]
	if p.ProviderConfigID != "pc_github_main" || p.ProviderKind != "github" {
		t.Fatalf("provider = %+v", p)
	}
	if p.TenantID != DefaultTenantID || p.WorkspaceID != DefaultWorkspaceID {
		t.Fatalf("tenant/workspace defaults = %q/%q, want %q/%q",
			p.TenantID, p.WorkspaceID, DefaultTenantID, DefaultWorkspaceID)
	}
	if !p.EnabledOrDefault() {
		t.Fatal("enabled must default to true when omitted")
	}
	if len(p.GroupRoleMappings) != 1 || p.GroupRoleMappings[0].RoleID != "admin" {
		t.Fatalf("mappings = %+v", p.GroupRoleMappings)
	}
}

func TestLoadFileYAML(t *testing.T) {
	path := writeTempFile(t, "providers.yaml", `
providers:
  - provider_config_id: pc_okta_oidc
    provider_kind: oidc
    display_label: Okta
    brand_preset: okta
    issuer: https://idp.example.com/oauth2/default
    client_id: okta-client
    client_secret_file: /run/secrets/okta_secret
    group_role_mappings:
      - external_group: Eshu Admins
        role_id: admin
`)

	file, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if len(file.Providers) != 1 || file.Providers[0].Issuer != "https://idp.example.com/oauth2/default" {
		t.Fatalf("providers = %+v", file.Providers)
	}
}

func TestLoadFileRejectsInlineSecretKey(t *testing.T) {
	path := writeTempFile(t, "providers.json", `{
  "providers": [
    {
      "provider_config_id": "pc_bad",
      "provider_kind": "oidc",
      "issuer": "https://idp.example.com",
      "client_id": "c",
      "client_secret": "inline-secret-value"
    }
  ]
}`)

	_, err := LoadFile(path)
	if !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("LoadFile error = %v, want ErrInvalidFile", err)
	}
	if err != nil && contains(err.Error(), "inline-secret-value") {
		t.Fatalf("error must never echo the rejected secret value: %v", err)
	}
}

func TestLoadFileRejectsUnknownTopLevelKeyYAML(t *testing.T) {
	path := writeTempFile(t, "providers.yaml", `
providers: []
bogus_key: true
`)

	_, err := LoadFile(path)
	if !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("LoadFile error = %v, want ErrInvalidFile", err)
	}
}

func TestLoadFileMissingFileFailsClosed(t *testing.T) {
	_, err := LoadFile(filepath.Join(t.TempDir(), "absent.json"))
	if !errors.Is(err, ErrFileUnreadable) {
		t.Fatalf("LoadFile error = %v, want ErrFileUnreadable", err)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("LoadFile error = %v, want wrapped fs.ErrNotExist", err)
	}
}

func TestLoadFileRejectsDuplicateProviderIDs(t *testing.T) {
	path := writeTempFile(t, "providers.json", `{
  "providers": [
    {"provider_config_id": "pc_dup", "provider_kind": "github", "client_id": "a",
     "client_secret_file": "/run/secrets/a", "allowed_orgs": ["example-org"]},
    {"provider_config_id": "pc_dup", "provider_kind": "github", "client_id": "b",
     "client_secret_file": "/run/secrets/b", "allowed_orgs": ["example-org"]}
  ]
}`)

	_, err := LoadFile(path)
	if !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("LoadFile error = %v, want ErrInvalidFile", err)
	}
}

func TestLoadFileRejectsMissingProviderConfigIDAndKind(t *testing.T) {
	for name, body := range map[string]string{
		"missing id":   `{"providers": [{"provider_kind": "github"}]}`,
		"missing kind": `{"providers": [{"provider_config_id": "pc_x"}]}`,
		"bad kind":     `{"providers": [{"provider_config_id": "pc_x", "provider_kind": "ldap"}]}`,
		"bad id chars": `{"providers": [{"provider_config_id": "pc x", "provider_kind": "github"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTempFile(t, "providers.json", body)
			_, err := LoadFile(path)
			if !errors.Is(err, ErrInvalidFile) {
				t.Fatalf("LoadFile error = %v, want ErrInvalidFile", err)
			}
		})
	}
}

func TestLoadFileEmptyProvidersIsValid(t *testing.T) {
	path := writeTempFile(t, "providers.json", `{"providers": []}`)
	file, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	if got := file.EnabledProviders(); len(got) != 0 {
		t.Fatalf("EnabledProviders = %d, want 0", len(got))
	}
}

func TestEnabledProvidersFiltersDisabled(t *testing.T) {
	path := writeTempFile(t, "providers.json", `{
  "providers": [
    {"provider_config_id": "pc_on", "provider_kind": "github", "client_id": "a",
     "client_secret_file": "/run/secrets/a", "allowed_orgs": ["example-org"]},
    {"provider_config_id": "pc_off", "provider_kind": "github", "enabled": false,
     "client_id": "b", "client_secret_file": "/run/secrets/b", "allowed_orgs": ["example-org"]}
  ]
}`)

	file, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	enabled := file.EnabledProviders()
	if len(enabled) != 1 || enabled[0].ProviderConfigID != "pc_on" {
		t.Fatalf("EnabledProviders = %+v, want only pc_on", enabled)
	}
}

// contains is a tiny local substring check so the secret-echo assertion does
// not need another import in this file.
func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// TestLoadFileEmptyDocumentsAreValid proves 0-byte, whitespace-only, and
// comments-only files load as an empty provider list, so a configured but
// empty file leaves the deployment in local-user mode instead of failing
// startup.
func TestLoadFileEmptyDocumentsAreValid(t *testing.T) {
	for name, body := range map[string]string{
		"zero byte":       "",
		"whitespace only": "  \n\t\n",
		"comments only":   "# providers managed elsewhere\n# nothing declared yet\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTempFile(t, "providers.yaml", body)
			file, err := LoadFile(path)
			if err != nil {
				t.Fatalf("LoadFile: %v", err)
			}
			if len(file.Providers) != 0 || len(file.EnabledProviders()) != 0 {
				t.Fatalf("file = %+v, want zero providers", file)
			}
		})
	}
}

// TestLoadFileRejectsInvalidProviderConfigIDsAndMultiDocYAML proves provider
// ids incompatible with governanceaudit correlation tokens (uppercase, dots,
// or >87 chars) and trailing YAML documents fail closed at load time.
func TestLoadFileRejectsInvalidProviderConfigIDsAndMultiDocYAML(t *testing.T) {
	tooLong := make([]byte, maxProviderConfigIDLen+1)
	for i := range tooLong {
		tooLong[i] = 'a'
	}
	for name, id := range map[string]string{
		"uppercase": "pc_Okta",
		"dot":       "okta.prod",
		"too long":  string(tooLong),
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTempFile(t, "providers.json", `{"providers":[{"provider_config_id":`+quoteJSON(id)+`,"provider_kind":"oidc"}]}`)
			if _, err := LoadFile(path); !errors.Is(err, ErrInvalidFile) {
				t.Fatalf("LoadFile(%q) error = %v, want ErrInvalidFile", id, err)
			}
		})
	}
	multiYAML := "providers:\n  - provider_config_id: pc_one\n    provider_kind: oidc\n---\nproviders: []\n"
	path := writeTempFile(t, "multi.yaml", multiYAML)
	if _, err := LoadFile(path); !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("LoadFile(multi-doc YAML) error = %v, want ErrInvalidFile", err)
	}
}
