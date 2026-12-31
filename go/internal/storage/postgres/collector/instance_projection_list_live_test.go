// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11715 disposable PostgreSQL 18 proof of the collector_instances projection's fail-closed freshness and repair: against a frozen copy of the pre-#11715 upsert, an old writer that changes configuration or inserts a row leaves projection_current false with stale values kept, an old rewrite of the same configuration or a deactivation by either binary keeps it true, a wrong projection_version or a direct INSERT without a projection is not current, and a direct write of projection_current is refused; the repair sweep makes every such row current and a second pass is a no-op; a configuration change that holds the row lock makes the sweep's compare-and-set wait, re-check, and match no row, and a retry with the new digest repairs it; and NewProjectedTerminalFailureAckStore listing under a column-granted reader role equals ListTerminalFailures on seedListFixture and fails closed on a row that is not current; isolated bootstrapped database per test; wall time is logged, not gated
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
)

// connQueryer runs a store on one pinned connection, so the store reads as
// the role the connection SET ROLE to.
type connQueryer struct{ conn *sql.Conn }

func (c connQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return c.conn.QueryContext(ctx, query, args...)
}

func (c connQueryer) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.conn.ExecContext(ctx, query, args...)
}

// terminalFailureReaderGrants are the column grants the projected list needs
// beyond collector_instances. last_failure_message and
// last_failure_status_code carry provider text and are not granted.
var terminalFailureReaderGrants = []string{
	`GRANT SELECT (work_item_id, collector_kind, collector_instance_id, scope_id, status, updated_at,
    last_failure_class, last_failure_operation) ON workflow_work_items TO {role}`,
	`GRANT SELECT (collector_kind, collector_instance_id, scope_id, failure_class, failure_at, acknowledged_at)
    ON collector_terminal_failure_acknowledgements TO {role}`,
}

func TestCollectorInstanceProjectionTerminalFailureListEqualsCoreLive(t *testing.T) {
	f := newTerminalFailureLiveFixture(t, "collector_instance_projection_list")
	seedListFixture(f)
	controlStore := workflowcontrol.NewWorkflowControlStore(pgshared.SQLDB{DB: f.database})
	if _, err := controlStore.RepairCollectorInstanceProjections(f.ctx); err != nil {
		t.Fatalf("repair seeded rows: %v", err)
	}
	reader, _ := collectorInstanceProjectionReaderConn(t, f.ctx, f.database, terminalFailureReaderGrants...)
	if _, err := reader.ExecContext(f.ctx, `SELECT last_failure_message FROM workflow_work_items`); sqlState(err) != "42501" {
		t.Fatalf("last_failure_message under the reader role: err = %v, want 42501", err)
	}
	core := f.ackStore()
	projected := NewProjectedTerminalFailureAckStore(connQueryer{conn: reader}, nil)
	projected.now = func() time.Time { return f.asOf }
	for _, instance := range []string{"li", "twin", "off", "gone", "nope"} {
		filter := TerminalFailureListFilter{CollectorKind: "security_alert", InstanceID: instance}
		want, err := core.ListTerminalFailures(f.ctx, filter)
		if err != nil {
			t.Fatalf("ListTerminalFailures(%s) error = %v", instance, err)
		}
		got, err := projected.ListTerminalFailures(f.ctx, filter)
		if err != nil {
			t.Fatalf("projected list(%s) error = %v", instance, err)
		}
		if !slices.Equal(got.Items, want.Items) {
			t.Fatalf("instance %s: projected list %+v, core list %+v; want equal", instance, got.Items, want.Items)
		}
	}
	// A configuration change by a writer without the projection fails the
	// satellite read closed instead of serving the stale window.
	f.exec(`UPDATE collector_instances SET configuration = '{"scan_interval": "6h"}'::jsonb WHERE instance_id = 'li'`)
	if _, err := projected.ListTerminalFailures(f.ctx, TerminalFailureListFilter{CollectorKind: "security_alert", InstanceID: "li"}); !errors.Is(err, ErrCollectorInstanceProjectionNotCurrent) {
		t.Fatalf("projected list on a stale row: err = %v, want the fail-closed refusal", err)
	}
}
