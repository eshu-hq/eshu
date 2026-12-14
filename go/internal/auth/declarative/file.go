// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declarative

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// LoadFile reads and validates one declarative providers document. The
// format is sniffed from the first non-space byte: '{' means JSON,
// anything else is parsed as YAML. Both parsers reject unknown fields,
// so a typo or an inline secret key fails the load instead of being
// silently ignored. Parse errors name the file and the rule; they never
// echo document contents. An empty, whitespace-only, or comments-only
// file is a valid empty document: zero providers, so the deployment
// stays in local-user mode exactly as if no file were configured.
func LoadFile(path string) (File, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- path is operator-controlled via ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE, not request input
	if err != nil {
		return File{}, fmt.Errorf("%w: %s: %w", ErrFileUnreadable, path, err)
	}
	file, err := parseFile(data)
	if err != nil {
		return File{}, fmt.Errorf("%w: %s: %w", ErrInvalidFile, path, err)
	}
	if err := normalizeFile(&file); err != nil {
		return File{}, fmt.Errorf("%w: %s: %w", ErrInvalidFile, path, err)
	}
	return file, nil
}

// parseFile decodes one document with unknown-field rejection.
func parseFile(data []byte) (File, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return File{}, nil
	}
	var file File
	if trimmed[0] == '{' {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&file); err != nil {
			return File{}, fmt.Errorf("parse JSON: %w", err)
		}
		if decoder.More() {
			return File{}, fmt.Errorf("parse JSON: trailing data after document")
		}
		return file, nil
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&file); err != nil {
		if errors.Is(err, io.EOF) {
			// Comments-only YAML: no document at all, same as empty.
			return File{}, nil
		}
		return File{}, fmt.Errorf("parse YAML: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return File{}, fmt.Errorf("parse YAML: multiple YAML documents are not allowed")
	}
	return file, nil
}

// normalizeFile trims identity fields, applies tenant and workspace
// defaults, and enforces file-level invariants: every entry carries a
// well-formed provider_config_id and a known provider_kind, and no id
// repeats. Kind-specific field rules run later in buildDesired so a
// disabled entry with incomplete kind fields still loads.
func normalizeFile(file *File) error {
	seen := make(map[string]struct{}, len(file.Providers))
	for i := range file.Providers {
		p := &file.Providers[i]
		p.ProviderConfigID = strings.TrimSpace(p.ProviderConfigID)
		p.ProviderKind = strings.ToLower(strings.TrimSpace(p.ProviderKind))
		p.TenantID = strings.TrimSpace(p.TenantID)
		p.WorkspaceID = strings.TrimSpace(p.WorkspaceID)
		if p.TenantID == "" {
			p.TenantID = DefaultTenantID
		}
		if p.WorkspaceID == "" {
			p.WorkspaceID = DefaultWorkspaceID
		}
		if !validProviderConfigID(p.ProviderConfigID) {
			return fmt.Errorf("providers[%d]: provider_config_id must be 1-87 lowercase ASCII characters matching [a-z0-9_-]", i)
		}
		switch p.ProviderKind {
		case "github", "oidc", "saml":
		default:
			return fmt.Errorf("provider %q: provider_kind must be one of github, oidc, saml", p.ProviderConfigID)
		}
		if _, dup := seen[p.ProviderConfigID]; dup {
			return fmt.Errorf("provider %q: duplicate provider_config_id", p.ProviderConfigID)
		}
		seen[p.ProviderConfigID] = struct{}{}
	}
	return nil
}

// maxProviderConfigIDLen caps provider_config_id so the audit correlation id
// ("provider:" + id) stays within governanceaudit's 96-character token limit.
const maxProviderConfigIDLen = 87

// validProviderConfigID reports whether id is safe to use as a durable GitOps
// provider_config_id and governance audit correlation id: 1-87 ASCII characters
// from [a-z0-9_-].
func validProviderConfigID(id string) bool {
	if id == "" || len(id) > maxProviderConfigIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}
