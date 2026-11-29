// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL least-privilege proof of the governance audit-append manifest: an insert and its ON CONFLICT replay succeed under force_generic_plan, force_custom_plan and auto; every column unit is necessary under force_generic_plan; reads of other columns, UPDATE and DELETE are denied; disposable bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query"
	adminaudit "github.com/eshu-hq/eshu/go/internal/query/admin/audit"
)

// TestAuditAppendLeastPrivilegeLive proves the audit role manifest through
// core's governance audit store: an append and its duplicate succeed in
// every plan mode, nothing in the manifest is removable, and the role can
// neither read other columns nor change or delete rows.
func TestAuditAppendLeastPrivilegeLive(t *testing.T) {
	db := openLiveDatabase(t)
	grants := mutation.AuditAppendGrants()

	for _, mode := range planModes {
		t.Run("sufficient/"+mode, func(t *testing.T) {
			appender := auditAppender(t, db, db.createRole(t, grants), mode)
			event := auditEvent("corr:sufficient-" + mode)
			for attempt := 1; attempt <= 2; attempt++ {
				if err := appender.Append(db.ctx, []governanceaudit.Event{event}); err != nil {
					t.Fatalf("append attempt %d: %v", attempt, err)
				}
			}
			if n := db.auditRows(t, event.CorrelationID); n != 1 {
				t.Fatalf("insert plus conflict replay left %d rows, want 1", n)
			}
		})
	}

	for i, unit := range columnUnits(grants) {
		t.Run("necessary/"+unit.label(grants), func(t *testing.T) {
			appender := auditAppender(t, db, db.createRole(t, withoutUnit(grants, unit)), minimalityMode)
			event := auditEvent(fmt.Sprintf("corr:necessary-%02d", i))
			err := appender.Append(db.ctx, []governanceaudit.Event{event})
			got := sqlState(err)
			if got != sqlStateDenied && (got != sqlStateUndefinedTable || grants[unit.row].Kind != mutation.ObjectSchema) {
				t.Fatalf("append without %s: SQLSTATE %q (err %v), want %s: the unit is not needed",
					unit.label(grants), got, err, sqlStateDenied)
			}
			if n := db.auditRows(t, event.CorrelationID); n != 0 {
				t.Fatalf("denied append left %d rows", n)
			}
		})
	}

	t.Run("denied outside the manifest", func(t *testing.T) {
		pool := db.rolePool(t, db.createRole(t, grants), minimalityMode)
		if _, err := pool.ExecContext(db.ctx, `SELECT event_id FROM governance_audit_events LIMIT 1`); err != nil {
			t.Fatalf("audit role cannot read the conflict-target column: %v", err)
		}
		for _, stmt := range []string{
			`SELECT actor_class FROM governance_audit_events`,
			`SELECT * FROM governance_audit_events`,
			`UPDATE governance_audit_events SET decision = 'denied'`,
			`DELETE FROM governance_audit_events`,
		} {
			_, err := pool.ExecContext(db.ctx, stmt)
			if got := sqlState(err); got != sqlStateDenied {
				t.Fatalf("audit role %q: SQLSTATE %q (err %v), want %s", stmt, got, err, sqlStateDenied)
			}
		}
	})
}

// auditAppender builds core's governance audit appender over a pool running
// as role.
func auditAppender(t *testing.T, db *liveDatabase, role, mode string) query.GovernanceAuditAppender {
	t.Helper()
	appender := query.CoreGovernanceAuditAppender(query.CoreGovernanceAuditStore(db.rolePool(t, role, mode), nil, nil))
	if appender == nil {
		t.Fatal("core governance audit store does not append")
	}
	return appender
}

// auditEvent is the event the retire-unclaimed handler appends for a shared
// principal, under a caller-chosen correlation id.
func auditEvent(correlationID string) governanceaudit.Event {
	return governanceaudit.Event{
		Type:          governanceaudit.EventTypeAdminRecoveryAction,
		ActorClass:    governanceaudit.ActorClassSharedToken,
		ActorIDHash:   adminaudit.SharedActorIDHash,
		ScopeClass:    governanceaudit.ScopeClassAdmin,
		Decision:      governanceaudit.DecisionAllowed,
		ReasonCode:    "retire_unclaimed_accepted",
		CorrelationID: correlationID,
		OccurredAt:    time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC),
	}
}

// auditRows counts governance audit rows with one correlation id.
func (db *liveDatabase) auditRows(t *testing.T, correlationID string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(db.ctx, 30*time.Second)
	defer cancel()
	var n int
	if err := db.admin.QueryRowContext(ctx,
		`SELECT count(*) FROM governance_audit_events WHERE correlation_id = $1`, correlationID,
	).Scan(&n); err != nil {
		t.Fatalf("count audit rows: %v", err)
	}
	return n
}
