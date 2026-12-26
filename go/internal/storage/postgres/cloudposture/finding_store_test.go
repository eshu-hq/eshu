// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

func sampleFindingRow(dedup string, now time.Time) FindingRow {
	score := 9.8
	epss := 0.75
	yes := true
	return FindingRow{
		Provider: "aws", SourceService: "inspector2", DedupKey: dedup,
		AccountID: "123456789012", Region: "us-east-1",
		SeverityLabel: "CRITICAL", RecordState: "ACTIVE",
		ImageTags: []string{"v1"}, SeverityScore: &score, EPSSScore: &epss,
		FixAvailable: &yes, ExploitAvailable: &yes, FirstSeenAt: &now, LastSeenAt: &now,
		FencingToken: 5, ObservedAt: now,
	}
}

func TestFindingStoreReplaceScopeGenerationCoverage(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	sentinel := errors.New("finding-boom")

	t.Run("nil store invalid row begin error and superseded", func(t *testing.T) {
		t.Parallel()
		var nilStore *FindingStore
		if _, err := nilStore.ReplaceScopeGeneration(context.Background(), FindingGenerationWrite{}); err == nil {
			t.Fatal("expected error for nil store")
		}
		if _, err := NewFindingStore(&stubDB{tx: &stubTx{}}).ReplaceScopeGeneration(context.Background(), FindingGenerationWrite{
			ScopeID: "s", GenerationID: "g", Rows: []FindingRow{{Provider: "aws"}},
		}); err == nil {
			t.Fatal("expected normalize error")
		}
		if _, err := NewFindingStore(&stubDB{beginErr: sentinel}).ReplaceScopeGeneration(context.Background(), FindingGenerationWrite{
			ScopeID: "s", GenerationID: "g",
		}); !errors.Is(err, sentinel) {
			t.Fatalf("begin err = %v", err)
		}
		txSup := &stubTx{activeGen: sql.NullString{String: "gen-2", Valid: true}}
		res, err := NewFindingStore(&stubDB{tx: txSup}).ReplaceScopeGeneration(context.Background(), FindingGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: true,
			Rows: []FindingRow{sampleFindingRow("dk-1", now)},
		})
		if err != nil || !res.Superseded || res.PruneStatus != PruneStatusSuperseded || res.StaleSkipped != 1 || txSup.committed || !txSup.rolledBack {
			t.Fatalf("superseded res=%+v err=%v", res, err)
		}
	})

	t.Run("multi-batch partial complete token watermark and skip branches", func(t *testing.T) {
		t.Parallel()
		rows := make([]FindingRow, upsertBatchSize+1)
		for i := range rows {
			rows[i] = sampleFindingRow(fmt.Sprintf("dk-%04d", i+1), now)
		}
		txPart := &stubTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, upsertRows: 100}
		resPart, err := NewFindingStore(&stubDB{tx: txPart}).ReplaceScopeGeneration(context.Background(), FindingGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: false, Rows: rows,
		})
		if err != nil || txPart.upsertCalls != 2 || resPart.Upserted != 200 || resPart.StaleSkipped != int64(len(rows))-200 || resPart.PruneStatus != PruneStatusNotComplete || !txPart.committed || txPart.rolledBack {
			t.Fatalf("partial calls=%d res=%+v err=%v", txPart.upsertCalls, resPart, err)
		}

		txTok := &stubTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, upsertRows: 1, pruneRows: 2}
		resTok, err := NewFindingStore(&stubDB{tx: txTok}).ReplaceScopeGeneration(context.Background(), FindingGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: true,
			HasFencingToken: true, FencingToken: 5, PruneWatermark: now,
			Rows: []FindingRow{sampleFindingRow("dk-1", now)},
		})
		if err != nil || resTok.Pruned != 2 || resTok.StaleSkipped != 0 || resTok.PruneFenceSource != PruneFenceSourceBatch || txTok.execCalls[2] != pruneAbsentFindingsSQL || !txTok.committed || txTok.rolledBack {
			t.Fatalf("tok res=%+v err=%v", resTok, err)
		}

		txWM := &stubTx{
			activeGen:  sql.NullString{String: "gen-1", Valid: true},
			watermark:  sql.NullTime{Time: now, Valid: true},
			upsertRows: 1, pruneRows: 3,
		}
		resWM, err := NewFindingStore(&stubDB{tx: txWM}).ReplaceScopeGeneration(context.Background(), FindingGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: true,
			Rows: []FindingRow{sampleFindingRow("dk-1", now)},
		})
		if err != nil || resWM.Pruned != 3 || resWM.PruneFenceSource != PruneFenceSourceGenWatermark || txWM.execCalls[2] != pruneAbsentFindingsByWatermarkSQL || !txWM.committed || txWM.rolledBack {
			t.Fatalf("wm res=%+v err=%v", resWM, err)
		}

		txSkip := &stubTx{watermark: sql.NullTime{Time: now, Valid: true}, upsertRows: 1}
		resSkip, err := NewFindingStore(&stubDB{tx: txSkip}).ReplaceScopeGeneration(context.Background(), FindingGenerationWrite{
			ScopeID: "s", GenerationID: "gen-1", Complete: true,
			Rows: []FindingRow{sampleFindingRow("dk-1", now)},
		})
		if err != nil || resSkip.PruneStatus != PruneStatusSkipped || len(txSkip.execCalls) != 2 || !txSkip.committed || txSkip.rolledBack {
			t.Fatalf("skip res=%+v err=%v", resSkip, err)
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
			write := FindingGenerationWrite{
				ScopeID: "s", GenerationID: "gen-1", Complete: true,
				HasFencingToken: true, FencingToken: 5, PruneWatermark: now,
				Rows: []FindingRow{sampleFindingRow("dk-1", now)},
			}
			if tc.name == "resolve prune fence error" {
				write.PruneWatermark = time.Time{}
			}
			_, err := NewFindingStore(&stubDB{tx: tx}).ReplaceScopeGeneration(context.Background(), write)
			if !errors.Is(err, sentinel) || !tx.rolledBack {
				t.Fatalf("err=%v rolledBack=%v", err, tx.rolledBack)
			}
		})
	}
}

// TestFindingStoreBindsPruneSourceServices pins the parameter both prune
// statements receive: nil binds NULL (whole scope), an empty list binds an
// empty array (nothing), and names are trimmed, lower-cased, sorted, and
// deduplicated (eshu-hq/eshu#12543).
func TestFindingStoreBindsPruneSourceServices(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	for _, tt := range []struct {
		name    string
		sources []string
		want    driver.Value
	}{
		{name: "nil", sources: nil, want: nil},
		{name: "empty", sources: []string{}, want: "{}"},
		{name: "blank entries only", sources: []string{" ", ""}, want: "{}"},
		{name: "two services", sources: []string{"guardduty", "inspector2"}, want: `{"guardduty","inspector2"}`},
		{name: "unnormalized", sources: []string{" Inspector2", "guardduty", "inspector2 ", ""}, want: `{"guardduty","inspector2"}`},
	} {
		for _, token := range []bool{true, false} {
			statement, position, fence := pruneAbsentFindingsByWatermarkSQL, 6, "watermark"
			if token {
				statement, position, fence = pruneAbsentFindingsSQL, 7, "token"
			}
			t.Run(tt.name+" by "+fence, func(t *testing.T) {
				t.Parallel()
				sources := slices.Clone(tt.sources)
				tx := &stubTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, upsertRows: 1}
				if _, err := NewFindingStore(&stubDB{tx: tx}).ReplaceScopeGeneration(context.Background(), FindingGenerationWrite{
					ScopeID: "s", GenerationID: "gen-1", Complete: true,
					HasFencingToken: token, FencingToken: 5, PruneWatermark: now,
					PruneSourceServices: sources,
					Rows:                []FindingRow{sampleFindingRow("dk-1", now)},
				}); err != nil {
					t.Fatalf("ReplaceScopeGeneration() error = %v", err)
				}
				if len(tx.execCalls) != 3 || tx.execCalls[2] != statement || len(tx.execArgs[2]) != position {
					t.Fatalf("exec calls = %d, want the %s prune with %d parameters third", len(tx.execCalls), fence, position)
				}
				bound, ok := tx.execArgs[2][position-1].(array.StringArray)
				if !ok {
					t.Fatalf("parameter $%d is %T, want array.StringArray", position, tx.execArgs[2][position-1])
				}
				got, err := bound.Value()
				if err != nil || got != tt.want {
					t.Fatalf("parameter $%d = %#v (err %v), want %#v", position, got, err, tt.want)
				}
				if !slices.Equal(sources, tt.sources) {
					t.Fatalf("caller's slice changed to %v", sources)
				}
			})
		}
	}
}

// TestFindingStoreStoresCanonicalSourceService proves the upsert and the prune
// keep list bind source_service in the lower-case form PruneSourceServices
// uses, since the prune compares them case-sensitively (eshu-hq/eshu#12543).
func TestFindingStoreStoresCanonicalSourceService(t *testing.T) {
	t.Parallel()
	row := sampleFindingRow("dk-1", time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	row.SourceService = " GuardDuty "
	tx := &stubTx{activeGen: sql.NullString{String: "gen-1", Valid: true}, upsertRows: 1}
	if _, err := NewFindingStore(&stubDB{tx: tx}).ReplaceScopeGeneration(context.Background(), FindingGenerationWrite{
		ScopeID: "s", GenerationID: "gen-1", Complete: true,
		HasFencingToken: true, FencingToken: 5, PruneWatermark: row.ObservedAt,
		PruneSourceServices: []string{"GuardDuty"},
		Rows:                []FindingRow{row},
	}); err != nil {
		t.Fatalf("ReplaceScopeGeneration() error = %v", err)
	}
	if len(tx.execCalls) != 3 || tx.execCalls[1] != upsertFindingsSQL || tx.execCalls[2] != pruneAbsentFindingsSQL {
		t.Fatalf("exec calls = %d, want an upsert then a token prune after the first statement", len(tx.execCalls))
	}
	// $3 is the source_service array in both statements.
	for name, call := range map[string]int{"upsert": 1, "prune keep list": 2} {
		bound, ok := tx.execArgs[call][2].(array.StringArray)
		if !ok {
			t.Fatalf("%s $3 is %T, want array.StringArray", name, tx.execArgs[call][2])
		}
		got, err := bound.Value()
		if err != nil || got != `{"guardduty"}` {
			t.Errorf("%s source_service = %#v (err %v), want %q", name, got, err, `{"guardduty"}`)
		}
	}
}

func TestFindingStoreListAndNormalize(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	sentinel := errors.New("finding-list-fail")
	vals := []any{
		"scope-1", "aws", "inspector2", "dk-1", "fid-1",
		"PACKAGE_VULNERABILITY", "CVE title", "123456789012", "us-east-1", "aws_ec2_instance",
		"i-1", "arn:1", "sha256:abc", []byte(`["v1"]`), "repo-1",
		"AL2023", "CVE-2026-0001", "openssl", "1.0", "1.1",
		"upgrade", "CRITICAL",
		sql.NullFloat64{Float64: 9.8, Valid: true},
		sql.NullBool{Bool: true, Valid: true},
		sql.NullBool{Bool: false, Valid: true},
		sql.NullFloat64{Float64: 0.5, Valid: true},
		"ACTIVE", int64(0),
		sql.NullTime{Time: now, Valid: true},
		sql.NullTime{Time: now, Valid: true},
		"gen-1", int64(5), now, now,
	}

	var nilStore *FindingStore
	if _, err := nilStore.List(context.Background(), FindingFilter{}); err == nil {
		t.Fatal("expected error for nil store")
	}
	if _, err := NewFindingStore(nil).List(context.Background(), FindingFilter{}); err == nil {
		t.Fatal("expected error for nil DB")
	}
	if _, err := NewFindingStore(&stubDB{queryErr: sentinel}).List(context.Background(), FindingFilter{}); !errors.Is(err, sentinel) {
		t.Fatalf("query err = %v", err)
	}
	if _, err := NewFindingStore(&stubDB{queryRows: &stubRows{values: [][]any{vals}, scanErr: sentinel}}).List(context.Background(), FindingFilter{}); !errors.Is(err, sentinel) {
		t.Fatalf("scan err = %v", err)
	}
	if _, err := NewFindingStore(&stubDB{queryRows: &stubRows{err: sentinel}}).List(context.Background(), FindingFilter{}); !errors.Is(err, sentinel) {
		t.Fatalf("rows.Err = %v", err)
	}
	badTagsVals := append([]any(nil), vals...)
	badTagsVals[13] = []byte("{bad")
	var syntaxErr *json.SyntaxError
	if _, err := NewFindingStore(&stubDB{queryRows: &stubRows{values: [][]any{badTagsVals}}}).List(context.Background(), FindingFilter{}); !errors.As(err, &syntaxErr) {
		t.Fatalf("corrupt image_tags err = %v, want wrapped *json.SyntaxError", err)
	}

	db := &stubDB{queryRows: &stubRows{values: [][]any{vals}}}
	got, err := NewFindingStore(db).List(context.Background(), FindingFilter{
		ScopeIDs: []string{"scope-1"}, AccountID: "123456789012", Region: "us-east-1",
		ResourceType: "aws_ec2_instance", ResourceID: "i-1", ImageDigest: "sha256:abc",
		CVEID: "CVE-2026-0001", PackageName: "openssl", SeverityLabel: "CRITICAL",
		RecordState: "ACTIVE", Limit: 20, Offset: 4,
	})
	if err != nil || len(got) != 1 || got[0].SeverityScore == nil || *got[0].SeverityScore != 9.8 ||
		got[0].FixAvailable == nil || !*got[0].FixAvailable || got[0].FirstSeenAt == nil {
		t.Fatalf("List() got=%+v err=%v", got, err)
	}
	if !strings.Contains(db.queryCalls[0], "scope_id = ANY($1::text[])") || !strings.Contains(db.queryCalls[0], "OFFSET $12") {
		t.Fatalf("unexpected SQL:\n%s", db.queryCalls[0])
	}
	bareSQL, bareArgs := buildFindingListSQL(FindingFilter{})
	if strings.Contains(bareSQL, "OFFSET") || strings.Contains(bareSQL, "scope_id = ANY") || len(bareArgs) != 1 {
		t.Fatalf("unexpected bare SQL: %s args=%v", bareSQL, bareArgs)
	}

	base := sampleFindingRow("dk-1", now)
	badCases := []func(*FindingRow){
		func(r *FindingRow) { r.Provider = "" },
		func(r *FindingRow) { r.SourceService = "" },
		func(r *FindingRow) { r.DedupKey = "" },
		func(r *FindingRow) { r.AccountID = "" },
		func(r *FindingRow) { r.Region = "" },
		func(r *FindingRow) { r.SeverityLabel = "" },
		func(r *FindingRow) { r.RecordState = "" },
		func(r *FindingRow) { r.ObservedAt = time.Time{} },
	}
	for i, mutate := range badCases {
		r := base
		mutate(&r)
		if _, err := normalizeFindingRows("s", "g", []FindingRow{r}); err == nil {
			t.Fatalf("badCases[%d] expected error", i)
		}
	}

	t2 := now.Add(time.Minute)
	mk := func(prov, svc, dk string, tok int64, obs time.Time, title string) FindingRow {
		r := sampleFindingRow(dk, obs)
		r.Provider, r.SourceService, r.FencingToken, r.Title = prov, svc, tok, title
		return r
	}
	norm, err := normalizeFindingRows("s", "g", []FindingRow{
		mk("gcp", "scc", "dk-1", 1, now, "G"),
		mk("aws", "securityhub", "dk-1", 1, now, "SH"),
		mk("aws", "inspector2", "dk-2", 10, now, "KEEP-HIGH-TOK"),
		mk("aws", "inspector2", "dk-2", 5, t2, "DROP-LOW-TOK"),
		mk("aws", "inspector2", "dk-3", 5, t2, "DROP-LOW-FIRST"),
		mk("aws", "inspector2", "dk-3", 10, now, "KEEP-HIGH-SECOND"),
		mk("aws", "inspector2", "dk-1", 7, t2, "KEEP-NEWER"),
		mk("aws", "inspector2", "dk-1", 7, now, "DROP-OLDER"),
		mk("aws", "inspector2", "dk-0", 7, now, "DROP-OLDER-FIRST"),
		mk("aws", "inspector2", "dk-0", 7, t2, "KEEP-NEWER-SECOND"),
	})
	if err != nil || len(norm) != 6 {
		t.Fatalf("norm len=%d err=%v", len(norm), err)
	}
	if norm[0].DedupKey != "dk-0" || norm[0].Title != "KEEP-NEWER-SECOND" ||
		norm[1].DedupKey != "dk-1" || norm[1].Title != "KEEP-NEWER" ||
		norm[2].DedupKey != "dk-2" || norm[2].Title != "KEEP-HIGH-TOK" ||
		norm[3].DedupKey != "dk-3" || norm[3].Title != "KEEP-HIGH-SECOND" ||
		norm[4].SourceService != "securityhub" || norm[5].Provider != "gcp" {
		t.Fatalf("unexpected order/dedup: %+v", norm)
	}
}
