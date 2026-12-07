// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// touchCountingDB is a non-nil ExecQueryer that records every call. A
// nil-keyring adapter must fail before touching it, so any recorded call is
// a fail-closed violation.
type touchCountingDB struct {
	queries []string
	execs   []string
}

func (f *touchCountingDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	f.queries = append(f.queries, query)
	return nil, errors.New("touchCountingDB: unexpected query")
}

func (f *touchCountingDB) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	f.execs = append(f.execs, query)
	return nil, errors.New("touchCountingDB: unexpected exec")
}

// TestNilKeyringProviderConfigWriteFailsClosed proves a provider-config
// secret write with no DEK fails closed without panicking and without
// touching the database. The seal-first ordering it pins lives in the
// store (sealProviderSecret returns ErrProviderSecretKeyringUnavailable
// before any transaction; see
// TestCreateProviderConfig_FailsClosedWithoutKeyring-adjacent pins in
// go/internal/storage/postgres/identity_provider_config_writes_test.go);
// this test pins that the core/auth adapter surfaces it as the query-layer
// keyring-unavailable error.
func TestNilKeyringProviderConfigWriteFailsClosed(t *testing.T) {
	t.Parallel()
	touched := &touchCountingDB{}
	store := pgstatus.NewIdentitySubjectStore(touched)
	// No SetProviderSecretKeyring call: the DEK is unconfigured.
	adapter := &coreProviderConfigMutationAdapter{store: store, now: time.Now}
	_, err := adapter.CreateProviderConfig(context.Background(), query.AdminProviderConfigCreateRequest{
		ProviderConfigID: "pc-1",
		TenantID:         "tenant-1",
		ProviderKind:     "external_oidc",
		ProviderKeyHash:  "keyhash",
		RevisionID:       "rev-1",
		PlaintextSecret:  "super-secret",
		Now:              time.Now(),
	})
	if !errors.Is(err, query.ErrAdminProviderConfigKeyringUnavailable) {
		t.Fatalf("CreateProviderConfig without DEK err = %v, want ErrAdminProviderConfigKeyringUnavailable", err)
	}
	if len(touched.queries)+len(touched.execs) != 0 {
		t.Fatalf("database touched without DEK: queries=%v execs=%v", touched.queries, touched.execs)
	}
}

// TestNilKeyringTOTPEnrollmentFailsClosed proves TOTP enrollment with no DEK
// fails closed without panicking and without touching the database. The
// store pin is
// TestBeginLocalIdentityTOTPEnrollment_FailsClosedWithoutKeyring in
// go/internal/storage/postgres/identity_local_totp_test.go; this test pins
// the core/auth adapter carries that failure, not a panic or a write.
func TestNilKeyringTOTPEnrollmentFailsClosed(t *testing.T) {
	t.Parallel()
	touched := &touchCountingDB{}
	// No SetTOTPSecretKeyring call: the DEK is unconfigured.
	adapter := &corePostgresLocalIdentityAdapter{store: pgstatus.NewIdentitySubjectStore(touched)}
	err := adapter.BeginLocalIdentityTOTPEnrollment(context.Background(), query.LocalIdentityTOTPEnrollmentBegin{
		UserID:          "user-1",
		FactorID:        "factor-1",
		SecretPlaintext: []byte("12345678901234567890"),
		CreatedAt:       time.Now(),
	})
	if !errors.Is(err, pgstatus.ErrLocalIdentityTOTPKeyringUnavailable) {
		t.Fatalf("BeginLocalIdentityTOTPEnrollment without DEK err = %v, want ErrLocalIdentityTOTPKeyringUnavailable", err)
	}
	if len(touched.queries)+len(touched.execs) != 0 {
		t.Fatalf("database touched without DEK: queries=%v execs=%v", touched.queries, touched.execs)
	}
}

// TestNilKeyringSetupVerifyFailsClosed proves the setup wizard's bootstrap
// credential check with no DEK fails closed (ok=false with an error, never
// ok=true) without panicking and without touching the database. The
// connection-tester half of the setup surface keeps its existing pins:
// TestNewCoreProviderConfigConnectionTesterNilProbe (nil probe builds a nil
// tester) in probe_client_test.go and the caller's nil-keyring error at
// adapters_provider_mutations.go.
func TestNilKeyringSetupVerifyFailsClosed(t *testing.T) {
	t.Parallel()
	// A nil database is fine here: the keyring check runs before any store
	// read, so VerifyBootstrapCredential never reaches the store.
	adapter := newCorePostgresSetupAdapter(nil, nil, nil)
	ok, err := adapter.VerifyBootstrapCredential(context.Background(), "admin", "password")
	if err == nil || !strings.Contains(err.Error(), "decryption key is not configured") {
		t.Fatalf("VerifyBootstrapCredential without DEK = (%v, %v), want (false, decryption-key-not-configured)", ok, err)
	}
	if ok {
		t.Fatal("VerifyBootstrapCredential without DEK = true, want false")
	}
}
