// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

func sampleAccountRow(acct string, now time.Time) AccountMetadataRow {
	return AccountMetadataRow{
		Provider:     "aws",
		AccountID:    acct,
		Alias:        "acme-prod",
		Environment:  AccountEnvProd,
		OrgUnitID:    "ou-1",
		OrgUnitPath:  "/Root/Prod",
		Status:       "ACTIVE",
		Tags:         map[string]string{"env": "prod"},
		FencingToken: 10,
		ObservedAt:   now,
	}
}

func TestAccountMetadataStoreReplaceScopeGeneration(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	sentinel := errors.New("boom")

	t.Run("nil receiver", func(t *testing.T) {
		t.Parallel()
		var s *AccountMetadataStore
		if _, err := s.ReplaceScopeGeneration(context.Background(), AccountMetadataGenerationWrite{}); err == nil {
			t.Fatal("expected error for nil store")
		}
	})

	t.Run("invalid row rejects before begin", func(t *testing.T) {
		t.Parallel()
		db := &stubDB{tx: &stubTx{}}
		_, err := NewAccountMetadataStore(db).ReplaceScopeGeneration(context.Background(), AccountMetadataGenerationWrite{
			ScopeID: "scope-1", GenerationID: "gen-1",
			Rows: []AccountMetadataRow{{Provider: "aws"}},
		})
		if err == nil {
			t.Fatal("expected normalize error")
		}
	})

	t.Run("begin error propagates", func(t *testing.T) {
		t.Parallel()
		db := &stubDB{beginErr: sentinel}
		_, err := NewAccountMetadataStore(db).ReplaceScopeGeneration(context.Background(), AccountMetadataGenerationWrite{
			ScopeID: "scope-1", GenerationID: "gen-1",
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want %v", err, sentinel)
		}
	})

	t.Run("superseded skips write and reports stale count", func(t *testing.T) {
		t.Parallel()
		tx := &stubTx{activeGen: sql.NullString{String: "gen-2", Valid: true}}
		res, err := NewAccountMetadataStore(&stubDB{tx: tx}).ReplaceScopeGeneration(context.Background(), AccountMetadataGenerationWrite{
			ScopeID: "scope-1", GenerationID: "gen-1", Complete: true,
			Rows: []AccountMetadataRow{sampleAccountRow("111111111111", now)},
		})
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if !res.Superseded || res.PruneStatus != PruneStatusSuperseded || res.StaleSkipped != 1 {
			t.Fatalf("res = %+v", res)
		}
		if tx.committed || !tx.rolledBack {
			t.Fatalf("committed=%v rolledBack=%v", tx.committed, tx.rolledBack)
		}
	})

	t.Run("partial generation multi-batch upsert and stale skipped math", func(t *testing.T) {
		t.Parallel()
		rows := make([]AccountMetadataRow, upsertBatchSize+1)
		for i := range rows {
			rows[i] = sampleAccountRow(fmt.Sprintf("%012d", i+1), now)
		}
		tx := &stubTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, upsertRows: 200}
		res, err := NewAccountMetadataStore(&stubDB{tx: tx}).ReplaceScopeGeneration(context.Background(), AccountMetadataGenerationWrite{
			ScopeID: "scope-1", GenerationID: "gen-1", Complete: false, Rows: rows,
		})
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if tx.upsertCalls != 2 || res.Upserted != 400 || res.StaleSkipped != int64(len(rows))-400 {
			t.Fatalf("upsertCalls=%d res=%+v", tx.upsertCalls, res)
		}
		if res.PruneStatus != PruneStatusNotComplete || !tx.committed || tx.rolledBack {
			t.Fatalf("res=%+v committed=%v rolledBack=%v", res, tx.committed, tx.rolledBack)
		}
	})

	t.Run("complete generation prunes with batch token", func(t *testing.T) {
		t.Parallel()
		tx := &stubTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, upsertRows: 1, pruneRows: 2}
		res, err := NewAccountMetadataStore(&stubDB{tx: tx}).ReplaceScopeGeneration(context.Background(), AccountMetadataGenerationWrite{
			ScopeID: "scope-1", GenerationID: "gen-1", Complete: true,
			HasFencingToken: true, FencingToken: 10, PruneWatermark: now,
			Rows: []AccountMetadataRow{sampleAccountRow("111111111111", now)},
		})
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if res.Upserted != 1 || res.StaleSkipped != 0 || res.Pruned != 2 ||
			res.PruneStatus != PruneStatusApplied || res.PruneFenceSource != PruneFenceSourceBatch {
			t.Fatalf("res = %+v", res)
		}
		if !tx.committed || tx.rolledBack || len(tx.execCalls) != 3 || tx.execCalls[2] != pruneAbsentAccountMetadataSQL {
			t.Fatalf("committed=%v rolledBack=%v execCalls=%d", tx.committed, tx.rolledBack, len(tx.execCalls))
		}
	})

	t.Run("complete generation prunes by watermark when active matches and skips when not active", func(t *testing.T) {
		t.Parallel()
		txActive := &stubTx{
			activeGen:  sql.NullString{String: "gen-1", Valid: true},
			watermark:  sql.NullTime{Time: now, Valid: true},
			upsertRows: 1, pruneRows: 3,
		}
		res, err := NewAccountMetadataStore(&stubDB{tx: txActive}).ReplaceScopeGeneration(context.Background(), AccountMetadataGenerationWrite{
			ScopeID: "scope-1", GenerationID: "gen-1", Complete: true,
			Rows: []AccountMetadataRow{sampleAccountRow("111111111111", now)},
		})
		if err != nil {
			t.Fatalf("active err = %v", err)
		}
		if res.Pruned != 3 || res.PruneStatus != PruneStatusApplied || res.PruneFenceSource != PruneFenceSourceGenWatermark {
			t.Fatalf("active res = %+v", res)
		}
		if txActive.execCalls[2] != pruneAbsentAccountMetadataByWatermarkSQL || !txActive.committed || txActive.rolledBack {
			t.Fatalf("unexpected active tx state: calls=%d committed=%v rolledBack=%v", len(txActive.execCalls), txActive.committed, txActive.rolledBack)
		}

		txInactive := &stubTx{
			watermark:  sql.NullTime{Time: now, Valid: true},
			upsertRows: 1,
		}
		res2, err := NewAccountMetadataStore(&stubDB{tx: txInactive}).ReplaceScopeGeneration(context.Background(), AccountMetadataGenerationWrite{
			ScopeID: "scope-1", GenerationID: "gen-1", Complete: true,
			Rows: []AccountMetadataRow{sampleAccountRow("111111111111", now)},
		})
		if err != nil {
			t.Fatalf("inactive err = %v", err)
		}
		if res2.PruneStatus != PruneStatusSkipped || !txInactive.committed || txInactive.rolledBack || len(txInactive.execCalls) != 2 {
			t.Fatalf("inactive res=%+v calls=%d committed=%v rolledBack=%v", res2, len(txInactive.execCalls), txInactive.committed, txInactive.rolledBack)
		}
	})

	errCases := []struct {
		name  string
		setup func() *stubTx
	}{
		{name: "upsert exec error", setup: func() *stubTx { return &stubTx{upsertErr: sentinel} }},
		{name: "upsert rows affected error", setup: func() *stubTx { return &stubTx{upsertRowsAffectedErr: sentinel} }},
		{name: "resolve prune fence error", setup: func() *stubTx { return &stubTx{upsertRows: 1, watermarkErr: sentinel} }},
		{name: "prune exec error", setup: func() *stubTx { return &stubTx{upsertRows: 1, pruneErr: sentinel} }},
		{name: "prune rows affected error", setup: func() *stubTx { return &stubTx{upsertRows: 1, pruneRowsAffectedErr: sentinel} }},
		{name: "commit error", setup: func() *stubTx { return &stubTx{upsertRows: 1, commitErr: sentinel} }},
	}
	for _, tc := range errCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tx := tc.setup()
			tx.activeGen = sql.NullString{String: "gen-1", Valid: true}
			write := AccountMetadataGenerationWrite{
				ScopeID: "scope-1", GenerationID: "gen-1", Complete: true,
				HasFencingToken: true, FencingToken: 10, PruneWatermark: now,
				Rows: []AccountMetadataRow{sampleAccountRow("111111111111", now)},
			}
			if tc.name == "resolve prune fence error" {
				write.PruneWatermark = time.Time{}
			}
			_, err := NewAccountMetadataStore(&stubDB{tx: tx}).ReplaceScopeGeneration(context.Background(), write)
			if !errors.Is(err, sentinel) {
				t.Fatalf("err = %v, want %v", err, sentinel)
			}
			if !tx.rolledBack {
				t.Fatal("expected rollback on error")
			}
		})
	}
}

func TestAccountMetadataStoreListAndGetByAccountID(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	sentinel := errors.New("query-fail")
	sampleVals := []any{
		"scope-1", "aws", "123456789012", "acme-prod", AccountEnvProd,
		"ou-1", "/Root/Prod", "ACTIVE", []byte(`{"env":"prod"}`), "gen-1",
		int64(7), now, now,
	}

	t.Run("List nil store and nil DB", func(t *testing.T) {
		t.Parallel()
		var nilStore *AccountMetadataStore
		if _, err := nilStore.List(context.Background(), AccountMetadataFilter{}); err == nil {
			t.Fatal("expected error for nil store")
		}
		if _, err := NewAccountMetadataStore(nil).List(context.Background(), AccountMetadataFilter{}); err == nil {
			t.Fatal("expected error for nil DB")
		}
	})

	t.Run("List and GetByAccountID return wrapped error on corrupt tags JSON", func(t *testing.T) {
		t.Parallel()
		badVals := append([]any(nil), sampleVals...)
		badVals[8] = []byte("{bad")

		_, err := NewAccountMetadataStore(&stubDB{queryRows: &stubRows{values: [][]any{badVals}}}).List(context.Background(), AccountMetadataFilter{})
		if err == nil {
			t.Fatal("List() error = nil, want wrapped JSON syntax error")
		}
		var syntaxErr *json.SyntaxError
		if !errors.As(err, &syntaxErr) {
			t.Fatalf("List() error = %v, want *json.SyntaxError", err)
		}

		_, found, err := NewAccountMetadataStore(&stubDB{queryRows: &stubRows{values: [][]any{badVals}}}).GetByAccountID(context.Background(), nil, "aws", "123456789012")
		if found {
			t.Fatal("GetByAccountID() found = true on corrupt tags JSON, want false")
		}
		if err == nil {
			t.Fatal("GetByAccountID() error = nil, want wrapped JSON syntax error")
		}
		if !errors.As(err, &syntaxErr) {
			t.Fatalf("GetByAccountID() error = %v, want *json.SyntaxError", err)
		}
	})

	t.Run("List query scan and rows.Err errors wrap cause", func(t *testing.T) {
		t.Parallel()
		if _, err := NewAccountMetadataStore(&stubDB{queryErr: sentinel}).List(context.Background(), AccountMetadataFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("query err = %v, want %v", err, sentinel)
		}
		if _, err := NewAccountMetadataStore(&stubDB{queryRows: &stubRows{values: [][]any{sampleVals}, scanErr: sentinel}}).List(context.Background(), AccountMetadataFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("scan err = %v, want %v", err, sentinel)
		}
		if _, err := NewAccountMetadataStore(&stubDB{queryRows: &stubRows{err: sentinel}}).List(context.Background(), AccountMetadataFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("rows.Err = %v, want %v", err, sentinel)
		}
	})

	t.Run("List scans rows and builds filters with offset", func(t *testing.T) {
		t.Parallel()
		db := &stubDB{queryRows: &stubRows{values: [][]any{sampleVals}}}
		rows, err := NewAccountMetadataStore(db).List(context.Background(), AccountMetadataFilter{
			ScopeIDs: []string{"scope-1"}, Provider: "aws", AccountID: "123456789012",
			Environment: AccountEnvProd, OrgUnitID: "ou-1", Limit: 50, Offset: 10,
		})
		if err != nil {
			t.Fatalf("List() err = %v", err)
		}
		if len(rows) != 1 || rows[0].AccountID != "123456789012" || rows[0].Tags["env"] != "prod" {
			t.Fatalf("rows = %+v", rows)
		}
		q := db.queryCalls[0]
		for _, sub := range []string{"scope_id = ANY($1::text[])", "provider = $2", "account_id = $3", "environment = $4", "org_unit_id <> '' AND org_unit_id = $5", "LIMIT $6", "OFFSET $7"} {
			if !strings.Contains(q, sub) {
				t.Errorf("SQL missing %q:\n%s", sub, q)
			}
		}
		if db.queryArgs[0][5] != 50 || db.queryArgs[0][6] != 10 {
			t.Fatalf("unexpected limit/offset args: %v", db.queryArgs[0])
		}
		qNoOff, argsNoOff := buildAccountMetadataListSQL(AccountMetadataFilter{})
		if strings.Contains(qNoOff, "OFFSET") || strings.Contains(qNoOff, "scope_id = ANY") || len(argsNoOff) != 1 {
			t.Fatalf("unexpected bare SQL: %s args=%v", qNoOff, argsNoOff)
		}
	})

	t.Run("GetByAccountID nil store nil DB and errors return found=false", func(t *testing.T) {
		t.Parallel()
		var nilStore *AccountMetadataStore
		if _, found, err := nilStore.GetByAccountID(context.Background(), nil, "aws", "123"); err == nil || found {
			t.Fatalf("nil store: found=%v err=%v", found, err)
		}
		if _, found, err := NewAccountMetadataStore(nil).GetByAccountID(context.Background(), nil, "aws", "123"); err == nil || found {
			t.Fatalf("nil DB: found=%v err=%v", found, err)
		}
		if _, found, err := NewAccountMetadataStore(&stubDB{queryErr: sentinel}).GetByAccountID(context.Background(), nil, "aws", "123"); !errors.Is(err, sentinel) || found {
			t.Fatalf("query err: found=%v err=%v", found, err)
		}
		if _, found, err := NewAccountMetadataStore(&stubDB{queryRows: &stubRows{err: sentinel}}).GetByAccountID(context.Background(), nil, "aws", "123"); !errors.Is(err, sentinel) || found {
			t.Fatalf("empty rows.Err: found=%v err=%v", found, err)
		}
		if _, found, err := NewAccountMetadataStore(&stubDB{queryRows: &stubRows{values: [][]any{sampleVals}, scanErr: sentinel}}).GetByAccountID(context.Background(), nil, "aws", "123"); !errors.Is(err, sentinel) || found {
			t.Fatalf("scan err: found=%v err=%v", found, err)
		}
		if _, found, err := NewAccountMetadataStore(&stubDB{queryRows: &stubRows{values: [][]any{sampleVals}, err: sentinel}}).GetByAccountID(context.Background(), nil, "aws", "123"); !errors.Is(err, sentinel) || found {
			t.Fatalf("post-scan rows.Err: found=%v err=%v", found, err)
		}
	})

	t.Run("GetByAccountID happy path with and without scope filter", func(t *testing.T) {
		t.Parallel()
		db := &stubDB{queryRows: &stubRows{values: [][]any{sampleVals}}}
		row, found, err := NewAccountMetadataStore(db).GetByAccountID(context.Background(), []string{"scope-1"}, "aws", "123456789012")
		if err != nil || !found || row.AccountID != "123456789012" || row.Tags["env"] != "prod" {
			t.Fatalf("row=%+v found=%v err=%v", row, found, err)
		}
		if !strings.Contains(db.queryCalls[0], "scope_id = ANY($3::text[])") {
			t.Fatalf("missing scope filter: %s", db.queryCalls[0])
		}
		if _, ok := db.queryArgs[0][2].(array.StringArray); !ok {
			t.Fatalf("scope arg type = %T", db.queryArgs[0][2])
		}
		qNoScope, argsNoScope := buildAccountMetadataGetByAccountIDSQL(nil, "", "123456789012")
		if strings.Contains(qNoScope, "scope_id = ANY") || strings.Contains(qNoScope, "provider =") || len(argsNoScope) != 1 {
			t.Fatalf("unexpected bare get SQL: %s args=%v", qNoScope, argsNoScope)
		}
	})
}

func TestNormalizeAccountMetadataRowsDedupAndSort(t *testing.T) {
	t.Parallel()
	t1 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)

	for _, bad := range []AccountMetadataRow{
		{AccountID: "111", ObservedAt: t1},
		{Provider: "aws", ObservedAt: t1},
		{Provider: "aws", AccountID: "111"},
		{Provider: "aws", AccountID: "111", Environment: "BAD", ObservedAt: t1},
	} {
		if _, err := normalizeAccountMetadataRows("s", "g", []AccountMetadataRow{bad}); err == nil {
			t.Fatalf("expected error for %+v", bad)
		}
	}

	rows, err := normalizeAccountMetadataRows("s", "g", []AccountMetadataRow{
		{Provider: "gcp", AccountID: "proj-1", Alias: "prod-1", FencingToken: 1, ObservedAt: t1},
		{Provider: "aws", AccountID: "222", Alias: "keep-high-token", Environment: AccountEnvProd, FencingToken: 10, ObservedAt: t1},
		{Provider: "aws", AccountID: "222", Alias: "drop-low-token", Environment: AccountEnvProd, FencingToken: 5, ObservedAt: t2},
		{Provider: "aws", AccountID: "333", Alias: "drop-low-first", Environment: AccountEnvNonProd, FencingToken: 5, ObservedAt: t2},
		{Provider: "aws", AccountID: "333", Alias: "keep-high-second", Environment: AccountEnvNonProd, FencingToken: 10, ObservedAt: t1},
		{Provider: "aws", AccountID: "444", Alias: "keep-newer-same-token", Environment: AccountEnvUnknown, FencingToken: 7, ObservedAt: t2},
		{Provider: "aws", AccountID: "444", Alias: "drop-older-same-token", Environment: AccountEnvUnknown, FencingToken: 7, ObservedAt: t1},
		{Provider: "aws", AccountID: "111", Alias: "drop-older-first", Environment: AccountEnvProd, FencingToken: 7, ObservedAt: t1},
		{Provider: "aws", AccountID: "111", Alias: "keep-newer-second", Environment: AccountEnvProd, FencingToken: 7, ObservedAt: t2},
	})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(rows) != 5 {
		t.Fatalf("len = %d, want 5", len(rows))
	}
	wantOrder := []struct{ prov, acct, alias string }{
		{"aws", "111", "keep-newer-second"},
		{"aws", "222", "keep-high-token"},
		{"aws", "333", "keep-high-second"},
		{"aws", "444", "keep-newer-same-token"},
		{"gcp", "proj-1", "prod-1"},
	}
	for i, w := range wantOrder {
		if rows[i].Provider != w.prov || rows[i].AccountID != w.acct || rows[i].Alias != w.alias {
			t.Errorf("rows[%d] = (%s,%s,%s), want %+v", i, rows[i].Provider, rows[i].AccountID, rows[i].Alias, w)
		}
	}
}
