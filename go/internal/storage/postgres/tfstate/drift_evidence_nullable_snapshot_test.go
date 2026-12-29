// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// stubDriverResultSet stages one result set for the hermetic database/sql
// driver below so rows.Scan runs through Go's real database/sql convertAssign
// implementation (reproducing "converting NULL to string is unsupported").
type stubDriverResultSet struct {
	columns []string
	rows    [][]driver.Value
	nextErr error
}

type stubSQLConnector struct {
	mu      sync.Mutex
	queries []string
	results []stubDriverResultSet
}

func (c *stubSQLConnector) Connect(context.Context) (driver.Conn, error) {
	return &stubSQLConn{connector: c}, nil
}

func (c *stubSQLConnector) Driver() driver.Driver { return stubSQLDriver{} }

func (c *stubSQLConnector) nextResult(query string) (stubDriverResultSet, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.queries = append(c.queries, query)
	if len(c.results) == 0 {
		return stubDriverResultSet{}, errors.New("unexpected query: " + query)
	}
	res := c.results[0]
	c.results = c.results[1:]
	return res, nil
}

func (c *stubSQLConnector) queryCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.queries)
}

type stubSQLDriver struct{}

func (stubSQLDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("stubSQLDriver requires sql.OpenDB")
}

type stubSQLConn struct{ connector *stubSQLConnector }

func (*stubSQLConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unsupported") }
func (*stubSQLConn) Close() error                        { return nil }
func (*stubSQLConn) Begin() (driver.Tx, error)           { return nil, errors.New("unsupported") }

func (c *stubSQLConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	res, err := c.connector.nextResult(query)
	if err != nil {
		return nil, err
	}
	return &stubSQLRows{columns: res.columns, rows: res.rows, nextErr: res.nextErr}, nil
}

type stubSQLRows struct {
	columns []string
	rows    [][]driver.Value
	nextErr error
	index   int
}

func (r *stubSQLRows) Columns() []string { return r.columns }
func (r *stubSQLRows) Close() error      { return nil }

func (r *stubSQLRows) Next(dest []driver.Value) error {
	if r.index >= len(r.rows) {
		if r.nextErr != nil {
			return r.nextErr
		}
		return io.EOF
	}
	copy(dest, r.rows[r.index])
	r.index++
	return nil
}

func openStubSQLDB(t *testing.T, results []stubDriverResultSet) (tfstateSQLDB, *stubSQLConnector) {
	t.Helper()
	connector := &stubSQLConnector{results: results}
	sqlDB := sql.OpenDB(connector)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return tfstateSQLDB{db: sqlDB}, connector
}

type capturedLogRecord struct {
	Level   slog.Level
	Message string
	Attrs   map[string]any
}

type capturingLogHandler struct {
	mu      sync.Mutex
	records []capturedLogRecord
}

func (*capturingLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *capturingLogHandler) WithAttrs([]slog.Attr) slog.Handler     { return h }
func (h *capturingLogHandler) WithGroup(string) slog.Handler          { return h }

func (h *capturingLogHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := map[string]any{}
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, capturedLogRecord{Level: r.Level, Message: r.Message, Attrs: attrs})
	return nil
}

func (h *capturingLogHandler) warnRecordsForClass(failureClass string) []capturedLogRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []capturedLogRecord
	for _, rec := range h.records {
		if rec.Level == slog.LevelWarn && rec.Attrs[telemetry.LogKeyFailureClass] == failureClass {
			out = append(out, rec)
		}
	}
	return out
}

func snapshotResultSet(rows ...[]driver.Value) stubDriverResultSet {
	return stubDriverResultSet{columns: []string{"lineage", "serial", "generation_id"}, rows: rows}
}

func configParserRowWithACL(resourceType, resourceName, acl string) string {
	return `{"name":"` + resourceType + `.` + resourceName + `","resource_type":"` + resourceType +
		`","resource_name":"` + resourceName + `","path":"main.tf","lang":"hcl","line_number":1,` +
		`"attributes":{"acl":"` + acl + `"}}`
}

func assertSnapshotMeta(t *testing.T, got, want snapshotMetadata, wantHasLineage bool, wantLineageState string) {
	t.Helper()
	if got != want {
		t.Fatalf("snapshotMetadata = %+v, want %+v", got, want)
	}
	if got.hasLineage() != wantHasLineage {
		t.Fatalf("hasLineage() = %v, want %v", got.hasLineage(), wantHasLineage)
	}
	if got.lineageState() != wantLineageState {
		t.Fatalf("lineageState() = %q, want %q", got.lineageState(), wantLineageState)
	}
}

func TestLoadActiveStateSnapshotNullableFields(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name             string
		row              []driver.Value
		want             snapshotMetadata
		wantHasLineage   bool
		wantLineageState string
	}{
		{
			name:             "null_lineage_and_null_serial",
			row:              []driver.Value{nil, nil, "gen-null-both"},
			want:             snapshotMetadata{generationID: "gen-null-both"},
			wantHasLineage:   false,
			wantLineageState: "null",
		},
		{
			name:             "null_lineage_valid_serial",
			row:              []driver.Value{nil, int64(5), "gen-null-lineage"},
			want:             snapshotMetadata{serial: 5, serialPresent: true, generationID: "gen-null-lineage"},
			wantHasLineage:   false,
			wantLineageState: "null",
		},
		{
			name:             "valid_lineage_null_serial",
			row:              []driver.Value{"lineage-1", nil, "gen-null-serial"},
			want:             snapshotMetadata{lineage: "lineage-1", lineagePresent: true, generationID: "gen-null-serial"},
			wantHasLineage:   true,
			wantLineageState: "present",
		},
		{
			name:             "empty_string_lineage_distinct_from_null",
			row:              []driver.Value{"", int64(0), "gen-empty-lineage"},
			want:             snapshotMetadata{lineagePresent: true, serialPresent: true, generationID: "gen-empty-lineage"},
			wantHasLineage:   false,
			wantLineageState: "empty",
		},
		{
			name:             "valid_lineage_zero_serial",
			row:              []driver.Value{"lineage-1", int64(0), "gen-zero-serial"},
			want:             snapshotMetadata{lineage: "lineage-1", lineagePresent: true, serialPresent: true, generationID: "gen-zero-serial"},
			wantHasLineage:   true,
			wantLineageState: "present",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, _ := openStubSQLDB(t, []stubDriverResultSet{snapshotResultSet(tc.row)})
			loader := PostgresDriftEvidenceLoader{DB: db}

			meta, ok, err := loader.loadActiveStateSnapshot(context.Background(), "state_snapshot:s3:hash-xyz")
			if err != nil {
				t.Fatalf("loadActiveStateSnapshot() error = %v, want nil", err)
			}
			if !ok {
				t.Fatal("loadActiveStateSnapshot() ok = false, want true")
			}
			assertSnapshotMeta(t, meta, tc.want, tc.wantHasLineage, tc.wantLineageState)
		})
	}
}

func TestLoadPriorStateSnapshotNullableFields(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name             string
		row              []driver.Value
		want             snapshotMetadata
		wantHasLineage   bool
		wantLineageState string
	}{
		{
			name:             "prior_null_lineage",
			row:              []driver.Value{nil, int64(4), "gen-prior-null-lineage"},
			want:             snapshotMetadata{serial: 4, serialPresent: true, generationID: "gen-prior-null-lineage"},
			wantHasLineage:   false,
			wantLineageState: "null",
		},
		{
			name:             "prior_null_serial",
			row:              []driver.Value{"lineage-1", nil, "gen-prior-null-serial"},
			want:             snapshotMetadata{lineage: "lineage-1", lineagePresent: true, generationID: "gen-prior-null-serial"},
			wantHasLineage:   true,
			wantLineageState: "present",
		},
		{
			name:             "prior_empty_string_lineage",
			row:              []driver.Value{"", int64(4), "gen-prior-empty-lineage"},
			want:             snapshotMetadata{lineagePresent: true, serial: 4, serialPresent: true, generationID: "gen-prior-empty-lineage"},
			wantHasLineage:   false,
			wantLineageState: "empty",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, _ := openStubSQLDB(t, []stubDriverResultSet{snapshotResultSet(tc.row)})
			loader := PostgresDriftEvidenceLoader{DB: db}

			meta, ok, err := loader.loadPriorStateSnapshot(context.Background(), "state_snapshot:s3:hash-xyz", 4)
			if err != nil {
				t.Fatalf("loadPriorStateSnapshot() error = %v, want nil", err)
			}
			if !ok {
				t.Fatal("loadPriorStateSnapshot() ok = false, want true")
			}
			assertSnapshotMeta(t, meta, tc.want, tc.wantHasLineage, tc.wantLineageState)
		})
	}
}

func TestLoadDriftEvidenceNullableActiveSnapshot(t *testing.T) {
	t.Parallel()

	anchor := tfstatebackend.CommitAnchor{
		RepoID: "repo-a", ScopeID: "repository:repo-a", CommitID: "gen-a1",
		BackendKind: "s3", LocatorHash: "hash-xyz",
	}
	stateScopeID := "state_snapshot:s3:hash-xyz"
	configRow := fixtures.ConfigResourcesArray(configParserRowWithACL("aws_s3_bucket", "logs", "private"))
	statePayload := fixtureStatePayload("aws_s3_bucket.logs", "aws_s3_bucket", "logs", `{"acl":"public-read"}`)

	cases := []struct {
		name              string
		snapshotRow       []driver.Value
		nilLogger         bool
		wantWarn          bool
		wantLineageState  string
		wantSerialPresent bool
	}{
		{"active_null_lineage_and_serial", []driver.Value{nil, nil, "gen-active-null-both"}, false, true, "null", false},
		{"active_null_lineage_nil_logger", []driver.Value{nil, nil, "gen-active-null-nolog"}, true, false, "", false},
		{"active_null_lineage_positive_serial", []driver.Value{nil, int64(5), "gen-active-null-lineage"}, false, true, "null", true},
		{"active_empty_string_lineage_positive_serial", []driver.Value{"", int64(5), "gen-active-empty-lineage"}, false, true, "empty", true},
		{"active_valid_lineage_null_serial", []driver.Value{"lineage-1", nil, "gen-active-null-serial"}, false, true, "present", false},
		{"active_valid_lineage_zero_serial_no_warn", []driver.Value{"lineage-1", int64(0), "gen-active-valid-zero"}, false, false, "", false},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, conn := openStubSQLDB(t, []stubDriverResultSet{
				{columns: []string{"terraform_modules", "relative_path"}},
				{columns: []string{"terraform_resources", "relative_path"}, rows: [][]driver.Value{{configRow, ""}}},
				snapshotResultSet(tc.snapshotRow),
				{columns: []string{"address", "payload"}, rows: [][]driver.Value{{"aws_s3_bucket.logs", statePayload}}},
			})
			logHandler := &capturingLogHandler{}
			loader := PostgresDriftEvidenceLoader{DB: db}
			if !tc.nilLogger {
				loader.Logger = slog.New(logHandler)
			}

			rows, err := loader.LoadDriftEvidence(context.Background(), stateScopeID, anchor)
			if err != nil {
				t.Fatalf("LoadDriftEvidence() error = %v, want nil", err)
			}
			if got, want := conn.queryCount(), 4; got != want {
				t.Fatalf("query count = %d, want %d (prior snapshot skipped)", got, want)
			}
			if got, want := len(rows), 1; got != want {
				t.Fatalf("len(rows) = %d, want %d", got, want)
			}
			if rows[0].Prior != nil {
				t.Fatalf("rows[0].Prior = %#v, want nil", rows[0].Prior)
			}
			if got, want := tfconfigstate.Classify(rows[0].Config, rows[0].State, rows[0].Prior), tfconfigstate.DriftKindAttributeDrift; got != want {
				t.Fatalf("Classify() = %q, want %q", got, want)
			}

			warns := logHandler.warnRecordsForClass("state_snapshot_metadata_missing")
			if !tc.wantWarn {
				if len(warns) != 0 {
					t.Fatalf("warn count = %d, want 0 (%#v)", len(warns), warns)
				}
				return
			}
			if got, want := len(warns), 1; got != want {
				t.Fatalf("warn count = %d, want %d", got, want)
			}
			attrs := warns[0].Attrs
			if attrs["snapshot.role"] != "active" || attrs["snapshot.lineage_state"] != tc.wantLineageState ||
				attrs["snapshot.serial_present"] != tc.wantSerialPresent || attrs[telemetry.LogKeyScopeID] != stateScopeID {
				t.Fatalf("unexpected warn attrs = %#v", attrs)
			}
		})
	}
}

func TestLoadDriftEvidencePriorSnapshotMissingLineage(t *testing.T) {
	t.Parallel()

	anchor := tfstatebackend.CommitAnchor{
		RepoID: "repo-a", ScopeID: "repository:repo-a", CommitID: "gen-a1",
		BackendKind: "s3", LocatorHash: "hash-xyz",
	}
	stateScopeID := "state_snapshot:s3:hash-xyz"
	configRows := fixtures.ConfigResourcesArray(
		configParserRowWithACL("aws_s3_bucket", "logs", "private"),
		fixtures.ConfigParserRow("aws_lambda_function", "worker"),
	)
	statePayload := fixtureStatePayload("aws_s3_bucket.logs", "aws_s3_bucket", "logs", `{"acl":"public-read"}`)

	cases := []struct {
		name             string
		priorSnapshotRow []driver.Value
		wantLineageState string
	}{
		{"prior_null_lineage", []driver.Value{nil, int64(4), "gen-prior-null"}, "null"},
		{"prior_empty_string_lineage", []driver.Value{"", int64(4), "gen-prior-empty"}, "empty"},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, conn := openStubSQLDB(t, []stubDriverResultSet{
				{columns: []string{"terraform_modules", "relative_path"}},
				{columns: []string{"terraform_resources", "relative_path"}, rows: [][]driver.Value{{configRows, ""}}},
				snapshotResultSet([]driver.Value{"lineage-2", int64(5), "gen-active"}),
				{columns: []string{"address", "payload"}, rows: [][]driver.Value{{"aws_s3_bucket.logs", statePayload}}},
				snapshotResultSet(tc.priorSnapshotRow),
			})
			logHandler := &capturingLogHandler{}
			loader := PostgresDriftEvidenceLoader{DB: db, Logger: slog.New(logHandler)}

			rows, err := loader.LoadDriftEvidence(context.Background(), stateScopeID, anchor)
			if err != nil {
				t.Fatalf("LoadDriftEvidence() error = %v, want nil", err)
			}
			// 5 queries: modules + config + active snapshot + active state + prior snapshot.
			// Prior state resources are skipped when prior lineage is missing so
			// neither false removed_from_state nor false LineageRotation suppression fires.
			if got, want := conn.queryCount(), 5; got != want {
				t.Fatalf("query count = %d, want %d", got, want)
			}

			byAddr := map[string]tfconfigstate.AddressedRow{}
			for _, row := range rows {
				byAddr[row.Address] = row
			}
			logsRow := byAddr["aws_s3_bucket.logs"]
			if logsRow.Prior != nil {
				t.Fatalf("logsRow.Prior = %#v, want nil", logsRow.Prior)
			}
			if got, want := tfconfigstate.Classify(logsRow.Config, logsRow.State, logsRow.Prior), tfconfigstate.DriftKindAttributeDrift; got != want {
				t.Fatalf("Classify(logs) = %q, want %q", got, want)
			}
			workerRow := byAddr["aws_lambda_function.worker"]
			if workerRow.Prior != nil {
				t.Fatalf("workerRow.Prior = %#v, want nil", workerRow.Prior)
			}
			if got, want := tfconfigstate.Classify(workerRow.Config, workerRow.State, workerRow.Prior), tfconfigstate.DriftKindAddedInConfig; got != want {
				t.Fatalf("Classify(worker) = %q, want %q", got, want)
			}

			warns := logHandler.warnRecordsForClass("state_snapshot_metadata_missing")
			if got, want := len(warns), 1; got != want {
				t.Fatalf("warn count = %d, want %d", got, want)
			}
			attrs := warns[0].Attrs
			if attrs["snapshot.role"] != "prior" || attrs["snapshot.lineage_state"] != tc.wantLineageState ||
				attrs["snapshot.serial_present"] != true || attrs[telemetry.LogKeyScopeID] != stateScopeID {
				t.Fatalf("unexpected warn attrs = %#v", attrs)
			}
		})
	}
}

func TestLoadStateSnapshotPropagatesRowsErrOnEmptyNext(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("connection reset mid-stream")
	cases := []struct {
		name     string
		wantRole string
		call     func(PostgresDriftEvidenceLoader) (snapshotMetadata, bool, error)
	}{
		{
			name:     "active",
			wantRole: "iterate active state snapshot",
			call: func(l PostgresDriftEvidenceLoader) (snapshotMetadata, bool, error) {
				return l.loadActiveStateSnapshot(context.Background(), "state_snapshot:s3:hash-xyz")
			},
		},
		{
			name:     "prior",
			wantRole: "iterate prior state snapshot",
			call: func(l PostgresDriftEvidenceLoader) (snapshotMetadata, bool, error) {
				return l.loadPriorStateSnapshot(context.Background(), "state_snapshot:s3:hash-xyz", 4)
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rs := snapshotResultSet()
			rs.nextErr = sentinel
			db, _ := openStubSQLDB(t, []stubDriverResultSet{rs})
			loader := PostgresDriftEvidenceLoader{DB: db}

			meta, ok, err := tc.call(loader)
			if !errors.Is(err, sentinel) {
				t.Fatalf("err = %v, want wrapped %v", err, sentinel)
			}
			if !strings.Contains(err.Error(), tc.wantRole) {
				t.Fatalf("err = %q, want substring %q", err.Error(), tc.wantRole)
			}
			if ok || meta != (snapshotMetadata{}) {
				t.Fatalf("got (%+v, %v), want zero metadata and ok=false", meta, ok)
			}
		})
	}
}
