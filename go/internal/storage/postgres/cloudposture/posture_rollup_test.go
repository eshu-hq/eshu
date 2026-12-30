// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestPostureFilterExtendedPredicatesSQL(t *testing.T) {
	t.Parallel()

	yes := true
	no := false

	sqlWithEnv, argsWithEnv := buildPostureListSQL(PostureFilter{
		ScopeIDs:         []string{"scope-1"},
		AccountID:        "123456789012",
		Environment:      "prod",
		EOLOnly:          true,
		HasPublicExploit: &yes,
		FixAvailable:     &no,
		Limit:            25,
		Offset:           10,
	})
	for _, want := range []string{
		"LEFT JOIN LATERAL",
		"cloud_account_metadata_current",
		`ORDER BY cam.observed_at DESC, cam.fencing_token DESC, cam.generation_id COLLATE "C" DESC, cam.scope_id ASC`,
		"COALESCE(acct_env.environment, 'UNKNOWN') =",
		"UPPER(p.eol_status) IN ('EOL', 'END_OF_LIFE', 'EXPIRED', 'UNSUPPORTED')",
		"p.public_exploit_count > 0",
		"(p.fix_os_update + p.fix_kernel_reboot + p.fix_app_dep) = 0",
		"ORDER BY p.critical_count DESC, p.high_count DESC, p.resource_id",
	} {
		if !strings.Contains(sqlWithEnv, want) {
			t.Fatalf("expected %q in SQL:\n%s", want, sqlWithEnv)
		}
	}
	if len(argsWithEnv) != 5 {
		t.Fatalf("args len = %d (%v), want 5", len(argsWithEnv), argsWithEnv)
	}
	if argsWithEnv[2] != AccountEnvProd {
		t.Fatalf("normalized env arg = %v, want %q", argsWithEnv[2], AccountEnvProd)
	}

	sqlFixTrue, _ := buildPostureListSQL(PostureFilter{
		HasPublicExploit: &no,
		FixAvailable:     &yes,
	})
	if !strings.Contains(sqlFixTrue, "public_exploit_count = 0") ||
		!strings.Contains(sqlFixTrue, "(fix_os_update + fix_kernel_reboot + fix_app_dep) > 0") {
		t.Fatalf("unexpected fix/exploit SQL:\n%s", sqlFixTrue)
	}
}

func TestPostureStoreCountAndRollup(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("rollup-boom")

	t.Run("nil checks and invalid group_by", func(t *testing.T) {
		t.Parallel()
		var nilStore *PostureStore
		if _, err := nilStore.Count(context.Background(), PostureFilter{}); err == nil {
			t.Fatal("expected error for nil store Count")
		}
		if _, err := NewPostureStore(nil).Rollup(context.Background(), PostureFilter{}, "platform", 10); err == nil {
			t.Fatal("expected error for nil DB Rollup")
		}
		if _, err := NewPostureStore(&stubDB{}).Rollup(context.Background(), PostureFilter{}, "invalid_dim", 10); err == nil {
			t.Fatal("expected error for unsupported group_by")
		}
	})

	t.Run("count returns totals, respects env join condition, and propagates errors", func(t *testing.T) {
		t.Parallel()
		if _, err := NewPostureStore(&stubDB{queryErr: sentinel}).Count(context.Background(), PostureFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("query err = %v, want %v", err, sentinel)
		}
		if emptyTotals, err := NewPostureStore(&stubDB{queryRows: &stubRows{}}).Count(context.Background(), PostureFilter{}); err != nil || emptyTotals.TotalResources != 0 {
			t.Fatalf("empty Count() = (%+v, %v), want zero and nil", emptyTotals, err)
		}
		if _, err := NewPostureStore(&stubDB{queryRows: &stubRows{err: sentinel}}).Count(context.Background(), PostureFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("empty iter err = %v, want %v", err, sentinel)
		}
		sampleRow := [][]any{{
			int64(12), int64(4), int64(3), int64(9),
			int64(5), int64(10), int64(20), int64(30), int64(2),
			int64(67), int64(4), int64(2),
			int64(15), int64(6), int64(8), int64(3),
		}}
		if _, err := NewPostureStore(&stubDB{queryRows: &stubRows{values: sampleRow, scanErr: sentinel}}).Count(context.Background(), PostureFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("scan err = %v, want %v", err, sentinel)
		}
		if _, err := NewPostureStore(&stubDB{queryRows: &stubRows{values: sampleRow, err: sentinel}}).Count(context.Background(), PostureFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("post-scan iter err = %v, want %v", err, sentinel)
		}

		dbNoEnv := &stubDB{queryRows: &stubRows{values: sampleRow}}
		got, err := NewPostureStore(dbNoEnv).Count(context.Background(), PostureFilter{
			ScopeIDs: []string{"scope-1"},
			EOLOnly:  true,
		})
		if err != nil {
			t.Fatalf("Count() err = %v", err)
		}
		if got.TotalResources != 12 || got.EOLResources != 4 || got.WithPublicExploit != 3 || got.WithFixAvailable != 9 || got.TotalFindingsCount != 67 {
			t.Fatalf("Count() = %+v", got)
		}
		if dbNoEnv.querySummaries[0] != "cloud_vulnerability_posture.count" {
			t.Fatalf("summary = %q", dbNoEnv.querySummaries[0])
		}
		if strings.Contains(dbNoEnv.queryCalls[0], "LEFT JOIN LATERAL") || strings.Contains(dbNoEnv.queryCalls[0], "cloud_account_metadata_current") {
			t.Fatalf("Count without env must not join account metadata:\n%s", dbNoEnv.queryCalls[0])
		}

		dbWithEnvScoped := &stubDB{queryRows: &stubRows{values: sampleRow}}
		if _, err := NewPostureStore(dbWithEnvScoped).Count(context.Background(), PostureFilter{
			ScopeIDs:    []string{"scope-1"},
			Environment: "prod",
		}); err != nil {
			t.Fatalf("Count(env+scope) err = %v", err)
		}
		if !strings.Contains(dbWithEnvScoped.queryCalls[0], "LEFT JOIN LATERAL") ||
			!strings.Contains(dbWithEnvScoped.queryCalls[0], "cam.scope_id = ANY($1::text[])") ||
			!strings.Contains(dbWithEnvScoped.queryCalls[0], "UPPER(p.eol_status)") {
			t.Fatalf("Count(env+scope) unexpected SQL:\n%s", dbWithEnvScoped.queryCalls[0])
		}

		dbWithEnvUnscoped := &stubDB{queryRows: &stubRows{values: sampleRow}}
		if _, err := NewPostureStore(dbWithEnvUnscoped).Count(context.Background(), PostureFilter{
			Environment: "non-prod",
		}); err != nil {
			t.Fatalf("Count(env,unscoped) err = %v", err)
		}
		if !strings.Contains(dbWithEnvUnscoped.queryCalls[0], "LEFT JOIN LATERAL") ||
			strings.Contains(dbWithEnvUnscoped.queryCalls[0], "cam.scope_id = ANY") {
			t.Fatalf("Count(env,unscoped) unexpected SQL:\n%s", dbWithEnvUnscoped.queryCalls[0])
		}
	})

	t.Run("rollup supports all six group_by dimensions, env join gating, and error wrapping", func(t *testing.T) {
		t.Parallel()
		if _, err := NewPostureStore(&stubDB{queryErr: sentinel}).Rollup(context.Background(), PostureFilter{}, "platform", 10); !errors.Is(err, sentinel) {
			t.Fatalf("Rollup query err = %v, want %v", err, sentinel)
		}
		sampleRollup := [][]any{{
			"AL2023", int64(8), int64(1), int64(2), int64(6),
			int64(3), int64(7), int64(10), int64(5), int64(25),
			int64(2), int64(10), int64(4), int64(3), int64(1),
		}}
		if _, err := NewPostureStore(&stubDB{queryRows: &stubRows{values: sampleRollup, scanErr: sentinel}}).Rollup(context.Background(), PostureFilter{}, "platform", 10); !errors.Is(err, sentinel) {
			t.Fatalf("Rollup scan err = %v, want %v", err, sentinel)
		}
		if _, err := NewPostureStore(&stubDB{queryRows: &stubRows{values: sampleRollup, err: sentinel}}).Rollup(context.Background(), PostureFilter{}, "platform", 10); !errors.Is(err, sentinel) {
			t.Fatalf("Rollup iter err = %v, want %v", err, sentinel)
		}

		dims := []string{"platform", "account_id", "env", "resource_type", "exposure_tier", "eol_status"}
		for _, dim := range dims {
			db := &stubDB{queryRows: &stubRows{values: sampleRollup}}
			groups, err := NewPostureStore(db).Rollup(context.Background(), PostureFilter{ScopeIDs: []string{"s1"}}, dim, 50)
			if err != nil {
				t.Fatalf("Rollup(%s) err = %v", dim, err)
			}
			if len(groups) != 1 || groups[0].Key != "AL2023" || groups[0].ResourceCount != 8 || groups[0].CriticalCount != 3 {
				t.Fatalf("Rollup(%s) got = %+v", dim, groups)
			}
			sqlText := db.queryCalls[0]
			if !strings.Contains(sqlText, "GROUP BY 1") || !strings.Contains(sqlText, "ORDER BY resource_count DESC, critical_count DESC, high_count DESC, group_key ASC") || !strings.Contains(sqlText, "LIMIT $") {
				t.Fatalf("Rollup(%s) unexpected SQL:\n%s", dim, sqlText)
			}
			if dim == "env" {
				if !strings.Contains(sqlText, "cloud_account_metadata_current") || !strings.Contains(sqlText, "cam.scope_id = ANY($1::text[])") {
					t.Fatalf("Rollup(env) missing scoped account metadata join:\n%s", sqlText)
				}
			} else if strings.Contains(sqlText, "cloud_account_metadata_current") {
				t.Fatalf("Rollup(%s) without env filter must not join account metadata:\n%s", dim, sqlText)
			}
		}

		// Non-env dimension WITH Environment filter must join account metadata.
		dbPlatEnv := &stubDB{queryRows: &stubRows{values: sampleRollup}}
		if _, err := NewPostureStore(dbPlatEnv).Rollup(context.Background(), PostureFilter{Environment: "prod"}, "platform", 10); err != nil {
			t.Fatalf("Rollup(platform+env) err = %v", err)
		}
		if !strings.Contains(dbPlatEnv.queryCalls[0], "LEFT JOIN LATERAL") ||
			!strings.Contains(dbPlatEnv.queryCalls[0], "p.platform") ||
			strings.Contains(dbPlatEnv.queryCalls[0], "cam.scope_id = ANY") {
			t.Fatalf("Rollup(platform+env) unexpected SQL:\n%s", dbPlatEnv.queryCalls[0])
		}
	})

	t.Run("read-only reader constructors fail writes closed and guard nil queryers", func(t *testing.T) {
		t.Parallel()
		if NewPostureReader(nil) != nil {
			t.Fatal("expected nil posture reader for nil queryer")
		}
		if NewSnapshotReader(nil) != nil {
			t.Fatal("expected nil snapshot reader for nil queryer")
		}
		if NewFindingReader(nil) != nil {
			t.Fatal("expected nil finding reader for nil queryer")
		}
		if NewTrustedAdvisorReader(nil) != nil {
			t.Fatal("expected nil trusted advisor reader for nil queryer")
		}
		if NewAccountMetadataReader(nil) != nil {
			t.Fatal("expected nil account metadata reader for nil queryer")
		}

		stub := &stubDB{
			queryRows: &stubRows{values: [][]any{{
				int64(1), int64(0), int64(0), int64(1),
				int64(0), int64(1), int64(0), int64(0), int64(0),
				int64(1), int64(0), int64(0),
				int64(1), int64(0), int64(0), int64(0),
			}}},
		}
		reader := NewPostureReader(stub)
		totals, err := reader.Count(context.Background(), PostureFilter{})
		if err != nil || totals.TotalResources != 1 {
			t.Fatalf("reader.Count() = %+v, err=%v", totals, err)
		}
		if _, err := reader.ReplaceScopeGeneration(context.Background(), PostureGenerationWrite{
			ScopeID: "s", GenerationID: "g",
		}); !errors.Is(err, ErrTransactionRequired) {
			t.Fatalf("write via read-only posture store err = %v, want ErrTransactionRequired", err)
		}
		if sr := NewSnapshotReader(&stubDB{}); sr == nil {
			t.Fatal("expected non-nil snapshot reader")
		}
		if fr := NewFindingReader(&stubDB{}); fr == nil {
			t.Fatal("expected non-nil finding reader")
		}
		if tr := NewTrustedAdvisorReader(&stubDB{}); tr == nil {
			t.Fatal("expected non-nil trusted advisor reader")
		}
		if ar := NewAccountMetadataReader(&stubDB{}); ar == nil {
			t.Fatal("expected non-nil account metadata reader")
		}
		if _, err := (readOnlyDB{Queryer: &stubDB{}}).ExecContext(context.Background(), "SELECT 1"); !errors.Is(err, ErrTransactionRequired) {
			t.Fatalf("readOnlyDB.ExecContext err = %v, want ErrTransactionRequired", err)
		}
	})
}

func TestBuildPostureRollupSQLOffset(t *testing.T) {
	t.Parallel()

	t.Run("offset zero omits OFFSET clause", func(t *testing.T) {
		t.Parallel()

		query, args, err := buildPostureRollupSQL(PostureFilter{Offset: 0}, "platform", 10)
		if err != nil {
			t.Fatalf("buildPostureRollupSQL() error = %v", err)
		}
		if strings.Contains(query, " OFFSET $") {
			t.Fatalf("offset 0 query unexpectedly contains OFFSET clause:\n%s", query)
		}
		if len(args) != 1 || args[0] != 10 {
			t.Fatalf("args = %#v, want [10]", args)
		}
	})

	t.Run("positive offset appends OFFSET clause and arg", func(t *testing.T) {
		t.Parallel()

		query, args, err := buildPostureRollupSQL(PostureFilter{Offset: 10}, "platform", 10)
		if err != nil {
			t.Fatalf("buildPostureRollupSQL() error = %v", err)
		}
		if !strings.Contains(query, " OFFSET $") {
			t.Fatalf("offset 10 query missing OFFSET clause:\n%s", query)
		}
		if len(args) != 2 || args[0] != 10 || args[1] != 10 {
			t.Fatalf("args = %#v, want [10 10]", args)
		}
	})
}
