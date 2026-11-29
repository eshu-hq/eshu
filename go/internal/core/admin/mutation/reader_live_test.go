// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL least-privilege proof of the collector-failure read manifest: NewCollectorFailureReader under a role holding only CollectorFailureReadGrants answers ListTerminalFailures and ListTerminalFailureAcks exactly as core's configured store does under force_generic_plan, force_custom_plan and auto, including a hosted-sensitive acknowledgement of an extension-hosted instance; every one of the 26 column units is necessary under force_generic_plan; writes, actor_id_hash, configuration and the projection digest are denied; an enabled instance whose projection is not current fails the list closed, a disabled one lists nothing, and a hosted-sensitive acknowledgement of a not-current instance fails the acknowledgement read while a read of insensitive records is served; disposable bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	apilibadmin "github.com/eshu-hq/eshu/go/apilib/admin"
	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestCollectorFailureReadLeastPrivilegeLive(t *testing.T) {
	db := openLiveDatabase(t)
	grants := mutation.CollectorFailureReadGrants()
	core := storagepostgres.NewTerminalFailureAckStore(storagepostgres.SQLDB{DB: db.admin}, storagepostgres.SQLDB{DB: db.admin})

	for _, mode := range planModes {
		t.Run("equal to core/"+mode, func(t *testing.T) {
			seed := db.seedFailures(t, "e-"+strings.ReplaceAll(mode, "_", ""))
			db.seedInsensitiveAck(t, seed)
			reader := mutation.NewCollectorFailureReader(db.rolePool(t, db.createRole(t, grants), mode))
			for _, instance := range []string{seed.live, seed.off, seed.hosted, seed.live + "-nope"} {
				filter := apilibadmin.TerminalFailureListFilter{CollectorKind: failureKind, InstanceID: instance}
				want, err := core.ListTerminalFailures(db.ctx, filter)
				if err != nil {
					t.Fatalf("core ListTerminalFailures(%s): %v", instance, err)
				}
				got, err := reader.ListTerminalFailures(db.ctx, filter)
				if err != nil {
					t.Fatalf("reader ListTerminalFailures(%s): %v", instance, err)
				}
				if !slices.Equal(got.Items, want.Items) || got.Truncated != want.Truncated || got.NextCursor != want.NextCursor {
					t.Fatalf("ListTerminalFailures(%s): reader %+v, core %+v", instance, got, want)
				}
			}
			for _, filter := range []apilibadmin.TerminalFailureAckListFilter{{}, {InstanceID: seed.hosted}, {InstanceID: seed.live}} {
				want, err := core.ListTerminalFailureAcks(db.ctx, filter)
				if err != nil {
					t.Fatalf("core ListTerminalFailureAcks(%+v): %v", filter, err)
				}
				got, err := reader.ListTerminalFailureAcks(db.ctx, filter)
				if err != nil {
					t.Fatalf("reader ListTerminalFailureAcks(%+v): %v", filter, err)
				}
				if len(want) == 0 || !slices.Equal(got, want) {
					t.Fatalf("ListTerminalFailureAcks(%+v): reader %+v, core %+v; want equal and not empty", filter, got, want)
				}
			}
		})
	}

	for i, unit := range columnUnits(grants) {
		t.Run("necessary/"+unit.label(grants), func(t *testing.T) {
			seed := db.seedFailures(t, fmt.Sprintf("r%02d", i))
			reader := mutation.NewCollectorFailureReader(db.rolePool(t, db.createRole(t, withoutUnit(grants, unit)), minimalityMode))
			allowed := []string{sqlStateDenied}
			if grants[unit.row].Kind == mutation.ObjectSchema {
				allowed = append(allowed, sqlStateUndefinedTable)
			}
			var states []string
			for _, instance := range []string{seed.live, seed.hosted} {
				_, err := reader.ListTerminalFailures(db.ctx, apilibadmin.TerminalFailureListFilter{CollectorKind: failureKind, InstanceID: instance})
				states = append(states, sqlState(err))
			}
			_, err := reader.ListTerminalFailureAcks(db.ctx, apilibadmin.TerminalFailureAckListFilter{InstanceID: seed.hosted})
			states = append(states, sqlState(err))
			if !slices.ContainsFunc(states, func(s string) bool { return slices.Contains(allowed, s) }) {
				t.Fatalf("without %s the reads answered SQLSTATEs %q, want one of %v: the unit is not needed", unit.label(grants), states, allowed)
			}
		})
	}

	t.Run("denied outside the manifest", func(t *testing.T) {
		pool := db.rolePool(t, db.createRole(t, grants), minimalityMode)
		if _, err := pool.ExecContext(db.ctx, `SELECT reason, failure_class FROM collector_terminal_failure_acknowledgements LIMIT 1`); err != nil {
			t.Fatalf("reader role cannot read a granted column: %v", err)
		}
		for _, stmt := range []string{
			`SELECT actor_id_hash FROM collector_terminal_failure_acknowledgements`,
			`SELECT * FROM collector_terminal_failure_acknowledgements`,
			`INSERT INTO collector_terminal_failure_acknowledgements (collector_kind) VALUES ('x')`,
			`UPDATE collector_terminal_failure_acknowledgements SET reason = 'x'`,
			`DELETE FROM collector_terminal_failure_acknowledgements`,
			`SELECT configuration FROM collector_instances`,
			`SELECT projection_source_sha256 FROM collector_instances`,
			`SELECT last_failure_message FROM workflow_work_items`,
			`UPDATE workflow_work_items SET status = 'pending'`,
			`INSERT INTO admin_replay_requests (idempotency_key) VALUES ('x')`,
			`SELECT event_id FROM governance_audit_events`,
		} {
			if _, err := pool.ExecContext(db.ctx, stmt); sqlState(err) != sqlStateDenied {
				t.Fatalf("reader role %q: SQLSTATE %q (err %v), want %s", stmt, sqlState(err), err, sqlStateDenied)
			}
		}
	})

	// Last, because it leaves instances not current.
	t.Run("fails closed", func(t *testing.T) {
		seed := db.seedFailures(t, "c")
		db.seedInsensitiveAck(t, seed)
		reader := mutation.NewCollectorFailureReader(db.rolePool(t, db.createRole(t, grants), minimalityMode))
		_, err := reader.ListTerminalFailures(db.ctx, apilibadmin.TerminalFailureListFilter{CollectorKind: failureKind, InstanceID: seed.stale})
		if !errors.Is(err, storagepostgres.ErrCollectorInstanceProjectionNotCurrent) {
			t.Fatalf("list of a not-current enabled instance: err = %v, want the not-current refusal", err)
		}
		db.makeNotCurrent(t, seed.off)
		if page, err := reader.ListTerminalFailures(db.ctx, apilibadmin.TerminalFailureListFilter{CollectorKind: failureKind, InstanceID: seed.off}); err != nil || len(page.Items) != 0 {
			t.Fatalf("list of a disabled not-current instance = %+v, %v; want an empty page", page, err)
		}
		db.makeNotCurrent(t, seed.hosted)
		db.exec(`UPDATE collector_instances SET enabled = FALSE WHERE instance_id = $1`, seed.hosted)
		_, err = reader.ListTerminalFailureAcks(db.ctx, apilibadmin.TerminalFailureAckListFilter{InstanceID: seed.hosted})
		var typed *storagepostgres.CollectorInstanceProjectionNotCurrentError
		if !errors.As(err, &typed) || typed.InstanceID != seed.hosted {
			t.Fatalf("acknowledgement read of a hosted-sensitive record on a not-current instance: err = %v, want the typed refusal", err)
		}
		if records, err := reader.ListTerminalFailureAcks(db.ctx, apilibadmin.TerminalFailureAckListFilter{InstanceID: seed.live}); err != nil || len(records) != 1 {
			t.Fatalf("acknowledgement read of insensitive records = %+v, %v; want the one record", records, err)
		}
	})
}

// seedInsensitiveAck acknowledges the live instance's scopeA failure with a
// class that bounds the same whether or not the instance is hosted.
func (db *liveDatabase) seedInsensitiveAck(t *testing.T, seed failureSeed) {
	t.Helper()
	failureAt := time.Now().UTC().Add(-5 * time.Minute)
	db.exec(`INSERT INTO collector_terminal_failure_acknowledgements (collector_kind, collector_instance_id, scope_id,
    failure_class, failure_at, work_item_id, reason, actor_class, actor_id_hash, correlation_id, acknowledged_at)
VALUES ($1, $2, $3, 'auth_denied', $4, $5, 'expected on purpose', 'admin_token', 'hash-2', 'corr-2', $4)`,
		failureKind, seed.live, seed.scopeA, failureAt, seed.live+"-a1")
}
