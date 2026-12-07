// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// totpWarnCapture is a slog.Handler that records every handled record so
// keyring-unavailable warning tests can assert exactly what was emitted
// without depending on process-wide log output.
type totpWarnCapture struct {
	mu      sync.Mutex
	records []totpWarnRecord
}

// totpWarnRecord is one captured log record: its level, message, and every
// string attribute value (user identifiers and secret material must never
// appear in any of them).
type totpWarnRecord struct {
	level slog.Level
	msg   string
	attrs []string
}

func (h *totpWarnCapture) Enabled(context.Context, slog.Level) bool { return true }

func (h *totpWarnCapture) Handle(_ context.Context, r slog.Record) error {
	rec := totpWarnRecord{level: r.Level, msg: r.Message}
	r.Attrs(func(a slog.Attr) bool {
		rec.attrs = append(rec.attrs, a.Value.String())
		return true
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, rec)
	return nil
}

func (h *totpWarnCapture) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h *totpWarnCapture) WithGroup(string) slog.Handler { return h }

// withCapturedSlog installs a capturing default logger for the test via the
// sanctioned logging.CaptureSlogDefault helper (which restores the previous
// sink afterwards). Tests using it must not call t.Parallel: the default
// logger is process-wide.
func withCapturedSlog(t *testing.T) *totpWarnCapture {
	t.Helper()
	h := &totpWarnCapture{}
	logging.CaptureSlogDefault(t, func(io.Writer) slog.Handler { return h })
	return h
}

// keyringWarnCount counts captured records carrying the keyring-unavailable
// signal. It matches on the message substring rather than the record total
// so unrelated records from parallel package tests cannot flake the count.
func keyringWarnCount(h *totpWarnCapture) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, rec := range h.records {
		if rec.level == slog.LevelWarn && strings.Contains(rec.msg, "totp secret keyring not configured") {
			n++
		}
	}
	return n
}

// assertNoTOTPLogLeak fails when any captured record names the user or
// carries sealed envelope material.
func assertNoTOTPLogLeak(t *testing.T, h *totpWarnCapture, userID string, sealed []string) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, rec := range h.records {
		if strings.Contains(rec.msg, userID) {
			t.Fatalf("log message carries user identifier %q: %q", userID, rec.msg)
		}
		for _, v := range rec.attrs {
			if strings.Contains(v, userID) {
				t.Fatalf("log attribute carries user identifier %q: %q", userID, v)
			}
			for _, s := range sealed {
				if s != "" && strings.Contains(v, s) {
					t.Fatalf("log attribute carries sealed envelope material: %q", v)
				}
			}
		}
	}
}

// TestVerifyLocalIdentityTOTPCode_NilKeyringWarnsOnce is the regression for
// the PR #12273 P2 finding: with the DEK unset, TOTP login verification used
// to collapse to a bare wrong-code (false,"",nil) with no operator signal,
// so repeated logins marched toward the 15-minute lockout invisibly. The
// fail-closed result is unchanged, but the attempt must emit exactly one
// warning no matter how many factors were skipped.
func TestVerifyLocalIdentityTOTPCode_NilKeyringWarnsOnce(t *testing.T) {
	h := withCapturedSlog(t)

	sealed := []string{"stale-envelope-a", "stale-envelope-b"}
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{"factor_totp_1", sealed[0]}, {"factor_totp_2", sealed[1]}}},
	}}
	store := NewIdentitySubjectStore(db)
	// No SetTOTPSecretKeyring call: the DEK is unset.

	ok, factorID, err := store.verifyLocalIdentityTOTPCode(context.Background(), db, "user_owner", "123456", time.Now())
	if err != nil {
		t.Fatalf("verifyLocalIdentityTOTPCode() error = %v, want nil (fail closed as wrong code)", err)
	}
	if ok || factorID != "" {
		t.Fatalf("verifyLocalIdentityTOTPCode() = (%v, %q), want (false, \"\")", ok, factorID)
	}
	if got := keyringWarnCount(h); got != 1 {
		t.Fatalf("keyring-unavailable warnings = %d, want exactly 1", got)
	}
	assertNoTOTPLogLeak(t, h, "user_owner", sealed)
}

// TestVerifyLocalIdentityTOTPCode_ValidKeyringWrongCodeEmitsNoWarn proves the
// warning fires only for the unconfigured-keyring path: a genuine wrong code
// against a working keyring stays silent.
func TestVerifyLocalIdentityTOTPCode_ValidKeyringWrongCodeEmitsNoWarn(t *testing.T) {
	h := withCapturedSlog(t)

	keyring := testTOTPKeyring(t)
	secret := []byte("12345678901234567890")
	sealed, err := keyring.Seal(secret, []byte(totpSecretAAD("user_owner", "factor_totp_1")))
	if err != nil {
		t.Fatalf("Seal() error = %v", err)
	}
	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{{"factor_totp_1", sealed}}},
	}}
	store := NewIdentitySubjectStore(db)
	store.SetTOTPSecretKeyring(keyring)

	ok, factorID, err := store.verifyLocalIdentityTOTPCode(context.Background(), db, "user_owner", "000000", time.Now())
	if err != nil {
		t.Fatalf("verifyLocalIdentityTOTPCode() error = %v", err)
	}
	if ok || factorID != "" {
		t.Fatalf("verifyLocalIdentityTOTPCode() = (%v, %q), want (false, \"\")", ok, factorID)
	}
	if got := keyringWarnCount(h); got != 0 {
		t.Fatalf("keyring-unavailable warnings on the wrong-code path = %d, want 0", got)
	}
}

// TestAuthenticateLocalIdentity_NilKeyringTOTPLoginWarnsAndFailsClosed drives
// the full MFA-required admin login from the finding: correct password plus a
// TOTP code with no DEK configured. The login must still fail closed as a
// wrong code (failed attempt recorded, lockout accounting untouched) while
// emitting the operator warning.
func TestAuthenticateLocalIdentity_NilKeyringTOTPLoginWarnsAndFailsClosed(t *testing.T) {
	h := withCapturedSlog(t)

	db := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{adminAuthCredentialRowWithMFA(t, "correct-password")}},
		{rows: [][]any{{"factor_totp_1", "stale-envelope"}}},
	}}
	store := NewIdentitySubjectStore(db)
	// No SetTOTPSecretKeyring call: the DEK is unset.

	result, err := store.AuthenticateLocalIdentity(context.Background(), LocalIdentityAuthenticationAttempt{
		SubjectIDHash: "sha256:owner-subject",
		Password:      "correct-password",
		MFATOTPCode:   "123456",
		Now:           time.Now(),
	})
	if err != nil {
		t.Fatalf("AuthenticateLocalIdentity() error = %v, want nil (fail closed as wrong code)", err)
	}
	if result.Status != LocalIdentityAuthInvalid || result.Authenticated {
		t.Fatalf("auth result = %#v, want invalid (failed attempt recorded)", result)
	}
	if !fakeExecsContainQuery(db.execs, "INSERT INTO identity_local_auth_attempts") {
		t.Fatalf("auth execs missing failed-attempt upsert: %#v", db.execs)
	}
	if got := keyringWarnCount(h); got != 1 {
		t.Fatalf("keyring-unavailable warnings = %d, want exactly 1", got)
	}
	assertNoTOTPLogLeak(t, h, "user_owner", []string{"stale-envelope"})
}
