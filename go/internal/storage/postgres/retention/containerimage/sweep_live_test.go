// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimageretention_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	containerimageretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/containerimage"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type liveFixture struct {
	ctx      context.Context
	db       *sql.DB
	database postgres.SQLDB
}

func openLiveFixture(t *testing.T) *liveFixture {
	t.Helper()
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the container-image support retention live proofs")
	}
	if disposable := os.Getenv("ESHU_POSTGRES_DISPOSABLE"); disposable != "" {
		ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
			t, dsn, disposable, 5*time.Minute,
			func(ctx context.Context, db *sql.DB) error {
				return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db})
			},
		)
		database.SetMaxOpenConns(16)
		return &liveFixture{ctx: ctx, db: database, database: postgres.SQLDB{DB: database}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	database.SetMaxOpenConns(16)
	if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database}); err != nil {
		t.Fatalf("ApplyBootstrap: %v", err)
	}
	return &liveFixture{ctx: ctx, db: database, database: postgres.SQLDB{DB: database}}
}

func (f *liveFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.db.ExecContext(f.ctx, query, args...); err != nil {
		t.Fatalf("exec %.80q: %v", query, err)
	}
}

func (f *liveFixture) seedScope(t *testing.T, scopeID string) {
	t.Helper()
	f.exec(t, `INSERT INTO ingestion_scopes (
		scope_id, scope_kind, source_system, source_key, collector_kind,
		partition_key, observed_at, ingested_at, status, payload
	) VALUES ($1, 'repository', 'git', $1, 'git', $1, now(), now(), 'active', '{}'::jsonb)`, scopeID)
}

func (f *liveFixture) seedSupportSet(t *testing.T, scopeID, label string, age time.Duration, childCount int) []byte {
	t.Helper()
	setID := sha256.Sum256([]byte("set:" + scopeID + ":" + label))
	contentHash := sha256.Sum256([]byte("content:" + scopeID + ":" + label))
	createdAt := time.Now().UTC().Add(-age)
	f.exec(t, `INSERT INTO container_image_identity_support_sets (
		set_id, scope_id, content_hash, support_count, created_at
	) VALUES ($1, $2, $3, $4, $5)`, setID[:], scopeID, contentHash[:], childCount, createdAt)
	for i := range childCount {
		supID := sha256.Sum256([]byte(fmt.Sprintf("sup:%s:%s:%d", scopeID, label, i)))
		digest := fmt.Sprintf("sha256:%064x", i+1)
		f.exec(t, `INSERT INTO container_image_identity_supports (
			set_id, digest, support_id, image_ref, repository_id, outcome,
			identity_strength, canonical_writes
		) VALUES ($1, $2, $3, $4, $5, 'exact_digest', 'explicit_digest', 1)`,
			setID[:], digest, supID[:], fmt.Sprintf("registry.example.com/app@%s", digest), scopeID)
	}
	return setID[:]
}

func (f *liveFixture) setScopeState(t *testing.T, scopeID string, activeSetID, lastSetID []byte) {
	t.Helper()
	var activeGen any
	if activeSetID != nil {
		activeGen = "gen-" + scopeID
	}
	var lastHash any
	if lastSetID != nil {
		var h []byte
		if err := f.db.QueryRowContext(f.ctx,
			`SELECT content_hash FROM container_image_identity_support_sets WHERE set_id = $1`, lastSetID,
		).Scan(&h); err != nil {
			t.Fatalf("lookup content_hash for lastSetID: %v", err)
		}
		lastHash = h
	}
	f.exec(t, `INSERT INTO container_image_identity_scope_state (
		scope_id, active_generation_id, activation_epoch, active_set_id, last_set_id, last_set_hash
	) VALUES ($1, $2, nextval('container_image_identity_activation_epoch_seq'), $3, $4, $5)
	ON CONFLICT (scope_id) DO UPDATE
	SET active_generation_id = EXCLUDED.active_generation_id,
	    active_set_id = EXCLUDED.active_set_id,
	    last_set_id = EXCLUDED.last_set_id,
	    last_set_hash = EXCLUDED.last_set_hash`, scopeID, activeGen, activeSetID, lastSetID, lastHash)
}

func (f *liveFixture) countSetAndChildren(t *testing.T, setID []byte) (int, int) {
	t.Helper()
	var sets, children int
	if err := f.db.QueryRowContext(f.ctx,
		`SELECT COUNT(*) FROM container_image_identity_support_sets WHERE set_id = $1`, setID,
	).Scan(&sets); err != nil {
		t.Fatalf("count set: %v", err)
	}
	if err := f.db.QueryRowContext(f.ctx,
		`SELECT COUNT(*) FROM container_image_identity_supports WHERE set_id = $1`, setID,
	).Scan(&children); err != nil {
		t.Fatalf("count children: %v", err)
	}
	return sets, children
}

// TestContainerImageSupportSweepProtectsActiveLastAndGraceLive proves against
// live PostgreSQL 18 that:
//   - Migration 425's partial index container_image_identity_scope_state_last_set_idx is present and valid;
//   - active_set_id sets are never deleted;
//   - last_set_id sets (even when active_set_id IS NULL after activation reset) are never deleted;
//   - unreferenced sets younger than GraceWindow are never deleted;
//   - unreferenced sets older than GraceWindow have child supports deleted in
//     bounded BatchRows transactions before deleting the empty parent set;
//   - concurrent row locks are skipped wait-free (lock_busy) and swept once released.
func TestContainerImageSupportSweepProtectsActiveLastAndGraceLive(t *testing.T) {
	f := openLiveFixture(t)

	// Verify Migration 425 partial index exists and is valid.
	var idxValid bool
	if err := f.db.QueryRowContext(f.ctx, `
		SELECT i.indisvalid
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema()
		  AND c.relname = 'container_image_identity_scope_state_last_set_idx'
	`).Scan(&idxValid); err != nil || !idxValid {
		t.Fatalf("migration 425 index valid=%v err=%v, want true/nil", idxValid, err)
	}

	const (
		scopeActive = "repository:12152-active"
		scopeLast   = "repository:12152-last-only"
		scopeOrphan = "repository:12152-orphan"
	)
	f.seedScope(t, scopeActive)
	f.seedScope(t, scopeLast)
	f.seedScope(t, scopeOrphan)

	activeSet := f.seedSupportSet(t, scopeActive, "active", 2*time.Hour, 4)
	f.setScopeState(t, scopeActive, activeSet, activeSet)

	// Post-activation scope: active_set_id IS NULL, last_set_id points to lastOnlySet.
	lastOnlySet := f.seedSupportSet(t, scopeLast, "last-only", 2*time.Hour, 4)
	f.setScopeState(t, scopeLast, nil, lastOnlySet)

	// Unreferenced but younger than 1h grace window.
	youngSet := f.seedSupportSet(t, scopeOrphan, "young", 5*time.Minute, 3)

	// Unreferenced and older than 1h grace window, with 11 children (> BatchRows=4).
	oldOrphanSet := f.seedSupportSet(t, scopeOrphan, "old-orphan", 2*time.Hour, 11)

	// Unreferenced old set held locked by another transaction during pass 1.
	lockedOrphanSet := f.seedSupportSet(t, scopeOrphan, "locked-orphan", 2*time.Hour, 3)

	// Census with Deletes=false must list only oldOrphanSet and lockedOrphanSet.
	censusRes, err := containerimageretention.Sweep(f.ctx, f.database, containerimageretention.Options{
		Deletes:     false,
		GraceWindow: time.Hour,
	})
	if err != nil {
		t.Fatalf("census-only Sweep() error = %v", err)
	}
	if censusRes.Census.UnreferencedSets != 2 || censusRes.Batches != 0 {
		t.Fatalf("census-only result = %+v, want UnreferencedSets=2 Batches=0", censusRes)
	}

	// Hold a FOR UPDATE lock on lockedOrphanSet in a separate transaction.
	holderTx, err := f.db.BeginTx(f.ctx, nil)
	if err != nil {
		t.Fatalf("begin holder tx: %v", err)
	}
	defer func() { _ = holderTx.Rollback() }()
	var lockedHex string
	if err := holderTx.QueryRowContext(f.ctx,
		`SELECT encode(set_id, 'hex') FROM container_image_identity_support_sets WHERE set_id = $1 FOR UPDATE`,
		lockedOrphanSet,
	).Scan(&lockedHex); err != nil {
		t.Fatalf("lock lockedOrphanSet: %v", err)
	}
	if lockedHex != hex.EncodeToString(lockedOrphanSet) {
		t.Fatalf("locked set hex = %s, want %s", lockedHex, hex.EncodeToString(lockedOrphanSet))
	}

	// Pass 1: deletes enabled, BatchRows=4 -> drains oldOrphanSet (11 rows) across 3 batches,
	// skips lockedOrphanSet wait-free as lock_busy, preserves activeSet, lastOnlySet, youngSet.
	pass1, err := containerimageretention.Sweep(f.ctx, f.database, containerimageretention.Options{
		Deletes:     true,
		GraceWindow: time.Hour,
		BatchRows:   4,
	})
	if err != nil {
		t.Fatalf("pass 1 Sweep() error = %v", err)
	}
	if pass1.SetsSwept != 1 {
		t.Fatalf("pass1.SetsSwept = %d, want 1", pass1.SetsSwept)
	}
	if pass1.Batches != 3 {
		t.Fatalf("pass1.Batches = %d, want 3 (11 children / BatchRows 4)", pass1.Batches)
	}
	if pass1.RowsSwept[containerimageretention.SupportsTable] != 11 ||
		pass1.RowsSwept[containerimageretention.SupportSetsTable] != 1 {
		t.Fatalf("pass1.RowsSwept = %v, want supports=11 sets=1", pass1.RowsSwept)
	}
	if pass1.Skipped[containerimageretention.SkipLockBusy] != 1 || pass1.Skipped[containerimageretention.SkipLockTimeout] != 0 {
		t.Fatalf("pass1.Skipped = %v, want lock_busy=1 lock_timeout=0", pass1.Skipped)
	}

	// Verify protected sets remain completely intact.
	if s, c := f.countSetAndChildren(t, activeSet); s != 1 || c != 4 {
		t.Fatalf("activeSet = (%d, %d), want (1, 4)", s, c)
	}
	if s, c := f.countSetAndChildren(t, lastOnlySet); s != 1 || c != 4 {
		t.Fatalf("lastOnlySet = (%d, %d), want (1, 4)", s, c)
	}
	if s, c := f.countSetAndChildren(t, youngSet); s != 1 || c != 3 {
		t.Fatalf("youngSet = (%d, %d), want (1, 3)", s, c)
	}
	if s, c := f.countSetAndChildren(t, oldOrphanSet); s != 0 || c != 0 {
		t.Fatalf("oldOrphanSet = (%d, %d), want (0, 0)", s, c)
	}
	if s, c := f.countSetAndChildren(t, lockedOrphanSet); s != 1 || c != 3 {
		t.Fatalf("lockedOrphanSet = (%d, %d), want (1, 3) while held", s, c)
	}

	// Release lock; pass 2 sweeps lockedOrphanSet cleanly.
	if err := holderTx.Rollback(); err != nil {
		t.Fatalf("rollback holder tx: %v", err)
	}
	pass2, err := containerimageretention.Sweep(f.ctx, f.database, containerimageretention.Options{
		Deletes:     true,
		GraceWindow: time.Hour,
	})
	if err != nil {
		t.Fatalf("pass 2 Sweep() error = %v", err)
	}
	if pass2.SetsSwept != 1 || pass2.RowsSwept[containerimageretention.SupportsTable] != 3 ||
		pass2.RowsSwept[containerimageretention.SupportSetsTable] != 1 {
		t.Fatalf("pass2 = %+v, want SetsSwept=1 supports=3 sets=1", pass2)
	}
	if s, c := f.countSetAndChildren(t, lockedOrphanSet); s != 0 || c != 0 {
		t.Fatalf("lockedOrphanSet after pass 2 = (%d, %d), want (0, 0)", s, c)
	}

	// Pass 3 is a clean no-op.
	pass3, err := containerimageretention.Sweep(f.ctx, f.database, containerimageretention.Options{
		Deletes:     true,
		GraceWindow: time.Hour,
	})
	if err != nil {
		t.Fatalf("pass 3 Sweep() error = %v", err)
	}
	if pass3.Census.UnreferencedSets != 0 || pass3.Batches != 0 {
		t.Fatalf("pass3 = %+v, want clean no-op", pass3)
	}

	// Verify 500ms lock_timeout backstop when another session holds an ACCESS
	// EXCLUSIVE table lock on container_image_identity_supports.
	ddlOrphanSet := f.seedSupportSet(t, scopeOrphan, "ddl-lock-timeout", 2*time.Hour, 2)
	ddlTx, err := f.db.BeginTx(f.ctx, nil)
	if err != nil {
		t.Fatalf("begin ddl tx: %v", err)
	}
	defer func() { _ = ddlTx.Rollback() }()
	if _, err := ddlTx.ExecContext(f.ctx, `LOCK TABLE container_image_identity_supports IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatalf("lock table: %v", err)
	}
	timeoutPass, err := containerimageretention.Sweep(f.ctx, f.database, containerimageretention.Options{
		Deletes:     true,
		GraceWindow: time.Hour,
	})
	if err != nil {
		t.Fatalf("timeoutPass Sweep() error = %v, want nil (55P03 counted as lock_timeout)", err)
	}
	if timeoutPass.Skipped[containerimageretention.SkipLockTimeout] != 1 || timeoutPass.Batches != 0 {
		t.Fatalf("timeoutPass = %+v, want lock_timeout=1 batches=0", timeoutPass)
	}
	if err := ddlTx.Rollback(); err != nil {
		t.Fatalf("rollback ddl tx: %v", err)
	}
	recoverPass, err := containerimageretention.Sweep(f.ctx, f.database, containerimageretention.Options{
		Deletes:     true,
		GraceWindow: time.Hour,
	})
	if err != nil {
		t.Fatalf("recoverPass Sweep() error = %v", err)
	}
	if recoverPass.SetsSwept != 1 || recoverPass.RowsSwept[containerimageretention.SupportsTable] != 2 {
		t.Fatalf("recoverPass = %+v, want SetsSwept=1 supports=2", recoverPass)
	}
	if s, c := f.countSetAndChildren(t, ddlOrphanSet); s != 0 || c != 0 {
		t.Fatalf("ddlOrphanSet after recovery = (%d, %d), want (0, 0)", s, c)
	}
}
