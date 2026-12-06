// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/scopedtoken"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ScopedTokenDeps carries the inputs BuildScopedTokenChain needs. Every
// field is optional: a nil Getenv reads as an empty environment, a nil DB
// drops the Postgres-backed resolvers, and a nil Logger falls back to the
// process default.
type ScopedTokenDeps struct {
	// Getenv reads operator configuration (ESHU_SCOPED_TOKENS_FILE,
	// ESHU_AUTH_RESOURCE_URI, ESHU_AUTH_OIDC_CONFIG_FILE).
	Getenv func(string) string
	// DB is the Postgres handle behind the identity and OIDC bearer
	// resolvers.
	DB *sql.DB
	// Instruments carries the OTEL instruments; nil turns emission off.
	Instruments *telemetry.Instruments
	// Logger receives operator-visible resolver logs.
	Logger *slog.Logger
	// APIKey is the shared API key; a non-empty value alone turns
	// enforcement on.
	APIKey string
	// HTTPClient is used ONLY for OIDC bearer discovery and JWKS fetches when
	// ESHU_AUTH_RESOURCE_URI is configured. The host client owns timeout,
	// redirect policy, TLS (it must enforce TLS >= 1.2), and dial/SSRF
	// policy — core adds none of those and uses the client exactly as given.
	// Nil fails closed when OIDC bearer is configured; core never falls back
	// to http.DefaultClient.
	HTTPClient *http.Client
}

// ScopedTokenChain is the resolver chain and the enforcement verdict core
// derives from it.
type ScopedTokenChain struct {
	// Resolver chains identity, OIDC bearer, and file-registry resolvers
	// (in that order). Nil when none is configured.
	Resolver query.ScopedTokenResolver
	// EnforcementConfigured is true when an API key, a file registry, or an
	// OIDC bearer resolver is configured.
	EnforcementConfigured bool
}

// BuildScopedTokenChain builds the scoped-token resolver chain and computes
// enforcement exactly as core does: a configured API key, file registry, or
// OIDC bearer resolver turns it on. A configured-but-broken registry or
// OIDC bearer source is a hard error, never a silent downgrade.
func BuildScopedTokenChain(ctx context.Context, deps ScopedTokenDeps) (ScopedTokenChain, error) {
	getenv := nonNilGetenv(deps.Getenv)
	logger := nonNilLogger(deps.Logger)

	identityResolver := scopedtokenPostgresIdentityResolver(deps.DB, logger, deps.Instruments)
	fileResolver, err := scopedtokenFileResolver(getenv)
	if err != nil {
		return ScopedTokenChain{}, fmt.Errorf("resolve scoped token registry: %w", err)
	}
	oidcResolver, err := coreOIDCBearerResolver(ctx, getenv, deps.DB, deps.Instruments, logger, deps.HTTPClient)
	if err != nil {
		return ScopedTokenChain{}, fmt.Errorf("construct oidc bearer resolver: %w", err)
	}
	return ScopedTokenChain{
		Resolver:              chainResolvers(identityResolver, oidcResolver, fileResolver),
		EnforcementConfigured: query.AuthEnforcementConfigured(deps.APIKey, fileResolver, oidcResolver),
	}, nil
}

// scopedtokenPostgresIdentityResolver builds the Postgres-backed scoped-token
// identity resolver for the auth chain with store-outage telemetry wired.
func scopedtokenPostgresIdentityResolver(
	rawDB *sql.DB,
	logger *slog.Logger,
	instruments *telemetry.Instruments,
) query.ScopedTokenResolver {
	if rawDB == nil {
		return nil
	}
	return scopedtoken.NewPostgresIdentityResolver(
		pgstatus.NewScopedAPITokenStore(db.ExecQueryer(pgstatus.SQLDB{DB: rawDB})),
	).WithTelemetry(logger, instruments)
}

// scopedtokenFileResolver builds the scoped-token file-registry resolver.
func scopedtokenFileResolver(getenv func(string) string) (query.ScopedTokenResolver, error) {
	return scopedtoken.ResolverFromEnv(getenv)
}

// chainResolvers merges identity, OIDC bearer, and file-registry resolvers
// into one chain (identity first, then bearer, then file). ChainResolvers
// drops nils and returns nil when no resolver is configured.
func chainResolvers(resolvers ...query.ScopedTokenResolver) query.ScopedTokenResolver {
	return scopedtoken.ChainResolvers(resolvers...)
}
