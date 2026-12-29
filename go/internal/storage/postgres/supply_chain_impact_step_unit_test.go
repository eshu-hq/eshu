// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestStaticEvidenceFoldedFileIDsShapes(t *testing.T) {
	t.Parallel()
	key := contractsupply.PayloadKeyFileReachabilityDigestFileIDs
	for _, tc := range []struct {
		name    string
		payload map[string]any
		wantIDs []string
		wantOK  bool
	}{
		{"nil payload misses", nil, nil, false},
		{"empty payload misses", map[string]any{}, nil, false},
		{"absent key misses", map[string]any{"other": []string{"a"}}, nil, false},
		{"nil value misses", map[string]any{key: nil}, nil, false},
		{"wrong type misses", map[string]any{key: "a"}, nil, false},
		{"empty string slice misses", map[string]any{key: []string{}}, nil, false},
		{"string slice hits", map[string]any{key: []string{"a", "b"}}, []string{"a", "b"}, true},
		{"empty any slice misses", map[string]any{key: []any{}}, nil, false},
		{"any slice hits", map[string]any{key: []any{"a"}}, []string{"a"}, true},
		{"any slice stops closed on non-string", map[string]any{key: []any{"a", 7}}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ids, ok := staticEvidenceFoldedFileIDs(tc.payload)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if len(ids) != len(tc.wantIDs) {
				t.Fatalf("ids = %v, want %v", ids, tc.wantIDs)
			}
			for i := range ids {
				if ids[i] != tc.wantIDs[i] {
					t.Fatalf("ids = %v, want %v", ids, tc.wantIDs)
				}
			}
		})
	}
}

func TestFoldAndSortAssetDirtyTriggers(t *testing.T) {
	t.Parallel()
	backfill := contractsupply.TriggerReasonStage2B1Backfill

	t.Run("empty input folds to nil", func(t *testing.T) {
		t.Parallel()
		if out := foldAndSortAssetDirtyTriggers(nil); out != nil {
			t.Fatalf("out = %+v, want nil", out)
		}
	})

	t.Run("empty scope rows drop and output sorts by scope", func(t *testing.T) {
		t.Parallel()
		out := foldAndSortAssetDirtyTriggers([]contractsupply.AssetDirtyTrigger{
			{AssetScopeID: "s2", TriggerReason: "r2", SourceScopeID: "src2"},
			{AssetScopeID: "  ", TriggerReason: "rx", SourceScopeID: "srcx"},
			{AssetScopeID: "s1", TriggerReason: "r1", SourceScopeID: "src1"},
		})
		if len(out) != 2 || out[0].assetScopeID != "s1" || out[1].assetScopeID != "s2" {
			t.Fatalf("out = %+v, want sorted [s1 s2]", out)
		}
		if out[0].triggerReason != "r1" || out[0].sourceScopeID != "src1" || out[0].batchCount != 1 {
			t.Fatalf("s1 = %+v, want r1/src1/count 1", out[0])
		}
	})

	t.Run("last reason wins and batch counts accumulate", func(t *testing.T) {
		t.Parallel()
		out := foldAndSortAssetDirtyTriggers([]contractsupply.AssetDirtyTrigger{
			{AssetScopeID: "s", TriggerReason: "first", SourceScopeID: "a"},
			{AssetScopeID: "s", TriggerReason: "second", SourceScopeID: "b"},
		})
		if len(out) != 1 {
			t.Fatalf("out = %+v, want one row", out)
		}
		if out[0].triggerReason != "second" || out[0].sourceScopeID != "b" || out[0].batchCount != 2 {
			t.Fatalf("row = %+v, want second/b/count 2", out[0])
		}
	})

	t.Run("backfill reason is sticky", func(t *testing.T) {
		t.Parallel()
		out := foldAndSortAssetDirtyTriggers([]contractsupply.AssetDirtyTrigger{
			{AssetScopeID: "s", TriggerReason: backfill},
			{AssetScopeID: "s", TriggerReason: "later"},
		})
		if len(out) != 1 || out[0].triggerReason != backfill {
			t.Fatalf("out = %+v, want sticky backfill", out)
		}
		out = foldAndSortAssetDirtyTriggers([]contractsupply.AssetDirtyTrigger{
			{AssetScopeID: "s", TriggerReason: "earlier"},
			{AssetScopeID: "s", TriggerReason: backfill},
		})
		if len(out) != 1 || out[0].triggerReason != backfill {
			t.Fatalf("out = %+v, want backfill", out)
		}
	})

	t.Run("empty reason never overwrites", func(t *testing.T) {
		t.Parallel()
		out := foldAndSortAssetDirtyTriggers([]contractsupply.AssetDirtyTrigger{
			{AssetScopeID: "s", TriggerReason: "r"},
			{AssetScopeID: "s", TriggerReason: ""},
		})
		if len(out) != 1 || out[0].triggerReason != "r" || out[0].batchCount != 2 {
			t.Fatalf("out = %+v, want r kept with count 2", out)
		}
	})
}

type stubQueryStep struct {
	rows [][]any
	err  error
}

type stubQueryRows struct {
	rows [][]any
	pos  int
}

func (r *stubQueryRows) Next() bool {
	if r.pos < len(r.rows) {
		r.pos++
		return true
	}
	return false
}

func (r *stubQueryRows) Scan(dest ...any) error {
	row := r.rows[r.pos-1]
	if len(dest) != len(row) {
		return errors.New("stubRows: column count mismatch")
	}
	for i := range dest {
		p, ok := dest[i].(*int)
		if !ok {
			return errors.New("stubRows: want *int dest")
		}
		n, ok := row[i].(int)
		if !ok {
			return errors.New("stubRows: want int value")
		}
		*p = n
	}
	return nil
}

func (r *stubQueryRows) Err() error { return nil }

func (r *stubQueryRows) Close() error { return nil }

type stubQueryDB struct {
	steps []stubQueryStep
	calls int
}

func (s *stubQueryDB) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	s.calls++
	if len(s.steps) == 0 {
		return &stubQueryRows{}, nil
	}
	step := s.steps[0]
	s.steps = s.steps[1:]
	if step.err != nil {
		return nil, step.err
	}
	return &stubQueryRows{rows: step.rows}, nil
}

func TestLoadAuthorizedImpactTargetQueryErrorWraps(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("boom")
	stub := &stubQueryDB{steps: []stubQueryStep{
		{rows: [][]any{{1}}},
		{err: sentinel},
	}}
	receipt := authorizedImpactTargetReceipt{
		scanTargetID: "t", scanGenerationID: "g", resultReceiptID: "r",
	}
	_, _, _, err := loadAuthorizedImpactTarget(context.Background(), stub, reducercontract.Intent{}, receipt, authorizedImpactPublicAdvisorySet{})
	if err == nil {
		t.Fatal("error = nil, want wrapped query error")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want it to wrap the sentinel", err)
	}
	if !strings.Contains(err.Error(), "load protected scan facts") {
		t.Fatalf("error = %v, want the load context", err)
	}
}
