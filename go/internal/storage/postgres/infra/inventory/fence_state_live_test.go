// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inventory_test

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/infra/inventory"
)

// TestReadFenceStateLiveReportsMarksAndReadiness proves the one query behind
// the fence gauges and the admin status field: it reports the marker, the
// number of marked repositories, the oldest mark's age, and the resulting read
// model state, and a reconcile cycle carries the same counts before it drains
// them.
func TestReadFenceStateLiveReportsMarksAndReadiness(t *testing.T) {
	sqlDB, ctx := isolatedDB(t)
	database := postgres.SQLDB{DB: sqlDB}

	state, err := inventory.ReadFenceState(ctx, database, time.Now())
	if err != nil {
		t.Fatalf("ReadFenceState() error = %v", err)
	}
	if !state.Installed || !state.MarkerPresent || state.DirtyRepos != 0 || state.ReadModelState() != "ready" {
		t.Fatalf("empty state = %+v (%s), want installed, no marks, ready", state, state.ReadModelState())
	}

	if _, err := sqlDB.ExecContext(ctx, `
INSERT INTO infra_resource_entity_dirty_repos (repo_id, marked_at)
VALUES ('repo-old', now() - interval '2 minutes'), ('repo-new', now())`); err != nil {
		t.Fatalf("seed marks: %v", err)
	}
	state, err = inventory.ReadFenceState(ctx, database, time.Now())
	if err != nil {
		t.Fatalf("ReadFenceState() error = %v", err)
	}
	if !state.MarkerPresent || state.DirtyRepos != 2 || state.ReadModelState() != "fenced" {
		t.Fatalf("marked state = %+v (%s), want marker, 2 marks, fenced", state, state.ReadModelState())
	}
	if state.OldestDirtyAge < 110*time.Second || state.OldestDirtyAge > 10*time.Minute {
		t.Fatalf("oldest mark age = %s, want about 2m", state.OldestDirtyAge)
	}

	batch, err := inventory.ReconcileCycle(ctx, database, inventory.ReconcileRequest{Budget: 10})
	if err != nil {
		t.Fatalf("ReconcileCycle() error = %v", err)
	}
	if batch.DirtyRepos != 2 || batch.DirtyOldestAge < 110*time.Second {
		t.Fatalf("cycle fence counts = %d / %s, want 2 / about 2m", batch.DirtyRepos, batch.DirtyOldestAge)
	}
	state, err = inventory.ReadFenceState(ctx, database, time.Now())
	if err != nil {
		t.Fatalf("ReadFenceState() error = %v", err)
	}
	if state.DirtyRepos != 0 || state.ReadModelState() != "ready" {
		t.Fatalf("drained state = %+v (%s), want no marks, ready", state, state.ReadModelState())
	}

	// Prove migration 540's upgrade-safety fence on real PostgreSQL: a pre-109
	// skipped-hop database with unbackfilled infra content_entities rows is
	// fenced (keeping readers on the graph) until ReconcileCycle derives them,
	// non-infra repos are ignored, and an already-marked database short-circuits
	// without scanning or fencing.
	t.Run("migration_540_fences_unbackfilled_infra_repos", func(t *testing.T) {
		sqlDB, ctx := isolatedDB(t)
		database := postgres.SQLDB{DB: sqlDB}

		// Simulate pre-109 data: content_entities rows written without creating
		// infra_resource_entities rows or dirty marks (derive-aware session skips
		// migration 109's trigger).
		putContent(t, ctx, sqlDB, "repo-unbackfilled", contentRow{"e-tf", "main.tf", "TerraformResource", "aws_s3_bucket.logs", `{"provider":"aws"}`})
		putContent(t, ctx, sqlDB, "repo-code-only", contentRow{"e-go", "main.go", "Function", "main", `{}`})

		if _, err := sqlDB.ExecContext(ctx, infraResourceEntitiesFence540SQL); err != nil {
			t.Fatalf("run migration 540 (skipped-hop): %v", err)
		}
		ready, err := inventory.ReadModelReady(ctx, database)
		if err != nil || ready {
			t.Fatalf("ReadModelReady(skipped-hop) = %v, %v; want false, nil", ready, err)
		}
		if !isDirty(t, ctx, sqlDB, "repo-unbackfilled") {
			t.Fatal("repo-unbackfilled was not fenced by migration 540")
		}
		if isDirty(t, ctx, sqlDB, "repo-code-only") {
			t.Fatal("non-infra repo-code-only was unexpectedly fenced by migration 540")
		}

		if _, err := inventory.ReconcileCycle(ctx, database, inventory.ReconcileRequest{Budget: 10}); err != nil {
			t.Fatalf("ReconcileCycle(heal skipped-hop): %v", err)
		}
		ready, err = inventory.ReadModelReady(ctx, database)
		if err != nil || !ready {
			t.Fatalf("ReadModelReady(healed) = %v, %v; want true, nil", ready, err)
		}
		var mirrored int
		if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM infra_resource_entities WHERE repo_id = 'repo-unbackfilled'`).Scan(&mirrored); err != nil {
			t.Fatalf("count mirrored rows: %v", err)
		}
		if mirrored != 1 {
			t.Fatalf("mirrored rows for repo-unbackfilled = %d, want 1", mirrored)
		}

		// A v1-only database (missing v2's TerraformModule/TerraformOutput
		// backfill) must NOT short-circuit: any repo with an unmirrored v2
		// entity is fenced even if an earlier v1 entity was already mirrored.
		if _, err := sqlDB.ExecContext(ctx, `
INSERT INTO infra_resource_entity_backfill_markers (marker_name, completed_at)
VALUES ('infra_resource_entities_v1', now())`); err != nil {
			t.Fatalf("seed v1 marker: %v", err)
		}
		putContent(t, ctx, sqlDB, "repo-unbackfilled", contentRow{"e-tf-mod", "mod.tf", "TerraformModule", "vpc", `{}`})
		if _, err := sqlDB.ExecContext(ctx, infraResourceEntitiesFence540SQL); err != nil {
			t.Fatalf("run migration 540 (v1-only marker): %v", err)
		}
		if !isDirty(t, ctx, sqlDB, "repo-unbackfilled") {
			t.Fatal("v1-only database with unmirrored TerraformModule was not fenced by migration 540")
		}
		if _, err := inventory.ReconcileCycle(ctx, database, inventory.ReconcileRequest{Budget: 10}); err != nil {
			t.Fatalf("ReconcileCycle(heal v1-only): %v", err)
		}

		// Databases that already completed the v2 backfill carry
		// infra_resource_entities_v2 and short-circuit without fencing.
		if _, err := sqlDB.ExecContext(ctx, `
INSERT INTO infra_resource_entity_backfill_markers (marker_name, completed_at)
VALUES ('infra_resource_entities_v2', now())`); err != nil {
			t.Fatalf("seed v2 marker: %v", err)
		}
		putContent(t, ctx, sqlDB, "repo-marked-skip", contentRow{"e-k8s", "deploy.yaml", "K8sResource", "web", `{}`})
		if _, err := sqlDB.ExecContext(ctx, infraResourceEntitiesFence540SQL); err != nil {
			t.Fatalf("run migration 540 (v2 marker present): %v", err)
		}
		if isDirty(t, ctx, sqlDB, "repo-marked-skip") {
			t.Fatal("migration 540 fenced a repo despite infra_resource_entities_v2 marker being present")
		}
	})
}

// infraResourceEntitiesFence540SQL is the frozen pre-squash 540
// upgrade-safety fence, replayed verbatim below (Wave 2A folded 540
// into 001_baseline.sql, whose clean-baseline rows are already
// backfilled, so applying the baseline never fences unbackfilled
// pre-109 rows). The label array must equal inventory.Labels.
const infraResourceEntitiesFence540SQL = `
INSERT INTO infra_resource_entity_dirty_repos (repo_id, marked_at)
SELECT DISTINCT ce.repo_id, now()
FROM content_entities AS ce
WHERE ce.entity_type = ANY (ARRAY[
    'K8sResource',
    'KustomizeOverlay',
    'TerraformResource',
    'TerraformModule',
    'TerraformVariable',
    'TerraformOutput',
    'TerraformDataSource',
    'TerraformProvider',
    'TerraformLocal',
    'TerraformBackend',
    'TerraformImport',
    'TerraformMovedBlock',
    'TerraformRemovedBlock',
    'TerraformCheck',
    'TerraformLockProvider',
    'TerraformBlock',
    'TerragruntConfig',
    'TerragruntDependency',
    'CloudFormationResource',
    'ArgoCDApplication',
    'ArgoCDApplicationSet',
    'CrossplaneXRD',
    'CrossplaneComposition',
    'HelmChart',
    'HelmValues'
]::text[])
  AND NOT EXISTS (
      SELECT 1
      FROM infra_resource_entity_backfill_markers
      WHERE marker_name = 'infra_resource_entities_v2'
  )
  AND NOT EXISTS (
      SELECT 1
      FROM infra_resource_entities AS ire
      WHERE ire.entity_id = ce.entity_id
  )
ON CONFLICT (repo_id) DO NOTHING;
`
