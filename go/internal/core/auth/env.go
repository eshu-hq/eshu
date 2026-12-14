// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"database/sql"
	"strings"

	"go.opentelemetry.io/otel"

	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Operator surface for login-provider activation and session tuning.
const (
	coreEnvAuthOIDCEnabled                 = "ESHU_AUTH_OIDC_ENABLED"
	coreEnvAuthOIDCConfigFile              = "ESHU_AUTH_OIDC_CONFIG_FILE"
	coreEnvAuthOIDCProviderID              = "ESHU_AUTH_OIDC_PROVIDER_ID"
	coreEnvAuthOIDCStateTTL                = "ESHU_AUTH_OIDC_STATE_TTL"
	coreEnvAuthOIDCSessionRefreshWindow    = "ESHU_AUTH_OIDC_SESSION_REFRESH_WINDOW"
	coreEnvAuthOIDCLoginRatePerSec         = "ESHU_AUTH_OIDC_LOGIN_RATE_PER_SEC"
	coreEnvAuthOIDCLoginRateBurst          = "ESHU_AUTH_OIDC_LOGIN_RATE_BURST"
	coreEnvAuthOIDCLoginProviderRatePerMin = "ESHU_AUTH_OIDC_LOGIN_PROVIDER_RATE_PER_MIN"
	coreEnvAuthOIDCLoginProviderBurst      = "ESHU_AUTH_OIDC_LOGIN_PROVIDER_BURST"
	coreEnvAuthGitHubEnabled               = "ESHU_AUTH_GITHUB_ENABLED"
	coreEnvAuthGitHubConfigFile            = "ESHU_AUTH_GITHUB_CONFIG_FILE"
	coreEnvAuthGitHubProviderID            = "ESHU_AUTH_GITHUB_PROVIDER_ID"
	coreEnvAuthGitHubStateTTL              = "ESHU_AUTH_GITHUB_STATE_TTL"
	coreEnvAuthGitHubSessionRefreshWindow  = "ESHU_AUTH_GITHUB_SESSION_REFRESH_WINDOW"
	coreEnvSAMLProvidersJSON               = "ESHU_SAML_PROVIDERS_JSON"
	coreEnvAuthSAMLEnabled                 = "ESHU_AUTH_SAML_ENABLED"
	coreEnvDefaultTenantID                 = "ESHU_DEFAULT_TENANT_ID"
)

// EnvOrEmpty reads one operator variable, trimmed. A nil getenv reads as
// empty.
func EnvOrEmpty(getenv func(string) string, key string) string {
	if getenv == nil {
		return ""
	}
	return strings.TrimSpace(getenv(key))
}

// InstrumentedDB wraps a writer handle with OTEL tracing when instruments
// are wired; otherwise it returns the plain handle. The tracer comes from
// the otel global, so the caller's global TracerProvider applies.
func InstrumentedDB(
	rawDB *sql.DB,
	instruments *telemetry.Instruments,
	storeName string,
) db.ExecQueryer {
	inner := db.ExecQueryer(pgstatus.SQLDB{DB: rawDB})
	if instruments == nil {
		return inner
	}
	return &pgstatus.InstrumentedDB{
		Inner:       inner,
		Tracer:      otel.Tracer(telemetry.DefaultSignalName),
		Instruments: instruments,
		StoreName:   storeName,
	}
}
