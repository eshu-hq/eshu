// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11135 disposable PostgreSQL 18 least-privilege proof of the nvd_baseline_trip_close manifest: verifies absent-row nothing_to_close, ineligible 422 refusal with close_refused metric and denied audit, eligible 200 close with closed metric and allowed audit, repeat nothing_to_close, concurrent revision-CAS race, necessity of every column unit under force_generic_plan, zero write triggers against pg_trigger, denied statements outside the manifest, HTTP 500 on missing grant without state change or audit, and ProbeSchema compatibility
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	coordvuln "github.com/eshu-hq/eshu/go/internal/coordinator/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestNVDBaselineTripCloseLeastPrivilegeLive proves the #11135 manifest
// against the production schema: sufficient through the mounted route under
// every plan_cache_mode with a separate audit role and metered instruments,
// every column unit necessary under force_generic_plan, every write trigger
// accounted for against pg_trigger, statements outside the manifest denied,
// and ProbeSchema compatibility verified.
func TestNVDBaselineTripCloseLeastPrivilegeLive(t *testing.T) {
	db := openLiveDatabase(t)
	grants := operationGrants(t, mutation.NVDBaselineTripClose)
	auditRole := db.createRole(t, mutation.AuditAppendGrants())

	t.Run("trigger accounting", func(t *testing.T) {
		requireWriteTriggersAccounted(t, db, grants, nil)
	})

	for _, mode := range planModes {
		t.Run("sufficient/"+mode, func(t *testing.T) {
			requireNVDBaselineTripCloseSufficient(t, db, grants, auditRole, mode)
		})
	}

	units := columnUnits(grants)
	t.Logf("nvd_baseline_trip_close manifest: %d rows, %d units", len(grants), len(units))
	for i, unit := range units {
		t.Run("necessary/"+unit.label(grants), func(t *testing.T) {
			runID := fmt.Sprintf("nvd-close-min-%02d-%s", i, randomHex(t, 4))
			sampledAt := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
			db.seedNVDBaselineTripLatch(t, runID, true, 2, true, 6, true, 1, sampledAt, 8)
			pool := db.rolePool(t, db.createRole(t, withoutUnit(grants, unit)), minimalityMode)
			pgStore := query.NewPostgresAdminStore(pool, nil)
			provider, ok := pgStore.(admin.NVDBaselineTripLatchProvider)
			if !ok {
				t.Fatal("query.NewPostgresAdminStore does not implement admin.NVDBaselineTripLatchProvider")
			}
			latchStore := provider.NVDBaselineTripLatchStore()
			requireFirstDenial(t, unit.label(grants), grants[unit.row].Kind == mutation.ObjectSchema, []storeStep{{
				name: "close",
				run: func() error {
					_, err := coordvuln.CloseNVDBaselineTrip(db.ctx, latchStore, runID)
					return err
				},
				unchanged: func(t *testing.T) {
					row := db.readNVDBaselineTripLatch(t, runID)
					if !row.open || row.revision != 8 || !row.reEnableEligible || row.softQuietStreak != 1 {
						t.Fatalf("denied close changed latch row: %+v", row)
					}
				},
			}})
		})
	}

	t.Run("denied outside the manifest", func(t *testing.T) {
		opPool := db.rolePool(t, db.createRole(t, grants), minimalityMode)
		auditPool := db.rolePool(t, auditRole, minimalityMode)
		if _, err := opPool.ExecContext(db.ctx, `SELECT open, revision FROM vulnerability_nvd_baseline_trip_latches LIMIT 1`); err != nil {
			t.Fatalf("nvd_baseline_trip_close role cannot read granted columns: %v", err)
		}
		requireDenied(t, db, opPool, "nvd_baseline_trip_close role", []string{
			`INSERT INTO vulnerability_nvd_baseline_trip_latches
				(baseline_run_id, open, consecutive_high, page, re_enable_samples, re_enable_eligible, soft_quiet_streak, sampled_at, revision, updated_at)
				VALUES ('denied', true, 0, false, 0, false, 0, now(), 1, now())`,
			`DELETE FROM vulnerability_nvd_baseline_trip_latches WHERE baseline_run_id = 'denied'`,
			`SELECT updated_at FROM vulnerability_nvd_baseline_trip_latches`,
			`SELECT * FROM vulnerability_nvd_baseline_trip_latches`,
			`UPDATE vulnerability_nvd_baseline_trip_latches SET baseline_run_id = 'denied'`,
			`INSERT INTO governance_audit_events (event_id) VALUES ('denied')`,
			`SELECT 1 FROM admin_replay_requests`,
			`SELECT 1 FROM fact_work_items`,
		})
		if _, err := auditPool.ExecContext(db.ctx, `SELECT open FROM vulnerability_nvd_baseline_trip_latches LIMIT 1`); sqlState(err) != sqlStateDenied {
			t.Fatalf("audit role read vulnerability_nvd_baseline_trip_latches: err %v, want SQLSTATE %s", err, sqlStateDenied)
		}
	})

	t.Run("missing grant over HTTP", func(t *testing.T) {
		runID := "nvd-close-http-denied-" + randomHex(t, 4)
		sampledAt := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
		db.seedNVDBaselineTripLatch(t, runID, true, 2, true, 6, true, 1, sampledAt, 8)
		short := withoutUnit(grants, findUnit(t, grants, "vulnerability_nvd_baseline_trip_latches", mutation.PrivilegeUpdate, "open"))
		mux := opMux(t, db, mutation.MountNVDBaselineTripClose, db.createRole(t, short), auditRole, minimalityMode, nil)
		before := db.auditReasons(t)
		requireReply(t, "missing UPDATE(open) over HTTP", postAdmin(mux, nvdBaselineTripCloseRoute, map[string]any{
			"baseline_run_id": runID,
			"actor":           "oncall-alice",
			"reason":          "six quiet hours confirmed",
		}), http.StatusInternalServerError)
		row := db.readNVDBaselineTripLatch(t, runID)
		if !row.open || row.revision != 8 {
			t.Fatalf("failed HTTP close mutated latch row: %+v", row)
		}
		if after := db.auditReasons(t); !maps.Equal(before, after) {
			t.Fatalf("failed HTTP close appended audit rows: before %v after %v", before, after)
		}
	})

	t.Run("schema probe", func(t *testing.T) {
		requireFindings(t, db.probeAs(t, probedGrants(grants), grants), mutation.SchemaCompatible)
		openUpdate := findUnit(t, grants, "vulnerability_nvd_baseline_trip_latches", mutation.PrivilegeUpdate, "open")
		requireFindings(t, db.probeAs(t, probedGrants(withoutUnit(grants, openUpdate)), grants), mutation.SchemaIncompatible,
			mutation.SchemaFinding{
				Kind: mutation.FindingPrivilegeMissing, Schema: "public",
				Relation: "vulnerability_nvd_baseline_trip_latches", Column: "open",
				Privilege: mutation.PrivilegeUpdate,
			})
	})
}

type nvdBaselineTripLatchSnapshot struct {
	open             bool
	consecutiveHigh  int
	page             bool
	reEnableSamples  int
	reEnableEligible bool
	softQuietStreak  int
	sampledAt        time.Time
	revision         int64
}

func (db *liveDatabase) seedNVDBaselineTripLatch(
	t *testing.T,
	runID string,
	open bool,
	consecutiveHigh int,
	page bool,
	reEnableSamples int,
	reEnableEligible bool,
	softQuietStreak int,
	sampledAt time.Time,
	revision int64,
) {
	t.Helper()
	db.exec(`INSERT INTO vulnerability_nvd_baseline_trip_latches
		(baseline_run_id, open, consecutive_high, page, re_enable_samples, re_enable_eligible, soft_quiet_streak, sampled_at, revision, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, now())`,
		runID, open, consecutiveHigh, page, reEnableSamples, reEnableEligible, softQuietStreak, sampledAt.UTC(), revision)
}

func (db *liveDatabase) readNVDBaselineTripLatch(t *testing.T, runID string) nvdBaselineTripLatchSnapshot {
	t.Helper()
	var s nvdBaselineTripLatchSnapshot
	if err := db.admin.QueryRowContext(db.ctx, `SELECT open, consecutive_high, page, re_enable_samples, re_enable_eligible, soft_quiet_streak, sampled_at, revision
		FROM vulnerability_nvd_baseline_trip_latches WHERE baseline_run_id = $1`, runID).
		Scan(&s.open, &s.consecutiveHigh, &s.page, &s.reEnableSamples, &s.reEnableEligible, &s.softQuietStreak, &s.sampledAt, &s.revision); err != nil {
		t.Fatalf("read latch %s: %v", runID, err)
	}
	s.sampledAt = s.sampledAt.UTC()
	return s
}

func requireNVDBaselineTripCloseSufficient(t *testing.T, db *liveDatabase, grants []mutation.Grant, auditRole, mode string) {
	t.Helper()
	prefix := "nvd-" + strings.ReplaceAll(mode, "_", "") + "-" + randomHex(t, 4)
	inst, reader := meteredInstruments(t)
	mux := opMux(t, db, mutation.MountNVDBaselineTripClose, db.createRole(t, grants), auditRole, mode, inst)
	before := db.auditReasons(t)

	// 1. Missing latch row -> 200 nothing_to_close without writing a row.
	missingID := prefix + "-missing"
	missing := requireReply(t, "absent latch", postAdmin(mux, nvdBaselineTripCloseRoute, map[string]any{
		"baseline_run_id": missingID,
		"actor":           "oncall-alice",
		"reason":          "operator check on absent run",
	}), http.StatusOK)
	if missing.body["status"] != "nothing_to_close" || missing.body["outcome"] != "nothing" {
		t.Fatalf("absent latch reply = %s, want nothing_to_close/nothing", missing.raw)
	}
	var missingExists bool
	if err := db.admin.QueryRowContext(db.ctx, `SELECT EXISTS (SELECT 1 FROM vulnerability_nvd_baseline_trip_latches WHERE baseline_run_id = $1)`, missingID).Scan(&missingExists); err != nil {
		t.Fatalf("check absent latch existence: %v", err)
	}
	if missingExists {
		t.Fatalf("absent latch close unexpectedly inserted a row for %s", missingID)
	}

	// 2. Open, ineligible latch -> 422 refused, close_refused metric, row untouched.
	ineligibleID := prefix + "-ineligible"
	sampledAt := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	db.seedNVDBaselineTripLatch(t, ineligibleID, true, 2, true, 3, false, 0, sampledAt, 5)
	refused := requireReply(t, "ineligible latch", postAdmin(mux, nvdBaselineTripCloseRoute, map[string]any{
		"baseline_run_id": ineligibleID,
		"actor":           "oncall-alice",
		"reason":          "early close attempt",
	}), http.StatusUnprocessableEntity)
	if refused.body["status"] != "refused" || refused.body["outcome"] != "refused" {
		t.Fatalf("ineligible latch reply = %s, want refused/refused", refused.raw)
	}
	if row := db.readNVDBaselineTripLatch(t, ineligibleID); !row.open || row.revision != 5 || row.reEnableSamples != 3 {
		t.Fatalf("ineligible latch changed after 422: %+v", row)
	}

	// 3. Open, eligible latch -> 200 closed, closed metric, row zeroed and revision bumped.
	eligibleID := prefix + "-eligible"
	db.seedNVDBaselineTripLatch(t, eligibleID, true, 2, true, 6, true, 2, sampledAt, 8)
	cleared := requireReply(t, "eligible latch", postAdmin(mux, nvdBaselineTripCloseRoute, map[string]any{
		"baseline_run_id": eligibleID,
		"actor":           "oncall-alice",
		"reason":          "six quiet hours confirmed",
	}), http.StatusOK)
	if cleared.body["status"] != "closed" || cleared.body["outcome"] != "cleared" {
		t.Fatalf("eligible latch reply = %s, want closed/cleared", cleared.raw)
	}
	row := db.readNVDBaselineTripLatch(t, eligibleID)
	if row.open || row.consecutiveHigh != 0 || row.page || row.reEnableSamples != 0 ||
		row.reEnableEligible || row.softQuietStreak != 0 || !row.sampledAt.Equal(sampledAt) || row.revision != 9 {
		t.Fatalf("cleared latch row = %+v, want shut zeroed state at revision 9 and sampled_at %s", row, sampledAt)
	}

	// 4. Repeat close on shut latch -> 200 nothing_to_close, revision unchanged.
	repeat := requireReply(t, "repeat on shut latch", postAdmin(mux, nvdBaselineTripCloseRoute, map[string]any{
		"baseline_run_id": eligibleID,
		"actor":           "oncall-alice",
		"reason":          "repeat close check",
	}), http.StatusOK)
	if repeat.body["status"] != "nothing_to_close" || repeat.body["outcome"] != "nothing" {
		t.Fatalf("repeat close reply = %s, want nothing_to_close/nothing", repeat.raw)
	}
	if after := db.readNVDBaselineTripLatch(t, eligibleID); after.revision != 9 {
		t.Fatalf("repeat close changed revision: got %d, want 9", after.revision)
	}

	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{
		"nvd_baseline_trip_close_nothing":              2,
		"nvd_baseline_trip_close_refused_not_eligible": 1,
		"nvd_baseline_trip_close_cleared":              1,
	})
	if got := counterTotal(t, reader, "eshu_dp_nvd_baseline_trip_transitions_total", "transition", telemetry.NVDBaselineTripCloseRefused); got != 1 {
		t.Fatalf("close_refused transition counter = %d, want 1", got)
	}
	if got := counterTotal(t, reader, "eshu_dp_nvd_baseline_trip_transitions_total", "transition", telemetry.NVDBaselineTripClosed); got != 1 {
		t.Fatalf("closed transition counter = %d, want 1", got)
	}

	// 5. Concurrent closes race on the revision CAS: exactly one clears.
	raceID := prefix + "-race"
	db.seedNVDBaselineTripLatch(t, raceID, true, 2, true, 6, true, 0, sampledAt, 8)
	replies := concurrentPosts(mux, nvdBaselineTripCloseRoute, map[string]any{
		"baseline_run_id": raceID,
		"actor":           "oncall-race",
		"reason":          "concurrent close race proof",
	}, 8)
	clearedCount := 0
	for _, r := range replies {
		switch {
		case r.code == http.StatusOK && r.body["status"] == "closed":
			clearedCount++
		case r.code == http.StatusConflict:
		case r.code == http.StatusOK && r.body["status"] == "nothing_to_close":
		default:
			t.Fatalf("unexpected concurrent close reply: code=%d body=%s", r.code, r.raw)
		}
	}
	if clearedCount != 1 {
		t.Fatalf("concurrent closes cleared = %d, want exactly 1 (replies=%+v)", clearedCount, replies)
	}
	if raced := db.readNVDBaselineTripLatch(t, raceID); raced.open || raced.revision != 9 {
		t.Fatalf("raced latch row = %+v, want shut at revision 9", raced)
	}
}
