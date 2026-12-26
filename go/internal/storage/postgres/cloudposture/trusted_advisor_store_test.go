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

func sampleTACheckRow(dk string, now time.Time) TrustedAdvisorCheckRow {
	return TrustedAdvisorCheckRow{
		Provider: "aws", DedupKey: dk, AccountID: "123456789012", Region: "global",
		CheckID: "chk-1", Name: "S3 Public", Status: "ERROR", Source: "ta_check",
		Pillars: []string{"security"}, LastUpdatedAt: &now, FencingToken: 5, ObservedAt: now,
	}
}

func sampleTAResourceRow(dk string, now time.Time) TrustedAdvisorResourceRow {
	return TrustedAdvisorResourceRow{
		Provider: "aws", DedupKey: dk, AccountID: "123456789012", Region: "us-east-1",
		CheckID: "chk-1", ResourceID: "res-1", Status: "WARNING",
		CorrelationAnchors: []string{"arn:1"}, Metadata: map[string]string{"k": "v"},
		LastUpdatedAt: &now, FencingToken: 5, ObservedAt: now,
	}
}

func TestTrustedAdvisorChecksStoreCoverage(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	sentinel := errors.New("ta-chk-boom")

	t.Run("write guards superseded multi-batch and prune modes", func(t *testing.T) {
		t.Parallel()
		var nilStore *TrustedAdvisorStore
		if _, err := nilStore.ReplaceChecksScopeGeneration(context.Background(), TrustedAdvisorCheckGenerationWrite{}); err == nil {
			t.Fatal("expected error for nil store")
		}
		if _, err := NewTrustedAdvisorStore(&stubDB{tx: &stubTx{}}).ReplaceChecksScopeGeneration(context.Background(), TrustedAdvisorCheckGenerationWrite{
			ScopeID: "s", GenerationID: "g", Rows: []TrustedAdvisorCheckRow{{Provider: "aws"}},
		}); err == nil {
			t.Fatal("expected normalize error")
		}
		if _, err := NewTrustedAdvisorStore(&stubDB{beginErr: sentinel}).ReplaceChecksScopeGeneration(context.Background(), TrustedAdvisorCheckGenerationWrite{
			ScopeID: "s", GenerationID: "g",
		}); !errors.Is(err, sentinel) {
			t.Fatalf("begin err = %v", err)
		}
		txSup := &stubTx{activeGen: sql.NullString{String: "gen-2", Valid: true}}
		resSup, err := NewTrustedAdvisorStore(&stubDB{tx: txSup}).ReplaceChecksScopeGeneration(context.Background(), TrustedAdvisorCheckGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: true,
			Rows: []TrustedAdvisorCheckRow{sampleTACheckRow("dk-1", now)},
		})
		if err != nil || !resSup.Superseded || resSup.PruneStatus != PruneStatusSuperseded || resSup.StaleSkipped != 1 || txSup.committed || !txSup.rolledBack {
			t.Fatalf("superseded res=%+v err=%v", resSup, err)
		}

		rows := make([]TrustedAdvisorCheckRow, upsertBatchSize+1)
		for i := range rows {
			rows[i] = sampleTACheckRow(fmt.Sprintf("dk-%04d", i+1), now)
		}
		txPart := &stubTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, upsertRows: 100}
		resPart, err := NewTrustedAdvisorStore(&stubDB{tx: txPart}).ReplaceChecksScopeGeneration(context.Background(), TrustedAdvisorCheckGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: false, Rows: rows,
		})
		if err != nil || txPart.upsertCalls != 2 || resPart.Upserted != 200 || resPart.StaleSkipped != int64(len(rows))-200 || resPart.PruneStatus != PruneStatusNotComplete || !txPart.committed || txPart.rolledBack {
			t.Fatalf("partial res=%+v err=%v", resPart, err)
		}

		txTok := &stubTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, upsertRows: 1, pruneRows: 2}
		resTok, err := NewTrustedAdvisorStore(&stubDB{tx: txTok}).ReplaceChecksScopeGeneration(context.Background(), TrustedAdvisorCheckGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: true,
			HasFencingToken: true, FencingToken: 5, PruneWatermark: now,
			Rows: []TrustedAdvisorCheckRow{sampleTACheckRow("dk-1", now)},
		})
		if err != nil || resTok.Pruned != 2 || resTok.StaleSkipped != 0 || resTok.PruneFenceSource != PruneFenceSourceBatch || txTok.execCalls[2] != pruneAbsentTAChecksSQL || !txTok.committed || txTok.rolledBack {
			t.Fatalf("tok res=%+v err=%v", resTok, err)
		}

		txWM := &stubTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, watermark: sql.NullTime{Time: now, Valid: true}, upsertRows: 1, pruneRows: 3}
		resWM, err := NewTrustedAdvisorStore(&stubDB{tx: txWM}).ReplaceChecksScopeGeneration(context.Background(), TrustedAdvisorCheckGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: true, Rows: []TrustedAdvisorCheckRow{sampleTACheckRow("dk-1", now)},
		})
		if err != nil || resWM.Pruned != 3 || resWM.PruneFenceSource != PruneFenceSourceGenWatermark || txWM.execCalls[2] != pruneAbsentTAChecksByWatermarkSQL || !txWM.committed || txWM.rolledBack {
			t.Fatalf("wm res=%+v err=%v", resWM, err)
		}

		txSkip := &stubTx{watermark: sql.NullTime{Time: now, Valid: true}, upsertRows: 1}
		resSkip, err := NewTrustedAdvisorStore(&stubDB{tx: txSkip}).ReplaceChecksScopeGeneration(context.Background(), TrustedAdvisorCheckGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: true, Rows: []TrustedAdvisorCheckRow{sampleTACheckRow("dk-1", now)},
		})
		if err != nil || resSkip.PruneStatus != PruneStatusSkipped || len(txSkip.execCalls) != 2 || !txSkip.committed || txSkip.rolledBack {
			t.Fatalf("skip res=%+v err=%v", resSkip, err)
		}
	})

	for _, tc := range []struct {
		name  string
		setup func() *stubTx
	}{
		{name: "upsert exec", setup: func() *stubTx { return &stubTx{upsertErr: sentinel} }},
		{name: "upsert rows", setup: func() *stubTx { return &stubTx{upsertRowsAffectedErr: sentinel} }},
		{name: "fence err", setup: func() *stubTx { return &stubTx{upsertRows: 1, watermarkErr: sentinel} }},
		{name: "prune exec", setup: func() *stubTx { return &stubTx{upsertRows: 1, pruneErr: sentinel} }},
		{name: "prune rows", setup: func() *stubTx { return &stubTx{upsertRows: 1, pruneRowsAffectedErr: sentinel} }},
		{name: "commit err", setup: func() *stubTx { return &stubTx{upsertRows: 1, commitErr: sentinel} }},
	} {
		tc := tc
		t.Run("check_err_"+tc.name, func(t *testing.T) {
			t.Parallel()
			tx := tc.setup()
			tx.activeGen = sql.NullString{String: "gen-1", Valid: true}
			w := TrustedAdvisorCheckGenerationWrite{
				ScopeID: "s", GenerationID: "gen-1", Complete: true,
				HasFencingToken: true, FencingToken: 5, PruneWatermark: now,
				Rows: []TrustedAdvisorCheckRow{sampleTACheckRow("dk-1", now)},
			}
			if tc.name == "fence err" {
				w.PruneWatermark = time.Time{}
			}
			if _, err := NewTrustedAdvisorStore(&stubDB{tx: tx}).ReplaceChecksScopeGeneration(context.Background(), w); !errors.Is(err, sentinel) || !tx.rolledBack {
				t.Fatalf("err=%v rolledBack=%v", err, tx.rolledBack)
			}
		})
	}

	t.Run("ListChecks and normalizeTACheckRows", func(t *testing.T) {
		t.Parallel()
		vals := []any{
			"scope-1", "aws", "dk-1", "123456789012", "global",
			"chk-1", "arn:rec", "S3 Public", "ERROR", "ta_check",
			"s3", "security", []byte(`["security"]`), "desc", "action",
			int64(1), int64(2), int64(3), int64(0), "https://console",
			sql.NullTime{Time: now, Valid: true},
			"gen-1", int64(5), now, now,
		}
		var nilStore *TrustedAdvisorStore
		if _, err := nilStore.ListChecks(context.Background(), TrustedAdvisorCheckFilter{}); err == nil {
			t.Fatal("expected error for nil store")
		}
		if _, err := NewTrustedAdvisorStore(nil).ListChecks(context.Background(), TrustedAdvisorCheckFilter{}); err == nil {
			t.Fatal("expected error for nil DB")
		}
		if _, err := NewTrustedAdvisorStore(&stubDB{queryErr: sentinel}).ListChecks(context.Background(), TrustedAdvisorCheckFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("query err = %v", err)
		}
		if _, err := NewTrustedAdvisorStore(&stubDB{queryRows: &stubRows{values: [][]any{vals}, scanErr: sentinel}}).ListChecks(context.Background(), TrustedAdvisorCheckFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("scan err = %v", err)
		}
		if _, err := NewTrustedAdvisorStore(&stubDB{queryRows: &stubRows{err: sentinel}}).ListChecks(context.Background(), TrustedAdvisorCheckFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("rows.Err = %v", err)
		}
		var syntaxErr *json.SyntaxError
		badPillarsVals := append([]any(nil), vals...)
		badPillarsVals[12] = []byte("{bad")
		if _, err := NewTrustedAdvisorStore(&stubDB{queryRows: &stubRows{values: [][]any{badPillarsVals}}}).ListChecks(context.Background(), TrustedAdvisorCheckFilter{}); !errors.As(err, &syntaxErr) {
			t.Fatalf("corrupt pillars err = %v, want wrapped *json.SyntaxError", err)
		}
		db := &stubDB{queryRows: &stubRows{values: [][]any{vals}}}
		got, err := NewTrustedAdvisorStore(db).ListChecks(context.Background(), TrustedAdvisorCheckFilter{
			ScopeIDs: []string{"scope-1"}, AccountID: "123456789012", CheckID: "chk-1",
			Status: "ERROR", Source: "ta_check", AWSService: "s3", Limit: 10, Offset: 3,
		})
		if err != nil || len(got) != 1 || len(got[0].Pillars) != 1 || got[0].LastUpdatedAt == nil {
			t.Fatalf("ListChecks got=%+v err=%v", got, err)
		}
		if !strings.Contains(db.queryCalls[0], "scope_id = ANY($1::text[])") || !strings.Contains(db.queryCalls[0], "OFFSET $8") {
			t.Fatalf("unexpected SQL:\n%s", db.queryCalls[0])
		}
		bareSQL, bareArgs := buildTACheckListSQL(TrustedAdvisorCheckFilter{})
		if strings.Contains(bareSQL, "OFFSET") || strings.Contains(bareSQL, "scope_id = ANY") || len(bareArgs) != 1 {
			t.Fatalf("unexpected bare SQL: %s args=%v", bareSQL, bareArgs)
		}

		base := sampleTACheckRow("dk-1", now)
		for i, mut := range []func(*TrustedAdvisorCheckRow){
			func(r *TrustedAdvisorCheckRow) { r.Provider = "" },
			func(r *TrustedAdvisorCheckRow) { r.DedupKey = "" },
			func(r *TrustedAdvisorCheckRow) { r.AccountID = "" },
			func(r *TrustedAdvisorCheckRow) { r.CheckID = "" },
			func(r *TrustedAdvisorCheckRow) { r.Name = "" },
			func(r *TrustedAdvisorCheckRow) { r.Status = "" },
			func(r *TrustedAdvisorCheckRow) { r.Source = "" },
			func(r *TrustedAdvisorCheckRow) { r.ObservedAt = time.Time{} },
		} {
			r := base
			mut(&r)
			if _, err := normalizeTACheckRows("s", "g", []TrustedAdvisorCheckRow{r}); err == nil {
				t.Fatalf("bad check[%d] expected error", i)
			}
		}
		t2 := now.Add(time.Minute)
		mk := func(prov, dk string, tok int64, obs time.Time, name string) TrustedAdvisorCheckRow {
			r := sampleTACheckRow(dk, obs)
			r.Provider, r.FencingToken, r.Name = prov, tok, name
			return r
		}
		norm, err := normalizeTACheckRows("s", "g", []TrustedAdvisorCheckRow{
			mk("gcp", "dk-1", 1, now, "G"),
			mk("aws", "dk-2", 10, now, "KEEP-HIGH-TOK"),
			mk("aws", "dk-2", 5, t2, "DROP-LOW-TOK"),
			mk("aws", "dk-3", 5, t2, "DROP-LOW-FIRST"),
			mk("aws", "dk-3", 10, now, "KEEP-HIGH-SECOND"),
			mk("aws", "dk-1", 7, t2, "KEEP-NEWER"),
			mk("aws", "dk-1", 7, now, "DROP-OLDER"),
			mk("aws", "dk-0", 7, now, "DROP-OLDER-FIRST"),
			mk("aws", "dk-0", 7, t2, "KEEP-NEWER-SECOND"),
		})
		if err != nil || len(norm) != 5 ||
			norm[0].Name != "KEEP-NEWER-SECOND" || norm[1].Name != "KEEP-NEWER" ||
			norm[2].Name != "KEEP-HIGH-TOK" || norm[3].Name != "KEEP-HIGH-SECOND" ||
			norm[4].Provider != "gcp" {
			t.Fatalf("unexpected normalized checks: %+v err=%v", norm, err)
		}
	})
}

func TestTrustedAdvisorResourcesStoreCoverage(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	sentinel := errors.New("ta-res-boom")

	t.Run("write guards superseded multi-batch and prune modes", func(t *testing.T) {
		t.Parallel()
		var nilStore *TrustedAdvisorStore
		if _, err := nilStore.ReplaceResourcesScopeGeneration(context.Background(), TrustedAdvisorResourceGenerationWrite{}); err == nil {
			t.Fatal("expected error for nil store")
		}
		if _, err := NewTrustedAdvisorStore(&stubDB{tx: &stubTx{}}).ReplaceResourcesScopeGeneration(context.Background(), TrustedAdvisorResourceGenerationWrite{
			ScopeID: "s", GenerationID: "g", Rows: []TrustedAdvisorResourceRow{{Provider: "aws"}},
		}); err == nil {
			t.Fatal("expected normalize error")
		}
		if _, err := NewTrustedAdvisorStore(&stubDB{beginErr: sentinel}).ReplaceResourcesScopeGeneration(context.Background(), TrustedAdvisorResourceGenerationWrite{
			ScopeID: "s", GenerationID: "g",
		}); !errors.Is(err, sentinel) {
			t.Fatalf("begin err = %v", err)
		}
		txSup := &stubTx{activeGen: sql.NullString{String: "gen-2", Valid: true}}
		resSup, err := NewTrustedAdvisorStore(&stubDB{tx: txSup}).ReplaceResourcesScopeGeneration(context.Background(), TrustedAdvisorResourceGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: true,
			Rows: []TrustedAdvisorResourceRow{sampleTAResourceRow("dk-1", now)},
		})
		if err != nil || !resSup.Superseded || resSup.PruneStatus != PruneStatusSuperseded || resSup.StaleSkipped != 1 || txSup.committed || !txSup.rolledBack {
			t.Fatalf("superseded res=%+v err=%v", resSup, err)
		}

		rows := make([]TrustedAdvisorResourceRow, upsertBatchSize+1)
		for i := range rows {
			rows[i] = sampleTAResourceRow(fmt.Sprintf("dk-%04d", i+1), now)
		}
		txPart := &stubTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, upsertRows: 100}
		resPart, err := NewTrustedAdvisorStore(&stubDB{tx: txPart}).ReplaceResourcesScopeGeneration(context.Background(), TrustedAdvisorResourceGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: false, Rows: rows,
		})
		if err != nil || txPart.upsertCalls != 2 || resPart.Upserted != 200 || resPart.StaleSkipped != int64(len(rows))-200 || resPart.PruneStatus != PruneStatusNotComplete || !txPart.committed || txPart.rolledBack {
			t.Fatalf("partial res=%+v err=%v", resPart, err)
		}

		txTok := &stubTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, upsertRows: 1, pruneRows: 2}
		resTok, err := NewTrustedAdvisorStore(&stubDB{tx: txTok}).ReplaceResourcesScopeGeneration(context.Background(), TrustedAdvisorResourceGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: true,
			HasFencingToken: true, FencingToken: 5, PruneWatermark: now,
			Rows: []TrustedAdvisorResourceRow{sampleTAResourceRow("dk-1", now)},
		})
		if err != nil || resTok.Pruned != 2 || resTok.StaleSkipped != 0 || resTok.PruneFenceSource != PruneFenceSourceBatch || txTok.execCalls[2] != pruneAbsentTAResourcesSQL || !txTok.committed || txTok.rolledBack {
			t.Fatalf("tok res=%+v err=%v", resTok, err)
		}

		txWM := &stubTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, watermark: sql.NullTime{Time: now, Valid: true}, upsertRows: 1, pruneRows: 3}
		resWM, err := NewTrustedAdvisorStore(&stubDB{tx: txWM}).ReplaceResourcesScopeGeneration(context.Background(), TrustedAdvisorResourceGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: true, Rows: []TrustedAdvisorResourceRow{sampleTAResourceRow("dk-1", now)},
		})
		if err != nil || resWM.Pruned != 3 || resWM.PruneFenceSource != PruneFenceSourceGenWatermark || txWM.execCalls[2] != pruneAbsentTAResourcesByWatermarkSQL || !txWM.committed || txWM.rolledBack {
			t.Fatalf("wm res=%+v err=%v", resWM, err)
		}

		txSkip := &stubTx{watermark: sql.NullTime{Time: now, Valid: true}, upsertRows: 1}
		resSkip, err := NewTrustedAdvisorStore(&stubDB{tx: txSkip}).ReplaceResourcesScopeGeneration(context.Background(), TrustedAdvisorResourceGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: true, Rows: []TrustedAdvisorResourceRow{sampleTAResourceRow("dk-1", now)},
		})
		if err != nil || resSkip.PruneStatus != PruneStatusSkipped || len(txSkip.execCalls) != 2 || !txSkip.committed || txSkip.rolledBack {
			t.Fatalf("skip res=%+v err=%v", resSkip, err)
		}
	})

	for _, tc := range []struct {
		name  string
		setup func() *stubTx
	}{
		{name: "upsert exec", setup: func() *stubTx { return &stubTx{upsertErr: sentinel} }},
		{name: "upsert rows", setup: func() *stubTx { return &stubTx{upsertRowsAffectedErr: sentinel} }},
		{name: "fence err", setup: func() *stubTx { return &stubTx{upsertRows: 1, watermarkErr: sentinel} }},
		{name: "prune exec", setup: func() *stubTx { return &stubTx{upsertRows: 1, pruneErr: sentinel} }},
		{name: "prune rows", setup: func() *stubTx { return &stubTx{upsertRows: 1, pruneRowsAffectedErr: sentinel} }},
		{name: "commit err", setup: func() *stubTx { return &stubTx{upsertRows: 1, commitErr: sentinel} }},
	} {
		tc := tc
		t.Run("res_err_"+tc.name, func(t *testing.T) {
			t.Parallel()
			tx := tc.setup()
			tx.activeGen = sql.NullString{String: "gen-1", Valid: true}
			w := TrustedAdvisorResourceGenerationWrite{
				ScopeID: "s", GenerationID: "gen-1", Complete: true,
				HasFencingToken: true, FencingToken: 5, PruneWatermark: now,
				Rows: []TrustedAdvisorResourceRow{sampleTAResourceRow("dk-1", now)},
			}
			if tc.name == "fence err" {
				w.PruneWatermark = time.Time{}
			}
			if _, err := NewTrustedAdvisorStore(&stubDB{tx: tx}).ReplaceResourcesScopeGeneration(context.Background(), w); !errors.Is(err, sentinel) || !tx.rolledBack {
				t.Fatalf("err=%v rolledBack=%v", err, tx.rolledBack)
			}
		})
	}

	t.Run("ListResources and normalizeTAResourceRows", func(t *testing.T) {
		t.Parallel()
		vals := []any{
			"scope-1", "aws", "dk-1", "123456789012", "us-east-1",
			"chk-1", "arn:rec", "res-1", "bucket-1", "aws_s3_bucket",
			"arn:aws:s3:::bucket-1", "WARNING", "ta_check", "s3", "included",
			false, []byte(`["arn:1"]`), []byte(`{"k":"v"}`),
			sql.NullTime{Time: now, Valid: true},
			"gen-1", int64(5), now, now,
		}
		var nilStore *TrustedAdvisorStore
		if _, err := nilStore.ListResources(context.Background(), TrustedAdvisorResourceFilter{}); err == nil {
			t.Fatal("expected error for nil store")
		}
		if _, err := NewTrustedAdvisorStore(nil).ListResources(context.Background(), TrustedAdvisorResourceFilter{}); err == nil {
			t.Fatal("expected error for nil DB")
		}
		if _, err := NewTrustedAdvisorStore(&stubDB{queryErr: sentinel}).ListResources(context.Background(), TrustedAdvisorResourceFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("query err = %v", err)
		}
		if _, err := NewTrustedAdvisorStore(&stubDB{queryRows: &stubRows{values: [][]any{vals}, scanErr: sentinel}}).ListResources(context.Background(), TrustedAdvisorResourceFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("scan err = %v", err)
		}
		if _, err := NewTrustedAdvisorStore(&stubDB{queryRows: &stubRows{err: sentinel}}).ListResources(context.Background(), TrustedAdvisorResourceFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("rows.Err = %v", err)
		}
		var syntaxErr *json.SyntaxError
		badAnchorsVals := append([]any(nil), vals...)
		badAnchorsVals[16] = []byte("{bad")
		if _, err := NewTrustedAdvisorStore(&stubDB{queryRows: &stubRows{values: [][]any{badAnchorsVals}}}).ListResources(context.Background(), TrustedAdvisorResourceFilter{}); !errors.As(err, &syntaxErr) {
			t.Fatalf("corrupt correlation_anchors err = %v, want wrapped *json.SyntaxError", err)
		}
		badMetaVals := append([]any(nil), vals...)
		badMetaVals[17] = []byte("{bad")
		if _, err := NewTrustedAdvisorStore(&stubDB{queryRows: &stubRows{values: [][]any{badMetaVals}}}).ListResources(context.Background(), TrustedAdvisorResourceFilter{}); !errors.As(err, &syntaxErr) {
			t.Fatalf("corrupt metadata err = %v, want wrapped *json.SyntaxError", err)
		}
		db := &stubDB{queryRows: &stubRows{values: [][]any{vals}}}
		got, err := NewTrustedAdvisorStore(db).ListResources(context.Background(), TrustedAdvisorResourceFilter{
			ScopeIDs: []string{"scope-1"}, AccountID: "123456789012", CheckID: "chk-1",
			Status: "WARNING", TargetResourceID: "bucket-1", ResourceARN: "arn:aws:s3:::bucket-1",
			IncludeExcluded: true, Limit: 10, Offset: 3,
		})
		if err != nil || len(got) != 1 || len(got[0].CorrelationAnchors) != 1 || got[0].Metadata["k"] != "v" || got[0].LastUpdatedAt == nil {
			t.Fatalf("ListResources got=%+v err=%v", got, err)
		}
		if !strings.Contains(db.queryCalls[0], "scope_id = ANY($1::text[])") ||
			strings.Contains(db.queryCalls[0], "is_excluded = FALSE") ||
			!strings.Contains(db.queryCalls[0], "OFFSET $8") {
			t.Fatalf("unexpected SQL:\n%s", db.queryCalls[0])
		}
		bareSQL, bareArgs := buildTAResourceListSQL(TrustedAdvisorResourceFilter{})
		if strings.Contains(bareSQL, "OFFSET") || strings.Contains(bareSQL, "scope_id = ANY") || !strings.Contains(bareSQL, "is_excluded = FALSE") || len(bareArgs) != 1 {
			t.Fatalf("unexpected bare SQL: %s args=%v", bareSQL, bareArgs)
		}

		base := sampleTAResourceRow("dk-1", now)
		for i, mut := range []func(*TrustedAdvisorResourceRow){
			func(r *TrustedAdvisorResourceRow) { r.Provider = "" },
			func(r *TrustedAdvisorResourceRow) { r.DedupKey = "" },
			func(r *TrustedAdvisorResourceRow) { r.AccountID = "" },
			func(r *TrustedAdvisorResourceRow) { r.CheckID = "" },
			func(r *TrustedAdvisorResourceRow) { r.ResourceID = "" },
			func(r *TrustedAdvisorResourceRow) { r.Status = "" },
			func(r *TrustedAdvisorResourceRow) { r.ObservedAt = time.Time{} },
		} {
			r := base
			mut(&r)
			if _, err := normalizeTAResourceRows("s", "g", []TrustedAdvisorResourceRow{r}); err == nil {
				t.Fatalf("bad resource[%d] expected error", i)
			}
		}
		t2 := now.Add(time.Minute)
		mk := func(prov, dk string, tok int64, obs time.Time, target string) TrustedAdvisorResourceRow {
			r := sampleTAResourceRow(dk, obs)
			r.Provider, r.FencingToken, r.TargetResourceID = prov, tok, target
			return r
		}
		norm, err := normalizeTAResourceRows("s", "g", []TrustedAdvisorResourceRow{
			mk("gcp", "dk-1", 1, now, "G"),
			mk("aws", "dk-2", 10, now, "KEEP-HIGH-TOK"),
			mk("aws", "dk-2", 5, t2, "DROP-LOW-TOK"),
			mk("aws", "dk-3", 5, t2, "DROP-LOW-FIRST"),
			mk("aws", "dk-3", 10, now, "KEEP-HIGH-SECOND"),
			mk("aws", "dk-1", 7, t2, "KEEP-NEWER"),
			mk("aws", "dk-1", 7, now, "DROP-OLDER"),
			mk("aws", "dk-0", 7, now, "DROP-OLDER-FIRST"),
			mk("aws", "dk-0", 7, t2, "KEEP-NEWER-SECOND"),
		})
		if err != nil || len(norm) != 5 ||
			norm[0].TargetResourceID != "KEEP-NEWER-SECOND" || norm[1].TargetResourceID != "KEEP-NEWER" ||
			norm[2].TargetResourceID != "KEEP-HIGH-TOK" || norm[3].TargetResourceID != "KEEP-HIGH-SECOND" ||
			norm[4].Provider != "gcp" {
			t.Fatalf("unexpected normalized resources: %+v err=%v", norm, err)
		}
	})
}
