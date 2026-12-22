// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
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
func TestBrowserSessionSwitchWorkspaceTenantAndGrantConfinementLive(t *testing.T) {
	dsn := staticGrantPolicyHashLiveProofDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the real-Postgres switch confinement proof")
	}

	ctx := context.Background()
	db := openStaticGrantPolicyHashLiveSchema(t, ctx, dsn)
	db.SetMaxOpenConns(1)
	seedStaticGrantPolicyHashLiveWorkspace(t, ctx, db, "tenant_a", "ws_a1")
	seedStaticGrantPolicyHashLiveWorkspace(t, ctx, db, "tenant_a", "ws_a2")
	seedStaticGrantPolicyHashLiveWorkspace(t, ctx, db, "tenant_b", "ws_b1")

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
