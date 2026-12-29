// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace/noop"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/collectorcursor"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

type cursorTestCtxKey struct{}

type stubCursorRow struct {
	values []any
	read   bool
}

func (r *stubCursorRow) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *stubCursorRow) Scan(dest ...any) error {
	for i := range dest {
		switch d := dest[i].(type) {
		case *string:
			*d = r.values[i].(string)
		case *int64:
			*d = r.values[i].(int64)
		case *time.Time:
			*d = r.values[i].(time.Time)
		case *sql.NullTime:
			*d = r.values[i].(sql.NullTime)
		case *[]byte:
			*d = append([]byte(nil), r.values[i].([]byte)...)
		default:
			return errors.New("unsupported scan dest")
		}
	}
	return nil
}

func (*stubCursorRow) Err() error   { return nil }
func (*stubCursorRow) Close() error { return nil }

type stubSQLResult int64

func (stubSQLResult) LastInsertId() (int64, error) { return 0, nil }
func (r stubSQLResult) RowsAffected() (int64, error) {
	return int64(r), nil
}

type scopeCursorFakeDB struct {
	queryRow      *stubCursorRow
	queryErr      error
	execAffected  int64
	execErr       error
	lastQuery     string
	lastQueryArgs []any
	lastExec      string
	lastExecArgs  []any
}

func (f *scopeCursorFakeDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.lastQuery = query
	f.lastQueryArgs = append([]any(nil), args...)
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	if f.queryRow == nil {
		return emptyRows{}, nil
	}
	return f.queryRow, nil
}

func (f *scopeCursorFakeDB) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.lastExec = query
	f.lastExecArgs = append([]any(nil), args...)
	if f.execErr != nil {
		return nil, f.execErr
	}
	return stubSQLResult(f.execAffected), nil
}

func TestScopeCursorStoreAdapterForwardsReadsAndWriters(t *testing.T) {
	t.Parallel()

	if got := scopeCursorStore(nil); got != nil {
		t.Fatalf("scopeCursorStore(nil) = %v, want nil", got)
	}

	wm := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)
	updated := wm.Add(5 * time.Minute)

	t.Run("GetScopeCursor hit miss and error", func(t *testing.T) {
		t.Parallel()
		fake := &scopeCursorFakeDB{
			queryRow: &stubCursorRow{values: []any{
				"inst-1", "terraform_state", "tfstate://prod",
				"cur-1", `W/"etag-1"`, "42",
				sql.NullTime{Time: wm, Valid: true},
				[]byte(`{"lineage":"lin-1"}`),
				int64(3), "gen-3", "complete", updated,
				sql.NullTime{},
			}},
		}
		adapter := scopeCursorStore(fake)
		got, found, err := adapter.GetScopeCursor(context.Background(), "inst-1", scope.CollectorTerraformState, "tfstate://prod")
		if err != nil || !found {
			t.Fatalf("GetScopeCursor(hit) = (found=%v, err=%v), want true nil", found, err)
		}
		if got.CursorValue != "cur-1" || got.ETag != `W/"etag-1"` || got.Serial != "42" ||
			got.CASVersion != 3 || !got.UpdatedAt.Equal(updated) ||
			got.WatermarkAt == nil || !got.WatermarkAt.Equal(wm) ||
			!maps.Equal(got.Metadata, map[string]string{"lineage": "lin-1"}) {
			t.Fatalf("GetScopeCursor(hit) = %+v", got)
		}

		// Miss returns false, nil.
		missAdapter := scopeCursorStore(&scopeCursorFakeDB{})
		if _, found, err := missAdapter.GetScopeCursor(context.Background(), "inst-1", scope.CollectorTerraformState, "tfstate://missing"); err != nil || found {
			t.Fatalf("GetScopeCursor(miss) = (found=%v, err=%v), want false nil", found, err)
		}

		// DB error propagates wrapped.
		dbErr := errors.New("connection refused")
		errAdapter := scopeCursorStore(&scopeCursorFakeDB{queryErr: dbErr})
		if _, _, err := errAdapter.GetScopeCursor(context.Background(), "inst-1", scope.CollectorTerraformState, "tfstate://err"); !errors.Is(err, dbErr) {
			t.Fatalf("GetScopeCursor(err) = %v, want %v", err, dbErr)
		}
	})

	t.Run("CompareAndAdvanceWriter forwards options and context callbacks", func(t *testing.T) {
		t.Parallel()
		adapter := scopeCursorStore(&scopeCursorFakeDB{})
		ctx := context.WithValue(context.Background(), cursorTestCtxKey{}, "trace-42")
		commit := extensionhost.ScopeCursorCommit{
			CursorValue:  "cur-2",
			ETag:         `W/"etag-2"`,
			Serial:       "43",
			WatermarkAt:  &wm,
			Metadata:     map[string]string{"mode": "etag"},
			GenerationID: "gen-4",
			Outcome:      string(collectorcursor.OutcomeComplete),
			ObservedAt:   updated,
		}

		// Success path invokes OnApplied with commit ctx.
		appliedVal := ""
		conflictCount := 0
		execOK := &scopeCursorFakeDB{execAffected: 1}
		writer := adapter.CompareAndAdvanceWriter("inst-1", scope.CollectorTerraformState, "tfstate://prod", 3, commit, extensionhost.ScopeCursorWriteOptions{
			OnApplied:     func(c context.Context) { appliedVal, _ = c.Value(cursorTestCtxKey{}).(string) },
			OnCASConflict: func(context.Context) { conflictCount++ },
		})
		if err := writer(ctx, execOK); err != nil {
			t.Fatalf("CompareAndAdvanceWriter(ok) error = %v", err)
		}
		if appliedVal != "trace-42" || conflictCount != 0 {
			t.Fatalf("callbacks: applied=%q conflict=%d", appliedVal, conflictCount)
		}
		if !strings.Contains(execOK.lastExec, "UPDATE collector_scope_cursors") {
			t.Fatalf("exec SQL = %q, want UPDATE collector_scope_cursors", execOK.lastExec)
		}

		// CAS conflict with AllowCASConflictHold=false returns ErrCASConflict and invokes OnCASConflict with ctx.
		conflictVal := ""
		appliedCount := 0
		execConflict := &scopeCursorFakeDB{execAffected: 0}
		failWriter := adapter.CompareAndAdvanceWriter("inst-1", scope.CollectorTerraformState, "tfstate://prod", 3, commit, extensionhost.ScopeCursorWriteOptions{
			AllowCASConflictHold: false,
			OnApplied:            func(context.Context) { appliedCount++ },
			OnCASConflict:        func(c context.Context) { conflictVal, _ = c.Value(cursorTestCtxKey{}).(string) },
		})
		if err := failWriter(ctx, execConflict); !errors.Is(err, collectorcursor.ErrCASConflict) {
			t.Fatalf("CompareAndAdvanceWriter(conflict) err = %v, want ErrCASConflict", err)
		}
		if conflictVal != "trace-42" || appliedCount != 0 {
			t.Fatalf("callbacks: conflict=%q applied=%d", conflictVal, appliedCount)
		}

		// CAS conflict with AllowCASConflictHold=true swallows ErrCASConflict and still invokes OnCASConflict.
		holdConflicts := 0
		holdWriter := adapter.CompareAndAdvanceWriter("inst-1", scope.CollectorTerraformState, "tfstate://prod", 0, commit, extensionhost.ScopeCursorWriteOptions{
			AllowCASConflictHold: true,
			OnCASConflict:        func(context.Context) { holdConflicts++ },
		})
		if err := holdWriter(ctx, execConflict); err != nil {
			t.Fatalf("CompareAndAdvanceWriter(hold conflict) err = %v, want nil", err)
		}
		if holdConflicts != 1 {
			t.Fatalf("holdConflicts = %d, want 1", holdConflicts)
		}
		if !strings.Contains(execConflict.lastExec, "INSERT INTO collector_scope_cursors") {
			t.Fatalf("exec SQL = %q, want INSERT INTO collector_scope_cursors", execConflict.lastExec)
		}

		// Non-CAS DB error still fails even with AllowCASConflictHold=true.
		dbErr := errors.New("deadlock detected")
		if err := holdWriter(ctx, &scopeCursorFakeDB{execErr: dbErr}); !errors.Is(err, dbErr) {
			t.Fatalf("CompareAndAdvanceWriter(dbErr) = %v, want %v", err, dbErr)
		}
	})

	t.Run("TouchUnchangedWriter forwards options and context callbacks", func(t *testing.T) {
		t.Parallel()
		adapter := scopeCursorStore(&scopeCursorFakeDB{})
		ctx := context.WithValue(context.Background(), cursorTestCtxKey{}, "touch-ctx")

		appliedVal := ""
		execOK := &scopeCursorFakeDB{execAffected: 1}
		writer := adapter.TouchUnchangedWriter("inst-1", scope.CollectorGrafana, "grafana://prod", 2, "gen-u", updated, extensionhost.ScopeCursorWriteOptions{
			AllowCASConflictHold: true,
			OnApplied:            func(c context.Context) { appliedVal, _ = c.Value(cursorTestCtxKey{}).(string) },
		})
		if err := writer(ctx, execOK); err != nil {
			t.Fatalf("TouchUnchangedWriter(ok) err = %v", err)
		}
		if appliedVal != "touch-ctx" {
			t.Fatalf("appliedVal = %q, want touch-ctx", appliedVal)
		}
		if !strings.Contains(execOK.lastExec, "last_unchanged_at") {
			t.Fatalf("exec SQL = %q, want TouchUnchangedCursorQuery", execOK.lastExec)
		}

		conflictVal := ""
		holdWriter := adapter.TouchUnchangedWriter("inst-1", scope.CollectorGrafana, "grafana://prod", 2, "gen-u", updated, extensionhost.ScopeCursorWriteOptions{
			AllowCASConflictHold: true,
			OnCASConflict:        func(c context.Context) { conflictVal, _ = c.Value(cursorTestCtxKey{}).(string) },
		})
		if err := holdWriter(ctx, &scopeCursorFakeDB{execAffected: 0}); err != nil {
			t.Fatalf("TouchUnchangedWriter(hold conflict) err = %v, want nil", err)
		}
		if conflictVal != "touch-ctx" {
			t.Fatalf("conflictVal = %q, want touch-ctx", conflictVal)
		}
	})
}

// TestBuildClaimedServiceWiresScopeCursorStore proves that buildClaimedService
// unconditionally wires collectorcursor.Store into extensionhost.Config for
// hosted collector kinds:
//  1. Static host_scope_cursor in activation config fails closed at startup.
//  2. A live NextClaimed call queries collector_scope_cursors, injects the
//     stored cursor into Request.Config["host_scope_cursor"], and arms both
//     StateWriter and FreshnessSkipStateWriter when the satellite emits "cursor".
func TestBuildClaimedServiceWiresScopeCursorStore(t *testing.T) {
	if os.Getenv("ESHU_COMPONENT_CURSOR_WIRED_HELPER") == "1" {
		cursorWiredHelper(t)
		os.Exit(0)
	}

	t.Run("rejects static host_scope_cursor at startup because ScopeCursorStore is wired", func(t *testing.T) {
		componentHome := t.TempDir()
		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		raw := `host:
  sourceSystem: openssf-scorecard
  scope:
    id: github.com/example/widgets
    kind: repository
process:
  command: /bin/true
config:
  host_scope_cursor:
    etag: forged
`
		if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		installEnabledComponent(t, componentHome, component.RuntimeAdapterProcess, cfgPath)

		_, err := buildClaimedService(
			&fakeExecQueryer{},
			mapEnv(map[string]string{
				envComponentHome:            componentHome,
				envComponentTrustMode:       component.TrustModeAllowlist,
				envComponentAllowIDs:        "dev.eshu.examples.scorecard",
				envComponentAllowPublishers: "eshu-hq",
				envComponentCoreVersion:     "dev",
				envCollectorOwnerID:         "component-owner-cursor",
			}),
			noop.NewTracerProvider().Tracer("test"),
			nil,
			nil,
		)
		if err == nil || !strings.Contains(err.Error(), extensionhost.HostScopeCursorKey) {
			t.Fatalf("buildClaimedService() err = %v, want rejection naming %q", err, extensionhost.HostScopeCursorKey)
		}
	})

	t.Run("injects stored cursor and arms writers through buildClaimedService", func(t *testing.T) {
		dump := filepath.Join(t.TempDir(), "cursor.json")
		componentHome := t.TempDir()
		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		raw := `host:
  sourceSystem: openssf-scorecard
  scope:
    id: github.com/example/widgets
    kind: repository
process:
  command: ` + os.Args[0] + `
  args:
    - -test.run=TestBuildClaimedServiceWiresScopeCursorStore
  env:
    - ESHU_COMPONENT_CURSOR_WIRED_HELPER=1
    - ESHU_COMPONENT_CURSOR_DUMP=` + dump + `
config:
  source:
    input: /fixtures/scorecard.json
`
		if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		installEnabledComponentV1Alpha3(t, componentHome, cfgPath)

		updated := time.Date(2026, time.December, 26, 18, 0, 0, 0, time.UTC)
		fakeDB := &scopeCursorFakeDB{
			queryRow: &stubCursorRow{values: []any{
				"scorecard-local", "scorecard", "repo-eshu",
				"cur-v1", `W/"v1"`, "7",
				sql.NullTime{},
				[]byte(`{"mode":"etag"}`),
				int64(1), "gen-0", "complete", updated,
				sql.NullTime{},
			}},
		}
		service, err := buildClaimedService(
			fakeDB,
			mapEnv(map[string]string{
				envComponentHome:            componentHome,
				envComponentTrustMode:       component.TrustModeAllowlist,
				envComponentAllowIDs:        "dev.eshu.examples.scorecard",
				envComponentAllowPublishers: "eshu-hq",
				envComponentCoreVersion:     "dev",
				envCollectorOwnerID:         "component-owner-cursor",
			}),
			noop.NewTracerProvider().Tracer("test"),
			nil,
			nil,
		)
		if err != nil {
			t.Fatalf("buildClaimedService() error = %v", err)
		}
		source, ok := service.Source.(*extensionhost.Source)
		if !ok {
			t.Fatalf("Source = %T, want *extensionhost.Source", service.Source)
		}

		collected, ok, err := source.NextClaimed(context.Background(), wiredProofWorkItem())
		if err != nil || !ok {
			t.Fatalf("NextClaimed() ok=%v err=%v", ok, err)
		}
		if !strings.Contains(fakeDB.lastQuery, "collector_scope_cursors") {
			t.Fatalf("expected collector_scope_cursors query, got %q", fakeDB.lastQuery)
		}
		if collected.StateWriter == nil || collected.FreshnessSkipStateWriter == nil {
			t.Fatalf("expected StateWriter and FreshnessSkipStateWriter armed, got state=%v freshness=%v",
				collected.StateWriter != nil, collected.FreshnessSkipStateWriter != nil)
		}

		rawInjected, err := os.ReadFile(dump)
		if err != nil {
			t.Fatalf("read injected cursor dump: %v", err)
		}
		var injected map[string]any
		if err := json.Unmarshal(rawInjected, &injected); err != nil {
			t.Fatalf("unmarshal injected cursor: %v", err)
		}
		if injected["etag"] != `W/"v1"` || injected["serial"] != "7" || injected["cas_version"] != float64(1) {
			t.Fatalf("injected host_scope_cursor = %#v", injected)
		}

		// Execute armed StateWriter and verify UPDATE collector_scope_cursors runs with expectedVersion=1.
		execDB := &scopeCursorFakeDB{execAffected: 1}
		if err := collected.StateWriter(context.Background(), execDB); err != nil {
			t.Fatalf("StateWriter() err = %v", err)
		}
		if !strings.Contains(execDB.lastExec, "UPDATE collector_scope_cursors") {
			t.Fatalf("StateWriter SQL = %q, want UPDATE collector_scope_cursors", execDB.lastExec)
		}
	})
}

func installEnabledComponentV1Alpha3(t *testing.T, home, configPath string) {
	t.Helper()
	manifestPath := writeComponentManifest(t, component.RuntimeAdapterProcess)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	upgraded := strings.Replace(string(raw), component.CollectorSDKProtocolV1Alpha1, component.CollectorSDKProtocolV1Alpha3, 1)
	if upgraded == string(raw) {
		t.Fatalf("manifest did not contain %s", component.CollectorSDKProtocolV1Alpha1)
	}
	if err := os.WriteFile(manifestPath, []byte(upgraded), 0o600); err != nil {
		t.Fatalf("write upgraded manifest: %v", err)
	}
	manifest, err := component.LoadManifest(manifestPath)
	if err != nil {
		t.Fatalf("LoadManifest(): %v", err)
	}
	policy := component.Policy{
		Mode:              component.TrustModeAllowlist,
		AllowedIDs:        []string{manifest.Metadata.ID},
		AllowedPublishers: []string{manifest.Metadata.Publisher},
		CoreVersion:       "dev",
	}
	registry := component.NewRegistry(home)
	if _, err := registry.Install(manifestPath, policy.Verify(manifest)); err != nil {
		t.Fatalf("Install(): %v", err)
	}
	if _, err := registry.Enable(manifest.Metadata.ID, component.Activation{
		InstanceID:    "scorecard-local",
		Mode:          "scheduled",
		ClaimsEnabled: true,
		ConfigPath:    configPath,
	}); err != nil {
		t.Fatalf("Enable(): %v", err)
	}
}

func cursorWiredHelper(t *testing.T) {
	t.Helper()
	var request extensionhost.Request
	if err := json.NewDecoder(os.Stdin).Decode(&request); err != nil {
		t.Fatalf("Decode(stdin): %v", err)
	}
	dump := os.Getenv("ESHU_COMPONENT_CURSOR_DUMP")
	encodedCursor, err := json.Marshal(request.Config[extensionhost.HostScopeCursorKey])
	if err != nil {
		t.Fatalf("marshal host_scope_cursor: %v", err)
	}
	if err := os.WriteFile(dump, encodedCursor, 0o600); err != nil {
		t.Fatalf("WriteFile(dump): %v", err)
	}
	now := time.Now().UTC()
	out := map[string]any{
		"protocol_version": request.ProtocolVersion,
		"state":            sdkcollector.ResultComplete,
		"claim":            request.Claim,
		"generation": sdkcollector.Generation{
			ID:            request.Claim.GenerationID,
			ObservedAt:    now,
			FreshnessHint: `W/"v2"`,
		},
		"facts": []sdkcollector.Fact{{
			Kind:             "dev.eshu.examples.scorecard.snapshot",
			SchemaVersion:    "1.0.0",
			StableKey:        "scorecard:repo-eshu",
			SourceConfidence: sdkcollector.SourceConfidenceReported,
			ObservedAt:       now,
			SourceRef: sdkcollector.SourceRef{
				SourceSystem: request.Claim.SourceSystem,
				ScopeID:      request.Claim.Scope.ID,
				GenerationID: request.Claim.GenerationID,
				FactKey:      "scorecard:repo-eshu",
				URI:          "git://repo-eshu",
				RecordID:     "scorecard-record",
			},
			Payload: map[string]any{"score": 99, "state": "pass"},
		}},
		"statuses": []sdkcollector.Status{{
			Class:     sdkcollector.StatusComplete,
			FactCount: 1,
		}},
		"cursor": map[string]any{
			"etag":   `W/"v2"`,
			"serial": "8",
		},
	}
	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		t.Fatalf("Encode(stdout): %v", err)
	}
}
