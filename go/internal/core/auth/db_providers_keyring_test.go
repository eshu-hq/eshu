// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"bytes"
	"database/sql"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/secretcrypto"
)

// dbProvidersLoginEnv carries the OIDC/GitHub/SAML login enablement shared by
// the nil- and valid-keyring wiring tests: every DB-backed login path is
// wired, so a nil keyring must disable each DB resolver with a warning while
// a valid keyring must wire them silently.
func dbProvidersLoginEnv(t *testing.T, getenv func(string) string) func(string) string {
	t.Helper()
	const metadataEnv = "TEST_SAML_METADATA_XML"
	return func(key string) string {
		switch key {
		case coreEnvAuthOIDCEnabled, coreEnvAuthGitHubEnabled:
			return "true"
		case coreEnvSAMLProvidersJSON:
			return `[{"provider_config_id":"saml-1","service_provider_entity_id":"sp-entity","service_provider_acs_url":"https://sp.example/acs","identity_provider_metadata_xml_env":"` + metadataEnv + `"}]`
		case metadataEnv:
			return "<xml/>"
		default:
			return getenv(key)
		}
	}
}

func openAuthFailDB(t *testing.T) *sql.DB {
	t.Helper()
	database, err := sql.Open("authfail", "")
	if err != nil {
		t.Fatalf("open fixture db: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

// TestBuildWiringNilKeyringDisablesDBProvidersWithWarning proves the P2
// fail-closed: with every login path wired but no DEK, BuildWiring still
// succeeds, every DB-backed provider resolver is disabled (nil), and the log
// carries exactly one keyring_unconfigured warning per family so the silent
// 400/empty-handler fallthrough is diagnosable. Env-file providers are
// unaffected: the OIDC/GitHub services and the SAML handler are still built.
func TestBuildWiringNilKeyringDisablesDBProvidersWithWarning(t *testing.T) {
	t.Parallel()
	database := openAuthFailDB(t)
	getenv := dbProvidersLoginEnv(t, func(string) string { return "" })

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	wiring, err := BuildWiring(Deps{
		Getenv:          getenv,
		DB:              database,
		Logger:          logger,
		LoginHTTPClient: &http.Client{Timeout: time.Second},
	})
	if err != nil {
		t.Fatalf("BuildWiring(nil keyring) err = %v, want build", err)
	}
	if newCoreOIDCDBProviderResolver(database, nil) != nil {
		t.Fatal("newCoreOIDCDBProviderResolver(nil keyring) != nil, want disabled resolver")
	}
	if newCoreGitHubDBProviderResolver(database, nil) != nil {
		t.Fatal("newCoreGitHubDBProviderResolver(nil keyring) != nil, want disabled resolver")
	}
	if newCoreSAMLDBProviderResolver(database, nil) != nil {
		t.Fatal("newCoreSAMLDBProviderResolver(nil keyring) != nil, want disabled resolver")
	}
	if wiring.OIDCLogin == nil || wiring.OIDCLogin.Service == nil {
		t.Fatal("OIDCLogin.Service = nil without DEK, want live service (env-file providers unaffected)")
	}
	if wiring.GitHubLogin == nil || wiring.GitHubLogin.Service == nil {
		t.Fatal("GitHubLogin.Service = nil without DEK, want live service (env-file providers unaffected)")
	}
	if wiring.SAML == nil || wiring.SAML.Store == nil {
		t.Fatal("SAML.Store = nil without DEK, want live handler (env-file providers unaffected)")
	}
	logged := logBuf.String()
	for _, eventKey := range []string{
		"auth.oidc.db_providers.keyring_unconfigured",
		"auth.github.db_providers.keyring_unconfigured",
		"auth.saml.db_providers.keyring_unconfigured",
	} {
		if got := strings.Count(logged, eventKey); got != 1 {
			t.Fatalf("wiring log = %q, want exactly one %s warning, got %d", logBuf.String(), eventKey, got)
		}
	}
}

// TestBuildWiringValidKeyringOmitsDBProvidersWarning proves the converse: a
// configured DEK wires every DB-backed provider resolver with no
// keyring_unconfigured warning.
func TestBuildWiringValidKeyringOmitsDBProvidersWarning(t *testing.T) {
	t.Parallel()
	database := openAuthFailDB(t)
	getenv := dbProvidersLoginEnv(t, validDEKEnv)
	keyring, err := secretcrypto.KeyringFromEnv(validDEKEnv)
	if err != nil {
		t.Fatalf("KeyringFromEnv(valid DEK) err = %v, want keyring", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	if _, err := BuildWiring(Deps{
		Getenv:          getenv,
		DB:              database,
		Logger:          logger,
		LoginHTTPClient: &http.Client{Timeout: time.Second},
	}); err != nil {
		t.Fatalf("BuildWiring(valid keyring) err = %v, want build", err)
	}
	if newCoreOIDCDBProviderResolver(database, keyring) == nil {
		t.Fatal("newCoreOIDCDBProviderResolver(valid keyring) = nil, want enabled resolver")
	}
	if newCoreGitHubDBProviderResolver(database, keyring) == nil {
		t.Fatal("newCoreGitHubDBProviderResolver(valid keyring) = nil, want enabled resolver")
	}
	if newCoreSAMLDBProviderResolver(database, keyring) == nil {
		t.Fatal("newCoreSAMLDBProviderResolver(valid keyring) = nil, want enabled resolver")
	}
	logged := logBuf.String()
	for _, eventKey := range []string{
		"auth.oidc.db_providers.keyring_unconfigured",
		"auth.github.db_providers.keyring_unconfigured",
		"auth.saml.db_providers.keyring_unconfigured",
	} {
		if got := strings.Count(logged, eventKey); got != 0 {
			t.Fatalf("wiring log = %q, want no %s warning, got %d", logBuf.String(), eventKey, got)
		}
	}
}
