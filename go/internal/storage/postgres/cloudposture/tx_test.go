// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestBeginScopeGenerationTxCoverage(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("tx-boom")

	if _, err := beginScopeGenerationTx(context.Background(), nil, "sum", "ns", "s", "g"); err == nil {
		t.Fatal("expected error for nil DB")
	}
	if _, err := beginScopeGenerationTx(context.Background(), &stubDB{}, "sum", "ns", "", "g"); err == nil {
		t.Fatal("expected error for blank scopeID")
	}
	if _, err := beginScopeGenerationTx(context.Background(), &stubDB{}, "sum", "ns", "s", ""); err == nil {
		t.Fatal("expected error for blank generationID")
	}
	if _, err := beginScopeGenerationTx(context.Background(), nonTxDB{}, "sum", "ns", "s", "g"); !errors.Is(err, ErrTransactionRequired) {
		t.Fatalf("err = %v, want ErrTransactionRequired", err)
	}
	if _, err := beginScopeGenerationTx(context.Background(), &stubDB{beginErr: sentinel}, "sum", "ns", "s", "g"); !errors.Is(err, sentinel) {
		t.Fatalf("begin err = %v", err)
	}

	txLockErr := &stubTx{lockErr: sentinel}
	if _, err := beginScopeGenerationTx(context.Background(), &stubDB{tx: txLockErr}, "sum", "ns", "s", "g"); !errors.Is(err, sentinel) || !txLockErr.rolledBack {
		t.Fatalf("lock err=%v rolledBack=%v", err, txLockErr.rolledBack)
	}

	txActiveErr := &stubTx{activeGenErr: sentinel}
	if _, err := beginScopeGenerationTx(context.Background(), &stubDB{tx: txActiveErr}, "sum", "ns", "s", "g"); !errors.Is(err, sentinel) || !txActiveErr.rolledBack {
		t.Fatalf("active err=%v rolledBack=%v", err, txActiveErr.rolledBack)
	}

	txSup := &stubTx{activeGen: sql.NullString{String: "gen-2", Valid: true}}
	sgSup, err := beginScopeGenerationTx(context.Background(), &stubDB{tx: txSup}, "sum", "ns", "s", "gen-1")
	if err != nil || !sgSup.superseded || sgSup.activeID != "gen-2" || !txSup.rolledBack {
		t.Fatalf("superseded sg=%+v err=%v rolledBack=%v", sgSup, err, txSup.rolledBack)
	}

	txNoActive := &stubTx{}
	sgNoActive, err := beginScopeGenerationTx(context.Background(), &stubDB{tx: txNoActive}, "sum", "ns", "s", "gen-1")
	if err != nil || sgNoActive.superseded || sgNoActive.activeID != "" || txNoActive.rolledBack {
		t.Fatalf("no-active sg=%+v err=%v rolledBack=%v", sgNoActive, err, txNoActive.rolledBack)
	}

	txMatch := &stubTx{activeGen: sql.NullString{String: "gen-1", Valid: true}}
	sgMatch, err := beginScopeGenerationTx(context.Background(), &stubDB{tx: txMatch}, "sum", "ns", "s", "gen-1")
	if err != nil || sgMatch.superseded || sgMatch.activeID != "gen-1" || txMatch.rolledBack {
		t.Fatalf("match sg=%+v err=%v rolledBack=%v", sgMatch, err, txMatch.rolledBack)
	}
}

func TestActiveGenerationAndFenceLoadersCoverage(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	sentinel := errors.New("loader-boom")

	// activeGeneration branches
	if _, err := activeGeneration(context.Background(), &stubTx{activeGenErr: sentinel}, "s"); !errors.Is(err, sentinel) {
		t.Fatalf("query err = %v", err)
	}
	if _, err := activeGeneration(context.Background(), &stubTx{activeGenRows: &stubRows{err: sentinel}}, "s"); !errors.Is(err, sentinel) {
		t.Fatalf("empty rows.Err = %v", err)
	}
	if got, err := activeGeneration(context.Background(), &stubTx{activeGenRows: &stubRows{}}, "s"); err != nil || got != "" {
		t.Fatalf("empty got=%q err=%v", got, err)
	}
	if _, err := activeGeneration(context.Background(), &stubTx{activeGenRows: &stubRows{values: [][]any{{sql.NullString{}}}, scanErr: sentinel}}, "s"); !errors.Is(err, sentinel) {
		t.Fatalf("scan err = %v", err)
	}

	// loadGenerationCommitFence branches
	if _, err := loadGenerationCommitFence(context.Background(), &stubTx{commitFenceErr: sentinel}, "s", "g"); !errors.Is(err, sentinel) {
		t.Fatalf("commitFence query err = %v", err)
	}
	if _, err := loadGenerationCommitFence(context.Background(), &stubTx{commitFenceRows: &stubRows{err: sentinel}}, "s", "g"); !errors.Is(err, sentinel) {
		t.Fatalf("commitFence empty err = %v", err)
	}
	if _, err := loadGenerationCommitFence(context.Background(), &stubTx{commitFenceRows: &stubRows{values: [][]any{{sql.NullInt64{}}}, scanErr: sentinel}}, "s", "g"); !errors.Is(err, sentinel) {
		t.Fatalf("commitFence scan err = %v", err)
	}
	if got, err := loadGenerationCommitFence(context.Background(), &stubTx{commitFence: sql.NullInt64{Int64: 42, Valid: true}}, "s", "g"); err != nil || !got.Valid || got.Int64 != 42 {
		t.Fatalf("commitFence got=%+v err=%v", got, err)
	}

	// loadGenerationWatermark branches
	if _, err := loadGenerationWatermark(context.Background(), &stubTx{watermarkErr: sentinel}, "s", "g"); !errors.Is(err, sentinel) {
		t.Fatalf("watermark query err = %v", err)
	}
	if _, err := loadGenerationWatermark(context.Background(), &stubTx{watermarkRows: &stubRows{err: sentinel}}, "s", "g"); !errors.Is(err, sentinel) {
		t.Fatalf("watermark empty err = %v", err)
	}
	if _, err := loadGenerationWatermark(context.Background(), &stubTx{watermarkRows: &stubRows{values: [][]any{{sql.NullTime{}}}, scanErr: sentinel}}, "s", "g"); !errors.Is(err, sentinel) {
		t.Fatalf("watermark scan err = %v", err)
	}
	if got, err := loadGenerationWatermark(context.Background(), &stubTx{watermarkRows: &stubRows{values: [][]any{{sql.NullTime{Valid: false}}}}}, "s", "g"); err != nil || !got.IsZero() {
		t.Fatalf("invalid watermark got=%v err=%v", got, err)
	}
	if got, err := loadGenerationWatermark(context.Background(), &stubTx{watermark: sql.NullTime{Time: now, Valid: true}}, "s", "g"); err != nil || !got.Equal(now) {
		t.Fatalf("valid watermark got=%v err=%v", got, err)
	}

	// resolvePruneFence branches
	if _, err := resolvePruneFence(context.Background(), &stubTx{watermarkErr: sentinel}, "s", "g", false, 0, time.Time{}, true); !errors.Is(err, sentinel) {
		t.Fatalf("resolve watermark err = %v", err)
	}
	if _, err := resolvePruneFence(context.Background(), &stubTx{commitFenceErr: sentinel}, "s", "g", false, 0, now, true); !errors.Is(err, sentinel) {
		t.Fatalf("resolve commitFence err = %v", err)
	}
	fBatch, err := resolvePruneFence(context.Background(), &stubTx{}, "s", "g", true, 99, now, false)
	if err != nil || fBatch.skip || !fBatch.hasToken || fBatch.token != 99 || fBatch.source != PruneFenceSourceBatch {
		t.Fatalf("fBatch = %+v err=%v", fBatch, err)
	}
	fCommit, err := resolvePruneFence(context.Background(), &stubTx{commitFence: sql.NullInt64{Int64: 77, Valid: true}}, "s", "g", false, 0, now, false)
	if err != nil || fCommit.skip || !fCommit.hasToken || fCommit.token != 77 || fCommit.source != PruneFenceSourceCommitFence {
		t.Fatalf("fCommit = %+v err=%v", fCommit, err)
	}
	fSkip, err := resolvePruneFence(context.Background(), &stubTx{}, "s", "g", false, 0, now, false)
	if err != nil || !fSkip.skip {
		t.Fatalf("fSkip = %+v err=%v", fSkip, err)
	}
	fWM, err := resolvePruneFence(context.Background(), &stubTx{}, "s", "g", false, 0, now, true)
	if err != nil || fWM.skip || fWM.hasToken || fWM.source != PruneFenceSourceGenWatermark {
		t.Fatalf("fWM = %+v err=%v", fWM, err)
	}
}

func TestTxHelpersCoverage(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	if clampLimit(-1) != DefaultQueryLimit || clampLimit(0) != DefaultQueryLimit ||
		clampLimit(1) != 1 || clampLimit(MaxQueryLimit) != MaxQueryLimit ||
		clampLimit(MaxQueryLimit+1) != MaxQueryLimit {
		t.Fatal("clampLimit boundary mismatch")
	}
	if clampOffset(-1) != 0 || clampOffset(0) != 0 || clampOffset(5) != 5 {
		t.Fatal("clampOffset boundary mismatch")
	}

	if marshalStringSliceJSON(nil) != "[]" || marshalStringSliceJSON([]string{"a"}) != `["a"]` {
		t.Fatal("marshalStringSliceJSON mismatch")
	}
	if marshalInt32SliceJSON(nil) != "[]" || marshalInt32SliceJSON([]int32{80}) != `[80]` {
		t.Fatal("marshalInt32SliceJSON mismatch")
	}
	if marshalStringMapJSON(nil) != "{}" || marshalStringMapJSON(map[string]string{"k": "v"}) != `{"k":"v"}` {
		t.Fatal("marshalStringMapJSON mismatch")
	}

	zero := time.Time{}
	if nullableTimeString(nil) != "" || nullableTimeString(&zero) != "" || nullableTimeString(&now) == "" {
		t.Fatal("nullableTimeString mismatch")
	}
	tr, fl := true, false
	if nullableBoolString(nil) != "" || nullableBoolString(&tr) != "true" || nullableBoolString(&fl) != "false" {
		t.Fatal("nullableBoolString mismatch")
	}
	f := 1.5
	if nullableFloat64String(nil) != "" || nullableFloat64String(&f) != "1.5" {
		t.Fatal("nullableFloat64String mismatch")
	}

	if nullTimePtr(sql.NullTime{}) != nil || !nullTimePtr(sql.NullTime{Time: now, Valid: true}).Equal(now) {
		t.Fatal("nullTimePtr mismatch")
	}
	if nullBoolPtr(sql.NullBool{}) != nil || !*nullBoolPtr(sql.NullBool{Bool: true, Valid: true}) {
		t.Fatal("nullBoolPtr mismatch")
	}
	if nullFloat64Ptr(sql.NullFloat64{}) != nil || *nullFloat64Ptr(sql.NullFloat64{Float64: 2.5, Valid: true}) != 2.5 {
		t.Fatal("nullFloat64Ptr mismatch")
	}

	var syntaxErr *json.SyntaxError
	if got, err := parseJSONStringSlice(nil); err != nil || got != nil {
		t.Fatalf("parseJSONStringSlice(nil) = (%v, %v), want (nil, nil)", got, err)
	}
	if _, err := parseJSONStringSlice([]byte("{bad")); !errors.As(err, &syntaxErr) {
		t.Fatalf("parseJSONStringSlice(bad) error = %v, want wrapped *json.SyntaxError", err)
	}
	if got, err := parseJSONStringSlice([]byte(`["x"]`)); err != nil || len(got) != 1 || got[0] != "x" {
		t.Fatalf("parseJSONStringSlice(valid) = (%v, %v), want ([x], nil)", got, err)
	}

	if got, err := parseJSONInt32Slice(nil); err != nil || got != nil {
		t.Fatalf("parseJSONInt32Slice(nil) = (%v, %v), want (nil, nil)", got, err)
	}
	if _, err := parseJSONInt32Slice([]byte("{bad")); !errors.As(err, &syntaxErr) {
		t.Fatalf("parseJSONInt32Slice(bad) error = %v, want wrapped *json.SyntaxError", err)
	}
	if got, err := parseJSONInt32Slice([]byte(`[443]`)); err != nil || len(got) != 1 || got[0] != 443 {
		t.Fatalf("parseJSONInt32Slice(valid) = (%v, %v), want ([443], nil)", got, err)
	}

	if got, err := parseJSONStringMap(nil); err != nil || got != nil {
		t.Fatalf("parseJSONStringMap(nil) = (%v, %v), want (nil, nil)", got, err)
	}
	if _, err := parseJSONStringMap([]byte("{bad")); !errors.As(err, &syntaxErr) {
		t.Fatalf("parseJSONStringMap(bad) error = %v, want wrapped *json.SyntaxError", err)
	}
	if got, err := parseJSONStringMap([]byte(`{}`)); err != nil || got != nil {
		t.Fatalf("parseJSONStringMap({}) = (%v, %v), want (nil, nil)", got, err)
	}
	if got, err := parseJSONStringMap([]byte(`{"a":"b"}`)); err != nil || got["a"] != "b" {
		t.Fatalf("parseJSONStringMap(valid) = (%v, %v), want (map[a:b], nil)", got, err)
	}

	var b strings.Builder
	var args []any
	appendEqCond(&b, &args, "col", "  ")
	appendPartialEqCond(&b, &args, "pcol", "  ")
	if b.Len() != 0 || len(args) != 0 {
		t.Fatalf("blank cond emitted %q %v", b.String(), args)
	}
	appendEqCond(&b, &args, "col", "v1")
	appendPartialEqCond(&b, &args, "pcol", "v2")
	if b.String() != " AND col = $1 AND pcol <> '' AND pcol = $2" || len(args) != 2 {
		t.Fatalf("unexpected cond output: %q %v", b.String(), args)
	}
}
