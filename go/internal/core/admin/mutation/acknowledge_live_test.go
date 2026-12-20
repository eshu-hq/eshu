// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL least-privilege proof of the collector-failures acknowledge manifest through the mounted route, with the audit appender on the separate audit role: no INSERT or UPDATE trigger fires on the written tables; the manifest is sufficient under force_generic_plan, force_custom_plan and auto for a fresh acknowledgement, a same-key duplicate, a key reused on another target, a second key on the same target, an unknown or disabled instance, a scope with no failure, an instance whose projection is not current (500, nothing written) and an extension-hosted instance; every one of the 62 column units is necessary under force_generic_plan, shown by a 42501 on the operation pool and the durable state of its stage (resolve, claim, reclaim, upsert, finalize or duplicate load); configuration, the projection digest and version, failure text, deletes, ungranted ledger columns and the audit table are denied; disposable bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
)

// ackStage is the step of the acknowledge route a missing unit stops.
type ackStage string

const (
	stageResolve   ackStage = "resolve"
	stageClaim     ackStage = "claim"
	stageReclaim   ackStage = "reclaim"
	stageUpsert    ackStage = "upsert"
	stageFinalize  ackStage = "finalize"
	stageDuplicate ackStage = "duplicate load"
)

// ackUnitStage names the first statement that needs a unit: the instance
// and failure reads resolve the target, the ledger INSERT and its RETURNING
// created_at claim the key, the CAS reclaim UPDATE resets created_at and
// reason_code on stale in_progress rows, the acknowledgement upsert records it,
// the ledger UPDATE and its status predicate finalize it, and the remaining
// ledger columns load a duplicate's stored outcome.
func ackUnitStage(g mutation.Grant, column string) ackStage {
	switch g.Table {
	case "collector_terminal_failure_acknowledgements":
		return stageUpsert
	case "admin_replay_requests":
		switch {
		case g.Privilege == mutation.PrivilegeInsert || (g.Privilege == mutation.PrivilegeSelect && (column == "idempotency_key" || column == "created_at")):
			return stageClaim
		case g.Privilege == mutation.PrivilegeUpdate && (column == "created_at" || column == "reason_code"):
			return stageReclaim
		case g.Privilege == mutation.PrivilegeUpdate || column == "status":
			return stageFinalize
		}
		return stageDuplicate
	}
	return stageResolve
}

// TestCollectorFailuresAcknowledgeLeastPrivilegeLive proves the #320
// manifest against the production schema through the mounted route.
func TestCollectorFailuresAcknowledgeLeastPrivilegeLive(t *testing.T) {
	db := openLiveDatabase(t)
	grants := operationGrants(t, mutation.CollectorFailuresAcknowledge)
	auditRole := db.createRole(t, mutation.AuditAppendGrants())

	t.Run("trigger accounting", func(t *testing.T) { requireTriggerAccounting(t, db, grants) })

	for _, mode := range planModes {
		t.Run("sufficient/"+mode, func(t *testing.T) {
			requireAcknowledgeSufficient(t, db, grants, auditRole, mode)
		})
	}

	for i, unit := range columnUnits(grants) {
		t.Run("necessary/"+unit.label(grants), func(t *testing.T) {
			requireAcknowledgeUnitNecessary(t, db, grants, auditRole, unit, fmt.Sprintf("n%02d", i))
		})
	}

	t.Run("denied outside the manifest", func(t *testing.T) {
		opPool := db.rolePool(t, db.createRole(t, grants), minimalityMode)
		auditPool := db.rolePool(t, auditRole, minimalityMode)
		if _, err := opPool.ExecContext(db.ctx, `SELECT status, scope_id FROM workflow_work_items LIMIT 1`); err != nil {
			t.Fatalf("operation role cannot read a granted column: %v", err)
		}
		for _, stmt := range []string{
			`SELECT configuration FROM collector_instances`,
			`SELECT projection_source_sha256 FROM collector_instances`,
			`SELECT projection_version FROM collector_instances`,
			`SELECT * FROM collector_instances`,
			`SELECT last_failure_message FROM workflow_work_items`,
			`SELECT last_failure_status_code FROM workflow_work_items`,
			`UPDATE workflow_work_items SET status = 'pending'`,
			`DELETE FROM collector_terminal_failure_acknowledgements`,
			`UPDATE collector_terminal_failure_acknowledgements SET collector_kind = 'x'`,
			`DELETE FROM admin_replay_requests`,
			`SELECT reason_code FROM admin_replay_requests`,
			`SELECT completed_at FROM admin_replay_requests`,
			`UPDATE admin_replay_requests SET idempotency_key = 'denied'`,
			`INSERT INTO governance_audit_events (event_id) VALUES ('denied')`,
			`SELECT event_id FROM governance_audit_events`,
		} {
			_, err := opPool.ExecContext(db.ctx, stmt)
			if got := sqlState(err); got != sqlStateDenied {
				t.Fatalf("operation role %q: SQLSTATE %q (err %v), want %s", stmt, got, err, sqlStateDenied)
			}
		}
		if _, err := auditPool.ExecContext(db.ctx, `SELECT reason FROM collector_terminal_failure_acknowledgements`); sqlState(err) != sqlStateDenied {
			t.Fatalf("audit role read the acknowledgement table: err %v, want SQLSTATE %s", err, sqlStateDenied)
		}
	})

	t.Run("missing grant over HTTP", func(t *testing.T) {
		seed := db.seedFailures(t, "h")
		short := withoutUnit(grants, findUnit(t, grants, "collector_terminal_failure_acknowledgements", mutation.PrivilegeInsert, "reason"))
		mux := ackMux(t, db, db.createRole(t, short), auditRole, minimalityMode, nil)
		before := db.auditReasons(t)
		if code, body := postAck(t, mux, seed.live, seed.scopeA, "h-key"); code != http.StatusInternalServerError {
			t.Fatalf("missing grant answered %d (%s), want 500", code, body)
		}
		if n := db.ackRowCount(t, seed.live); n != 0 {
			t.Fatalf("missing grant wrote %d acknowledgement rows, want 0", n)
		}
		if got := db.ledgerKeyStatus(t, "h-key"); got != "in_progress" {
			t.Fatalf("ledger row after a failed upsert = %q, want in_progress", got)
		}
		requireAuditDelta(t, before, db.auditReasons(t), map[string]int{"ack_failed": 1})
	})
}

// requireAcknowledgeSufficient runs every answer the route gives under one
// plan mode with the full manifest.
func requireAcknowledgeSufficient(t *testing.T, db *liveDatabase, grants []mutation.Grant, auditRole, mode string) {
	t.Helper()
	prefix := "s-" + strings.ReplaceAll(mode, "_", "")
	seed := db.seedFailures(t, prefix)
	mux := ackMux(t, db, db.createRole(t, grants), auditRole, mode, nil)
	before := db.auditReasons(t)
	k1, k2, k3 := prefix+"-k1", prefix+"-k2", prefix+"-k3"
	for _, c := range []struct {
		name, instance, scope, key string
		status                     int
		result                     string
	}{
		{"fresh", seed.live, seed.scopeA, k1, http.StatusOK, "acknowledged"},
		{"same-key duplicate", seed.live, seed.scopeA, k1, http.StatusOK, "duplicate"},
		{"same key on another target", seed.live, seed.scopeB, k1, http.StatusConflict, ""},
		{"second key on the same target", seed.live, seed.scopeA, k2, http.StatusOK, "acknowledged"},
		{"unknown instance", prefix + "-nope", seed.scopeA, prefix + "-k4", http.StatusNotFound, ""},
		{"disabled instance", seed.off, seed.scopeA, prefix + "-k5", http.StatusNotFound, ""},
		{"scope with no failure", seed.live, seed.scopeNone, prefix + "-k6", http.StatusUnprocessableEntity, ""},
		{"projection not current", seed.stale, seed.scopeA, prefix + "-k7", http.StatusInternalServerError, ""},
		{"extension-hosted instance", seed.hosted, seed.scopeHosted, k3, http.StatusOK, "acknowledged"},
	} {
		code, body := postAck(t, mux, c.instance, c.scope, c.key)
		if code != c.status {
			t.Fatalf("%s: status %d (%s), want %d", c.name, code, body, c.status)
		}
		if c.result == "" {
			continue
		}
		var payload struct {
			Status          string `json:"status"`
			Acknowledgement struct {
				FailureClass string `json:"failure_class"`
			} `json:"acknowledgement"`
		}
		if err := json.Unmarshal([]byte(body), &payload); err != nil || payload.Status != c.result {
			t.Fatalf("%s: body %s, want status %q (decode err %v)", c.name, body, c.result, err)
		}
		if c.instance == seed.hosted && payload.Acknowledgement.FailureClass != collector.ExtensionDefinedFailureToken {
			t.Fatalf("%s: failure_class %q, want %q", c.name, payload.Acknowledgement.FailureClass, collector.ExtensionDefinedFailureToken)
		}
	}
	if n := db.ackRowCount(t, seed.live); n != 1 {
		t.Fatalf("live instance has %d acknowledgement rows, want 1 (the second key replaced the first)", n)
	}
	if n, status := db.ackRowCount(t, seed.stale), db.ledgerKeyStatus(t, prefix+"-k7"); n != 0 || status != "" {
		t.Fatalf("not-current instance: %d acknowledgement rows, ledger %q; want nothing written and the key unused", n, status)
	}
	for _, key := range []string{k1, k2, k3} {
		if got := db.ledgerKeyStatus(t, key); got != "completed" {
			t.Fatalf("ledger %s = %q, want completed", key, got)
		}
	}
	requireAuditDelta(t, before, db.auditReasons(t), map[string]int{
		"ack_recorded":                    3,
		"ack_idempotent_replay":           1,
		"ack_idempotency_key_reused":      1,
		"ack_refused_instance_not_found":  2,
		"ack_refused_no_terminal_failure": 1,
		"ack_failed":                      1,
	})
}

// requireAcknowledgeUnitNecessary removes one unit and drives the route:
// the operation pool must record a 42501 (42P01 for the schema unit) and the
// durable state must be the one the unit's stage leaves.
func requireAcknowledgeUnitNecessary(t *testing.T, db *liveDatabase, grants []mutation.Grant, auditRole string, unit grantUnit, prefix string) {
	t.Helper()
	seed := db.seedFailures(t, prefix)
	tracer := &sqlStateRecorder{}
	mux := ackMux(t, db, db.createRole(t, withoutUnit(grants, unit)), auditRole, minimalityMode, tracer)
	key := prefix + "-key"
	stage := ackUnitStage(grants[unit.row], unit.column)
	if stage == stageReclaim {
		sum := sha256.Sum256([]byte("collector_failure_ack\x00" + failureKind + "\x00" + seed.live + "\x00" + seed.scopeA))
		fp := hex.EncodeToString(sum[:])
		db.exec(`INSERT INTO admin_replay_requests (idempotency_key, request_fingerprint, status, created_at)
VALUES ($1, $2, 'in_progress', $3)`, key, fp, time.Now().UTC().Add(-2*time.Hour))
	}
	before := db.auditReasons(t)
	code, body := postAck(t, mux, seed.live, seed.scopeA, key)
	want := map[ackStage]int{stageDuplicate: http.StatusOK}[stage]
	if want == 0 {
		want = http.StatusInternalServerError
	}
	if code != want {
		t.Fatalf("without %s (stage %s): status %d (%s), want %d", unit.label(grants), stage, code, body, want)
	}
	acks, ledger, after := db.ackRowCount(t, seed.live), db.ledgerKeyStatus(t, key), db.auditReasons(t)
	switch stage {
	case stageResolve:
		requireAckState(t, unit.label(grants), acks, ledger, 0, "")
		requireAuditDelta(t, before, after, map[string]int{"ack_failed": 1})
	case stageClaim:
		requireAckState(t, unit.label(grants), acks, ledger, 0, "")
		requireAuditDelta(t, before, after, nil)
	case stageReclaim:
		requireAckState(t, unit.label(grants), acks, ledger, 0, "in_progress")
		requireAuditDelta(t, before, after, nil)
	case stageUpsert:
		requireAckState(t, unit.label(grants), acks, ledger, 0, "in_progress")
		requireAuditDelta(t, before, after, map[string]int{"ack_failed": 1})
		if code, body := postAck(t, mux, seed.live, seed.scopeA, key); code != http.StatusConflict {
			t.Fatalf("same-key retry after a failed upsert: %d (%s), want 409", code, body)
		}
	case stageFinalize:
		requireAckState(t, unit.label(grants), acks, ledger, 1, "in_progress")
		requireAuditDelta(t, before, after, nil)
	case stageDuplicate:
		requireAckState(t, unit.label(grants), acks, ledger, 1, "completed")
		if code, body := postAck(t, mux, seed.live, seed.scopeA, key); code != http.StatusInternalServerError {
			t.Fatalf("duplicate without %s: %d (%s), want 500", unit.label(grants), code, body)
		}
	}
	allowed := []string{sqlStateDenied}
	if grants[unit.row].Kind == mutation.ObjectSchema {
		allowed = append(allowed, sqlStateUndefinedTable)
	}
	if !tracer.seen(allowed...) {
		t.Fatalf("without %s the operation pool recorded no SQLSTATE in %v: the unit is not needed", unit.label(grants), allowed)
	}
}

func requireAckState(t *testing.T, label string, acks int, ledger string, wantAcks int, wantLedger string) {
	t.Helper()
	if acks != wantAcks || ledger != wantLedger {
		t.Fatalf("without %s: %d acknowledgement rows and ledger %q, want %d and %q", label, acks, ledger, wantAcks, wantLedger)
	}
}

// ackMux mounts the operation over a pool running as opRole (traced by
// tracer when set) and an audit appender over a pool running as auditRole.
func ackMux(t *testing.T, db *liveDatabase, opRole, auditRole, mode string, tracer pgx.QueryTracer) *http.ServeMux {
	t.Helper()
	auditStore := query.CoreGovernanceAuditStore(db.rolePool(t, auditRole, mode), nil, nil)
	opPool := db.tracedRolePool(t, opRole, mode, tracer)
	mux := http.NewServeMux()
	if err := mutation.MountCollectorFailuresAcknowledge(mux, mutation.Deps{DB: opPool, Audit: query.CoreGovernanceAuditAppender(auditStore)}); err != nil {
		t.Fatalf("mount: %v", err)
	}
	return mux
}

func postAck(t *testing.T, mux *http.ServeMux, instance, scope, key string) (int, string) {
	t.Helper()
	body := fmt.Sprintf(`{"collector_kind":%q,"instance_id":%q,"scope_id":%q,"reason":"least-privilege proof","idempotency_key":%q}`,
		failureKind, instance, scope, key)
	req := httptest.NewRequest(http.MethodPost, acknowledgeRoute, strings.NewReader(body))
	req = req.WithContext(query.ContextWithSharedAuthContext(req.Context()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}
