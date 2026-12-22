// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"
)

// TestBrowserSessionSwitchWorkspaceTenantAndGrantConfinementLive is the
// real-Postgres proof for issue #10203 finding M2: SwitchSessionWorkspace
// must refuse a session-hash replay into another tenant and a switch into a
// same-tenant workspace that holds no live tenant_scope_grants row for the
// session's subject class, and must still switch once that grant exists.
//
// Run with: ESHU_POSTGRES_DSN=postgresql:///postgres?host=/var/run/postgresql
//
//	go test ./internal/storage/postgres -run 'TestBrowserSessionSwitchWorkspaceTenantAndGrantConfinementLive' -count=1
//
// switchWorkspaceLiveProofDSN prefers ESHU_POSTGRES_DSN and falls back to
// the postgres-scheduled disposable_storage group's admin DSN, matching the
// other disposable_storage identity proofs in this package.
func switchWorkspaceLiveProofDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN")); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv("ESHU_TEST_SUPPLY_CHAIN_RUNTIME_INDEX_POSTGRES_DSN"))
}

func TestBrowserSessionSwitchWorkspaceTenantAndGrantConfinementLive(t *testing.T) {
	dsn := switchWorkspaceLiveProofDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the real-Postgres switch confinement proof")
	}

	ctx := context.Background()
	db := openStaticGrantPolicyHashLiveSchema(t, ctx, dsn)
	db.SetMaxOpenConns(1)
	seedStaticGrantPolicyHashLiveWorkspace(t, ctx, db, "tenant_a", "ws_a1")
	seedStaticGrantPolicyHashLiveWorkspace(t, ctx, db, "tenant_a", "ws_a2")
	seedStaticGrantPolicyHashLiveWorkspace(t, ctx, db, "tenant_b", "ws_b1")
	for _, ws := range []string{"ws_future", "ws_expired", "ws_tombstoned", "ws_wrong_subject"} {
		seedStaticGrantPolicyHashLiveWorkspace(t, ctx, db, "tenant_a", ws)
	}

	store := NewBrowserSessionStore(SQLDB{DB: db})
	now := time.Now().UTC()
	const sessionHash = "sha256:switch-confinement-session"
	if err := store.CreateSession(ctx, BrowserSessionRecord{
		SessionHash:        sessionHash,
		CSRFTokenHash:      "sha256:csrf-switch",
		TenantID:           "tenant_a",
		WorkspaceID:        "ws_a1",
		SubjectIDHash:      "sha256:subject-switch",
		SubjectClass:       "local_user",
		PolicyRevisionHash: "",
		RoleIDs:            []string{"admin"},
		AllScopes:          true,
		IssuedAt:           now,
		LastSeenAt:         now,
		IdleExpiresAt:      now.Add(30 * time.Minute),
		AbsoluteExpiresAt:  now.Add(12 * time.Hour),
		UpdatedAt:          now,
	}); err != nil {
		t.Fatalf("CreateSession() error = %v", err)
	}

	if _, ok, err := store.SwitchSessionWorkspace(ctx, sessionHash, "tenant_b", "ws_b1", now); err != nil || ok {
		t.Fatalf("cross-tenant switch = (ok=%v, err=%v), want refused (false, nil)", ok, err)
	}
	if _, ok, err := store.SwitchSessionWorkspace(ctx, sessionHash, "tenant_a", "ws_a2", now); err != nil || ok {
		t.Fatalf("grantless switch = (ok=%v, err=%v), want refused (false, nil)", ok, err)
	}

	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key,
    collector_kind, partition_key, observed_at, ingested_at, status)
VALUES ('scope_switch', 'repository', 'git', 'switch', 'git', 'switch', $1, $1, 'active')
ON CONFLICT (scope_id) DO NOTHING`, now); err != nil {
		t.Fatalf("seed ingestion scope: %v", err)
	}

	seedGrant := func(workspace, subject string, effective time.Time, expires, tombstoned sql.NullTime) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
INSERT INTO tenant_scope_grants (tenant_id, workspace_id, scope_id, subject_class,
    grant_source, policy_revision_hash, effective_at, expires_at, tombstoned_at, created_at, updated_at)
VALUES ('tenant_a', $1, 'scope_switch', $2, 'test',
    'sha256:live-workspace-hash-' || $1, $3, $4, $5, $3, $3)`,
			workspace, subject, effective, expires, tombstoned); err != nil {
			t.Fatalf("seed grant for %s: %v", workspace, err)
		}
	}
	assertRefused := func(name, workspace string) {
		t.Helper()
		if _, ok, err := store.SwitchSessionWorkspace(ctx, sessionHash, "tenant_a", workspace, now); err != nil || ok {
			t.Fatalf("%s switch = (ok=%v, err=%v), want refused (false, nil)", name, ok, err)
		}
		var bound string
		if err := db.QueryRowContext(ctx,
			`SELECT workspace_id FROM browser_sessions WHERE session_hash = $1`, sessionHash,
		).Scan(&bound); err != nil {
			t.Fatalf("%s: read bound workspace: %v", name, err)
		}
		if bound != "ws_a1" {
			t.Fatalf("%s: session workspace = %q, want untouched ws_a1", name, bound)
		}
	}

	seedGrant("ws_future", "local_user", now.Add(time.Hour), sql.NullTime{}, sql.NullTime{})
	assertRefused("future-dated grant", "ws_future")

	seedGrant("ws_expired", "local_user", now.Add(-time.Hour),
		sql.NullTime{Time: now.Add(-time.Minute), Valid: true}, sql.NullTime{})
	assertRefused("expired grant", "ws_expired")

	seedGrant("ws_tombstoned", "local_user", now.Add(-time.Hour), sql.NullTime{},
		sql.NullTime{Time: now.Add(-time.Minute), Valid: true})
	assertRefused("tombstoned grant", "ws_tombstoned")

	seedGrant("ws_wrong_subject", "runtime", now.Add(-time.Hour), sql.NullTime{}, sql.NullTime{})
	assertRefused("wrong subject_class grant", "ws_wrong_subject")
	if _, err := db.ExecContext(ctx, `
INSERT INTO tenant_scope_grants (tenant_id, workspace_id, scope_id, subject_class,
    grant_source, policy_revision_hash, effective_at, created_at, updated_at)
VALUES ('tenant_a', 'ws_a2', 'scope_switch', 'local_user', 'test',
    'sha256:live-workspace-hash-ws_a2', $1, $1, $1)`, now.Add(-time.Hour)); err != nil {
		t.Fatalf("seed tenant scope grant: %v", err)
	}

	record, ok, err := store.SwitchSessionWorkspace(ctx, sessionHash, "tenant_a", "ws_a2", now)
	if err != nil || !ok {
		t.Fatalf("granted switch = (ok=%v, err=%v), want (true, nil)", ok, err)
	}
	if record.TenantID != "tenant_a" || record.WorkspaceID != "ws_a2" {
		t.Fatalf("switched session = %s/%s, want tenant_a/ws_a2", record.TenantID, record.WorkspaceID)
	}
}
