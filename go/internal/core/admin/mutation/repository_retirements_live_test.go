// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL least-privilege proof of the admin repository retirement manifest: the manifest marks and fences one and two repositories through the mounted route under force_generic_plan, force_custom_plan and auto with a separate audit role and the outcome counter, returning 202 retiring with nothing purged; every unit, the sequence USAGE row included, is necessary under force_generic_plan with the denied stage read from durable state; statements outside it are denied; every write trigger is accounted for and the only DELETE row is the fence reindex delete; a denied catalog, mark or fence statement answers 500 and a same-key re-post resumes it to retiring, a different key against an open tombstone answers 409; six concurrent posts of one key converge to one open fenced tombstone with no deadlock; the schema probe sees the sequence row; disposable bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"fmt"
	"net/http"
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
// pending, claimed or running, so none fires. Every other write trigger
// on ingestion_scopes and scope_generations is SECURITY DEFINER.
var retirementTriggerExemptions = map[string]triggerExemption{
	"fact_work_items.fact_work_items_cross_scope_completion":                 {kind: exemptWhen, def: crossScopeCompletionDef},
	"fact_work_items.fact_work_items_enforce_cross_scope_interest_unbounded": {kind: exemptWhen, def: enforceCrossScopeInterestDef},
	"fact_work_items.fact_work_items_enforce_cross_scope_required_replay":    {kind: exemptWhen, def: enforceCrossScopeReplayDef},
	"ingestion_scopes.ingestion_scopes_advisory_catalog_dirty_capture":       {kind: exemptDefiner},
	"ingestion_scopes.ingestion_scopes_winners_dirty_capture":                {kind: exemptDefiner},
	"ingestion_scopes.scanner_advisory_scope_authority_epoch":                {kind: exemptDefiner},
	"scope_generations.scope_generations_advisory_catalog_dirty_capture":     {kind: exemptDefiner},
}

// TestRepositoryRetirementsLeastPrivilegeLive proves the #333 manifest
// against the production schema: enough to mark and fence through the
// mounted route in every plan mode, every unit necessary, nothing outside
// it usable, every write trigger accounted for, and the failure and resume
// paths observable from durable state.
func TestRepositoryRetirementsLeastPrivilegeLive(t *testing.T) {
	db := openLiveDatabase(t)
	grants := operationGrants(t, mutation.RepositoryRetirements)
	auditRole := db.createRole(t, mutation.AuditAppendGrants())

	t.Run("trigger accounting", func(t *testing.T) {
		requireWriteTriggersAccounted(t, db, grants, retirementTriggerExemptions)
	})

	t.Run("only fence delete row", func(t *testing.T) {
		for _, g := range grants {
			if g.Privilege == mutation.PrivilegeDelete && g.Table != "repository_reindex_requests" {
				t.Fatalf("handoff manifest holds DELETE on %s; only the fence reindex delete is allowed", g.Table)
			}
		}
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
// content payloads. Since #10822 S1 the in-fence capture reads the active
// generations' repository fact payloads, so fact_records payload is a
// granted residual (repository-retirements.md), not a denial.
var retirementDenied = []string{
	`DELETE FROM ingestion_scopes`,
	`DELETE FROM content_files`,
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
	befores := map[string]map[string]int{}
	for _, s := range []retirementSeed{one, two, three} {
		befores[s.repo] = db.seededCounts(t, s)
	}
	inst, reader := meteredInstruments(t)
	mux := opMux(t, db, mutation.MountRepositoryRetirements, db.createRole(t, grants), auditRole, mode, inst)
	before := db.auditReasons(t)

	requireCompleted(t, "retire one repository", postAdmin(mux, retirementsRoute, retireBody(p+"-k1", one.name)), false, one)
	requireCompleted(t, "retire two repositories", postAdmin(mux, retirementsRoute, retireBody(p+"-k2", two.name, three.name)),
		false, two, three)
	for _, s := range []retirementSeed{one, two, three} {
		requireFencedRetiring(t, db, s, befores[s.repo])
	}
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{"repository_retire_accepted": 3, "repository_retire_retiring": 3})
	for outcome, want := range map[string]int64{"accepted": 3, "retiring": 3, "failed": 0, "refused": 0} {
		if got := counterTotal(t, reader, retirementCounter, "outcome", outcome); got != want {
			t.Fatalf("%s{outcome=%s} = %d, want %d", retirementCounter, outcome, got, want)
		}
	}

	// A same-key re-post resumes the open fenced tombstone to retiring again.
	requireCompleted(t, "re-post same key", postAdmin(mux, retirementsRoute, retireBody(p+"-k1", one.name)), true, one)
	if tomb := db.tombstone(t, one); tomb != "pending/fenced" {
		t.Fatalf("re-post moved the tombstone to %s", tomb)
	}
}

// requireRetirementUnitNecessary removes one unit and posts one retirement
// through the traced mounted route under force_generic_plan. The route must
// answer 500 with 42501 recorded (42P01 for the schema unit), purge nothing,
// and leave no fenced-complete tombstone. It returns the stage that failed.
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
