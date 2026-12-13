// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"

	"github.com/eshu-hq/eshu/go/internal/query"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	auditstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/governance/audit"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Deps carries everything BuildWiring needs. Every field is optional: a nil
// DB yields fail-closed handlers, a nil Getenv reads as an empty
// environment, a nil Logger falls back to the process default, a nil
// ProbeHTTPClient disables provider-config test-connection/enable (503),
// and a nil LoginHTTPClient disables OIDC and GitHub login (503).
type Deps struct {
	// Getenv reads operator configuration. The provider-config DEK keyring
	// is resolved from it inside BuildWiring, so no secretcrypto type
	// appears in any signature.
	Getenv func(string) string
	// DB is the Postgres handle behind every auth store. Nil mounts
	// fail-closed (503) handlers.
	DB *sql.DB
	// Instruments carries the OTEL instruments; nil turns emission off.
	Instruments *telemetry.Instruments
	// CookieSecure selects the Secure attribute mode for session cookies.
	CookieSecure query.CookieSecureMode
	// BootstrapMode is the setup wizard posture from LoadBootstrapMode.
	BootstrapMode string
	// GovernanceAudit backs the audit appenders and admin audit reads.
	GovernanceAudit query.GovernanceAuditSummaryReader
	// Logger receives operator-visible wiring logs.
	Logger *slog.Logger
	// ProbeHTTPClient is used ONLY for provider connection-test probes:
	// OIDC discovery/JWKS document fetch, SAML metadata_url fetch, and the
	// GitHub API-root GET. Login connectors do not use it. The host client
	// owns timeout, redirect policy, TLS (it must enforce TLS >= 1.2), and
	// dial/SSRF policy — core adds none of those and uses the client
	// exactly as given. Nil disables test-connection/enable, which then
	// fail closed with the existing audited 503; core never falls back to
	// http.DefaultClient.
	ProbeHTTPClient *http.Client
	// LoginHTTPClient is used ONLY for OIDC and GitHub login egress:
	// OIDC discovery, JWKS fetches during ID-token verification, and the
	// token exchange, plus the GitHub token exchange and its user,
	// emails, org-membership, and teams calls. Connection-test probes do
	// not use it. The host client owns timeout, redirect policy, TLS (it
	// must enforce TLS >= 1.2), and dial/SSRF policy — core adds none of
	// those and uses the client exactly as given. Nil disables OIDC and
	// GitHub login, which then fail closed (503) while every other route
	// keeps working; core never falls back to http.DefaultClient.
	LoginHTTPClient *http.Client
}

// nonNilGetenv returns getenv, or a reader of an empty environment when nil.
func nonNilGetenv(getenv func(string) string) func(string) string {
	if getenv == nil {
		return func(string) string { return "" }
	}
	return getenv
}

// nonNilLogger returns logger, or the process default when nil.
func nonNilLogger(logger *slog.Logger) *slog.Logger {
	if logger == nil {
		return slog.Default()
	}
	return logger
}

// unwrapNilAdmissionPort returns nil when port holds a nil dynamic value of
// any nilable kind, so a typed-nil admission implementation fails closed to
// 503 instead of hiding from the handler's nil check.
func unwrapNilAdmissionPort[T any](port T) T {
	v := reflect.ValueOf(port)
	if !v.IsValid() {
		return port
	}
	k := v.Kind()
	if (k == reflect.Chan ||
		k == reflect.Func ||
		k == reflect.Interface ||
		k == reflect.Map ||
		k == reflect.Pointer ||
		k == reflect.Slice ||
		k == reflect.UnsafePointer) && v.IsNil() {
		var zero T
		return zero
	}
	return port
}

// coreRecoveryAuditAppender adapts the governance audit reader into the
// append surface admin handlers need.
func coreRecoveryAuditAppender(
	reader query.GovernanceAuditSummaryReader,
) query.GovernanceAuditAppender {
	return query.CoreGovernanceAuditAppender(reader)
}

// newCoreGovernanceAuditReader builds the Postgres governance-audit reader
// over the shared read store.
func newCoreGovernanceAuditReader(
	reader db.Queryer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) auditstore.GovernanceAuditReader {
	if instruments != nil {
		reader = &pgstatus.InstrumentedQueryer{
			Inner:       reader,
			Instruments: instruments,
			StoreName:   "governance_audit",
		}
	}
	return auditstore.NewGovernanceAuditReader(reader).WithLogger(logger)
}

// newCoreReadQueryer returns the read store as a queryer, or nil when the
// database is unwired.
func newCoreReadQueryer(rawDB *sql.DB) db.Queryer {
	if rawDB == nil {
		return nil
	}
	return pgstatus.NewSQLReadStore(rawDB)
}

// BuildWiring builds the auth-family handlers: local identity, sessions,
// setup, sign-in policy, OIDC/SAML/GitHub login, the provider list, and
// provider-config admin. Secret-sealed material never crosses package
// query or this package's signatures: the provider-config keyring is
// resolved here from Deps.Getenv and handed straight to the adapters that
// seal and open secrets. A nil database yields fail-closed handlers, never
// a panic. An unset DEK builds a nil keyring (every mode starts; secret
// writes fail closed at request time) while a malformed DEK fails with
// "configure provider secret keyring" in every mode.
func BuildWiring(deps Deps) (*query.CoreAuthWiring, error) {
	getenv := nonNilGetenv(deps.Getenv)
	logger := nonNilLogger(deps.Logger)
	rawDB := deps.DB
	instruments := deps.Instruments
	cookieSecureMode := deps.CookieSecure
	bootstrapMode := deps.BootstrapMode
	governanceAudit := deps.GovernanceAudit

	keyring, err := resolveProviderKeyring(getenv, logger)
	if err != nil {
		return nil, err
	}

	audit := query.CoreGovernanceAuditAppender(governanceAudit)
	localIdentity := &query.LocalIdentityHandler{
		Audit:        audit,
		CookieSecure: cookieSecureMode,
	}
	if store := newCorePostgresLocalIdentityAdapter(rawDB, instruments); store != nil {
		localIdentity.Store = store
	}
	localIdentity.Sessions = newCoreBrowserSessionStore(rawDB, instruments)
	browserSessions := newCoreBrowserSessionHandler(rawDB, instruments, cookieSecureMode)

	adminIdentityReads := &query.AdminIdentityReadHandler{}
	if store := newCoreAdminIdentityReadAdapter(rawDB, instruments); store != nil {
		adminIdentityReads.Store = store
	}
	if reader := newCoreAdminGovernanceAuditReaderWithReadStore(
		newCoreReadQueryer(rawDB), instruments, governanceAudit, logger,
	); reader != nil {
		adminIdentityReads.Audit = reader
	}
	adminIdentityMutations := newCoreAdminIdentityMutationHandler(
		unwrapNilAdmissionPort(newCorePostgresAdminIdentityMutationAdapter(rawDB, instruments)),
		governanceAudit,
	)

	signInPolicyReads := newCoreSignInPolicyReadHandler(rawDB, instruments)
	var signInPolicyAdmission query.SignInPolicyAdmission
	if adapter := newCorePostgresSignInPolicyAdapter(rawDB, instruments); adapter != nil {
		signInPolicyAdmission = adapter
	}
	signInPolicyMutations := newCoreSignInPolicyMutationHandler(signInPolicyAdmission, instruments, governanceAudit)
	localIdentity.SignInPolicy = signInPolicyReads.Store
	localIdentity.Instruments = instruments
	if adapter, ok := localIdentity.Store.(*corePostgresLocalIdentityAdapter); ok && adapter != nil {
		adapter.setCoreTOTPSecretKeyring(keyring)
	}

	setupTokenVerifier, err := LoadSetupTokenVerifier(getenv)
	if err != nil {
		return nil, fmt.Errorf("configure setup token: %w", err)
	}
	setup := newCoreSetupHandler(
		unwrapNilAdmissionPort(newCorePostgresSetupAdapter(rawDB, keyring, instruments)),
		rawDB, instruments, governanceAudit, cookieSecureMode, bootstrapMode, setupTokenVerifier,
	)

	oidcLoginHandler, err := newCoreOIDCLoginHandler(getenv, rawDB, instruments, keyring, logger, deps.LoginHTTPClient)
	if err != nil {
		return nil, fmt.Errorf("configure oidc login: %w", err)
	}
	if oidcLoginHandler == nil {
		oidcLoginHandler = &query.OIDCLoginHandler{}
	} else {
		oidcLoginHandler.Audit = audit
	}

	sessionAdapter := newCorePostgresBrowserSessionAdapter(rawDB, instruments)
	var samlSessions query.BrowserSessionStore
	if sessionAdapter != nil {
		samlSessions = sessionAdapter
	}
	samlHandler, err := newCoreSAMLHandler(
		rawDB, instruments, getenv, samlSessions, cookieSecureMode, keyring, logger,
	)
	if err != nil {
		return nil, fmt.Errorf("configure saml sso: %w", err)
	}
	if samlHandler == nil {
		samlHandler = &query.SAMLHandler{}
	} else {
		if sessionAdapter != nil {
			samlHandler.SignInPolicy = sessionAdapter
		}
		samlHandler.Audit = audit
	}

	githubLoginHandler, err := newCoreGitHubLoginHandler(getenv, rawDB, instruments, keyring, logger, deps.LoginHTTPClient)
	if err != nil {
		return nil, fmt.Errorf("configure github login: %w", err)
	}
	if githubLoginHandler == nil {
		githubLoginHandler = &query.GitHubLoginHandler{}
	} else {
		githubLoginHandler.Audit = audit
	}

	authProviders := &query.AuthProviderListHandler{
		Store:           newCoreAuthProviderListStore(rawDB, samlHandler, oidcLoginHandler, githubLoginHandler),
		DefaultTenantID: query.ResolveDefaultTenantID(EnvOrEmpty(getenv, coreEnvDefaultTenantID)),
	}
	if sessionAdapter != nil {
		authProviders.Policy = sessionAdapter
	}

	return &query.CoreAuthWiring{
		LocalIdentity:            localIdentity,
		BrowserSessions:          browserSessions,
		SessionList:              newCoreBrowserSessionListHandler(rawDB, instruments),
		AdminIdentityReads:       adminIdentityReads,
		AdminIdentityMutations:   adminIdentityMutations,
		Profile:                  newCoreProfileHandler(rawDB, instruments),
		SignInPolicyReads:        signInPolicyReads,
		SignInPolicyMutations:    signInPolicyMutations,
		Setup:                    setup,
		OIDCLogin:                oidcLoginHandler,
		SAML:                     samlHandler,
		GitHubLogin:              githubLoginHandler,
		AuthProviders:            authProviders,
		AdminProviderConfigReads: newCoreAdminProviderConfigReadHandler(rawDB, oidcLoginHandler, samlHandler, logger),
		AdminProviderConfigMutations: newCoreAdminProviderConfigMutationHandler(
			rawDB, governanceAudit, keyring,
			newCoreProviderConfigConnectionTester(rawDB, keyring, deps.ProbeHTTPClient),
			oidcLoginHandler, samlHandler, logger,
		),
	}, nil
}
