// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/query"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// decodeProviderConfiguration parses the stored non-secret configuration JSON
// text into a generic map for the API response. A malformed value decodes to
// nil rather than erroring the whole list/detail read — the configuration
// column is never secret, so a decode failure here is a data quality signal
// for the admin, not a security concern — but it is logged (naming
// providerConfigID and the parse error) so a corrupt row is diagnosable
// instead of silently indistinguishable from a legitimately empty
// configuration. logger may be nil (e.g. in tests), in which case the warning
// is skipped.
func decodeProviderConfiguration(ctx context.Context, logger *slog.Logger, providerConfigID, configurationJSON string) map[string]any {
	if configurationJSON == "" {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(configurationJSON), &out); err != nil {
		if logger != nil {
			logger.WarnContext(
				ctx,
				"provider config: stored configuration failed to parse as JSON",
				"provider_config_id", providerConfigID,
				"err", err,
			)
		}
		return nil
	}
	return out
}

// newAdminProviderConfigReadHandler wires the DB-backed provider-config admin
// read endpoints (#4966). The handler is nil-safe: a nil database yields a
// handler whose store is nil, so each route returns 503 rather than
// panicking. logger may be nil.
func newAdminProviderConfigReadHandler(
	database *sql.DB,
	oidcLoginHandler *query.OIDCLoginHandler,
	samlHandler *query.SAMLHandler,
	logger *slog.Logger,
) *query.AdminProviderConfigReadHandler {
	handler := &query.AdminProviderConfigReadHandler{}
	if store := newProviderConfigReadAdapter(database, oidcLoginHandler, samlHandler, logger); store != nil {
		handler.Store = store
	}
	return handler
}

// providerConfigReadAdapter implements query.AdminProviderConfigReadStore by
// combining the Postgres-backed CRUD provider configs with the env-file
// -registered OIDC/SAML providers (ESHU_AUTH_OIDC_CONFIG_FILE,
// ESHU_SAML_PROVIDERS_JSON): env/file providers are authoritative, and a
// DB row whose provider_config_id matches a registered env provider is
// returned read-only with ShadowedByEnvironment=true and ManagedBy="environment"
// — its sealed_secret is never consulted for that determination (env config
// wins by construction: this adapter still surfaces the DB row's has_secret
// metadata for admin visibility, but the login/authn path (oidclogin,
// samlauth) never sources the DB row's secret when it is shadowed; see
// wiring.go). A pure env-file-only OIDC provider — one with NO DB row at
// all — is additionally synthesized into ListProviderConfigDetails so it is
// visible to the admin console at all, also with ManagedBy="environment".
//
// A pure env-file-only SAML provider is synthesized the same way, but
// tenant-agnostically: query.SAMLProviderIDLister exposes provider_config_id
// only, with no tenant attribution (unlike OIDCRegisteredProvider, which
// carries TenantID, because ESHU_SAML_PROVIDERS_JSON has no tenant_id field —
// GetSAMLProvider's env-file lookup is documented as "tenant-agnostic lookup
// by id" in saml_sso.go for the same reason). A synthesized env-only SAML
// entry therefore appears on every tenant's admin list rather than being
// filtered to one owning tenant; this matches the pre-auth discovery list's
// own tenant-agnostic treatment of env SAML ids (auth_providers.go checks a
// requested tenant's own DB-row activity, not a fixed owning tenant, for the
// same reason). #4978.
type providerConfigReadAdapter struct {
	store              *pgstatus.IdentitySubjectStore
	envProviderIDs     map[string]struct{}
	envOIDCProviders   []query.OIDCRegisteredProvider
	envSAMLProviderIDs []string
	// logger receives a warning when a stored configuration column fails to
	// parse as JSON (see decodeProviderConfiguration). May be nil.
	logger *slog.Logger
}

func newProviderConfigReadAdapter(
	rawDB *sql.DB,
	oidcLoginHandler *query.OIDCLoginHandler,
	samlHandler *query.SAMLHandler,
	logger *slog.Logger,
) *providerConfigReadAdapter {
	if rawDB == nil {
		return nil
	}
	var envOIDCProviders []query.OIDCRegisteredProvider
	if oidcLoginHandler != nil {
		envOIDCProviders = oidcLoginHandler.RegisteredProviders()
	}
	var envSAMLProviderIDs []string
	if samlHandler != nil {
		envSAMLProviderIDs = samlHandler.RegisteredProviderIDs()
	}
	return &providerConfigReadAdapter{
		store:              pgstatus.NewIdentitySubjectStore(db.ExecQueryer(pgstatus.SQLDB{DB: rawDB})),
		envProviderIDs:     envRegisteredProviderIDs(oidcLoginHandler, samlHandler),
		envOIDCProviders:   envOIDCProviders,
		envSAMLProviderIDs: envSAMLProviderIDs,
		logger:             logger,
	}
}

// envRegisteredProviderIDs collects every provider_config_id registered via
// env/file config, across OIDC and SAML, for the shadow-detection check. This
// is a global (not tenant-scoped) id set: provider_config_id is already
// globally unique by construction (identity_provider_configs primary key),
// so no tenant filter is needed here — the tenant scoping for what a caller
// may even see happens in the DB query (WHERE tenant_id = $1).
func envRegisteredProviderIDs(oidcLoginHandler *query.OIDCLoginHandler, samlHandler *query.SAMLHandler) map[string]struct{} {
	ids := make(map[string]struct{})
	if oidcLoginHandler != nil {
		for _, p := range oidcLoginHandler.RegisteredProviders() {
			ids[p.ProviderConfigID] = struct{}{}
		}
	}
	if samlHandler != nil {
		for _, id := range samlHandler.RegisteredProviderIDs() {
			ids[id] = struct{}{}
		}
	}
	return ids
}

func (a *providerConfigReadAdapter) GetProviderConfigDetail(
	ctx context.Context,
	providerConfigID, tenantID string,
) (query.AdminProviderConfigDetail, bool, error) {
	detail, found, err := a.store.GetProviderConfigDetail(ctx, providerConfigID, tenantID)
	if err != nil || !found {
		return query.AdminProviderConfigDetail{}, found, err
	}
	return a.toAdminDetail(ctx, detail), true, nil
}

func (a *providerConfigReadAdapter) ListProviderConfigDetails(
	ctx context.Context,
	tenantID string,
) ([]query.AdminProviderConfigDetail, error) {
	items, err := a.store.ListProviderConfigs(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return a.mergeEnvProviders(ctx, tenantID, items)
}

func (a *providerConfigReadAdapter) ListProviderConfigDetailsPage(
	ctx context.Context,
	tenantID string,
	limit, offset int,
) ([]query.AdminProviderConfigDetail, error) {
	if len(a.envOIDCProviders) == 0 && len(a.envSAMLProviderIDs) == 0 {
		items, err := a.store.ListProviderConfigsPage(ctx, tenantID, limit, offset)
		if err != nil {
			return nil, err
		}
		out := make([]query.AdminProviderConfigDetail, 0, len(items))
		for _, item := range items {
			out = append(out, a.toAdminDetail(ctx, item))
		}
		return out, nil
	}
	items, err := a.store.ListProviderConfigsPage(ctx, tenantID, max(offset, 0)+max(limit, 1), 0)
	if err != nil {
		return nil, err
	}
	all, err := a.mergeEnvProviders(ctx, tenantID, items)
	if err != nil {
		return nil, err
	}
	start := min(max(offset, 0), len(all))
	end := min(start+max(limit, 1), len(all))
	return all[start:end], nil
}

func (a *providerConfigReadAdapter) mergeEnvProviders(
	ctx context.Context,
	tenantID string,
	items []pgstatus.ProviderConfigDetail,
) ([]query.AdminProviderConfigDetail, error) {
	seen := make(map[string]struct{}, len(items))
	out := make([]query.AdminProviderConfigDetail, 0, len(items))
	for _, item := range items {
		seen[item.ProviderConfigID] = struct{}{}
		out = append(out, a.toAdminDetail(ctx, item))
	}
	// Synthesize entries for pure env-file-only OIDC providers (no DB row at
	// all) so they are visible to the admin console.
	for _, p := range a.envOIDCProviders {
		if p.TenantID != tenantID {
			continue
		}
		if _, alreadyListed := seen[p.ProviderConfigID]; alreadyListed {
			continue
		}
		seen[p.ProviderConfigID] = struct{}{}
		out = append(out, query.AdminProviderConfigDetail{
			ProviderConfigID: p.ProviderConfigID,
			ProviderKind:     "oidc",
			Status:           "active",
			ManagedBy:        "environment",
		})
	}
	// Synthesize entries for pure env-file-only SAML providers (no DB row at
	// all), tenant-agnostically — see the package doc comment on
	// providerConfigReadAdapter for why a SAML env id has no owning tenant to
	// filter by, unlike the OIDC loop above.
	for _, providerID := range a.envSAMLProviderIDs {
		if _, alreadyListed := seen[providerID]; alreadyListed {
			continue
		}
		// Only synthesize a GENUINELY env-only SAML id: one with no active DB
		// provider_config row in ANY tenant (codex PR #5064 P1). A SAML env id
		// carries no tenant attribution, so synthesizing an id that a DIFFERENT
		// tenant owns via a DB row would advertise that tenant's provider on
		// this admin list. The current tenant's own DB rows are already in
		// `seen`; HasActiveSAMLProviderConfig is the non-tenant-scoped check
		// that also catches a DB row owned by another tenant. A colliding id is
		// surfaced only via the DB path on its owning tenant's list.
		hasDBRow, err := a.store.HasActiveSAMLProviderConfig(ctx, providerID)
		if err != nil {
			return nil, fmt.Errorf("check active saml provider config for env-only synthesis: %w", err)
		}
		if hasDBRow {
			continue
		}
		seen[providerID] = struct{}{}
		out = append(out, query.AdminProviderConfigDetail{
			ProviderConfigID: providerID,
			ProviderKind:     "saml",
			Status:           "active",
			ManagedBy:        "environment",
		})
	}
	return out, nil
}

func (a *providerConfigReadAdapter) ListProviderConfigRevisions(
	ctx context.Context,
	providerConfigID, tenantID string,
) ([]query.AdminProviderConfigRevisionItem, error) {
	items, err := a.store.ListProviderConfigRevisions(ctx, providerConfigID, tenantID)
	if err != nil {
		return nil, err
	}
	return mapProviderConfigRevisions(items), nil
}

func (a *providerConfigReadAdapter) ListProviderConfigRevisionsPage(
	ctx context.Context,
	providerConfigID, tenantID string,
	limit, offset int,
) ([]query.AdminProviderConfigRevisionItem, error) {
	items, err := a.store.ListProviderConfigRevisionsPage(ctx, providerConfigID, tenantID, limit, offset)
	if err != nil {
		return nil, err
	}
	return mapProviderConfigRevisions(items), nil
}

func mapProviderConfigRevisions(items []pgstatus.ProviderConfigRevisionItem) []query.AdminProviderConfigRevisionItem {
	out := make([]query.AdminProviderConfigRevisionItem, 0, len(items))
	for _, item := range items {
		out = append(out, query.AdminProviderConfigRevisionItem{
			RevisionID:   item.RevisionID,
			Status:       item.Status,
			HasSecret:    item.HasSecret,
			CreatedAt:    item.CreatedAt,
			ActivatedAt:  item.ActivatedAt,
			SupersededAt: item.SupersededAt,
		})
	}
	return out
}

func (a *providerConfigReadAdapter) toAdminDetail(ctx context.Context, detail pgstatus.ProviderConfigDetail) query.AdminProviderConfigDetail {
	_, shadowed := a.envProviderIDs[detail.ProviderConfigID]
	managedBy := "database"
	if shadowed {
		managedBy = "environment"
	}
	return query.AdminProviderConfigDetail{
		ProviderConfigID:      detail.ProviderConfigID,
		ProviderKind:          detail.ProviderKind,
		Status:                detail.Status,
		ActiveRevisionID:      detail.ActiveRevisionID,
		Configuration:         decodeProviderConfiguration(ctx, a.logger, detail.ProviderConfigID, detail.Configuration),
		HasSecret:             detail.HasSecret,
		SecretFingerprint:     detail.SecretFingerprint,
		SecretKeyID:           detail.SecretKeyID,
		ShadowedByEnvironment: shadowed,
		ManagedBy:             managedBy,
		DisplayLabel:          detail.DisplayLabel,
		BrandPreset:           detail.BrandPreset,
		CreatedAt:             detail.CreatedAt,
		UpdatedAt:             detail.UpdatedAt,
	}
}
