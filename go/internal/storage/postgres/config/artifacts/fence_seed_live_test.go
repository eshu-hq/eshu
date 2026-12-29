// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package artifacts_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #8155 migrations 186 and 187 on a database that already holds content: one version-0 row per repository with bumped_xid 0, a row a fenced write created between the two files kept, a re-apply changes nothing, and the first write bumps 0 to 1; the seed racing an open fenced write converges on one row (commit: version 1, rollback: version 0); enrolled in the live-postgres-readiness runner; about 1-2 s per proof on a local PostgreSQL 18.6 on 2026-10-16; wall time is logged, not gated
//eshu:readiness:env ESHU_TEST_CONTENT_INDEX_POSTGRES_DISPOSABLE ESHU_TEST_CONTENT_INDEX_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
)

// fence186SQL and fence187SQL are the frozen pre-squash 186/187
// statements, replayed verbatim below (Wave 2A folded both into the
// baseline catalog).
const fence186SQL = `CREATE UNLOGGED TABLE IF NOT EXISTS config_artifact_fence_pending (
    bumped_xid xid8 NOT NULL,
    repo_id TEXT NOT NULL,
    PRIMARY KEY (bumped_xid, repo_id)
);

CREATE OR REPLACE FUNCTION config_artifact_version_fence_stage_new()
RETURNS trigger
LANGUAGE plpgsql
AS $fn$
BEGIN
    INSERT INTO config_artifact_fence_pending (bumped_xid, repo_id)
    SELECT pg_current_xact_id(), r.repo_id
    FROM (SELECT DISTINCT repo_id FROM fence_new_rows) AS r
    ON CONFLICT DO NOTHING;
    RETURN NULL;
END;
$fn$;

CREATE OR REPLACE FUNCTION config_artifact_version_fence_stage_old()
RETURNS trigger
LANGUAGE plpgsql
AS $fn$
BEGIN
    INSERT INTO config_artifact_fence_pending (bumped_xid, repo_id)
    SELECT pg_current_xact_id(), r.repo_id
    FROM (SELECT DISTINCT repo_id FROM fence_old_rows) AS r
    ON CONFLICT DO NOTHING;
    RETURN NULL;
END;
$fn$;

CREATE OR REPLACE FUNCTION config_artifact_version_fence_stage_all()
RETURNS trigger
LANGUAGE plpgsql
AS $fn$
BEGIN
    INSERT INTO config_artifact_fence_pending (bumped_xid, repo_id)
    SELECT pg_current_xact_id(), v.repo_id
    FROM config_artifact_content_versions AS v
    ON CONFLICT DO NOTHING;
    RETURN NULL;
END;
$fn$;

CREATE OR REPLACE FUNCTION config_artifact_version_fence_commit()
RETURNS trigger
LANGUAGE plpgsql
AS $fn$
BEGIN
    INSERT INTO config_artifact_content_versions AS v (repo_id, version, bumped_xid, bumped_at)
    SELECT p.repo_id, 1, pg_current_xact_id(), now()
    FROM config_artifact_fence_pending AS p
    WHERE p.bumped_xid = pg_current_xact_id()
    ORDER BY p.repo_id
    ON CONFLICT (repo_id) DO UPDATE
    SET version = v.version + 1, bumped_xid = EXCLUDED.bumped_xid, bumped_at = EXCLUDED.bumped_at
    WHERE v.bumped_xid IS DISTINCT FROM EXCLUDED.bumped_xid
       OR v.bumped_at IS DISTINCT FROM EXCLUDED.bumped_at;
    DELETE FROM config_artifact_fence_pending WHERE bumped_xid = pg_current_xact_id();
    RETURN NULL;
END;
$fn$;

CREATE OR REPLACE TRIGGER content_files_version_fence_insert
    AFTER INSERT ON content_files
    REFERENCING NEW TABLE AS fence_new_rows
    FOR EACH STATEMENT
    EXECUTE FUNCTION config_artifact_version_fence_stage_new();

CREATE OR REPLACE TRIGGER content_files_version_fence_update
    AFTER UPDATE ON content_files
    REFERENCING NEW TABLE AS fence_new_rows
    FOR EACH STATEMENT
    EXECUTE FUNCTION config_artifact_version_fence_stage_new();

CREATE OR REPLACE TRIGGER content_files_version_fence_delete
    AFTER DELETE ON content_files
    REFERENCING OLD TABLE AS fence_old_rows
    FOR EACH STATEMENT
    EXECUTE FUNCTION config_artifact_version_fence_stage_old();

CREATE OR REPLACE TRIGGER content_files_version_fence_truncate
    AFTER TRUNCATE ON content_files
    FOR EACH STATEMENT
    EXECUTE FUNCTION config_artifact_version_fence_stage_all();

-- Last, and only when missing: a re-run must not take ACCESS EXCLUSIVE on the
-- pending table while a writer that already holds content_files waits to
-- stage into it (review finding N1). CREATE OR REPLACE does not apply to a
-- constraint trigger, so an existing one is left in place; it is bound to
-- the function above by OID, which CREATE OR REPLACE FUNCTION keeps.
DO $create_commit_trigger$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger
        WHERE tgrelid = 'config_artifact_fence_pending'::regclass
          AND tgname = 'config_artifact_fence_pending_commit'
    ) THEN
        CREATE CONSTRAINT TRIGGER config_artifact_fence_pending_commit
            AFTER INSERT ON config_artifact_fence_pending
            DEFERRABLE INITIALLY DEFERRED
            FOR EACH ROW
            EXECUTE FUNCTION config_artifact_version_fence_commit();
    END IF;
END
$create_commit_trigger$;`

const fence187SQL = `INSERT INTO config_artifact_content_versions (repo_id, version, bumped_xid, bumped_at)
SELECT d.repo_id, 0, '0'::xid8, now()
FROM (SELECT DISTINCT repo_id FROM content_files) AS d
ORDER BY d.repo_id
ON CONFLICT (repo_id) DO NOTHING;`

// fenceMigrations are the PR3b-1b migrations in apply order: the triggers,
// then the version-0 seed.
var fenceMigrations = []string{"content_files_version_fence", "config_artifact_content_versions_seed"}

func migrationSQL(t *testing.T, name string) string {
	t.Helper()
	switch name {
	case "content_files_version_fence":
		return fence186SQL
	case "config_artifact_content_versions_seed":
		return fence187SQL
	}
	t.Fatalf("migration %s not found", name)
	return ""
}

// rewindToPreFence returns a bootstrapped database to its state before
// migration 186: no fence trigger and no version row.
func rewindToPreFence(ctx context.Context, t *testing.T, db *sql.DB) {
	t.Helper()
	dropFence(ctx, t, db)
	mustExec(ctx, t, db, `TRUNCATE config_artifact_content_versions`)
}

type versionRow struct {
	version int64
	xid     string
}

func versionRows(ctx context.Context, t *testing.T, db *sql.DB) map[string]versionRow {
	t.Helper()
	rows, err := db.QueryContext(ctx, `SELECT repo_id, version, bumped_xid::text FROM config_artifact_content_versions`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]versionRow{}
	for rows.Next() {
		var repo string
		var row versionRow
		if err := rows.Scan(&repo, &row.version, &row.xid); err != nil {
			t.Fatal(err)
		}
		out[repo] = row
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestVersionFenceMigrationsOnExistingContentLive applies migrations 186 and
// 187 to a database that already holds content: every repository with
// content gets one version-0 row with bumped_xid 0, a version row that a
// fenced write created before the seed is kept, a re-apply of both files
// changes nothing, and the first write after the seed bumps 0 to 1 (no real
// transaction id equals 0, so the seed row never satisfies the guard).
func TestVersionFenceMigrationsOnExistingContentLive(t *testing.T) {
	ctx, db := openDatabase(t)
	rewindToPreFence(ctx, t, db)
	repos := []string{"repo-seed-a", "repo-seed-b", "repo-seed-c"}
	insertContentRows(ctx, t, db, "src", 7, repos...)
	if got := len(versionRows(ctx, t, db)); got != 0 {
		t.Fatalf("pre-fence database has %d version rows, want 0", got)
	}

	mustExec(ctx, t, db, migrationSQL(t, fenceMigrations[0]))
	insertContentRows(ctx, t, db, "late", 2, "repo-between") // a write between 186 and 187
	mustExec(ctx, t, db, migrationSQL(t, fenceMigrations[1]))

	seeded := versionRows(ctx, t, db)
	if len(seeded) != len(repos)+1 {
		t.Fatalf("seed wrote %d version rows, want %d: %v", len(seeded), len(repos)+1, seeded)
	}
	for _, repo := range repos {
		if row := seeded[repo]; row.version != 0 || row.xid != "0" {
			t.Errorf("%s seeded as version %d xid %s, want version 0 xid 0", repo, row.version, row.xid)
		}
	}
	if row := seeded["repo-between"]; row.version != 1 || row.xid == "0" {
		t.Errorf("repo-between = version %d xid %s, want the fenced write's version 1 kept", row.version, row.xid)
	}

	for _, name := range fenceMigrations {
		mustExec(ctx, t, db, migrationSQL(t, name))
	}
	if again := versionRows(ctx, t, db); fmt.Sprint(again) != fmt.Sprint(seeded) {
		t.Fatalf("re-apply changed the version rows: %v, want %v", again, seeded)
	}

	mustExec(ctx, t, db, `UPDATE content_files SET content = 'v2' WHERE repo_id = 'repo-seed-a'`)
	if got := versionOf(ctx, t, db, "repo-seed-a"); got != 1 {
		t.Fatalf("first write after the seed: version %d, want 1", got)
	}
}

// TestVersionFenceSeedRacesAFencedWriteLive runs the seed while a fenced
// write of a repository with pre-fence content and no version row has its
// version insert in flight (SET CONSTRAINTS ALL IMMEDIATE runs the
// commit-time bump early). The seed's insert waits on that uncommitted row;
// when the write commits the seed does nothing, and when it rolls back the
// seed inserts version 0. Either way: one row, no error.
func TestVersionFenceSeedRacesAFencedWriteLive(t *testing.T) {
	for _, outcome := range []string{"commit", "rollback"} {
		t.Run(outcome, func(t *testing.T) {
			ctx, db := openDatabase(t)
			rewindToPreFence(ctx, t, db)
			insertContentRows(ctx, t, db, "src", 3, "repo-race")
			mustExec(ctx, t, db, migrationSQL(t, fenceMigrations[0]))

			write, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := write.ExecContext(ctx, `UPDATE content_files SET content = 'w' WHERE repo_id = 'repo-race'`); err != nil {
				t.Fatal(err)
			}
			if _, err := write.ExecContext(ctx, "SET CONSTRAINTS ALL IMMEDIATE"); err != nil {
				t.Fatal(err)
			}
			seed := "/* fence-seed-race */ " + migrationSQL(t, fenceMigrations[1])
			seedDone := make(chan error, 1)
			go func() {
				_, err := db.ExecContext(ctx, seed)
				seedDone <- err
			}()
			waitForLockWaiters(ctx, t, db, "fence-seed-race", 1)
			want := int64(1)
			if outcome == "commit" {
				err = write.Commit()
			} else {
				err = write.Rollback()
				want = 0
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := <-seedDone; err != nil {
				t.Fatalf("seed: %v", err)
			}
			rows := versionRows(ctx, t, db)
			if len(rows) != 1 || rows["repo-race"].version != want {
				t.Fatalf("after the race: %v, want one repo-race row at version %d", rows, want)
			}
		})
	}
}

// TestVersionFenceSeedOrderDoesNotDeadlockWithAWriterLive is the closing
// proof of review finding F2: a writer holds the version row of a low
// repository (its bump run early by SET CONSTRAINTS ALL IMMEDIATE) and then
// commits a write of a higher one while the seed runs. The seed inserts in
// repo_id order, so it waits at the low row before it reaches the high one;
// the writer's commit takes the high row unopposed. 3 rounds over 200
// repositories: 0 deadlocks, one row per repository.
func TestVersionFenceSeedOrderDoesNotDeadlockWithAWriterLive(t *testing.T) {
	ctx, db := openDatabase(t)
	repos := make([]string, 200)
	for i := range repos {
		repos[i] = fmt.Sprintf("repo-order-%03d", i)
	}
	for round := range 3 {
		rewindToPreFence(ctx, t, db)
		mustExec(ctx, t, db, "TRUNCATE content_files CASCADE")
		insertContentRows(ctx, t, db, "src", 2, repos...)
		mustExec(ctx, t, db, migrationSQL(t, fenceMigrations[0]))
		low, high := repos[20+round], repos[180-round]

		write, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, statement := range []string{
			"UPDATE content_files SET content = 'w' WHERE repo_id = '" + low + "'",
			"SET CONSTRAINTS ALL IMMEDIATE",
		} {
			if _, err := write.ExecContext(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
		seed := "/* fence-seed-order */ " + migrationSQL(t, fenceMigrations[1])
		seedDone := make(chan error, 1)
		go func() {
			_, err := db.ExecContext(ctx, seed)
			seedDone <- err
		}()
		waitForLockWaiters(ctx, t, db, "fence-seed-order", 1)
		if _, err := write.ExecContext(ctx, "UPDATE content_files SET content = 'w' WHERE repo_id = '"+high+"'"); err != nil {
			t.Fatal(err)
		}
		writeErr := write.Commit()
		seedErr := <-seedDone
		for name, err := range map[string]error{"writer": writeErr, "seed": seedErr} {
			if isDeadlock(err) {
				t.Fatalf("round %d: %s lost a deadlock: %v", round, name, err)
			}
			if err != nil {
				t.Fatalf("round %d %s: %v", round, name, err)
			}
		}
		rows := versionRows(ctx, t, db)
		if len(rows) != len(repos) || rows[low].version != 1 || rows[high].version != 1 {
			t.Fatalf("round %d: %d rows, low %v, high %v; want %d rows, both written repositories at 1",
				round, len(rows), rows[low], rows[high], len(repos))
		}
	}
}
