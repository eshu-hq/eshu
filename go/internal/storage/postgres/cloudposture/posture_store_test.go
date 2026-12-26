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
)

func samplePostureRow(resID string, now time.Time) PostureRow {
	return PostureRow{
		Provider: "aws", SourceService: "inspector2", AccountID: "123456789012",
		Region: "us-east-1", ResourceType: "aws_ec2_instance", ResourceID: resID,
		ScanStatus: "ACTIVE", ImageTags: []string{"latest"}, OpenInternetPorts: []int32{443},
		CriticalCount: 2, HighCount: 3, LastScannedAt: &now, FencingToken: 10, ObservedAt: now,
	}
}

func TestPostureStoreReplaceScopeGenerationCoverage(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	sentinel := errors.New("posture-boom")

	t.Run("nil store and invalid row and begin error", func(t *testing.T) {
		t.Parallel()
		var nilStore *PostureStore
		if _, err := nilStore.ReplaceScopeGeneration(context.Background(), PostureGenerationWrite{}); err == nil {
			t.Fatal("expected error for nil store")
		}
		if _, err := NewPostureStore(&stubDB{tx: &stubTx{}}).ReplaceScopeGeneration(context.Background(), PostureGenerationWrite{
			ScopeID: "s", GenerationID: "g", Rows: []PostureRow{{Provider: "aws"}},
		}); err == nil {
			t.Fatal("expected normalize error")
		}
		if _, err := NewPostureStore(&stubDB{beginErr: sentinel}).ReplaceScopeGeneration(context.Background(), PostureGenerationWrite{
			ScopeID: "s", GenerationID: "g",
		}); !errors.Is(err, sentinel) {
			t.Fatalf("begin err = %v, want %v", err, sentinel)
		}
	})

	t.Run("multi-batch partial write and stale skipped", func(t *testing.T) {
		t.Parallel()
		rows := make([]PostureRow, upsertBatchSize+1)
		for i := range rows {
			rows[i] = samplePostureRow(fmt.Sprintf("i-%04d", i+1), now)
		}
		tx := &stubTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, upsertRows: 100}
		res, err := NewPostureStore(&stubDB{tx: tx}).ReplaceScopeGeneration(context.Background(), PostureGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: false, Rows: rows,
		})
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if tx.upsertCalls != 2 || res.Upserted != 200 || res.StaleSkipped != int64(len(rows))-200 || res.PruneStatus != PruneStatusNotComplete {
			t.Fatalf("upsertCalls=%d res=%+v", tx.upsertCalls, res)
		}
		if !tx.committed || tx.rolledBack {
			t.Fatalf("committed=%v rolledBack=%v", tx.committed, tx.rolledBack)
		}
	})

	t.Run("complete generation batch token watermark and skip branches", func(t *testing.T) {
		t.Parallel()
		txTok := &stubTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, upsertRows: 1, pruneRows: 2}
		resTok, err := NewPostureStore(&stubDB{tx: txTok}).ReplaceScopeGeneration(context.Background(), PostureGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: true,
			HasFencingToken: true, FencingToken: 10, PruneWatermark: now,
			Rows: []PostureRow{samplePostureRow("i-1", now)},
		})
		if err != nil || resTok.Pruned != 2 || resTok.StaleSkipped != 0 || resTok.PruneFenceSource != PruneFenceSourceBatch || !txTok.committed || txTok.rolledBack {
			t.Fatalf("tok res=%+v err=%v committed=%v rolledBack=%v", resTok, err, txTok.committed, txTok.rolledBack)
		}
		if txTok.execCalls[3] != pruneAbsentPostureSQL {
			t.Fatalf("expected token prune SQL")
		}

		txWM := &stubTx{
			activeGen:  sql.NullString{String: "gen-1", Valid: true},
			watermark:  sql.NullTime{Time: now, Valid: true},
			upsertRows: 1, pruneRows: 3,
		}
		resWM, err := NewPostureStore(&stubDB{tx: txWM}).ReplaceScopeGeneration(context.Background(), PostureGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: true,
			Rows: []PostureRow{samplePostureRow("i-1", now)},
		})
		if err != nil || resWM.Pruned != 3 || resWM.PruneFenceSource != PruneFenceSourceGenWatermark || txWM.execCalls[3] != pruneAbsentPostureByWatermarkSQL || !txWM.committed || txWM.rolledBack {
			t.Fatalf("wm res=%+v err=%v", resWM, err)
		}

		txSkip := &stubTx{watermark: sql.NullTime{Time: now, Valid: true}, upsertRows: 1}
		resSkip, err := NewPostureStore(&stubDB{tx: txSkip}).ReplaceScopeGeneration(context.Background(), PostureGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: true,
			Rows: []PostureRow{samplePostureRow("i-1", now)},
		})
		if err != nil || resSkip.PruneStatus != PruneStatusSkipped || len(txSkip.execCalls) != 3 || !txSkip.committed || txSkip.rolledBack {
			t.Fatalf("skip res=%+v err=%v calls=%d", resSkip, err, len(txSkip.execCalls))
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
			write := PostureGenerationWrite{
				ScopeID: "s", GenerationID: "gen-1", Complete: true,
				HasFencingToken: true, FencingToken: 10, PruneWatermark: now,
				Rows: []PostureRow{samplePostureRow("i-1", now)},
			}
			if tc.name == "resolve prune fence error" {
				write.PruneWatermark = time.Time{}
			}
			_, err := NewPostureStore(&stubDB{tx: tx}).ReplaceScopeGeneration(context.Background(), write)
			if !errors.Is(err, sentinel) || !tx.rolledBack {
				t.Fatalf("err=%v rolledBack=%v", err, tx.rolledBack)
			}
		})
	}
}

func TestPostureStoreListAndNormalize(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	sentinel := errors.New("posture-list-fail")
	vals := []any{
		"scope-1", "aws", "inspector2", "123456789012", "us-east-1",
		"aws_ec2_instance", "i-1", "gen-1", int64(10), "arn:aws:ec2:us-east-1:123456789012:instance/i-1",
		"sha256:abc", []byte(`["latest"]`), "repo-1", "AL2023", "ACTIVE",
		"internet_exposed", []byte(`[80,443]`), "ACTIVE", "", false,
		int64(1), int64(2), int64(3), int64(4), int64(5),
		int64(15), int64(1), int64(1),
		int64(1), int64(0), int64(1), int64(0),
		sql.NullTime{Time: now, Valid: true},
		now, now,
	}

	var nilStore *PostureStore
	if _, err := nilStore.List(context.Background(), PostureFilter{}); err == nil {
		t.Fatal("expected error for nil store")
	}
	if _, err := NewPostureStore(nil).List(context.Background(), PostureFilter{}); err == nil {
		t.Fatal("expected error for nil DB")
	}
	if _, err := NewPostureStore(&stubDB{queryErr: sentinel}).List(context.Background(), PostureFilter{}); !errors.Is(err, sentinel) {
		t.Fatalf("query err = %v", err)
	}
	if _, err := NewPostureStore(&stubDB{queryRows: &stubRows{values: [][]any{vals}, scanErr: sentinel}}).List(context.Background(), PostureFilter{}); !errors.Is(err, sentinel) {
		t.Fatalf("scan err = %v", err)
	}
	if _, err := NewPostureStore(&stubDB{queryRows: &stubRows{err: sentinel}}).List(context.Background(), PostureFilter{}); !errors.Is(err, sentinel) {
		t.Fatalf("rows.Err = %v", err)
	}
	var syntaxErr *json.SyntaxError
	badTagsVals := append([]any(nil), vals...)
	badTagsVals[11] = []byte("{bad")
	if _, err := NewPostureStore(&stubDB{queryRows: &stubRows{values: [][]any{badTagsVals}}}).List(context.Background(), PostureFilter{}); !errors.As(err, &syntaxErr) {
		t.Fatalf("corrupt image_tags err = %v, want wrapped *json.SyntaxError", err)
	}
	badPortsVals := append([]any(nil), vals...)
	badPortsVals[16] = []byte("{bad")
	if _, err := NewPostureStore(&stubDB{queryRows: &stubRows{values: [][]any{badPortsVals}}}).List(context.Background(), PostureFilter{}); !errors.As(err, &syntaxErr) {
		t.Fatalf("corrupt open_internet_ports err = %v, want wrapped *json.SyntaxError", err)
	}

	db := &stubDB{queryRows: &stubRows{values: [][]any{vals}}}
	got, err := NewPostureStore(db).List(context.Background(), PostureFilter{
		ScopeIDs: []string{"scope-1"}, AccountID: "123456789012", Region: "us-east-1",
		ResourceType: "aws_ec2_instance", Platform: "AL2023", ImageDigest: "sha256:abc",
		ExposureTier: "internet_exposed", ScanStatus: "ACTIVE", Limit: 25, Offset: 5,
	})
	if err != nil || len(got) != 1 || len(got[0].ImageTags) != 1 || len(got[0].OpenInternetPorts) != 2 || got[0].LastScannedAt == nil {
		t.Fatalf("List() got=%+v err=%v", got, err)
	}
	if !strings.Contains(db.queryCalls[0], "scope_id = ANY($1::text[])") || !strings.Contains(db.queryCalls[0], "OFFSET $10") {
		t.Fatalf("unexpected SQL:\n%s", db.queryCalls[0])
	}
	bareSQL, bareArgs := buildPostureListSQL(PostureFilter{})
	if strings.Contains(bareSQL, "OFFSET") || strings.Contains(bareSQL, "scope_id = ANY") || len(bareArgs) != 1 {
		t.Fatalf("unexpected bare SQL: %s args=%v", bareSQL, bareArgs)
	}

	// Required field validation: omit each required field individually.
	base := samplePostureRow("i-1", now)
	badCases := []func(*PostureRow){
		func(r *PostureRow) { r.Provider = "" },
		func(r *PostureRow) { r.SourceService = "" },
		func(r *PostureRow) { r.AccountID = "" },
		func(r *PostureRow) { r.Region = "" },
		func(r *PostureRow) { r.ResourceType = "" },
		func(r *PostureRow) { r.ResourceID = "" },
		func(r *PostureRow) { r.ScanStatus = "" },
		func(r *PostureRow) { r.ObservedAt = time.Time{} },
	}
	for i, mutate := range badCases {
		r := base
		mutate(&r)
		if _, err := normalizePostureRows("s", "g", []PostureRow{r}); err == nil {
			t.Fatalf("badCases[%d] expected error", i)
		}
	}

	// Dedup and full 6-key sort order.
	t2 := now.Add(time.Minute)
	mk := func(prov, svc, acct, reg, rtype, rid string, tok int64, obs time.Time, scan string) PostureRow {
		return PostureRow{
			Provider: prov, SourceService: svc, AccountID: acct, Region: reg,
			ResourceType: rtype, ResourceID: rid, ScanStatus: scan, FencingToken: tok, ObservedAt: obs,
		}
	}
	normalized, err := normalizePostureRows("s", "g", []PostureRow{
		mk("gcp", "scc", "111", "us-east-1", "t1", "r1", 1, now, "A"),
		mk("aws", "securityhub", "111", "us-east-1", "t1", "r1", 1, now, "A"),
		mk("aws", "inspector2", "222", "us-east-1", "t1", "r1", 1, now, "A"),
		mk("aws", "inspector2", "111", "us-west-2", "t1", "r1", 1, now, "A"),
		mk("aws", "inspector2", "111", "us-east-1", "t2", "r1", 1, now, "A"),
		mk("aws", "inspector2", "111", "us-east-1", "t1", "r2", 10, now, "KEEP-HIGH-TOK"),
		mk("aws", "inspector2", "111", "us-east-1", "t1", "r2", 5, t2, "DROP-LOW-TOK"),
		mk("aws", "inspector2", "111", "us-east-1", "t1", "r3", 5, t2, "DROP-LOW-FIRST"),
		mk("aws", "inspector2", "111", "us-east-1", "t1", "r3", 10, now, "KEEP-HIGH-SECOND"),
		mk("aws", "inspector2", "111", "us-east-1", "t1", "r1", 7, t2, "KEEP-NEWER"),
		mk("aws", "inspector2", "111", "us-east-1", "t1", "r1", 7, now, "DROP-OLDER"),
		mk("aws", "inspector2", "111", "us-east-1", "t1", "r0", 7, now, "DROP-OLDER-FIRST"),
		mk("aws", "inspector2", "111", "us-east-1", "t1", "r0", 7, t2, "KEEP-NEWER-SECOND"),
	})
	if err != nil {
		t.Fatalf("normalize err = %v", err)
	}
	if len(normalized) != 9 {
		t.Fatalf("len = %d, want 9", len(normalized))
	}
	if normalized[0].ResourceID != "r0" || normalized[0].ScanStatus != "KEEP-NEWER-SECOND" ||
		normalized[1].ResourceID != "r1" || normalized[1].ScanStatus != "KEEP-NEWER" ||
		normalized[2].ResourceID != "r2" || normalized[2].ScanStatus != "KEEP-HIGH-TOK" ||
		normalized[3].ResourceID != "r3" || normalized[3].ScanStatus != "KEEP-HIGH-SECOND" ||
		normalized[4].ResourceType != "t2" ||
		normalized[5].Region != "us-west-2" ||
		normalized[6].AccountID != "222" ||
		normalized[7].SourceService != "securityhub" ||
		normalized[8].Provider != "gcp" {
		t.Fatalf("unexpected order/dedup: %+v", normalized)
	}
}
