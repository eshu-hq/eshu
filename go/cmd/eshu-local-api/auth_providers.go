// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/query"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// authProviderListStore implements query.AuthProviderStore by combining:
//   - active external_oidc and external_saml rows from identity_provider_configs
//     (DB-backed; both kinds have a working login-runtime resolver — see
//     oidcDBProviderResolver and samlDBProviderResolver, #4966/#4978 — but a
//     DB-backed external_saml row is only surfaced when the SAML runtime is
//     actually mounted, see samlRuntimeEnabled below)
//   - SAML providers registered via ESHU_SAML_PROVIDERS_JSON env config that
//     are also active in identity_provider_configs (to avoid surfacing
//     env-only providers the DB hasn't provisioned)
//   - OIDC providers registered via ESHU_AUTH_OIDC_CONFIG_FILE env config that
//     are also active in identity_provider_configs for the requested tenant
//
// Only provider_config_id and a safe generic display label are returned.
// No domain, metadata URL, entity ID, client ID, org name, or group name is
// ever included — see query.AuthProviderItem for the allowed surface.
type authProviderListStore struct {
	// identity provides the DB-backed provider listing and activity check.
	identity *pgstatus.IdentitySubjectStore
	// samlRuntimeEnabled reports whether the SAML login runtime is mounted at
	// all (samlHandler != nil, i.e. ESHU_SAML_PROVIDERS_JSON is set). SAML has
	// no DB-only activation toggle — unlike OIDC's ESHU_AUTH_OIDC_ENABLED — so
	// when this is false, query.APIRouter.Mount never registers
	// /api/v0/auth/saml/providers/{id}/login (see its `if a.SAML != nil`
	// gate). A DB-backed external_saml row must never be surfaced as a login
	// option while this is false: the button would 404 every time.
	samlRuntimeEnabled bool
	// samlProviderIDs is the set of provider_config_ids from the env-config
	// SAML runtime (ESHU_SAML_PROVIDERS_JSON). Only IDs whose DB row is also
	// active are surfaced.
	samlProviderIDs []string
	// oidcProviders is the set of (provider_config_id, tenant_id) pairs from
	// the env-config OIDC runtime (ESHU_AUTH_OIDC_CONFIG_FILE). Only entries
	// whose DB row is active for the matching tenant are surfaced.
	oidcProviders []query.OIDCRegisteredProvider
	// githubProviders is the set of (provider_config_id, tenant_id) pairs
	// from the env-config GitHub runtime (ESHU_AUTH_GITHUB_CONFIG_FILE).
	// Only entries whose DB row is active for the matching tenant are
	// surfaced, mirroring oidcProviders (issue #5166, F-5).
	githubProviders []query.GitHubRegisteredProvider
	// githubRuntimeEnabled reports whether the GitHub login runtime is mounted
	// at all (githubHandler != nil, i.e. ESHU_AUTH_GITHUB_ENABLED=true or a
	// config file is set — see newGitHubLoginHandler). Like SAML,
	// newGitHubLoginHandler returns nil when no activation path is configured,
	// and query.APIRouter.Mount then never registers /api/v0/auth/github/login
	// (its `if a.GitHubLogin != nil` gate). A DB-backed external_github row
	// must never be surfaced as a login option while this is false: the button
	// would 404 every time (issue #5166, F-5).
	githubRuntimeEnabled bool
}

// newAuthProviderListStore constructs the store. db may be nil in test-only
// environments without a database; the handler then returns an empty list.
// samlHandler and oidcHandler may be nil when those providers are not configured.
func newAuthProviderListStore(
	rawDB *sql.DB,
	samlHandler *query.SAMLHandler,
	oidcHandler *query.OIDCLoginHandler,
	githubHandler *query.GitHubLoginHandler,
) *authProviderListStore {
	var samlIDs []string
	if samlHandler != nil {
		samlIDs = samlHandler.RegisteredProviderIDs()
	}
	var oidcProviders []query.OIDCRegisteredProvider
	if oidcHandler != nil {
		oidcProviders = oidcHandler.RegisteredProviders()
	}
	var githubProviders []query.GitHubRegisteredProvider
	if githubHandler != nil {
		githubProviders = githubHandler.RegisteredProviders()
	}
	var identityStore *pgstatus.IdentitySubjectStore
	if rawDB != nil {
		identityStore = pgstatus.NewIdentitySubjectStore(db.ExecQueryer(pgstatus.SQLDB{DB: rawDB}))
	}
	return &authProviderListStore{
		identity:             identityStore,
		samlRuntimeEnabled:   samlHandler != nil,
		samlProviderIDs:      samlIDs,
		oidcProviders:        oidcProviders,
		githubProviders:      githubProviders,
		githubRuntimeEnabled: githubHandler != nil,
	}
}

// ListLoginProviders returns the active OIDC and SAML providers for the
// supplied tenant. Env/file-registered providers are authoritative: when a
// provider_config_id is registered via both ESHU_SAML_PROVIDERS_JSON /
// ESHU_AUTH_OIDC_CONFIG_FILE and a DB row, the env-config entry wins and the
// colliding DB row is excluded from this list (this must agree with the
// admin read surface's shadowed_by_environment derivation — see
// providerConfigReadAdapter.toAdminDetail in admin_provider_config_reads.go,
// which flags the same collision for the same reason: env config is the
// source of truth for login, so the DB row's own secret must never be
// consulted for it here). Order: non-colliding DB-sourced rows (as returned
// by ListActiveLoginProviders), then env-config SAML entries, then env-config
// OIDC entries — each only when their DB row is separately confirmed active
// for the tenant (env config supplies identity/auth material; the DB row
// still gates whether the provider is turned on).
//
// A non-colliding DB-sourced external_saml row is surfaced only when
// s.samlRuntimeEnabled is true (see that field's doc comment): the SAML
// login runtime has a working DB resolver now (#4966, epic #4962; completes
// #4978), but its routes are never mounted at all unless
// ESHU_SAML_PROVIDERS_JSON is set — SAML has no DB-only activation toggle
// (unlike OIDC's ESHU_AUTH_OIDC_ENABLED). Surfacing a DB-only external_saml
// row while the runtime is disabled would produce a login button whose route
// 404s every time. external_oidc rows are unaffected by this gate.
// tenantID must be non-empty; callers must not invoke this method with an empty
// tenantID — the handler returns an empty list in that case without calling here.
func (s *authProviderListStore) ListLoginProviders(ctx context.Context, tenantID string) ([]query.AuthProviderItem, error) {
	items, _, err := s.ListLoginProvidersPage(ctx, tenantID, 500, 0)
	return items, err
}

// ListLoginProvidersPage returns one bounded offset page of active login
// providers using SQL LIMIT+1/OFFSET probing via ListActiveLoginProvidersPage
// so tenants with more than 500 active providers paginate cleanly without
// silent truncation.
func (s *authProviderListStore) ListLoginProvidersPage(
	ctx context.Context,
	tenantID string,
	limit, offset int,
) ([]query.AuthProviderItem, bool, error) {
	if s.identity == nil {
		return []query.AuthProviderItem{}, false, nil
	}
	if limit <= 0 {
		limit = 100
	} else if limit > 500 {
		limit = 500
	}
	const maxAuthProvidersOffset = 10000
	offset = min(max(offset, 0), maxAuthProvidersOffset)

	// Build the env-registered id set first so DB rows that collide with an
	// env-registered provider are excluded below — env wins, not the DB row.
	envIDs := make(map[string]struct{}, len(s.samlProviderIDs)+len(s.oidcProviders)+len(s.githubProviders))
	for _, providerID := range s.samlProviderIDs {
		envIDs[providerID] = struct{}{}
	}
	for _, p := range s.oidcProviders {
		if p.TenantID == tenantID {
			envIDs[p.ProviderConfigID] = struct{}{}
		}
	}
	for _, p := range s.githubProviders {
		if p.TenantID == tenantID {
			envIDs[p.ProviderConfigID] = struct{}{}
		}
	}

	if len(envIDs) == 0 && s.samlRuntimeEnabled && s.githubRuntimeEnabled {
		dbItems, err := s.identity.ListActiveLoginProvidersPage(ctx, tenantID, limit+1, offset)
		if err != nil {
			return nil, false, err
		}
		result := make([]query.AuthProviderItem, 0, min(len(dbItems), limit))
		for _, item := range dbItems {
			label := displayLabelForKind(item.ProviderKind)
			if label == "" {
				continue
			}
			if len(result) == limit {
				return result, true, nil
			}
			result = append(result, query.AuthProviderItem{
				ProviderConfigID: item.ProviderConfigID,
				DisplayLabel:     label,
				ProviderKind:     canonicalKind(item.ProviderKind),
				IconHint:         iconHintForKind(item.ProviderKind),
			})
		}
		return result, false, nil
	}

	target := offset + limit + 1
	seen := make(map[string]struct{}, min(target, 501))
	result := make([]query.AuthProviderItem, 0, min(target, 501))

	for dbOffset := 0; len(result) < target; {
		batchLimit := min(target-len(result), 501)
		dbItems, err := s.identity.ListActiveLoginProvidersPage(ctx, tenantID, batchLimit, dbOffset)
		if err != nil {
			return nil, false, err
		}
		for _, item := range dbItems {
			if _, envRegistered := envIDs[item.ProviderConfigID]; envRegistered {
				continue
			}
			if item.ProviderKind == "external_saml" && !s.samlRuntimeEnabled {
				continue
			}
			if item.ProviderKind == "external_github" && !s.githubRuntimeEnabled {
				continue
			}
			label := displayLabelForKind(item.ProviderKind)
			if label == "" {
				continue
			}
			if _, dup := seen[item.ProviderConfigID]; dup {
				continue
			}
			seen[item.ProviderConfigID] = struct{}{}
			result = append(result, query.AuthProviderItem{
				ProviderConfigID: item.ProviderConfigID,
				DisplayLabel:     label,
				ProviderKind:     canonicalKind(item.ProviderKind),
				IconHint:         iconHintForKind(item.ProviderKind),
			})
			if len(result) >= target {
				break
			}
		}
		if len(dbItems) < batchLimit {
			break
		}
		dbOffset += len(dbItems)
	}

	result = s.appendEnvLoginProviders(ctx, tenantID, target, seen, result)

	if offset >= len(result) {
		return []query.AuthProviderItem{}, false, nil
	}
	end := min(offset+limit, len(result))
	truncated := len(result) > offset+limit
	return result[offset:end], truncated, nil
}

func (s *authProviderListStore) appendEnvLoginProviders(
	ctx context.Context,
	tenantID string,
	target int,
	seen map[string]struct{},
	result []query.AuthProviderItem,
) []query.AuthProviderItem {
	// Add env-config SAML providers. Use the tenant-scoped check to prevent a
	// SAML provider active for a different tenant from leaking into this
	// tenant's provider list.
	for _, providerID := range s.samlProviderIDs {
		if len(result) >= target {
			break
		}
		if _, alreadySeen := seen[providerID]; alreadySeen {
			continue
		}
		active, err := s.identity.HasActiveSAMLProviderConfigForTenant(ctx, providerID, tenantID)
		if err != nil || !active {
			continue
		}
		seen[providerID] = struct{}{}
		result = append(result, query.AuthProviderItem{
			ProviderConfigID: providerID,
			DisplayLabel:     displayLabelForKind("external_saml"),
			ProviderKind:     "saml",
			IconHint:         iconHintForKind("external_saml"),
		})
	}

	// Add env-config OIDC providers. Only include providers whose config-file
	// tenant_id matches the requested tenant to prevent cross-tenant provider
	// enumeration.
	for _, p := range s.oidcProviders {
		if len(result) >= target {
			break
		}
		if p.TenantID != tenantID {
			continue
		}
		if _, alreadySeen := seen[p.ProviderConfigID]; alreadySeen {
			continue
		}
		active, err := s.identity.HasActiveOIDCProviderConfigForTenant(ctx, p.ProviderConfigID, tenantID)
		if err != nil || !active {
			continue
		}
		seen[p.ProviderConfigID] = struct{}{}
		result = append(result, query.AuthProviderItem{
			ProviderConfigID: p.ProviderConfigID,
			DisplayLabel:     displayLabelForKind("external_oidc"),
			ProviderKind:     "oidc",
			IconHint:         iconHintForKind("external_oidc"),
		})
	}

	// Add env-config GitHub providers (issue #5166, F-5). Only include
	// providers whose config-file tenant_id matches the requested tenant to
	// prevent cross-tenant provider enumeration, mirroring the OIDC loop
	// above.
	for _, p := range s.githubProviders {
		if len(result) >= target {
			break
		}
		if p.TenantID != tenantID {
			continue
		}
		if _, alreadySeen := seen[p.ProviderConfigID]; alreadySeen {
			continue
		}
		active, err := s.identity.HasActiveGitHubProviderConfigForTenant(ctx, p.ProviderConfigID, tenantID)
		if err != nil || !active {
			continue
		}
		seen[p.ProviderConfigID] = struct{}{}
		result = append(result, query.AuthProviderItem{
			ProviderConfigID: p.ProviderConfigID,
			DisplayLabel:     displayLabelForKind("external_github"),
			ProviderKind:     "github",
			IconHint:         iconHintForKind("external_github"),
		})
	}
	return result
}

// displayLabelForKind returns a safe generic label for a provider_kind value.
// NEVER echoes a domain, metadata URL, org name, or IdP identifier.
// Returns "" for unknown or non-login-facing kinds (e.g. "local").
//
// GitHub (issue #5166, F-5) is the one exception to "never name the IdP
// brand": unlike OIDC/SAML, where the underlying IdP is an operator choice
// this label deliberately hides, a GitHub provider IS github.com (or a
// GitHub Enterprise Server instance) by construction — there is no distinct
// brand to protect. The label is "GitHub" (not "Continue with GitHub"): the
// console's SSO button template already renders "Continue with
// {display_label}" (LoginPage.tsx) for every provider_kind, so the issue's
// acceptance criteria — the login page rendering "Continue with GitHub" —
// is satisfied by composition, not by this label carrying the verb itself.
func displayLabelForKind(kind string) string {
	switch kind {
	case "external_oidc", "oidc":
		return "Single sign-on (OIDC)"
	case "external_saml", "saml":
		return "Single sign-on (SAML)"
	case "external_github", "github":
		return "GitHub"
	default:
		return ""
	}
}

// canonicalKind normalises the DB provider_kind to the short form used in the
// API response ("oidc", "saml", "github").
func canonicalKind(kind string) string {
	switch kind {
	case "external_oidc":
		return "oidc"
	case "external_saml":
		return "saml"
	case "external_github":
		return "github"
	default:
		return kind
	}
}

// iconHintForKind returns a generic icon selector for a provider_kind value,
// derived the same way displayLabelForKind is. It intentionally carries no
// IdP brand information (see AuthProviderItem.IconHint's doc comment) — only
// the protocol class, so the console can pick a generic OIDC/SAML glyph
// without the backend ever learning or echoing which specific IdP an
// operator configured.
func iconHintForKind(kind string) string {
	switch kind {
	case "external_oidc", "oidc":
		return "oidc"
	case "external_saml", "saml":
		return "saml"
	case "external_github", "github":
		return "github"
	default:
		return ""
	}
}
