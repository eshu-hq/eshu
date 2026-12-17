// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL least-privilege proof of the admin repository retirement manifest: the manifest retires one and two repositories through the mounted route under force_generic_plan, force_custom_plan and auto with a separate audit role and the outcome counter; every unit, the sequence USAGE row included, is necessary under force_generic_plan with the denied stage read from durable state; statements outside it are denied; every write trigger and every cascaded-child DELETE trigger is accounted for; a denied catalog, mark, fence, purge statement or purge commit answers 500 and a same-key re-post completes it, a different key against an open tombstone answers 409; six concurrent posts of one key purge once with no deadlock; the schema probe sees the sequence row; disposable bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// retirementCounter is the trigger outcome counter core's handler emits.
const retirementCounter = "eshu_dp_repository_retirements_total"

// retirementTriggerExemptions: the fence moves fact_work_items rows to
// superseded, pending and retrying projector rows plus pending, retrying,
// failed, dead_letter and expired claimed reducer rows. Every WHEN clause
// below needs a new status of succeeded, retrying, failed, dead_letter,
// pending, claimed or running, so none fires; the claim-epoch trigger fires
// on UPDATE OF columns the manifest cannot update. Every other write trigger
// on ingestion_scopes and scope_generations is SECURITY DEFINER.
var retirementTriggerExemptions = map[string]triggerExemption{
	"fact_work_items.fact_work_items_container_image_identity_claim_epoch_advance": {kind: exemptColumns},
	"fact_work_items.fact_work_items_cross_scope_completion":                       {kind: exemptWhen, def: crossScopeCompletionDef},
	"fact_work_items.fact_work_items_enforce_cross_scope_interest_unbounded":       {kind: exemptWhen, def: enforceCrossScopeInterestDef},
	"fact_work_items.fact_work_items_enforce_cross_scope_required_replay":          {kind: exemptWhen, def: enforceCrossScopeReplayDef},
	"fact_work_items.fact_work_items_enforce_provenance_edge_identity_upgrade":     {kind: exemptWhen, def: enforceProvenanceUpgradeDef},
	"fact_work_items.fact_work_items_require_provenance_edge_identity_update":      {kind: exemptWhen, def: requireProvenanceUpdateDef},
	"ingestion_scopes.ingestion_scopes_advisory_catalog_dirty_capture":             {kind: exemptDefiner},
	"ingestion_scopes.ingestion_scopes_changed_since_cleanup":                      {kind: exemptDefiner},
	"ingestion_scopes.ingestion_scopes_winners_dirty_capture":                      {kind: exemptDefiner},
	"ingestion_scopes.ingestion_scopes_winners_dirty_capture_delete":               {kind: exemptDefiner},
	"ingestion_scopes.scanner_advisory_scope_authority_epoch":                      {kind: exemptDefiner},
	"scope_generations.scope_generations_advisory_catalog_dirty_capture":           {kind: exemptDefiner},
}

// TestRepositoryRetirementsLeastPrivilegeLive proves the #333 manifest
// against the production schema: enough to retire through the mounted route
// in every plan mode, every unit necessary, nothing outside it usable, every
// write trigger and every cascade trigger accounted for, and the
// multi-transaction failure and resume paths observable from durable state.
func TestRepositoryRetirementsLeastPrivilegeLive(t *testing.T) {
	db := openLiveDatabase(t)
	grants := operationGrants(t, mutation.RepositoryRetirements)
	auditRole := db.createRole(t, mutation.AuditAppendGrants())

	t.Run("trigger accounting", func(t *testing.T) {
		requireWriteTriggersAccounted(t, db, grants, retirementTriggerExemptions)
	})

	t.Run("cascade census", func(t *testing.T) {
		requireCascadeTriggers(t, db, grants)
	})

	for _, mode := range planModes {
		t.Run("sufficient/"+mode, func(t *testing.T) {
			requireRetirementSufficient(t, db, grants, auditRole, mode)
		})
	}

	units := columnUnits(grants)
	t.Logf("repository_retirements manifest: %d rows, %d units", len(grants), len(units))
	stages := map[string]int{}
	for i, unit := range units {
		t.Run("necessary/"+unit.label(grants), func(t *testing.T) {
			stages[requireRetirementUnitNecessary(t, db, grants, unit, fmt.Sprintf("rn%03d", i))]++
		})
	}
	t.Logf("necessity stages: %v", stages)

	t.Run("denied outside the manifest", func(t *testing.T) {
		opPool := db.rolePool(t, db.createRole(t, grants), minimalityMode)
		if _, err := opPool.ExecContext(db.ctx, `SELECT payload FROM ingestion_scopes LIMIT 1`); err != nil {
			t.Fatalf("retirement role cannot read a granted column: %v", err)
		}
		requireDenied(t, db, opPool, "retirement role", retirementDenied)
		requireLockDenied(t, db, opPool, "retirement role", "fact_work_items")
	})

	t.Run("denied stages over HTTP", func(t *testing.T) {
		requireStageDenials(t, db, grants, auditRole)
	})

	t.Run("bounded connector conflict and resume", func(t *testing.T) {
		requireBoundedConnectorConflictAndResume(t, db, grants, auditRole)
	})

	t.Run("concurrent posts of one key", func(t *testing.T) {
		requireConcurrentRetirement(t, db, grants)
	})

	t.Run("schema probe", func(t *testing.T) {
		requireFindings(t, db.probeAs(t, probedGrants(grants), grants), mutation.SchemaCompatible)
		seq := findUnit(t, grants, epochSequence, mutation.PrivilegeUsage, "")
		requireFindings(t, db.probeAs(t, probedGrants(withoutUnit(grants, seq)), grants), mutation.SchemaIncompatible,
			mutation.SchemaFinding{
				Kind: mutation.FindingPrivilegeMissing, Schema: "public", Relation: epochSequence, Privilege: mutation.PrivilegeUsage,
			})
	})
}

// retirementDenied are statements the retirement role must not run: DDL
// and TRUNCATE, erasing or readmitting a tombstone, touching a cascaded
// table directly, writing a dirty mark, moving the sequence, and reading
// content or fact payloads.
var retirementDenied = []string{
	`TRUNCATE content_files`,
	`TRUNCATE ingestion_scopes CASCADE`,
	`DROP TABLE repository_retirements`,
	`DELETE FROM repository_retirements`,
	`UPDATE repository_retirements SET readmitted_at = now()`,
	`DELETE FROM fact_records`,
	`DELETE FROM scope_generations`,
	`INSERT INTO package_manifest_consumption_key_dirty_scopes (scope_id) VALUES ('denied')`,
	`SELECT setval('container_image_identity_activation_epoch_seq', 1)`,
	`SELECT content FROM content_files`,
	`SELECT file_count FROM repository_content_coverage_summaries`,
	`SELECT payload FROM fact_records`,
	`SELECT payload FROM fact_work_items`,
	`SELECT source_key FROM ingestion_scopes`,
	`UPDATE ingestion_scopes SET payload = '{}'::jsonb`,
	`INSERT INTO ingestion_scopes (scope_id) VALUES ('denied')`,
	`UPDATE scope_generations SET payload = '{}'::jsonb`,
	`SELECT payload FROM scope_generations`,
	`UPDATE fact_work_items SET payload = '{}'::jsonb`,
	`DELETE FROM fact_work_items`,
	`INSERT INTO fact_work_items (work_item_id) VALUES ('denied')`,
	`INSERT INTO container_image_identity_scope_state (scope_id, fencing_token) VALUES ('denied', 1)`,
	`UPDATE config_artifact_content_versions SET repo_id = 'denied'`,
	`INSERT INTO governance_audit_events (event_id) VALUES ('denied')`,
	`SELECT completed_at FROM admin_replay_requests`,
}

func requireRetirementSufficient(t *testing.T, db *liveDatabase, grants []mutation.Grant, auditRole, mode string) {
	t.Helper()
	p := "rs-" + strings.ReplaceAll(mode, "_", "")
	one, two, three := db.seedRetirement(t, p+"-a"), db.seedRetirement(t, p+"-b"), db.seedRetirement(t, p+"-c")
	inst, reader := meteredInstruments(t)
	mux := opMux(t, db, mutation.MountRepositoryRetirements, db.createRole(t, grants), auditRole, mode, inst)
	before := db.auditReasons(t)

	requireCompleted(t, "retire one repository", postAdmin(mux, retirementsRoute, retireBody(p+"-k1", one.name)), false, one)
	requireCompleted(t, "retire two repositories", postAdmin(mux, retirementsRoute, retireBody(p+"-k2", two.name, three.name)),
		false, two, three)
	for _, s := range []retirementSeed{one, two, three} {
		requireRetired(t, db, s)
		ledger := db.ledger(t, s)
		for table, want := range map[string]int{
			"ingestion_scopes": 2, "derived_ingestion_scopes": 1, "derived_fact_records": 1, "content_files": 1,
			"content_entities": 1, "repository_content_coverage_summaries": 1, "package_registry_identity_keys": 2,
			"relationship_generations": 1, "shared_projection_intents": 1, "supply_chain_impact_scope_pass_state": 1,
			"supply_chain_impact_asset_dirty_triggers": 1,
			// The cascade's SECURITY INVOKER fact_records trigger marked both
			// scopes, running as the table owner: the role holds no INSERT here.
			"package_manifest_consumption_key_dirty_scopes": 2,
		} {
			if ledger[table] != want {
				t.Fatalf("ledger of %s: %s = %d, want %d (ledger %v)", s.repo, table, ledger[table], want, ledger)
			}
		}
		t.Logf("%s ledger: %v", s.repo, ledger)
	}
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{"repository_retire_accepted": 3, "repository_retire_completed": 3})
	for outcome, want := range map[string]int64{"accepted": 3, "completed": 3, "failed": 0, "refused": 0, "blocked": 0} {
		if got := counterTotal(t, reader, retirementCounter, "outcome", outcome); got != want {
			t.Fatalf("%s{outcome=%s} = %d, want %d", retirementCounter, outcome, got, want)
		}
	}

	// A same-key re-post after completion finds no repository to retire and
	// opens nothing.
	again := requireReply(t, "re-post after completion", postAdmin(mux, retirementsRoute, retireBody(p+"-k1", one.name)),
		http.StatusBadRequest)
	if !strings.Contains(again.raw, "no repository matched") {
		t.Fatalf("re-post after completion: %s, want no repository matched", again.raw)
	}
	if tomb := db.tombstone(t, one); tomb != "complete/done" {
		t.Fatalf("re-post moved the tombstone to %s", tomb)
	}
}

// requireRetirementUnitNecessary removes one unit and posts one retirement
// through the traced mounted route under force_generic_plan. The route must
// answer 500 with 42501 recorded (42P01 for the schema unit), purge nothing,
// and leave no complete tombstone. It returns the stage that failed.
func requireRetirementUnitNecessary(t *testing.T, db *liveDatabase, grants []mutation.Grant, unit grantUnit, prefix string) string {
	t.Helper()
	s := db.seedRetirement(t, prefix)
	before := db.seededCounts(t, s)
	recorder := &sqlStateRecorder{}
	mux := tracedOpMux(t, db, mutation.MountRepositoryRetirements, db.createRole(t, withoutUnit(grants, unit)), recorder)
	label := unit.label(grants)
	reply := postAdmin(mux, retirementsRoute, retireBody(prefix+"-key", s.name))
	if reply.code != http.StatusInternalServerError {
		t.Fatalf("without %s the route answered %d (%s), want 500: the unit is not needed", label, reply.code, reply.raw)
	}
	states := []string{sqlStateDenied}
	if grants[unit.row].Kind == mutation.ObjectSchema {
		states = append(states, sqlStateUndefinedTable)
	}
	if !recorder.seen(states...) {
		t.Fatalf("without %s the route answered 500 but no statement failed with %v (recorded %v)", label, states, recorder.states)
	}
	requireNothingPurged(t, db, s, before)
	stage := db.retirementStage(t, s)
	t.Logf("without %s: denied at %s", label, stage)
	return stage
}

// requireCascadeTriggers walks the ON DELETE closure of every table the
// manifest deletes from and pins the user DELETE triggers on the cascaded
// children to the measured ones. The manifest holds no row for the four
// SECURITY DEFINER ones on any version. The SECURITY INVOKER one, on
// fact_records, runs as the table owner only on PostgreSQL 18 and later,
// where AFTER triggers fire as the role that was active when the trigger
// event was queued (the cascade's owner); before 18 it runs as the calling
// role and the manifest would need its rows. The test therefore fails fast
// below PostgreSQL 18 instead of reporting that gap as a missing grant. A
// SET NULL child would fire UPDATE triggers the same way; there is one, and
// it has none. Inherited partition-leaf trigger copies are excluded
// (t.tgparentid = 0): since the 524 cutover fact_records is partitioned
// and each leaf inherits the parent's triggers (the same function, eight
// copies), which would drown the pin in duplicates, while any leaf-only
// trigger attached directly to a partition leaf (tgparentid = 0) stays
// pinned; the cutover proof pins the propagation itself, and the 524
// cutover drops the fact_records_partition_delta_capture_trg row below
// for good.
func requireCascadeTriggers(t *testing.T, db *liveDatabase, grants []mutation.Grant) {
	t.Helper()
	var versionNum int
	if err := db.admin.QueryRowContext(db.ctx, `SELECT current_setting('server_version_num')::int`).Scan(&versionNum); err != nil {
		t.Fatalf("read server_version_num: %v", err)
	}
	if versionNum < 180000 {
		t.Fatalf("server_version_num = %d: the manifest relies on PostgreSQL 18 firing the cascaded fact_records AFTER trigger as the table owner; below 18 it needs the dirty-scope rows", versionNum)
	}
	var deleted []string
	for _, g := range grants {
		if g.Privilege == mutation.PrivilegeDelete {
			deleted = append(deleted, g.Table)
		}
	}
	rows, err := db.admin.QueryContext(db.ctx, `WITH RECURSIVE closure(rel, action) AS (
    SELECT c.conrelid, c.confdeltype FROM pg_constraint AS c
    WHERE c.contype = 'f' AND c.confdeltype IN ('c', 'n', 'd') AND c.confrelid::regclass::text = ANY($1)
  UNION
    SELECT c.conrelid, c.confdeltype FROM pg_constraint AS c JOIN closure ON c.confrelid = closure.rel
    WHERE c.contype = 'f' AND closure.action = 'c' AND c.confdeltype IN ('c', 'n', 'd')
)
SELECT closure.rel::regclass::text, closure.action::text, coalesce(t.tgname::text, ''), coalesce(p.prosecdef, FALSE),
       coalesce((t.tgtype & 8) <> 0, FALSE), coalesce((t.tgtype & 16) <> 0, FALSE)
FROM closure
LEFT JOIN pg_trigger AS t ON t.tgrelid = closure.rel AND NOT t.tgisinternal
  AND t.tgparentid = 0
LEFT JOIN pg_proc AS p ON p.oid = t.tgfoid`, deleted)
	if err != nil {
		t.Fatalf("walk the cascade closure: %v", err)
	}
	defer func() { _ = rows.Close() }()
	cascaded, setNull := map[string]bool{}, map[string]bool{}
	var deleteTriggers, setNullTriggers []string
	for rows.Next() {
		var rel, action, trigger string
		var secdef, onDelete, onUpdate bool
		if err := rows.Scan(&rel, &action, &trigger, &secdef, &onDelete, &onUpdate); err != nil {
			t.Fatalf("scan closure: %v", err)
		}
		if action == "c" {
			cascaded[rel] = true
			if trigger != "" && onDelete {
				deleteTriggers = append(deleteTriggers, fmt.Sprintf("%s.%s definer=%t", rel, trigger, secdef))
			}
			continue
		}
		setNull[rel] = true
		if trigger != "" && onUpdate {
			setNullTriggers = append(setNullTriggers, rel+"."+trigger)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("walk the cascade closure: %v", err)
	}
	slices.Sort(deleteTriggers)
	deleteTriggers = slices.Compact(deleteTriggers)
	want := []string{
		"fact_records.package_manifest_consumption_keys_dirty_delete definer=false",
		"graph_projection_phase_state.graph_projection_phase_state_domain_readiness_delete definer=true",
		"scope_generations.scope_generations_advisory_catalog_dirty_capture definer=true",
		"scope_generations.scope_generations_retention_row_count_cache_cleanup definer=true",
		"tenant_scope_grants.scanner_scope_grant_authority_epoch definer=true",
	}
	if !slices.Equal(deleteTriggers, want) {
		t.Fatalf("DELETE triggers on cascaded children = %v, want %v: reassess what they write as the table owner", deleteTriggers, want)
	}
	if got := slices.Sorted(maps.Keys(setNull)); !slices.Equal(got, []string{"fact_backfill_requests"}) || len(setNullTriggers) != 0 {
		t.Fatalf("SET NULL children %v with UPDATE triggers %v, want fact_backfill_requests with none", got, setNullTriggers)
	}
	var publicTables int
	if err := db.admin.QueryRowContext(db.ctx, `SELECT count(*) FROM pg_class AS c JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')`).Scan(&publicTables); err != nil {
		t.Fatalf("count public tables: %v", err)
	}
	t.Logf("cascade closure: server_version_num %d, %d tables reached by ON DELETE CASCADE from %d DELETE rows, %d tables in public",
		versionNum, len(cascaded), len(deleted), publicTables)
}
