// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/runtimecontract/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type fakeReopenDB struct {
	fakeCredentialDB
	reopenRowsAffected int64
	reopenUpdates      int
}

func (f *fakeReopenDB) Begin(_ context.Context) (db.Transaction, error) {
	return &fakeReopenTx{parent: f}, nil
}

type fakeReopenTx struct {
	parent *fakeReopenDB
}

func (t *fakeReopenTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if strings.Contains(query, "setup_completed_at = NULL") {
		t.parent.reopenUpdates++
		return fakeReopenResult(t.parent.reopenRowsAffected), nil
	}
	return t.parent.ExecContext(ctx, query, args...)
}

func (t *fakeReopenTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.parent.QueryContext(ctx, query, args...)
}

func (t *fakeReopenTx) Commit() error   { return nil }
func (t *fakeReopenTx) Rollback() error { return nil }

type fakeReopenResult int64

func (r fakeReopenResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeReopenResult) RowsAffected() (int64, error) { return int64(r), nil }

func TestReopenSetupFailsClosedWithoutEnvOrConfirm(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		allowReopen bool
		confirm     bool
		wantSubstr  string
	}{
		{"env unset and no confirm", false, false, "ESHU_AUTH_SETUP_REOPEN=true"},
		{"env unset with confirm", false, true, "ESHU_AUTH_SETUP_REOPEN=true"},
		{"env true without confirm", true, false, "--confirm"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			database := &fakeReopenDB{reopenRowsAffected: 1}
			err := ReopenSetup(context.Background(), database, tc.allowReopen, tc.confirm)
			if err == nil {
				t.Fatal("ReopenSetup() error = nil, want fail-closed refusal")
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("ReopenSetup() error = %q, want substring %q", err.Error(), tc.wantSubstr)
			}
			if database.reopenUpdates != 0 {
				t.Fatalf("reopenUpdates = %d, want 0 when refused", database.reopenUpdates)
			}
			got := wantExactlyOneAuditEvent(t, &database.fakeCredentialDB, tc.name)
			if got.reason != setupAuditReasonReopenDenied {
				t.Fatalf("audit reason = %q, want %q", got.reason, setupAuditReasonReopenDenied)
			}
			if got.decision != string(governanceaudit.DecisionDenied) {
				t.Fatalf("audit decision = %q, want %q", got.decision, governanceaudit.DecisionDenied)
			}
		})
	}
}

func TestReopenSetupClearsSealAndAuditsSetupReopened(t *testing.T) {
	t.Parallel()

	database := &fakeReopenDB{reopenRowsAffected: 1}
	if err := ReopenSetup(context.Background(), database, true, true); err != nil {
		t.Fatalf("ReopenSetup() error = %v", err)
	}
	if database.reopenUpdates != 1 {
		t.Fatalf("reopenUpdates = %d, want 1", database.reopenUpdates)
	}
	got := wantExactlyOneAuditEvent(t, &database.fakeCredentialDB, "reopen success")
	if got.reason != "setup_reopened" {
		t.Fatalf("audit reason = %q, want setup_reopened", got.reason)
	}
	if got.decision != string(governanceaudit.DecisionAllowed) {
		t.Fatalf("audit decision = %q, want %q", got.decision, governanceaudit.DecisionAllowed)
	}
}

func TestReopenSetupSurfacesAuditAppendError(t *testing.T) {
	t.Parallel()

	auditBoom := errors.New("audit insert unavailable")

	t.Run("success path surfaces audit error", func(t *testing.T) {
		t.Parallel()
		database := &fakeReopenDB{
			fakeCredentialDB:   fakeCredentialDB{auditExecErr: auditBoom},
			reopenRowsAffected: 1,
		}
		err := ReopenSetup(context.Background(), database, true, true)
		if !errors.Is(err, auditBoom) {
			t.Fatalf("ReopenSetup() error = %v, want wrapped %v", err, auditBoom)
		}
	})

	t.Run("denied path surfaces both policy denial and audit error", func(t *testing.T) {
		t.Parallel()
		database := &fakeReopenDB{
			fakeCredentialDB:   fakeCredentialDB{auditExecErr: auditBoom},
			reopenRowsAffected: 1,
		}
		err := ReopenSetup(context.Background(), database, false, true)
		if !errors.Is(err, auditBoom) {
			t.Fatalf("ReopenSetup() error = %v, want wrapped %v", err, auditBoom)
		}
		if !strings.Contains(err.Error(), "ESHU_AUTH_SETUP_REOPEN=true") {
			t.Fatalf("ReopenSetup() error = %q, want policy refusal preserved", err.Error())
		}
	})
}

func TestReopenSetupFailsWhenNoBootstrapRowExists(t *testing.T) {
	t.Parallel()

	database := &fakeReopenDB{reopenRowsAffected: 0}
	err := ReopenSetup(context.Background(), database, true, true)
	if err == nil {
		t.Fatal("ReopenSetup() error = nil, want error when no bootstrap row exists")
	}
	if !strings.Contains(err.Error(), "no bootstrap credential row exists") {
		t.Fatalf("error = %q, want actionable missing-row guidance", err.Error())
	}
	got := wantExactlyOneAuditEvent(t, &database.fakeCredentialDB, "reopen missing row")
	if got.reason != setupAuditReasonReopenFailed {
		t.Fatalf("audit reason = %q, want %q", got.reason, setupAuditReasonReopenFailed)
	}
	if got.decision != string(governanceaudit.DecisionDenied) {
		t.Fatalf("audit decision = %q, want %q", got.decision, governanceaudit.DecisionDenied)
	}
}

func TestResetInitialCredentialRejectsOldUsernameAfterRenameAndAcceptsNew(t *testing.T) {
	t.Parallel()

	keyring := newCredentialInvariantKeyring(t, "key-a")

	t.Run("old pre-rename username fails closed", func(t *testing.T) {
		t.Parallel()
		database := &fakeCredentialDB{
			subjectIDHash: identityHash("alice"),
			usernameHash:  identityHash("alice"),
			ownerUserID:   "user-alice",
		}
		_, err := ResetInitialCredential(context.Background(), database, keyring, "admin")
		if err == nil {
			t.Fatal("ResetInitialCredential(old username) error = nil, want mismatch refusal")
		}
		if !strings.Contains(err.Error(), "does not match") {
			t.Fatalf("error = %q, want username mismatch guidance", err.Error())
		}
		got := wantExactlyOneAuditEvent(t, database, "reset username mismatch")
		if got.reason != bootstrapCredentialAuditReasonResetFailed {
			t.Fatalf("audit reason = %q, want %q", got.reason, bootstrapCredentialAuditReasonResetFailed)
		}
	})

	t.Run("current renamed username succeeds", func(t *testing.T) {
		t.Parallel()
		database := &fakeCredentialDB{
			subjectIDHash: identityHash("alice"),
			usernameHash:  identityHash("alice"),
			ownerUserID:   "user-alice",
		}
		payload, err := ResetInitialCredential(context.Background(), database, keyring, "alice")
		if err != nil {
			t.Fatalf("ResetInitialCredential(renamed username) error = %v", err)
		}
		if payload.Username != "alice" || payload.Password == "" || payload.RecoveryCode == "" {
			t.Fatalf("payload = %+v, want alice with generated secrets", payload)
		}
		got := wantExactlyOneAuditEvent(t, database, "reset renamed username")
		if got.reason != bootstrapCredentialAuditReasonReset {
			t.Fatalf("audit reason = %q, want %q", got.reason, bootstrapCredentialAuditReasonReset)
		}
	})
}
