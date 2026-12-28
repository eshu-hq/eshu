// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declarative

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// FileEnv is the environment variable that points at the declarative
// provider document. It is registered in go/internal/env/registry.
const FileEnv = "ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE"

// DefaultTenantID and DefaultWorkspaceID are the single-tenant slots a
// provider entry lands in when it omits tenant_id or workspace_id. They
// match the bootstrap admin slot (pgstatus.BootstrapAdminTenantID and
// pgstatus.BootstrapAdminWorkspaceID).
const (
	DefaultTenantID    = "default"
	DefaultWorkspaceID = "default"
)

// MappingSourceDeclarative stamps group-role mappings this reconciler
// creates, so operators can tell them apart from Admin UI mappings.
const MappingSourceDeclarative = "declarative"

// Governance audit reason codes for declarative reconciliation outcomes.
// Bounded, lowercase snake_case, matching the seed audit convention.
const (
	ReasonProviderCreated = "declarative_provider_created"
	ReasonProviderUpdated = "declarative_provider_updated"
	ReasonMappingCreated  = "declarative_mapping_created"
	ReasonMappingRevoked  = "declarative_mapping_revoked"
	// ReasonProviderDisabled marks an active provider turned off because
	// its declarative entry says enabled: false (#12793).
	ReasonProviderDisabled = "declarative_provider_disabled"
)

// Sentinel errors. Every failure path in this package wraps one of these
// (or a store/authbrand sentinel) with %w so startup callers and tests can
// classify with errors.Is. Messages name the field, provider, tenant, or
// role an operator must fix; they never carry secret or file contents.
var (
	// ErrStoreRequired reports a reconciler built without a Store.
	ErrStoreRequired = errors.New("declarative: provider config store is required")
	// ErrFileUnreadable wraps any failure to read the configured
	// declarative file (the wrapped cause keeps fs.ErrNotExist visible).
	ErrFileUnreadable = errors.New("declarative: read declarative providers file")
	// ErrInvalidFile wraps any parse or file-level validation failure.
	ErrInvalidFile = errors.New("declarative: invalid declarative providers file")
	// ErrInvalidProvider wraps one provider entry's validation failure.
	ErrInvalidProvider = errors.New("declarative: invalid provider entry")
	// ErrSecretFileUnreadable wraps any failure to read a *_secret_file or
	// metadata_xml_file reference (cause keeps fs errors visible).
	ErrSecretFileUnreadable = errors.New("declarative: read provider secret file")
	// ErrKeyringRequired reports enabled providers with no DEK configured;
	// it always wraps secretcrypto.ErrKeyNotConfigured.
	ErrKeyringRequired = errors.New("declarative: ESHU_AUTH_SECRET_ENC_KEY (_FILE) must be configured to seal declarative provider secrets")
	// ErrProviderKindConflict reports an existing row whose provider_kind
	// disagrees with the declared kind for the same provider_config_id.
	ErrProviderKindConflict = errors.New("declarative: existing provider config has a different provider_kind")
	// ErrUnknownRole reports a group_role_mappings role_id that is not an
	// active role in the provider tenant (seed the catalog or fix the id).
	ErrUnknownRole = errors.New("declarative: mapped role does not exist or is not active in the tenant")
	// ErrProviderNotActive reports a mapping write rejected because the
	// provider row is not active after convergence.
	ErrProviderNotActive = errors.New("declarative: provider config is not active after reconciliation")
)

// Mapping is one external group or GitHub team handle mapped to an Eshu
// role. For GitHub providers ExternalGroup is the "org/team" handle; for
// OIDC and SAML it is the raw group claim or attribute value.
type Mapping struct {
	ExternalGroup string `json:"external_group" yaml:"external_group"`
	RoleID        string `json:"role_id" yaml:"role_id"`
}

// Provider is one declarative identity-provider entry. Field names are the
// on-disk contract for both JSON and YAML documents; unknown fields are
// rejected at load so an inline secret key (for example client_secret) can
// never be accepted by accident.
type Provider struct {
	ProviderConfigID string `json:"provider_config_id" yaml:"provider_config_id"`
	// ProviderKind is "github", "oidc", or "saml".
	ProviderKind string `json:"provider_kind" yaml:"provider_kind"`
	// Enabled defaults to true when omitted. An explicit false is the
	// incident kill switch (#12793): if the database holds an active row for
	// (tenant_id, provider_config_id), the reconciler disables it; otherwise
	// it is a no-op. A disabled entry never writes a revision and needs no
	// endpoint, client, or *_file fields, so a compromised secret can be
	// unmounted in the same change.
	Enabled     *bool  `json:"enabled,omitempty" yaml:"enabled,omitempty"`
	TenantID    string `json:"tenant_id,omitempty" yaml:"tenant_id,omitempty"`
	WorkspaceID string `json:"workspace_id,omitempty" yaml:"workspace_id,omitempty"`
	// DisplayLabel and BrandPreset are the login-button branding validated
	// by internal/auth/brand; empty means the generic protocol default.
	DisplayLabel string `json:"display_label,omitempty" yaml:"display_label,omitempty"`
	BrandPreset  string `json:"brand_preset,omitempty" yaml:"brand_preset,omitempty"`

	// OIDC fields (also ClientID, ClientSecretFile, Scopes, RedirectURL
	// shared with GitHub below).
	Issuer     string `json:"issuer,omitempty" yaml:"issuer,omitempty"`
	GroupClaim string `json:"group_claim,omitempty" yaml:"group_claim,omitempty"`

	// Shared OIDC and GitHub fields.
	ClientID         string   `json:"client_id,omitempty" yaml:"client_id,omitempty"`
	ClientSecretFile string   `json:"client_secret_file,omitempty" yaml:"client_secret_file,omitempty"` // #nosec G101 -- file path field name, not a credential
	Scopes           []string `json:"scopes,omitempty" yaml:"scopes,omitempty"`
	RedirectURL      string   `json:"redirect_url,omitempty" yaml:"redirect_url,omitempty"`

	// GitHub fields. AllowedOrgs is required and non-empty for GitHub: it
	// is the connector tenant boundary. BaseURL and APIBaseURL select a
	// GitHub Enterprise host; empty means github.com defaults.
	AllowedOrgs []string `json:"allowed_orgs,omitempty" yaml:"allowed_orgs,omitempty"`
	BaseURL     string   `json:"base_url,omitempty" yaml:"base_url,omitempty"`
	APIBaseURL  string   `json:"api_base_url,omitempty" yaml:"api_base_url,omitempty"`

	// SAML fields. EntityID is the IdP entity id; MetadataURL or
	// MetadataXMLFile supplies the IdP metadata; the two
	// ServiceProvider* fields are Eshu's own SP endpoints.
	EntityID                string `json:"entity_id,omitempty" yaml:"entity_id,omitempty"`
	MetadataURL             string `json:"metadata_url,omitempty" yaml:"metadata_url,omitempty"`
	MetadataXMLFile         string `json:"metadata_xml_file,omitempty" yaml:"metadata_xml_file,omitempty"`
	GroupAttribute          string `json:"group_attribute,omitempty" yaml:"group_attribute,omitempty"`
	ServiceProviderEntityID string `json:"service_provider_entity_id,omitempty" yaml:"service_provider_entity_id,omitempty"`
	ServiceProviderACSURL   string `json:"service_provider_acs_url,omitempty" yaml:"service_provider_acs_url,omitempty"`
	SPPrivateKeyFile        string `json:"sp_private_key_file,omitempty" yaml:"sp_private_key_file,omitempty"` // #nosec G101 -- file path field name, not a credential
	SPCertificateFile       string `json:"sp_certificate_file,omitempty" yaml:"sp_certificate_file,omitempty"`

	GroupRoleMappings []Mapping `json:"group_role_mappings,omitempty" yaml:"group_role_mappings,omitempty"`
}

// EnabledOrDefault reports whether the entry participates in
// reconciliation: an omitted enabled flag means true.
func (p Provider) EnabledOrDefault() bool {
	return p.Enabled == nil || *p.Enabled
}

// File is the parsed declarative document.
type File struct {
	Providers []Provider `json:"providers" yaml:"providers"`
}

// EnabledProviders returns the entries that participate in reconciliation,
// in file order.
func (f File) EnabledProviders() []Provider {
	var enabled []Provider
	for _, p := range f.Providers {
		if p.EnabledOrDefault() {
			enabled = append(enabled, p)
		}
	}
	return enabled
}

// DisabledProviders returns the entries that carry an explicit
// enabled: false, in file order. It is the exact complement of
// EnabledProviders.
func (f File) DisabledProviders() []Provider {
	var disabled []Provider
	for _, p := range f.Providers {
		if !p.EnabledOrDefault() {
			disabled = append(disabled, p)
		}
	}
	return disabled
}

// Store is the slice of the Postgres identity store the reconciler needs.
// *pgstatus.IdentitySubjectStore satisfies it. It is declared here, at the
// consumption point, so unit tests can substitute a fake without a
// database.
type Store interface {
	EnsureTenantCatalogForDeclarativeProviders(ctx context.Context, tenantID, workspaceID, policyRevisionHash string, now time.Time) error
	GetProviderConfigDetail(ctx context.Context, providerConfigID, tenantID string) (pgstatus.ProviderConfigDetail, bool, error)
	CreateProviderConfig(ctx context.Context, create pgstatus.ProviderConfigCreate) (pgstatus.ProviderConfigWriteResult, error)
	UpdateProviderConfig(ctx context.Context, update pgstatus.ProviderConfigUpdate) (pgstatus.ProviderConfigWriteResult, error)
	UpdateProviderConfigBranding(ctx context.Context, branding pgstatus.ProviderConfigBrandingUpdate) (pgstatus.ProviderConfigWriteResult, error)
	DisableProviderConfig(ctx context.Context, disable pgstatus.ProviderConfigDisable) (pgstatus.ProviderConfigWriteResult, error)
	RevertProviderConfig(ctx context.Context, revert pgstatus.ProviderConfigRevert) (pgstatus.ProviderConfigWriteResult, error)
	EnableProviderConfig(ctx context.Context, enable pgstatus.ProviderConfigEnable) (pgstatus.ProviderConfigWriteResult, error)
	ListProviderConfigRevisions(ctx context.Context, providerConfigID, tenantID string) ([]pgstatus.ProviderConfigRevisionItem, error)
	CreateAdminIdPGroupMapping(ctx context.Context, create pgstatus.AdminIdPGroupMappingCreate) (pgstatus.AdminIdPGroupMappingCreateResult, error)
	DeleteAdminIdPGroupMapping(ctx context.Context, del pgstatus.AdminIdPGroupMappingDelete) (pgstatus.AdminIdPGroupMappingDeleteResult, error)
	ListAdminIdPGroupMappingsPage(ctx context.Context, tenantID, workspaceID, afterRef string, limit int) ([]pgstatus.AdminIdPGroupMappingListItem, error)
}

// AuditAppender records governance audit events. It carries the same
// single-method set as query.GovernanceAuditAppender, so both API binaries
// can pass their existing appender directly.
type AuditAppender interface {
	Append(ctx context.Context, events []governanceaudit.Event) error
}

// Summary counts one reconciliation run's outcomes. The zero value is the
// local-user-mode no-op. Disabled counts active rows an enabled: false entry
// turned off in this run; Skipped counts enabled: false entries that were
// already a no-op (no row, or a row that is not active). The two together
// equal the number of enabled: false entries processed.
type Summary struct {
	Created         int
	Updated         int
	Unchanged       int
	Disabled        int
	Skipped         int
	MappingsCreated int
	MappingsDeleted int
}

// Reconciler converges declared providers into the Store. Keyring gates
// reconciliation (enabled providers fail closed without one) and keys
// the deterministic revision-id MAC; the Store performs the actual
// sealing with the keyring wiring installed via
// IdentitySubjectStore.SetProviderSecretKeyring. Logger, Audit, and Now
// are optional; Now defaults to time.Now.
type Reconciler struct {
	Store   Store
	Keyring *secretcrypto.Keyring
	Logger  *slog.Logger
	Audit   AuditAppender
	Now     func() time.Time
}

// revisionMACPurpose separates the revision-id key from every other use
// of the DEK. The revision id is HMAC-SHA256 over the canonical desired
// payload (configuration + secret, never branding) keyed by the DEK via
// secretcrypto MACWithPurpose: deterministic across restarts with the
// same DEK, but an Admin API reader who sees revision ids cannot test
// secret guesses offline the way an unkeyed SHA-256 would allow.
const revisionMACPurpose = "eshu-declarative-revision-v1"

// revisionMAC computes the keyed revision digest for one canonical
// desired-state payload. Callers guarantee Keyring is non-nil.
func (r *Reconciler) revisionMAC(payload string) string {
	return r.Keyring.MACWithPurpose(revisionMACPurpose, []byte(payload))
}

// now returns the reconciler clock reading in UTC.
func (r *Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

// ReconcileFromEnv is the startup entry point both API binaries call. An
// unset or blank ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE returns a zero
// Summary and nil error without touching the store, which is what keeps
// unconfigured deployments in local-user mode. A configured file that is
// missing, invalid, or unreconcilable returns an error so startup fails
// closed with an actionable message.
func (r *Reconciler) ReconcileFromEnv(ctx context.Context, getenv func(string) string) (Summary, error) {
	if r == nil || r.Store == nil {
		return Summary{}, ErrStoreRequired
	}
	path := ""
	if getenv != nil {
		path = strings.TrimSpace(getenv(FileEnv))
	}
	if path == "" {
		r.logInfo(ctx, "declarative providers file not configured; local-user mode",
			slog.String("event", "auth.declarative.skipped"))
		return Summary{}, nil
	}
	file, err := LoadFile(path)
	if err != nil {
		return Summary{}, err
	}
	return r.Reconcile(ctx, file)
}

// Reconcile converges one parsed document. Explicit enabled: false entries
// are applied first (see applyDisables), so an incident kill switch lands
// even when an enabled sibling later fails closed. When no entry is enabled
// the run never requires a keyring. When entries are enabled, a nil Keyring
// fails closed before any enabled write: the store would refuse to seal, and
// persisting anything else first would strand a half-converged provider.
func (r *Reconciler) Reconcile(ctx context.Context, file File) (Summary, error) {
	if r == nil || r.Store == nil {
		return Summary{}, ErrStoreRequired
	}
	var summary Summary
	if err := r.applyDisables(ctx, file.DisabledProviders(), &summary); err != nil {
		return summary, err
	}
	enabled := file.EnabledProviders()
	if len(enabled) == 0 {
		r.logInfo(ctx, "declarative providers file declares no enabled providers",
			slog.String("event", "auth.declarative.skipped"),
			slog.Int("disabled", summary.Disabled),
			slog.Int("skipped", summary.Skipped))
		return summary, nil
	}
	if r.Keyring == nil {
		return summary, fmt.Errorf("%w: %w", ErrKeyringRequired, secretcrypto.ErrKeyNotConfigured)
	}
	// Build and validate every entry before writing anything, so one
	// invalid later entry can never leave earlier providers half-applied.
	desiredAll := make([]desiredProvider, 0, len(enabled))
	for _, provider := range enabled {
		desired, err := buildDesired(provider, r.revisionMAC)
		if err != nil {
			return summary, fmt.Errorf("provider %q: %w", provider.ProviderConfigID, err)
		}
		desiredAll = append(desiredAll, desired)
	}
	// Ensure every declared tenant slot exists with its built-in role
	// catalog before the first provider write. In sso-only/disabled
	// bootstrap modes no local bootstrap created the default tenant, and
	// the identity_provider_configs tenant FK would otherwise fail raw.
	ensured := make(map[string]struct{})
	for _, desired := range desiredAll {
		slot := desired.tenantID + "\x00" + desired.workspaceID
		if _, done := ensured[slot]; done {
			continue
		}
		ensured[slot] = struct{}{}
		if err := r.Store.EnsureTenantCatalogForDeclarativeProviders(
			ctx, desired.tenantID, desired.workspaceID,
			policyRevisionHash(desired.tenantID, desired.workspaceID), r.now(),
		); err != nil {
			return summary, fmt.Errorf("provider %q: ensure tenant %q: %w", desired.providerConfigID, desired.tenantID, err)
		}
	}
	for _, desired := range desiredAll {
		outcome, err := r.convergeProvider(ctx, desired)
		if err != nil {
			return summary, fmt.Errorf("provider %q: %w", desired.providerConfigID, err)
		}
		switch outcome {
		case outcomeCreated:
			summary.Created++
		case outcomeUpdated:
			summary.Updated++
		default:
			summary.Unchanged++
		}
		created, deleted, err := r.syncMappings(ctx, desired)
		if err != nil {
			return summary, fmt.Errorf("provider %q: %w", desired.providerConfigID, err)
		}
		summary.MappingsCreated += created
		summary.MappingsDeleted += deleted
		r.auditOutcome(ctx, desired, outcome, created, deleted)
	}
	r.logInfo(ctx, "declarative provider reconciliation complete",
		slog.String("event", "auth.declarative.complete"),
		slog.Int("created", summary.Created),
		slog.Int("updated", summary.Updated),
		slog.Int("unchanged", summary.Unchanged),
		slog.Int("disabled", summary.Disabled),
		slog.Int("skipped", summary.Skipped),
		slog.Int("mappings_created", summary.MappingsCreated),
		slog.Int("mappings_deleted", summary.MappingsDeleted))
	return summary, nil
}

// logInfo emits one structured info line when a logger is wired.
func (r *Reconciler) logInfo(ctx context.Context, message string, attrs ...slog.Attr) {
	if r.Logger == nil {
		return
	}
	r.Logger.LogAttrs(ctx, slog.LevelInfo, message, attrs...)
}

// logWarn emits one structured warning line when a logger is wired.
func (r *Reconciler) logWarn(ctx context.Context, message string, attrs ...slog.Attr) {
	if r.Logger == nil {
		return
	}
	r.Logger.LogAttrs(ctx, slog.LevelWarn, message, attrs...)
}
