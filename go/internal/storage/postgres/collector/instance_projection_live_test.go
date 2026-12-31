// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #11715 disposable PostgreSQL 18 proof of the collector_instances extension_hosted and scan interval projection: a NOLOGIN reader role granted seven named columns reads the projection and gets 42501 for configuration, SELECT *, configuration in WHERE, the digest column, a whole-row reference, row_to_json and UPDATE; the projected (instance, kind, enabled, deactivated, extension_hosted, scan interval) set equals listCoordinatorCollectorInstances over the golden corpus, three duplicate-key documents, disabled and deactivated rows, all written by ReconcileCollectorInstances and all current; the ON CONFLICT DO UPDATE branch rewrites the projection; the migration's ALTER rewrites the table once (relfilenode changes) and a re-run changes nothing; isolated bootstrapped database per test; wall time is logged, not gated
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/component/activation"
)

const collectorInstanceProjectionLiveSkip = "set ESHU_POSTGRES_DSN to run the #11715 collector instance projection live proofs"

// collectorInstanceProjectionReaderColumns is the documented satellite grant:
// the seven columns eshu_api_admin_read may read, never configuration or the
// digest.
const collectorInstanceProjectionReaderColumns = "instance_id, collector_kind, enabled, deactivated_at, extension_hosted, scan_interval_ns, projection_current"

var collectorInstanceProjectionRoleSeq atomic.Int64

// collectorInstanceProjectionReaderConn returns a pinned connection running as
// a fresh NOLOGIN role holding exactly the documented grant plus any extra
// statements (column grants on the failure tables for the list proof).
func collectorInstanceProjectionReaderConn(t *testing.T, ctx context.Context, database *sql.DB, extraGrants ...string) (*sql.Conn, string) {
	t.Helper()
	role := fmt.Sprintf("projection_reader_%d_%d", time.Now().UnixNano(), collectorInstanceProjectionRoleSeq.Add(1))
	statements := []string{
		`CREATE ROLE ` + role + ` NOLOGIN`,
		`GRANT USAGE ON SCHEMA public TO ` + role,
		`GRANT SELECT (` + collectorInstanceProjectionReaderColumns + `) ON collector_instances TO ` + role,
	}
	for _, grant := range extraGrants {
		statements = append(statements, strings.ReplaceAll(grant, "{role}", role))
	}
	for _, statement := range statements {
		if _, err := database.ExecContext(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DROP OWNED BY `+role)
		_, _ = database.ExecContext(context.Background(), `DROP ROLE IF EXISTS `+role)
	})
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("pin a connection: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), `RESET ROLE`)
		_ = conn.Close()
	})
	if _, err := conn.ExecContext(ctx, `SET ROLE `+role); err != nil {
		t.Fatalf("set role: %v", err)
	}
	return conn, role
}

func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// projectedInstance is one row of the satellite read.
type projectedInstance struct {
	instanceID      string
	kind            string
	enabled         bool
	deactivated     bool
	extensionHosted bool
	scanInterval    time.Duration
}

// readProjectedInstances runs the satellite read on conn and fails the test on
// any row that is not current.
func readProjectedInstances(t *testing.T, ctx context.Context, conn *sql.Conn) []projectedInstance {
	t.Helper()
	rows, err := conn.QueryContext(ctx, `SELECT `+collectorInstanceProjectionReaderColumns+`
FROM collector_instances ORDER BY collector_kind, instance_id`)
	if err != nil {
		t.Fatalf("projected read: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var got []projectedInstance
	for rows.Next() {
		var row projectedInstance
		var deactivatedAt sql.NullTime
		var hosted sql.NullBool
		var intervalNS sql.NullInt64
		var current bool
		if err := rows.Scan(&row.instanceID, &row.kind, &row.enabled, &deactivatedAt, &hosted, &intervalNS, &current); err != nil {
			t.Fatalf("scan projected row: %v", err)
		}
		if !current || !hosted.Valid {
			t.Fatalf("row %s projection_current=%t extension_hosted=%+v, want every reconciled row current", row.instanceID, current, hosted)
		}
		row.deactivated, row.extensionHosted, row.scanInterval = deactivatedAt.Valid, hosted.Bool, time.Duration(intervalNS.Int64)
		got = append(got, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("projected read: %v", err)
	}
	return got
}

// coreInstances is core's own answer, from listCoordinatorCollectorInstances.
func coreInstances(t *testing.T, ctx context.Context, database *sql.DB) []projectedInstance {
	t.Helper()
	instances, err := statusstore.ListCoordinatorCollectorInstances(ctx, pgshared.SQLDB{DB: database})
	if err != nil {
		t.Fatalf("listCoordinatorCollectorInstances() error = %v", err)
	}
	got := make([]projectedInstance, 0, len(instances))
	for _, instance := range instances {
		got = append(got, projectedInstance{
			instanceID: instance.InstanceID, kind: instance.CollectorKind, enabled: instance.Enabled,
			deactivated: !instance.DeactivatedAt.IsZero(), extensionHosted: instance.ExtensionHosted,
			scanInterval: instance.ScanInterval,
		})
	}
	return got
}

// duplicateKeyDocuments are raw documents whose stored jsonb text derives
// differently from the raw text: a raw-input derivation would fail
// set-equality against core's list.
var duplicateKeyDocuments = []string{
	`{"schema_version":7,"schema_version":"x"}`,
	`{"schema_version":"eshu.component.instance.v1","SCHEMA_VERSION":""}`,
	`{"scan_interval":"bogus","scan_interval":"2h"}`,
}

// legacyPreValidationGoldenNames names the golden shapes that predate #13344's
// write-boundary JSON-object and string-schema_version checks in
// ReconcileCollectorInstances. They remain in collectorInstanceProjectionGolden
// so the projection repair sweep and read-side set-equality proof still cover
// pre-existing legacy rows in collector_instances.
var legacyPreValidationGoldenNames = map[string]bool{
	"schema_version number": true,
	"array":                 true,
	"string":                true,
	"null":                  true,
	"number":                true,
}

func projectionCorpus() ([]workflow.DesiredCollectorInstance, []workflow.DesiredCollectorInstance) {
	desired := make([]workflow.DesiredCollectorInstance, 0, len(collectorInstanceProjectionGolden)+len(duplicateKeyDocuments)+2)
	var legacy []workflow.DesiredCollectorInstance
	makeInstance := func(id, configuration string, enabled bool) workflow.DesiredCollectorInstance {
		return workflow.DesiredCollectorInstance{
			InstanceID: id, CollectorKind: scope.CollectorGit, Mode: workflow.CollectorModeContinuous,
			Enabled: enabled, Configuration: configuration,
		}
	}
	for i, row := range collectorInstanceProjectionGolden {
		inst := makeInstance(fmt.Sprintf("golden-%02d", i), row.configuration, true)
		if legacyPreValidationGoldenNames[row.name] {
			legacy = append(legacy, inst)
			continue
		}
		desired = append(desired, inst)
	}
	for i, document := range duplicateKeyDocuments {
		inst := makeInstance(fmt.Sprintf("dup-%d", i), document, true)
		if i == 1 {
			// dup-1 carries schema_version=eshu.component.instance.v1 without
			// component_id so activation.IsConfiguration(raw) differs from
			// Postgres's canonical JSONB; seed it as a pre-#13344 legacy row.
			legacy = append(legacy, inst)
			continue
		}
		desired = append(desired, inst)
	}
	desired = append(desired, makeInstance("disabled", `{"scan_interval": "45m"}`, false))
	desired = append(desired, makeInstance("to-deactivate", `{"runtime": "x", "scan_interval": "1h"}`, true))
	return desired, legacy
}

func seedLegacyProjectionRows(
	t *testing.T, ctx context.Context, database *sql.DB, observedAt time.Time, rows []workflow.DesiredCollectorInstance,
) {
	t.Helper()
	for _, row := range rows {
		if _, err := database.ExecContext(ctx, `
INSERT INTO collector_instances (
    instance_id, collector_kind, mode, enabled, configuration,
    last_observed_at, created_at, updated_at
) VALUES ($1, $2, $3, $4, $5::jsonb, $6, $6, $6)`,
			row.InstanceID, string(row.CollectorKind), string(row.Mode), row.Enabled, row.Configuration, observedAt,
		); err != nil {
			t.Fatalf("seed legacy collector instance %s: %v", row.InstanceID, err)
		}
	}
}

func TestCollectorInstanceProjectionReaderGrantAndSetEqualityLive(t *testing.T) {
	started := time.Now()
	database, ctx := openIsolatedLiveDB(t, "collector_instance_projection_grant", collectorInstanceProjectionLiveSkip)
	store := workflowcontrol.NewWorkflowControlStore(pgshared.SQLDB{DB: database})
	corpus, legacy := projectionCorpus()
	observedAt := time.Now().UTC().Truncate(time.Second)
	if err := store.ReconcileCollectorInstances(ctx, observedAt, corpus); err != nil {
		t.Fatalf("ReconcileCollectorInstances() error = %v", err)
	}
	// The second reconcile drops one row, so it is deactivated by the unchanged
	// deactivation statement; its projection stays current.
	if err := store.ReconcileCollectorInstances(ctx, observedAt.Add(time.Minute), corpus[:len(corpus)-1]); err != nil {
		t.Fatalf("ReconcileCollectorInstances() second pass error = %v", err)
	}
	// Seed the pre-#13344 legacy JSONB shapes directly and repair their
	// projections through the production repair sweep so set-equality still
	// covers every golden row without weakening ReconcileCollectorInstances.
	seedLegacyProjectionRows(t, ctx, database, observedAt, legacy)
	if _, err := store.RepairCollectorInstanceProjections(ctx); err != nil {
		t.Fatalf("RepairCollectorInstanceProjections() error = %v", err)
	}
	totalRows := len(corpus) + len(legacy)

	reader, role := collectorInstanceProjectionReaderConn(t, ctx, database)
	for name, statement := range map[string]string{
		"configuration":  `SELECT configuration FROM collector_instances`,
		"select star":    `SELECT * FROM collector_instances`,
		"where":          `SELECT instance_id FROM collector_instances WHERE configuration ? 'scan_interval'`,
		"digest column":  `SELECT projection_source_sha256 FROM collector_instances`,
		"whole row":      `SELECT c FROM collector_instances AS c`,
		"row_to_json":    `SELECT row_to_json(c) FROM collector_instances AS c`,
		"update":         `UPDATE collector_instances SET enabled = enabled`,
		"version column": `SELECT projection_version FROM collector_instances`,
	} {
		_, err := reader.ExecContext(ctx, statement)
		if got := sqlState(err); got != "42501" {
			t.Fatalf("%s under the reader role: err = %v (SQLSTATE %q), want 42501", name, err, got)
		}
	}
	var tablePrivilege bool
	if err := database.QueryRowContext(ctx, `SELECT has_table_privilege($1, 'collector_instances', 'SELECT')`, role).Scan(&tablePrivilege); err != nil || tablePrivilege {
		t.Fatalf("has_table_privilege = %t, %v; want the reader to hold column grants only", tablePrivilege, err)
	}
	var count int
	if err := reader.QueryRowContext(ctx, `SELECT count(*) FROM collector_instances`).Scan(&count); err != nil || count != totalRows {
		t.Fatalf("count(*) under the reader role = %d, %v; want %d", count, err, totalRows)
	}

	projected := readProjectedInstances(t, ctx, reader)
	core := coreInstances(t, ctx, database)
	if !slices.Equal(projected, core) {
		t.Fatalf("projected set differs from core's list:\nprojected %+v\ncore      %+v", projected, core)
	}
	byID := make(map[string]projectedInstance, len(projected))
	for _, row := range projected {
		byID[row.instanceID] = row
	}
	for i, row := range collectorInstanceProjectionGolden {
		got := byID[fmt.Sprintf("golden-%02d", i)]
		if got.extensionHosted != row.wantHosted || got.scanInterval != time.Duration(row.wantIntervalNS.Int64) {
			t.Fatalf("%s stored hosted=%t interval=%s, want the golden %t %s", row.name, got.extensionHosted, got.scanInterval, row.wantHosted, time.Duration(row.wantIntervalNS.Int64))
		}
	}
	// The canonical text is load-bearing: the raw document derives the other
	// way for the two activation duplicates.
	for i, document := range duplicateKeyDocuments[:2] {
		if raw, stored := activation.IsConfiguration(document), byID[fmt.Sprintf("dup-%d", i)].extensionHosted; raw == stored {
			t.Fatalf("dup-%d: raw IsConfiguration = stored = %t; the fixture no longer proves the canonical derivation", i, raw)
		}
	}
	if got := byID["dup-2"].scanInterval; got != 2*time.Hour {
		t.Fatalf("dup-2 scan interval = %s, want the stored last value 2h", got)
	}
	if !byID["to-deactivate"].deactivated || byID["disabled"].enabled {
		t.Fatalf("deactivated=%+v disabled=%+v, want the lifecycle rows in the set", byID["to-deactivate"], byID["disabled"])
	}
	t.Logf("reader grant and set-equality proof over %d rows: %s", len(projected), time.Since(started))
}

func TestCollectorInstanceProjectionUpsertConflictBranchLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "collector_instance_projection_conflict", collectorInstanceProjectionLiveSkip)
	store := workflowcontrol.NewWorkflowControlStore(pgshared.SQLDB{DB: database})
	instance := workflow.DesiredCollectorInstance{
		InstanceID: "conflict", CollectorKind: scope.CollectorGit, Mode: workflow.CollectorModeContinuous,
		Enabled: true, Configuration: `{"scan_interval":"15m"}`,
	}
	now := time.Now().UTC()
	if err := store.ReconcileCollectorInstances(ctx, now, []workflow.DesiredCollectorInstance{instance}); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	instance.Configuration = `{"runtime":"x","scan_interval":"3h"}`
	if err := store.ReconcileCollectorInstances(ctx, now.Add(time.Minute), []workflow.DesiredCollectorInstance{instance}); err != nil {
		t.Fatalf("conflict reconcile: %v", err)
	}
	row := projectionRow(t, ctx, database, "conflict")
	if !row.current || !row.hosted.Bool || row.intervalNS.Int64 != int64(3*time.Hour) || row.version.Int64 != CollectorInstanceProjectionVersion {
		t.Fatalf("after the ON CONFLICT branch: %+v, want current, hosted, 3h, version 1", row)
	}
}

// projectionState is one row's stored projection, read as the owner.
type projectionState struct {
	hosted     sql.NullBool
	intervalNS sql.NullInt64
	version    sql.NullInt64
	current    bool
}

func projectionRow(t *testing.T, ctx context.Context, database *sql.DB, instanceID string) projectionState {
	t.Helper()
	var state projectionState
	if err := database.QueryRowContext(ctx, `SELECT extension_hosted, scan_interval_ns, projection_version, projection_current
FROM collector_instances WHERE instance_id = $1`, instanceID).Scan(&state.hosted, &state.intervalNS, &state.version, &state.current); err != nil {
		t.Fatalf("read projection of %s: %v", instanceID, err)
	}
	return state
}

func TestCollectorInstanceProjectionMigrationRewriteTimingLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "collector_instance_projection_alter", collectorInstanceProjectionLiveSkip)
	if _, err := database.ExecContext(ctx, `
ALTER TABLE collector_instances
    DROP COLUMN projection_current,
    DROP COLUMN extension_hosted,
    DROP COLUMN scan_interval_ns,
    DROP COLUMN projection_version,
    DROP COLUMN projection_source_sha256`); err != nil {
		t.Fatalf("reset to the pre-367 shape: %v", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO collector_instances (instance_id, collector_kind, mode, enabled, configuration, last_observed_at, created_at, updated_at)
SELECT 'bulk-' || g, 'git', 'continuous', TRUE, jsonb_build_object('scan_interval', '15m', 'n', g), now(), now(), now()
FROM generate_series(1, 1000) AS g`); err != nil {
		t.Fatalf("seed 1,000 rows: %v", err)
	}
	relfilenode := func() int64 {
		var node int64
		if err := database.QueryRowContext(ctx, `SELECT relfilenode FROM pg_class WHERE oid = 'collector_instances'::regclass`).Scan(&node); err != nil {
			t.Fatalf("read relfilenode: %v", err)
		}
		return node
	}
	migration := collectorInstanceProjectionMigration(t).SQL
	before := relfilenode()
	started := time.Now()
	if _, err := database.ExecContext(ctx, migration); err != nil {
		t.Fatalf("apply 367: %v", err)
	}
	first := time.Since(started)
	rewritten := relfilenode()
	started = time.Now()
	if _, err := database.ExecContext(ctx, migration); err != nil {
		t.Fatalf("re-apply 367: %v", err)
	}
	rerun := time.Since(started)
	if rewritten == before {
		t.Fatal("relfilenode unchanged after 367; the STORED generated column was expected to rewrite the table")
	}
	if relfilenode() != rewritten {
		t.Fatal("relfilenode changed on the re-run; every column should have been skipped")
	}
	var notCurrent int
	if err := database.QueryRowContext(ctx, `SELECT count(*) FROM collector_instances WHERE NOT projection_current`).Scan(&notCurrent); err != nil || notCurrent != 1000 {
		t.Fatalf("not current after 367 = %d, %v; want every pre-existing row not current until the sweep", notCurrent, err)
	}
	t.Logf("migration 367 on 1,000 rows: first apply %s (rewrite), re-apply %s (no-op)", first, rerun)
}
