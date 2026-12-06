// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
	"time"
)

// TestBrowserSessionStoreListSessionsBySubjectQueryIncludesRequiredClauses
// verifies that the SQL for listing a caller's own sessions by subject hash
// selects only the metadata columns that are safe to expose (no session_hash,
// no csrf_token_hash, no external auth secrets), filters by subject_id_hash,
// and orders deterministically.
func TestBrowserSessionStoreListSessionsBySubjectQueryIncludesRequiredClauses(t *testing.T) {
	t.Parallel()

	q := listBrowserSessionsBySubjectQuery

	for _, want := range []string{
		"subject_id_hash",
		"tenant_id",
		"workspace_id",
		"issued_at",
		"last_seen_at",
		"idle_expires_at",
		"absolute_expires_at",
		"revoked_at",
	} {
		if !strings.Contains(q, want) {
			t.Errorf("listBrowserSessionsBySubjectQuery missing %q", want)
		}
	}

	// Security: session_hash is permitted ONLY as a boolean comparison parameter
	// in the form "(session_hash = $N) AS current" — it must never appear as a
	// bare SELECT column that would return the raw hash to the caller.
	// csrf_token_hash, external_subject_id_hash, and token_hash must not appear at all.
	for _, forbidden := range []string{
		"csrf_token_hash",
		"external_subject_id_hash",
		"token_hash",
	} {
		if strings.Contains(q, forbidden) {
			t.Errorf("listBrowserSessionsBySubjectQuery must not expose %q", forbidden)
		}
	}
	// session_hash may appear only inside a boolean comparison expression, never
	// as a standalone SELECT column. Verify the comparison form is present and
	// that no SELECT line contains session_hash as a bare column.
	if !strings.Contains(q, "(session_hash =") {
		t.Error("listBrowserSessionsBySubjectQuery must use (session_hash = $N) AS current for current-session flag")
	}
	// Scope the bare-column scan to the SELECT projection (SELECT ... FROM). The
	// security property is that session_hash must never be RETURNED to the caller,
	// i.e. never a bare projected column. It legitimately appears in the ORDER BY
	// tiebreaker for deterministic pagination, which does not expose its value.
	inSelectProjection := false
	for _, line := range strings.Split(q, "\n") {
		trimmed := strings.TrimSpace(line)
		switch upper := strings.ToUpper(trimmed); {
		case strings.HasPrefix(upper, "SELECT"):
			inSelectProjection = true
		case strings.HasPrefix(upper, "FROM"):
			inSelectProjection = false
		}
		if !inSelectProjection {
			continue
		}
		// A bare column reference looks like "session_hash" or "    session_hash,"
		// without the surrounding parenthesis of a comparison expression.
		if strings.Contains(trimmed, "session_hash") && !strings.Contains(trimmed, "(session_hash") {
			t.Errorf("listBrowserSessionsBySubjectQuery exposes session_hash as a bare column in the SELECT projection on line: %q", trimmed)
		}
	}

	if !strings.Contains(q, "$1") {
		t.Error("listBrowserSessionsBySubjectQuery must accept subject_id_hash parameter ($1)")
	}
	// $2 is the session hash used for the current-session boolean comparison.
	// There is no asOf upper bound on issued_at — "list my own rows" must not
	// hide a just-issued session under clock skew.
	if !strings.Contains(q, "$2") {
		t.Error("listBrowserSessionsBySubjectQuery must accept sessionHash parameter ($2) for current-session comparison")
	}
	if !strings.Contains(q, "$3") {
		t.Error("listBrowserSessionsBySubjectQuery must accept limit parameter ($3)")
	}
	if !strings.Contains(q, "$4") {
		t.Error("listBrowserSessionsBySubjectQuery must accept offset parameter ($4)")
	}
}

// TestBrowserSessionStoreListSessionsBySubjectNilDatabase verifies that calling
// ListSessionsBySubject with a nil database returns an error rather than panicking.
func TestBrowserSessionStoreListSessionsBySubjectNilDatabase(t *testing.T) {
	t.Parallel()

	store := &BrowserSessionStore{database: nil}
	_, err := store.ListSessionsBySubject(nil, "subject-hash", time.Now(), "", 20, 0) //nolint:staticcheck // intentionally passes nil context to test pre-query validation
	if err == nil {
		t.Fatal("expected error for nil database, got nil")
	}
}

// TestBrowserSessionStoreListSessionsBySubjectRejectsBlankInputs verifies that
// blank subject hash or zero asOf are rejected without hitting the database.
func TestBrowserSessionStoreListSessionsBySubjectRejectsBlankInputs(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{}
	store := &BrowserSessionStore{database: db}
	now := time.Date(2026, 6, 24, 0, 0, 0, 0, time.UTC)

	if _, err := store.ListSessionsBySubject(nil, "", now, "", 20, 0); err == nil { //nolint:staticcheck // intentionally passes nil context to test pre-query validation
		t.Fatal("expected error for blank subject hash")
	}
	if _, err := store.ListSessionsBySubject(nil, "subject-hash", time.Time{}, "", 20, 0); err == nil { //nolint:staticcheck // intentionally passes nil context to test pre-query validation
		t.Fatal("expected error for zero asOf")
	}
}
