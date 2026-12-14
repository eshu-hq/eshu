// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"context"
	"database/sql"

	"github.com/eshu-hq/eshu/go/internal/authbrand"
	"github.com/eshu-hq/eshu/go/internal/query"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// coreAuthProviderListStore implements query.AuthProviderStore by combining
// DB-backed provider rows with env-file-registered OIDC/SAML/GitHub
// providers. Only provider_config_id and a safe display label are ever
// returned: no domain, metadata URL, entity ID, or group name.
type coreAuthProviderListStore struct {
	identity *pgstatus.IdentitySubjectStore
	// samlRuntimeEnabled reports whether the SAML login runtime is mounted.
	// A DB-backed external_saml row is never surfaced while this is false:
	// the button would 404 every time.
	samlRuntimeEnabled bool
	samlProviderIDs    []string
	// oidcProviders and githubProviders are the env-config (id, tenant)
	// pairs, surfaced only when their DB row is active for the tenant.
	oidcProviders   []query.OIDCRegisteredProvider
	githubProviders []query.GitHubRegisteredProvider
	// githubRuntimeEnabled mirrors samlRuntimeEnabled for GitHub.
	githubRuntimeEnabled bool
}

// newCoreAuthProviderListStore constructs the store. db may be nil; the
// handler then returns an empty list. query.Handler arguments may be nil when
// those runtimes are not configured.
func newCoreAuthProviderListStore(
	rawDB *sql.DB,
	samlHandler *query.SAMLHandler,
	oidcHandler *query.OIDCLoginHandler,
	githubHandler *query.GitHubLoginHandler,
) *coreAuthProviderListStore {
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
	return &coreAuthProviderListStore{
		identity:             identityStore,
		samlRuntimeEnabled:   samlHandler != nil,
		samlProviderIDs:      samlIDs,
		oidcProviders:        oidcProviders,
		githubProviders:      githubProviders,
		githubRuntimeEnabled: githubHandler != nil,
	}
}

// ListLoginProviders returns the active login providers for the tenant.
// Env/file-registered providers are authoritative: a DB row colliding with
// an env-registered id is excluded (env wins), and pure env-only providers
// are synthesized only when their DB row is separately confirmed active.
func (s *coreAuthProviderListStore) ListLoginProviders(
	ctx context.Context,
	tenantID string,
) ([]query.AuthProviderItem, error) {
	items, _, err := s.ListLoginProvidersPage(ctx, tenantID, 500, 0)
	return items, err
}

// ListLoginProvidersPage returns one bounded offset page of active login
// providers using SQL LIMIT+1/OFFSET probing via ListActiveLoginProvidersPage
// so tenants with more than 500 active providers paginate without silent
// truncation.
func (s *coreAuthProviderListStore) ListLoginProvidersPage(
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
			providerItem, ok := coreLoginProviderItem(item)
			if !ok {
				continue
			}
			if len(result) == limit {
				return result, true, nil
			}
			result = append(result, providerItem)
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
			providerItem, ok := coreLoginProviderItem(item)
			if !ok {
				continue
			}
			if _, dup := seen[item.ProviderConfigID]; dup {
				continue
			}
			seen[item.ProviderConfigID] = struct{}{}
			result = append(result, providerItem)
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

func (s *coreAuthProviderListStore) appendEnvLoginProviders(
	ctx context.Context,
	tenantID string,
	target int,
	seen map[string]struct{},
	result []query.AuthProviderItem,
) []query.AuthProviderItem {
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
			DisplayLabel:     displayLabelForCoreProviderKind("external_saml"),
			ProviderKind:     "saml",
			IconHint:         iconHintForCoreProviderKind("external_saml"),
		})
	}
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
			DisplayLabel:     displayLabelForCoreProviderKind("external_oidc"),
			ProviderKind:     "oidc",
			IconHint:         iconHintForCoreProviderKind("external_oidc"),
		})
	}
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
			DisplayLabel:     displayLabelForCoreProviderKind("external_github"),
			ProviderKind:     "github",
			IconHint:         iconHintForCoreProviderKind("external_github"),
		})
	}
	return result
}

// coreLoginProviderItem builds the pre-auth view of one DB-backed provider
// row. The label and icon come from authbrand, which uses the operator's
// display_label and brand_preset only while they still pass today's
// validation and otherwise falls back to the generic protocol label and icon
// (#12774). ok is false for a kind that is not login-facing. Env-registered
// providers carry no DB branding and use the generic helpers below.
func coreLoginProviderItem(row pgstatus.LoginProviderItem) (query.AuthProviderItem, bool) {
	label := authbrand.DisplayLabel(row.ProviderKind, row.DisplayLabel)
	if label == "" {
		return query.AuthProviderItem{}, false
	}
	return query.AuthProviderItem{
		ProviderConfigID: row.ProviderConfigID,
		DisplayLabel:     label,
		ProviderKind:     canonicalCoreProviderKind(row.ProviderKind),
		IconHint:         authbrand.IconHint(row.ProviderKind, row.BrandPreset),
	}, true
}

// displayLabelForCoreProviderKind returns the generic protocol label. It never
// echoes a domain, metadata URL, org name, or IdP identifier.
func displayLabelForCoreProviderKind(kind string) string {
	return authbrand.DisplayLabel(kind, "")
}

// canonicalCoreProviderKind normalises the DB provider_kind to the short API
// form.
func canonicalCoreProviderKind(kind string) string {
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

// iconHintForCoreProviderKind returns the protocol-class glyph key; a DB row
// with a brand_preset uses authbrand.IconHint with it instead.
func iconHintForCoreProviderKind(kind string) string {
	return authbrand.IconHint(kind, "")
}
