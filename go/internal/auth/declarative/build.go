// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declarative

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"

	authbrand "github.com/eshu-hq/eshu/go/internal/auth/brand"
)

// Long-form provider kinds stored in identity_provider_configs.provider_kind.
const (
	kindOIDC   = "external_oidc"
	kindSAML   = "external_saml"
	kindGitHub = "external_github"
)

// desiredMapping is one normalized group-to-role mapping: the raw group
// has been reduced to the same hash the login grant resolver looks up, and
// ref is the opaque mapping reference the store's list and delete paths
// use. The raw group name is dropped here and never reaches the store,
// logs, or errors.
type desiredMapping struct {
	externalGroupHash string
	roleID            string
	ref               string
}

// desiredProvider is the fully built desired state for one entry: the
// exact configuration and secret JSON shapes the Admin API write path
// stores (go/internal/query/admin/provider/config/build.go), the dedup
// hashes, branding, a deterministic revision id, and normalized mappings.
// secretJSON exists only in memory for the duration of one reconcile and
// is handed to the store, which seals it before it reaches SQL.
type desiredProvider struct {
	providerConfigID  string
	tenantID          string
	workspaceID       string
	kind              string
	keyHash           string
	issuerHash        string
	clientIDHash      string
	metadataURLHash   string
	entityIDHash      string
	configurationJSON string
	secretJSON        string
	metadataForHash   string
	displayLabel      string
	brandPreset       string
	revisionID        string
	mappings          []desiredMapping
}

// configurationHash mirrors the admin write path: IdentityHash of the
// non-secret configuration JSON.
func (d desiredProvider) configurationHash() string {
	return identityHash(d.configurationJSON)
}

// metadataHash mirrors the admin write path: IdentityHash of the SAML
// metadata source (XML when present, else the URL), empty for other kinds.
func (d desiredProvider) metadataHash() string {
	return identityHash(d.metadataForHash)
}

// Configuration JSON shapes. These mirror
// go/internal/query/admin/provider/config/build.go byte for byte because
// the login resolvers (oidclogin, samlauth, githublogin) decode exactly
// these fields from the stored revision.
type oidcConfigurationFields struct {
	Issuer      string   `json:"issuer"`
	ClientID    string   `json:"client_id"`
	Scopes      []string `json:"scopes,omitempty"`
	GroupClaim  string   `json:"group_claim,omitempty"`
	RedirectURL string   `json:"redirect_url,omitempty"`
}

type clientSecretFields struct {
	ClientSecret string `json:"client_secret"` // #nosec G101 -- JSON field name, not a credential
}

type samlConfigurationFields struct {
	MetadataURL             string `json:"metadata_url,omitempty"`
	MetadataXML             string `json:"metadata_xml,omitempty"`
	EntityID                string `json:"entity_id"`
	GroupAttribute          string `json:"group_attribute,omitempty"`
	ServiceProviderEntityID string `json:"service_provider_entity_id,omitempty"`
	ServiceProviderACSURL   string `json:"service_provider_acs_url,omitempty"`
}

type samlSecretFields struct {
	SPPrivateKey  string `json:"sp_private_key"` // #nosec G101 -- JSON field name, not a credential
	SPCertificate string `json:"sp_certificate"`
}

type githubConfigurationFields struct {
	ClientID    string   `json:"client_id"`
	BaseURL     string   `json:"base_url,omitempty"`
	APIBaseURL  string   `json:"api_base_url,omitempty"`
	RedirectURL string   `json:"redirect_url,omitempty"`
	Scopes      []string `json:"scopes,omitempty"`
	AllowedOrgs []string `json:"allowed_orgs"`
}

// buildDesired validates one entry, reads its secret and metadata files,
// and assembles the desired state. Validation mirrors the Admin API write
// path so a declarative entry can never store a shape the admin path would
// reject. Errors wrap ErrInvalidProvider, ErrSecretFileUnreadable, or the
// authbrand sentinels; none of them echo secret or file contents.
func buildDesired(p Provider, revisionMAC func(payload string) string) (desiredProvider, error) {
	desired := desiredProvider{
		providerConfigID: p.ProviderConfigID,
		tenantID:         p.TenantID,
		workspaceID:      p.WorkspaceID,
	}
	var err error
	switch p.ProviderKind {
	case "oidc":
		err = buildOIDCDesired(p, &desired)
	case "saml":
		err = buildSAMLDesired(p, &desired)
	case "github":
		err = buildGitHubDesired(p, &desired)
	default:
		return desiredProvider{}, fmt.Errorf("%w: provider_kind must be one of github, oidc, saml", ErrInvalidProvider)
	}
	if err != nil {
		return desiredProvider{}, err
	}

	desired.displayLabel, err = authbrand.NormalizeDisplayLabel(p.DisplayLabel)
	if err != nil {
		return desiredProvider{}, fmt.Errorf("%w: %w", ErrInvalidProvider, err)
	}
	desired.brandPreset, err = authbrand.NormalizeBrandPreset(desired.kind, p.BrandPreset)
	if err != nil {
		return desiredProvider{}, fmt.Errorf("%w: %w", ErrInvalidProvider, err)
	}

	desired.mappings, err = buildMappings(p, desired.kind)
	if err != nil {
		return desiredProvider{}, err
	}
	for i := range desired.mappings {
		desired.mappings[i].ref = mappingRef(
			desired.providerConfigID, desired.tenantID, desired.workspaceID,
			desired.mappings[i].roleID, desired.mappings[i].externalGroupHash)
	}

	// The revision id is a keyed MAC over the login-relevant desired
	// state (configuration and secret), so identical desired state
	// always names the same revision under the same DEK. That is what
	// makes a re-run a no-op and lets a flip back to an older secret
	// reactivate its existing revision instead of duplicating it.
	// Branding is deliberately excluded: it lives on the provider row,
	// RevertProviderConfig never restores it, and the reconciler
	// converges it separately — including it here would strand a
	// branding-only A -> B -> A flip on a revert that cannot write it.
	desired.revisionID = "rev_" + revisionMAC(strings.Join([]string{
		desired.providerConfigID,
		desired.kind,
		desired.tenantID,
		desired.configurationJSON,
		desired.secretJSON,
	}, "|"))
	return desired, nil
}

func buildOIDCDesired(p Provider, desired *desiredProvider) error {
	issuer := strings.TrimSpace(p.Issuer)
	clientID := strings.TrimSpace(p.ClientID)
	if issuer == "" || clientID == "" {
		return fmt.Errorf("%w: issuer and client_id are required for an oidc provider", ErrInvalidProvider)
	}
	if err := validateProviderEndpointURL("issuer", issuer); err != nil {
		return err
	}
	secret, err := readSecretFile("client_secret_file", p.ClientSecretFile)
	if err != nil {
		return err
	}
	scopes := append([]string(nil), p.Scopes...)
	sort.Strings(scopes)
	configJSON, err := json.Marshal(oidcConfigurationFields{
		Issuer:      issuer,
		ClientID:    clientID,
		Scopes:      scopes,
		GroupClaim:  strings.TrimSpace(p.GroupClaim),
		RedirectURL: strings.TrimSpace(p.RedirectURL),
	})
	if err != nil {
		return fmt.Errorf("%w: encode oidc configuration: %w", ErrInvalidProvider, err)
	}
	secretJSON, err := json.Marshal(clientSecretFields{ClientSecret: secret}) // #nosec G117 -- write-only secret payload marshaled solely to be sealed by the store; never emitted to any read surface.
	if err != nil {
		return fmt.Errorf("%w: encode oidc secret: %w", ErrInvalidProvider, err)
	}
	desired.kind = kindOIDC
	desired.keyHash = identityHash(issuer + "|" + clientID)
	desired.issuerHash = identityHash(issuer)
	desired.clientIDHash = identityHash(clientID)
	desired.configurationJSON = string(configJSON)
	desired.secretJSON = string(secretJSON)
	return nil
}

func buildSAMLDesired(p Provider, desired *desiredProvider) error {
	if len(p.GroupRoleMappings) > 0 {
		return fmt.Errorf("%w: group_role_mappings is not supported for saml providers: SAML login resolves access through linked external subjects and tenant membership roles, not identity_provider_group_role_mappings, so declared mappings would never grant anything; remove group_role_mappings and manage SAML users' roles through tenant memberships", ErrInvalidProvider)
	}
	entityID := strings.TrimSpace(p.EntityID)
	metadataURL := strings.TrimSpace(p.MetadataURL)
	if entityID == "" {
		return fmt.Errorf("%w: entity_id is required for a saml provider", ErrInvalidProvider)
	}
	metadataXML := ""
	var err error
	if strings.TrimSpace(p.MetadataXMLFile) != "" {
		metadataXML, err = readSecretFile("metadata_xml_file", p.MetadataXMLFile)
		if err != nil {
			return err
		}
	}
	if metadataURL == "" && metadataXML == "" {
		return fmt.Errorf("%w: metadata_url or metadata_xml_file is required for a saml provider", ErrInvalidProvider)
	}
	if metadataURL != "" {
		if err := validateProviderEndpointURL("metadata_url", metadataURL); err != nil {
			return err
		}
	}
	privateKey, err := readSecretFile("sp_private_key_file", p.SPPrivateKeyFile)
	if err != nil {
		return err
	}
	cert, err := readSecretFile("sp_certificate_file", p.SPCertificateFile)
	if err != nil {
		return err
	}
	configJSON, err := json.Marshal(samlConfigurationFields{
		MetadataURL:             metadataURL,
		MetadataXML:             metadataXML,
		EntityID:                entityID,
		GroupAttribute:          strings.TrimSpace(p.GroupAttribute),
		ServiceProviderEntityID: strings.TrimSpace(p.ServiceProviderEntityID),
		ServiceProviderACSURL:   strings.TrimSpace(p.ServiceProviderACSURL),
	})
	if err != nil {
		return fmt.Errorf("%w: encode saml configuration: %w", ErrInvalidProvider, err)
	}
	secretJSON, err := json.Marshal(samlSecretFields{SPPrivateKey: privateKey, SPCertificate: cert})
	if err != nil {
		return fmt.Errorf("%w: encode saml secret: %w", ErrInvalidProvider, err)
	}
	metadataForHash := metadataXML
	if metadataForHash == "" {
		metadataForHash = metadataURL
	}
	desired.kind = kindSAML
	desired.keyHash = identityHash(entityID)
	desired.entityIDHash = identityHash(entityID)
	desired.metadataURLHash = identityHash(metadataURL)
	desired.configurationJSON = string(configJSON)
	desired.secretJSON = string(secretJSON)
	desired.metadataForHash = metadataForHash
	return nil
}

func buildGitHubDesired(p Provider, desired *desiredProvider) error {
	clientID := strings.TrimSpace(p.ClientID)
	baseURL := strings.TrimSpace(p.BaseURL)
	apiBaseURL := strings.TrimSpace(p.APIBaseURL)
	if clientID == "" {
		return fmt.Errorf("%w: client_id is required for a github provider", ErrInvalidProvider)
	}
	if baseURL != "" {
		if err := validateProviderEndpointURL("base_url", baseURL); err != nil {
			return err
		}
	}
	if apiBaseURL != "" {
		if err := validateProviderEndpointURL("api_base_url", apiBaseURL); err != nil {
			return err
		}
	}
	secret, err := readSecretFile("client_secret_file", p.ClientSecretFile)
	if err != nil {
		return err
	}
	allowedOrgs := cleanLowerSorted(p.AllowedOrgs)
	if len(allowedOrgs) == 0 {
		return fmt.Errorf("%w: allowed_orgs is required and must be non-empty for a github provider: a github provider with no org allow-list would let any github account sign in", ErrInvalidProvider)
	}
	scopes := append([]string(nil), p.Scopes...)
	sort.Strings(scopes)
	configJSON, err := json.Marshal(githubConfigurationFields{
		ClientID:    clientID,
		BaseURL:     baseURL,
		APIBaseURL:  apiBaseURL,
		RedirectURL: strings.TrimSpace(p.RedirectURL),
		Scopes:      scopes,
		AllowedOrgs: allowedOrgs,
	})
	if err != nil {
		return fmt.Errorf("%w: encode github configuration: %w", ErrInvalidProvider, err)
	}
	secretJSON, err := json.Marshal(clientSecretFields{ClientSecret: secret}) // #nosec G117 -- write-only secret payload marshaled solely to be sealed by the store; never emitted to any read surface.
	if err != nil {
		return fmt.Errorf("%w: encode github secret: %w", ErrInvalidProvider, err)
	}
	keySeed := baseURL
	if keySeed == "" {
		keySeed = "https://github.com"
	}
	desired.kind = kindGitHub
	desired.keyHash = identityHash(keySeed + "|" + clientID)
	desired.issuerHash = identityHash(keySeed)
	desired.clientIDHash = identityHash(clientID)
	desired.configurationJSON = string(configJSON)
	desired.secretJSON = string(secretJSON)
	return nil
}

// buildMappings normalizes and hashes the declared group mappings.
// Normalization must match each login path exactly or grants silently
// never resolve: GitHub team handles are lowercased before hashing
// (githublogin hashTeamHandles), while OIDC group values keep their case
// (oidclogin hashStrings). SAML entries never reach here with mappings:
// buildSAMLDesired rejects them because SAML login does not consult
// identity_provider_group_role_mappings. Exact (hash, role) duplicates
// collapse; the result is sorted for deterministic processing.
func buildMappings(p Provider, kind string) ([]desiredMapping, error) {
	allowedOrgs := map[string]struct{}{}
	if kind == kindGitHub {
		for _, org := range cleanLowerSorted(p.AllowedOrgs) {
			allowedOrgs[org] = struct{}{}
		}
	}
	seen := make(map[string]struct{}, len(p.GroupRoleMappings))
	mappings := make([]desiredMapping, 0, len(p.GroupRoleMappings))
	for _, m := range p.GroupRoleMappings {
		group := strings.TrimSpace(m.ExternalGroup)
		roleID := strings.TrimSpace(m.RoleID)
		if group == "" || roleID == "" {
			return nil, fmt.Errorf("%w: group_role_mappings entries require external_group and role_id", ErrInvalidProvider)
		}
		if kind == kindGitHub {
			group = strings.ToLower(group)
			org, team, ok := strings.Cut(group, "/")
			if !ok || org == "" || team == "" || strings.Contains(team, "/") {
				return nil, fmt.Errorf("%w: github group_role_mappings external_group must be an org/team handle", ErrInvalidProvider)
			}
			if _, ok := allowedOrgs[org]; !ok {
				return nil, fmt.Errorf("%w: github group_role_mappings org %q is not in allowed_orgs, so its members can never sign in through this provider", ErrInvalidProvider, org)
			}
		}
		hash := identityHash(group)
		key := hash + "|" + roleID
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		mappings = append(mappings, desiredMapping{externalGroupHash: hash, roleID: roleID})
	}
	sort.Slice(mappings, func(i, j int) bool {
		if mappings[i].externalGroupHash != mappings[j].externalGroupHash {
			return mappings[i].externalGroupHash < mappings[j].externalGroupHash
		}
		return mappings[i].roleID < mappings[j].roleID
	})
	return mappings, nil
}

// readSecretFile reads one operator-supplied file reference and trims
// surrounding whitespace, because mounted secret files routinely end in
// a newline that is not part of the secret. An unset path is an entry
// error; an unreadable or empty file fails closed. The field name and
// path are safe to report; contents are never included in any error.
func readSecretFile(field, path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("%w: %s is required (inline secrets are not accepted in the declarative file)", ErrInvalidProvider, field)
	}
	data, err := os.ReadFile(path) // #nosec G304 -- path is operator-controlled via the declarative file, not request input
	if err != nil {
		return "", fmt.Errorf("%w: %s %s: %w", ErrSecretFileUnreadable, field, path, err)
	}
	content := strings.TrimSpace(string(data))
	if content == "" {
		return "", fmt.Errorf("%w: %s file is empty: %s", ErrInvalidProvider, field, path)
	}
	return content, nil
}

// validateProviderEndpointURL mirrors the admin write path's rule for URLs
// the server itself later fetches: https with a host, no userinfo, no
// fragment. The error names the field and rule only, never the raw value,
// because a value could carry userinfo an operator should not see echoed
// into startup logs.
func validateProviderEndpointURL(field, raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" || strings.Contains(raw, "#") {
		return fmt.Errorf("%w: %s must be an https URL with a host and no userinfo or fragment", ErrInvalidProvider, field)
	}
	return nil
}

// cleanLowerSorted lowercases, trims, dedupes, and sorts values, matching
// the admin GitHub path's allowed_orgs normalization.
func cleanLowerSorted(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.ToLower(strings.TrimSpace(v))
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// identityHash returns "sha256:" plus the hex SHA-256 of the trimmed
// value, or "" for a blank value. It is byte-identical to
// audit.IdentityHash (admin write path) and oidclogin.SHA256Hash (login
// grant resolution); build_test.go pins that identity so declarative rows
// dedupe and resolve grants under the same hashes as admin-created rows.
// It is duplicated here instead of imported because both existing homes
// sit behind the query tree, which must never import this boot-time
// package's secret-handling dependencies.
func identityHash(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	return "sha256:" + sha256Hex(value)
}

// sha256Hex returns the lowercase hex SHA-256 digest of value.
func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// mappingRef reproduces the store's opaque mapping reference:
// hex(sha256(provider_config_id:tenant_id:workspace_id:role_id:external_group_hash))
// — see createAdminIdPGroupMappingQuery in
// go/internal/storage/postgres/identity_admin_mutations_sql.go. The
// reconciler needs it locally to diff desired mappings against the
// store's list output, which deliberately exposes the group hash only
// inside this digest.
func mappingRef(providerConfigID, tenantID, workspaceID, roleID, externalGroupHash string) string {
	return sha256Hex(strings.Join([]string{providerConfigID, tenantID, workspaceID, roleID, externalGroupHash}, ":"))
}

// policyRevisionHash derives the mapping policy revision stamp the admin
// mapping path writes: IdentityHash of "tenant:workspace".
func policyRevisionHash(tenantID, workspaceID string) string {
	return identityHash(strings.TrimSpace(tenantID) + ":" + strings.TrimSpace(workspaceID))
}
