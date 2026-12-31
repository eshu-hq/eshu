// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11666 disposable PostgreSQL 18 proof of the projected terminal-failure store that reads the migration 367 projection instead of collector_instances.configuration: under a column-granted role that cannot read configuration, ResolveTarget, Acknowledge, ListTerminalFailures and ListTerminalFailureAcks equal core's configured store on seedListFixture plus an extension-hosted instance whose projection is current with extension_hosted TRUE (the hosted class bounds to the extension-defined token); an enabled live row whose projection is not current is a typed refusal on the resolve, the list and the in-transaction re-resolve with no acknowledgement written, a disabled or deactivated row is not found, and a hosted-sensitive acknowledgement whose instance is not current fails the acks read whatever its enabled state while a read of insensitive records is served; isolated bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/status/collector"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/jackc/pgx/v5"
)

// projectedStoreGrants is the role the live proof runs the projected store
// as: the projection columns, the failure columns, and the acknowledgement
// table, never configuration, the digest, or the failure message.
var projectedStoreGrants = []string{
	`GRANT USAGE ON SCHEMA public TO {role}`,
	`GRANT SELECT (instance_id, collector_kind, enabled, deactivated_at, extension_hosted, scan_interval_ns,
    projection_current) ON collector_instances TO {role}`,
	`GRANT SELECT (work_item_id, collector_kind, collector_instance_id, scope_id, status, updated_at,
    last_failure_class, last_failure_operation) ON workflow_work_items TO {role}`,
	`GRANT SELECT, INSERT (collector_kind, collector_instance_id, scope_id, failure_class, failure_at, work_item_id,
    reason, actor_class, actor_id_hash, correlation_id, acknowledged_at) ON collector_terminal_failure_acknowledgements TO {role}`,
	`GRANT UPDATE (failure_class, failure_at, work_item_id, reason, actor_class, actor_id_hash, correlation_id,
    acknowledged_at) ON collector_terminal_failure_acknowledgements TO {role}`,
}

var projectedStoreRoleSeq atomic.Int64

// projectedStorePool returns a pool on the fixture's database running as a
// fresh NOLOGIN role that holds projectedStoreGrants, and proves the role
// cannot read configuration.
func (f *terminalFailureLiveFixture) projectedStorePool() *sql.DB {
	f.t.Helper()
	role := fmt.Sprintf("projected_store_%d_%d", time.Now().UnixNano(), projectedStoreRoleSeq.Add(1))
	f.exec(`CREATE ROLE ` + role + ` NOLOGIN`)
	f.t.Cleanup(func() {
		_, _ = f.database.Exec(`DROP OWNED BY ` + role)
		_, _ = f.database.Exec(`DROP ROLE IF EXISTS ` + role)
	})
	for _, grant := range projectedStoreGrants {
		f.exec(strings.ReplaceAll(grant, "{role}", role))
	}
	var name string
	if err := f.database.QueryRowContext(f.ctx, `SELECT current_database()`).Scan(&name); err != nil {
		f.t.Fatalf("read database name: %v", err)
	}
	dsn, err := postgresproof.WithDatabase(postgresproof.DisposableAdminDSN(f.t, os.Getenv("ESHU_POSTGRES_DSN")), name)
	if err != nil {
		f.t.Fatalf("derive DSN: %v", err)
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		f.t.Fatalf("parse DSN: %v", err)
	}
	cfg.RuntimeParams["role"] = role
	cfg.RuntimeParams["search_path"] = "public"
	pool := stdlib.OpenDB(*cfg)
	f.t.Cleanup(func() { _ = pool.Close() })
	if _, err := pool.ExecContext(f.ctx, `SELECT configuration FROM collector_instances`); sqlState(err) != "42501" {
		f.t.Fatalf("configuration under the projected role: err = %v, want 42501", err)
	}
	return pool
}

func (f *terminalFailureLiveFixture) projectedStore(pool *sql.DB) *TerminalFailureAckStore {
	store := NewProjectedTerminalFailureAckStore(pgshared.SQLDB{DB: pool}, pgshared.SQLDB{DB: pool})
	store.now = func() time.Time { return f.asOf }
	return store
}

// seedProjectedFixture seeds seedListFixture plus an extension-hosted
// instance with a vendor-class failure and its hosted-sensitive
// acknowledgement, then projects every row through the coordinator's repair
// sweep and checks the hosted row is current with extension_hosted TRUE.
func seedProjectedFixture(f *terminalFailureLiveFixture) {
	f.t.Helper()
	const sa = "security_alert"
	seedListFixture(f)
	f.instance(sa, "hosted", true, false, hostedActivationConfiguration)
	f.item("h1", sa, "hosted", "scope-h", "failed_terminal", "vendor_quota_exceeded", true, 30*time.Minute)
	f.item("h2", sa, "hosted", "scope-k", "failed_terminal", "vendor_quota_exceeded", true, 7*time.Minute)
	f.ack(sa, "hosted", "scope-h", "vendor_quota_exceeded", "h1", 30*time.Minute)
	if _, err := workflowcontrol.NewWorkflowControlStore(pgshared.SQLDB{DB: f.database}).RepairCollectorInstanceProjections(f.ctx); err != nil {
		f.t.Fatalf("repair seeded projections: %v", err)
	}
	if row := projectionRow(f.t, f.ctx, f.database, "hosted"); !row.current || !row.hosted.Valid || !row.hosted.Bool {
		f.t.Fatalf("hosted instance projection = %+v, want current with extension_hosted TRUE", row)
	}
}

// resolveOutcome is a comparable summary of one ResolveTarget answer.
func resolveOutcome(target TerminalFailureAckTarget, err error) string {
	switch {
	case errors.Is(err, ErrTerminalFailureAckInstanceNotFound):
		return "not found"
	case errors.Is(err, ErrTerminalFailureAckNoFailure):
		return "no failure"
	case err != nil:
		return "error: " + err.Error()
	}
	return fmt.Sprintf("%+v raw=%s", target, target.rawClass)
}

func TestProjectedTerminalFailureStoreEqualsCoreLive(t *testing.T) {
	f := newTerminalFailureLiveFixture(t, "terminal_failure_projected_equal")
	seedProjectedFixture(f)
	core, projected := f.ackStore(), f.projectedStore(f.projectedStorePool())
	const sa = "security_alert"

	for _, req := range []TerminalFailureAckRequest{
		ackRequest("li", "scope-b"), ackRequest("li", "scope-e"), ackRequest("li", "scope-r"), ackRequest("li", "scope-a"),
		ackRequest("li", "scope-c"), ackRequest("li", "scope-d"), ackRequest("off", "scope-a"), ackRequest("gone", "scope-a"),
		ackRequest("nope", "scope-a"), ackRequest("hosted", "scope-k"),
		{CollectorKind: "git", InstanceID: "li", ScopeID: "scope-b"},
	} {
		want, got := resolveOutcome(core.ResolveTarget(f.ctx, req)), resolveOutcome(projected.ResolveTarget(f.ctx, req))
		if got != want {
			t.Fatalf("ResolveTarget(%s/%s/%s): projected %s, core %s", req.CollectorKind, req.InstanceID, req.ScopeID, got, want)
		}
	}
	hostedTarget, err := projected.ResolveTarget(f.ctx, ackRequest("hosted", "scope-k"))
	if err != nil || hostedTarget.FailureClass != collector.ExtensionDefinedFailureToken {
		t.Fatalf("hosted target = %+v, %v; want the extension-defined class", hostedTarget, err)
	}

	for _, instance := range []string{"li", "twin", "off", "gone", "nope", "hosted"} {
		filter := TerminalFailureListFilter{CollectorKind: sa, InstanceID: instance}
		want, err := core.ListTerminalFailures(f.ctx, filter)
		if err != nil {
			t.Fatalf("core ListTerminalFailures(%s): %v", instance, err)
		}
		got, err := projected.ListTerminalFailures(f.ctx, filter)
		if err != nil {
			t.Fatalf("projected ListTerminalFailures(%s): %v", instance, err)
		}
		if !slices.Equal(got.Items, want.Items) || got.Truncated != want.Truncated || got.NextCursor != want.NextCursor {
			t.Fatalf("ListTerminalFailures(%s): projected %+v, core %+v", instance, got, want)
		}
	}

	// Acknowledge through the projected store records what core resolves.
	for _, req := range []TerminalFailureAckRequest{ackRequest("li", "scope-b"), ackRequest("hosted", "scope-k")} {
		want, err := core.ResolveTarget(f.ctx, req)
		if err != nil {
			t.Fatalf("core ResolveTarget(%s/%s): %v", req.InstanceID, req.ScopeID, err)
		}
		got, err := projected.Acknowledge(f.ctx, req)
		if err != nil {
			t.Fatalf("projected Acknowledge(%s/%s): %v", req.InstanceID, req.ScopeID, err)
		}
		if got.TerminalFailureAckTarget != want || !got.AcknowledgedAt.Equal(f.asOf) {
			t.Fatalf("projected Acknowledge(%s/%s) = %+v, want core's target %+v at %s", req.InstanceID, req.ScopeID, got, want, f.asOf)
		}
	}

	for _, filter := range []TerminalFailureAckListFilter{{}, {InstanceID: "hosted"}, {InstanceID: "li"}, {ScopeID: "scope-a"}} {
		want, err := core.ListTerminalFailureAcks(f.ctx, filter)
		if err != nil {
			t.Fatalf("core ListTerminalFailureAcks(%+v): %v", filter, err)
		}
		got, err := projected.ListTerminalFailureAcks(f.ctx, filter)
		if err != nil {
			t.Fatalf("projected ListTerminalFailureAcks(%+v): %v", filter, err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("ListTerminalFailureAcks(%+v): projected %+v, core %+v", filter, got, want)
		}
	}
	all, _ := projected.ListTerminalFailureAcks(f.ctx, TerminalFailureAckListFilter{InstanceID: "hosted"})
	if len(all) != 2 || all[0].FailureClass != collector.ExtensionDefinedFailureToken || all[1].FailureClass != collector.ExtensionDefinedFailureToken {
		t.Fatalf("hosted acknowledgements = %+v, want two with the extension-defined class", all)
	}
}

func TestProjectedTerminalFailureStoreFailsClosedLive(t *testing.T) {
	f := newTerminalFailureLiveFixture(t, "terminal_failure_projected_closed")
	seedProjectedFixture(f)
	core, projected := f.ackStore(), f.projectedStore(f.projectedStorePool())
	const sa = "security_alert"
	notCurrent := func(what string, err error, instance string) {
		t.Helper()
		var typed *CollectorInstanceProjectionNotCurrentError
		if !errors.Is(err, ErrCollectorInstanceProjectionNotCurrent) || !errors.As(err, &typed) ||
			typed.CollectorKind != sa || typed.InstanceID != instance {
			t.Fatalf("%s: err = %v, want the typed not-current refusal for %s", what, err, instance)
		}
	}
	// An old writer's configuration change between the pre-claim resolve and
	// the transaction: the in-transaction re-resolve refuses, nothing is
	// written, and core (which reads configuration) still answers.
	if _, err := projected.ResolveTarget(f.ctx, ackRequest("li", "scope-b")); err != nil {
		t.Fatalf("pre-change ResolveTarget: %v", err)
	}
	before := f.ackRows()
	f.exec(`UPDATE collector_instances SET configuration = '{"scan_interval": "6h"}'::jsonb WHERE instance_id = 'li'`)
	_, err := projected.Acknowledge(f.ctx, ackRequest("li", "scope-b"))
	notCurrent("Acknowledge after the change", err, "li")
	if after := f.ackRows(); after != before {
		t.Fatalf("a refused acknowledgement wrote rows: %d before, %d after", before, after)
	}
	_, err = projected.ResolveTarget(f.ctx, ackRequest("li", "scope-b"))
	notCurrent("ResolveTarget", err, "li")
	_, err = projected.ListTerminalFailures(f.ctx, TerminalFailureListFilter{CollectorKind: sa, InstanceID: "li"})
	notCurrent("ListTerminalFailures", err, "li")
	if _, err := core.ResolveTarget(f.ctx, ackRequest("li", "scope-b")); err != nil {
		t.Fatalf("core ResolveTarget on the changed row: %v", err)
	}

	// A disabled row that is not current is not found, never refused.
	f.exec(`UPDATE collector_instances SET configuration = '{"scan_interval": "7h"}'::jsonb WHERE instance_id = 'off'`)
	if row := projectionRow(t, f.ctx, f.database, "off"); row.current {
		t.Fatalf("changed disabled row is still current: %+v", row)
	}
	if _, err := projected.ResolveTarget(f.ctx, ackRequest("off", "scope-a")); !errors.Is(err, ErrTerminalFailureAckInstanceNotFound) {
		t.Fatalf("ResolveTarget on a disabled not-current row: %v, want not found", err)
	}
	if page, err := projected.ListTerminalFailures(f.ctx, TerminalFailureListFilter{CollectorKind: sa, InstanceID: "off"}); err != nil || len(page.Items) != 0 {
		t.Fatalf("ListTerminalFailures on a disabled not-current row = %+v, %v; want an empty page", page, err)
	}

	// A deactivation between the resolve and the transaction is not found.
	if _, err := projected.ResolveTarget(f.ctx, ackRequest("twin", "scope-a")); err != nil {
		t.Fatalf("ResolveTarget(twin): %v", err)
	}
	f.exec(`UPDATE collector_instances SET deactivated_at = $1 WHERE instance_id = 'twin'`, f.asOf)
	if _, err := projected.Acknowledge(f.ctx, ackRequest("twin", "scope-a")); !errors.Is(err, ErrTerminalFailureAckInstanceNotFound) {
		t.Fatalf("Acknowledge after deactivation: %v, want not found", err)
	}

	// The acks read: a hosted-sensitive record whose instance is not current
	// fails the read, enabled or not; a read of insensitive records is served.
	f.exec(`UPDATE collector_instances SET configuration = '{}'::jsonb WHERE instance_id = 'hosted'`)
	_, err = projected.ListTerminalFailureAcks(f.ctx, TerminalFailureAckListFilter{})
	notCurrent("ListTerminalFailureAcks on a not-current hosted instance", err, "hosted")
	f.exec(`UPDATE collector_instances SET enabled = FALSE WHERE instance_id = 'hosted'`)
	_, err = projected.ListTerminalFailureAcks(f.ctx, TerminalFailureAckListFilter{})
	notCurrent("ListTerminalFailureAcks on a disabled not-current hosted instance", err, "hosted")
	if records, err := projected.ListTerminalFailureAcks(f.ctx, TerminalFailureAckListFilter{InstanceID: "li"}); err != nil || len(records) != 2 {
		t.Fatalf("ListTerminalFailureAcks(li) = %+v, %v; want the two insensitive records of the not-current li row", records, err)
	}
	// After the repair sweep the disabled hosted row is current again and its
	// flag (now FALSE, from the new configuration) bounds the record.
	if _, err := workflowcontrol.NewWorkflowControlStore(pgshared.SQLDB{DB: f.database}).RepairCollectorInstanceProjections(f.ctx); err != nil {
		t.Fatalf("repair: %v", err)
	}
	want, err := core.ListTerminalFailureAcks(f.ctx, TerminalFailureAckListFilter{})
	if err != nil {
		t.Fatalf("core ListTerminalFailureAcks: %v", err)
	}
	if got, err := projected.ListTerminalFailureAcks(f.ctx, TerminalFailureAckListFilter{}); err != nil || !slices.Equal(got, want) {
		t.Fatalf("after repair: projected %+v, %v; core %+v", got, err, want)
	}
}
