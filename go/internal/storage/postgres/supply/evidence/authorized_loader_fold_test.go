// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"testing"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// disengagedPolicyDB answers the protection-engagement probe with no rows, the
// state of a store that never installed role policy, and rejects every other
// statement: the static expansion under test is a callback that reads nothing.
type disengagedPolicyDB struct{}

func (disengagedPolicyDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if query == authorizedImpactProtectionEngagedQuery {
		return &fake.Rows{}, nil
	}
	return nil, sql.ErrConnDone
}

func (disengagedPolicyDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, sql.ErrConnDone
}

func (disengagedPolicyDB) BeginReadOnlyRepeatableRead(context.Context) (db.Transaction, error) {
	return nil, sql.ErrConnDone
}

// TestAuthorizedLoaderListsFoldedFilesAsStaticEvidence is the #9855 F1
// regression. A folded pass hands the loader one synthetic digest envelope in
// place of its JS/TS and Python file facts. The protected writer accepts a
// finding's evidence fact ID only when the loader listed it, so the loader must
// list the folded file IDs, not the digest's synthetic ID.
func TestAuthorizedLoaderListsFoldedFilesAsStaticEvidence(t *testing.T) {
	t.Parallel()

	fold := supplychaincore.NewFileReachabilityFold(nil)
	for _, id := range []string{"file-a", "file-b"} {
		fold.Add(facts.Envelope{FactID: id, FactKind: factload.FactKindFile, Payload: map[string]any{"repo_id": "repo"}})
	}
	digest, ok := fold.DigestEnvelope()
	if !ok {
		t.Fatal("DigestEnvelope() ok = false, want a digest for two folded files")
	}
	scope := facts.Envelope{FactID: "scope-fact", FactKind: "package_registry.package"}

	loader := NewAuthorizedSupplyChainImpactEvidenceLoader(disengagedPolicyDB{})
	loader.FactStoreFactory = func(db.ExecQueryer, *telemetry.Instruments, *slog.Logger, db.LSNFencedReader) factload.FactLoader {
		return nil
	}
	loaded, err := loader.ListAuthorizedSupplyChainImpactEvidence(
		context.Background(),
		reducercontract.Intent{ScopeID: "scope", GenerationID: "gen", Domain: reducercontract.DomainSupplyChainImpact},
		func(context.Context, factload.FactLoader, []facts.Envelope) (supplychaincore.AuthorizedStaticSupplyChainImpactLoad, error) {
			return supplychaincore.AuthorizedStaticSupplyChainImpactLoad{
				Envelopes: []facts.Envelope{scope, digest}, Complete: true,
			}, nil
		},
	)
	if err != nil {
		t.Fatalf("ListAuthorizedSupplyChainImpactEvidence() error = %v", err)
	}
	want := []string{"file-a", "file-b", "scope-fact"}
	got := slices.Clone(loaded.StaticNonAdvisoryEvidenceFactIDs)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("StaticNonAdvisoryEvidenceFactIDs = %v, want %v", got, want)
	}
}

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

func TestAppendStaticEvidenceFactID(t *testing.T) {
	t.Parallel()

	plain := facts.Envelope{FactID: "scope-fact"}
	if got := appendStaticEvidenceFactID(nil, plain); !slices.Equal(got, []string{"scope-fact"}) {
		t.Fatalf("plain envelope = %v, want [scope-fact]", got)
	}
	nonDigestWithKey := facts.Envelope{
		FactID:   "file-fact",
		FactKind: "file",
		Payload: map[string]any{
			contractsupply.PayloadKeyFileReachabilityDigestFileIDs: []string{"file-b", "file-a"},
		},
	}
	if got := appendStaticEvidenceFactID(nil, nonDigestWithKey); !slices.Equal(got, []string{"file-fact"}) {
		t.Fatalf("non-digest envelope carrying folded_file_ids = %v, want [file-fact]", got)
	}
	digest := facts.Envelope{
		FactID:   "digest",
		FactKind: contractsupply.FactKindFileReachabilityDigest,
		Payload: map[string]any{
			contractsupply.PayloadKeyFileReachabilityDigestFileIDs: []string{"file-b", "file-a"},
		},
	}
	if got := appendStaticEvidenceFactID(nil, digest); !slices.Equal(got, []string{"file-b", "file-a"}) {
		t.Fatalf("digest envelope = %v, want [file-b file-a] in stashed order", got)
	}
	coerced := facts.Envelope{
		FactID:   "digest",
		FactKind: contractsupply.FactKindFileReachabilityDigest,
		Payload: map[string]any{
			contractsupply.PayloadKeyFileReachabilityDigestFileIDs: []any{"file-a", "file-b"},
		},
	}
	if got := appendStaticEvidenceFactID(nil, coerced); !slices.Equal(got, []string{"file-a", "file-b"}) {
		t.Fatalf("coerced envelope = %v, want [file-a file-b]", got)
	}
	for name, payload := range map[string]map[string]any{
		"nil payload":   nil,
		"missing key":   {"other": "x"},
		"nil value":     {contractsupply.PayloadKeyFileReachabilityDigestFileIDs: nil},
		"wrong type":    {contractsupply.PayloadKeyFileReachabilityDigestFileIDs: 42},
		"mixed list":    {contractsupply.PayloadKeyFileReachabilityDigestFileIDs: []any{"file-a", 42}},
		"empty strings": {contractsupply.PayloadKeyFileReachabilityDigestFileIDs: []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := facts.Envelope{
				FactID:   "digest",
				FactKind: contractsupply.FactKindFileReachabilityDigest,
				Payload:  payload,
			}
			if got := appendStaticEvidenceFactID([]string{"prior"}, env); !slices.Equal(got, []string{"prior", "digest"}) {
				t.Fatalf("fallback = %v, want [prior digest]", got)
			}
		})
	}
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

// foldAndSortAssetDirtyTriggers and foldedAssetDirtyTrigger are test-local
// copies of the fanout leaf's folding helper (which the evidence leaf
// cannot import), kept byte-identical so this proof pins the same fold.
type foldedAssetDirtyTrigger struct {
	assetScopeID  string
	triggerReason string
	sourceScopeID string
	batchCount    int64
}

func foldAndSortAssetDirtyTriggers(triggers []contractsupply.AssetDirtyTrigger) []foldedAssetDirtyTrigger {
	byScope := make(map[string]foldedAssetDirtyTrigger, len(triggers))
	for _, tr := range triggers {
		scope := strings.TrimSpace(tr.AssetScopeID)
		if scope == "" {
			continue
		}
		cur := byScope[scope]
		cur.assetScopeID = scope
		if reason := strings.TrimSpace(tr.TriggerReason); reason != "" && cur.triggerReason != contractsupply.TriggerReasonStage2B1Backfill {
			cur.triggerReason = reason
		}
		if src := strings.TrimSpace(tr.SourceScopeID); src != "" {
			cur.sourceScopeID = src
		}
		cur.batchCount++
		byScope[scope] = cur
	}
	if len(byScope) == 0 {
		return nil
	}
	out := make([]foldedAssetDirtyTrigger, 0, len(byScope))
	for _, item := range byScope {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].assetScopeID < out[j].assetScopeID
	})
	return out
}
