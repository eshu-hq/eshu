// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"reflect"
	"sort"
	"testing"
	"time"

	factload "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// typedFileScanPayloads returns hostile file-payload bytes with the heavy
// ballast real parser rows carry: padded strings, numbers/bools/nulls as
// scalars, mixed-type arrays with nulls, non-object parsed_file_data, and
// bare-string decorators.
func typedFileScanPayloads(t *testing.T) []string {
	t.Helper()
	return []string{
		`{"repo_id":"  repo-a  ","repository_id":"  repo-a  ","relative_path":"  src/a.ts  ","parsed_file_data":{"language":"  typescript  ","lang":"typescript","imports":[{"source":"  react  ","name":"useState","alias":"useState","import_type":"import","lang":"typescript","full_import_name":"react"}],"function_calls":[{"full_name":"useState.run","name":"run"}],"function_calls_scip":[{"package":"npm react 1.0.0","callee_symbol":"scip-typescript npm react 1.0.0 x/y()."}],"functions":[{"decorators":["  a0.route  ",""]}],"classes":[{"name":"C"}],"variables":[{"name":"v","source":"const SnippetTextPayloadPadding0123456789","loc":{"line":1}}],"source":"padding source text body 0123456789","symbols":["sym-a"],"tokens":["tok-a","tok-b"]}}`,
		`{"repo_id":"repo-a","relative_path":"pkg/f.py","parsed_file_data":{"language":"python","imports":[null,42,{"source":7,"name":true,"alias":null,"import_type":"import","lang":"python"}],"function_calls":[null,{"full_name":"requests.get","name":"get","lang":"python"}],"functions":[{"decorators":[null,7,"  app.route  ",""]}],"classes":[{"decorators":"bare-decorator"}],"variables":[{"name":"v","source":"padding"}],"source":"padding"}}`,
		`{"repo_id":"repo-b","relative_path":"src/main/java/example/App.java","parsed_file_data":{"lang":true,"imports":[{"source":123,"name":456,"full_import_name":"org.apache.commons.lang3.StringUtils"}],"function_calls":[{"full_name":null,"inferred_obj_type":"org.apache.commons.lang3.StringUtils","name":7}],"function_calls_scip":[null,{"callee_symbol":"org.apache.commons.lang3.StringUtils#method().","callee_name":null}]}}`,
		`{"repo_id":"repo-b","relative_path":"src/c.java","parsed_file_data":"oops","variables":[{"name":"v","source":"padding"}]}`,
		`{"repo_id":"repo-b","relative_path":"src/d.java"}`,
		`{"repo_id":null,"relative_path":null,"parsed_file_data":null}`,
	}
}

// typedFileScanRow renders one sixteen-column loader row for a payload.
func typedFileScanRow(id, scope, generation, kind string, tombstone bool, raw []byte) []any {
	return []any{
		id, scope, generation, kind, "stable:" + id, "1.0.0", "synthetic",
		int64(1), "reported", "synthetic", "source:" + id, "", "",
		time.Date(2026, time.October, 23, 12, 0, 0, 0, time.UTC), tombstone, raw,
	}
}

func decodeMapScanEnvelope(t *testing.T, id, scope string, tombstone bool, raw []byte) facts.Envelope {
	t.Helper()
	decoded, err := payloadstore.UnmarshalPayload(raw)
	if err != nil {
		t.Fatal(err)
	}
	return facts.Envelope{
		FactID: id, FactKind: factload.FactKindFile, ScopeID: scope,
		Payload: decoded, IsTombstone: tombstone,
	}
}

// TestScanTypedSizedSupplyChainImpactFactMatchesMap proves the file-fold row
// scan carries the same envelope metadata and raw-byte size as the map path
// while projecting only the used payload keys.
func TestScanTypedSizedSupplyChainImpactFactMatchesMap(t *testing.T) {
	t.Parallel()

	for i, body := range typedFileScanPayloads(t) {
		raw := []byte(body)
		rows := &fake.Rows{Data: [][]any{typedFileScanRow("file-scan", "scope-s", "gen-g", factload.FactKindFile, false, raw)}}
		typed, typedSize, err := scanTypedSizedSupplyChainImpactFact(rows)
		if err != nil {
			t.Fatalf("payload %d: scanTypedSizedSupplyChainImpactFact() error = %v", i, err)
		}
		mapRows := &fake.Rows{Data: [][]any{typedFileScanRow("file-scan", "scope-s", "gen-g", factload.FactKindFile, false, raw)}}
		want, wantSize, err := pgshared.ScanSizedSupplyChainImpactFact(mapRows)
		if err != nil {
			t.Fatalf("payload %d: pgshared.ScanSizedSupplyChainImpactFact() error = %v", i, err)
		}
		if typedSize != wantSize || typedSize != len(raw) {
			t.Fatalf("payload %d: size = %d, want raw %d", i, typedSize, len(raw))
		}
		for _, field := range []struct {
			name string
			got  any
			want any
		}{
			{"FactID", typed.FactID, want.FactID},
			{"ScopeID", typed.ScopeID, want.ScopeID},
			{"GenerationID", typed.GenerationID, want.GenerationID},
			{"FactKind", typed.FactKind, want.FactKind},
			{"ObservedAt", typed.ObservedAt, want.ObservedAt},
			{"IsTombstone", typed.IsTombstone, want.IsTombstone},
			{"SourceRef", typed.SourceRef, want.SourceRef},
		} {
			if !reflect.DeepEqual(field.got, field.want) {
				t.Fatalf("payload %d: %s = %#v, want %#v", i, field.name, field.got, field.want)
			}
		}
		if _, ok := typed.Payload["parsed_file_data"]; (body == `{"repo_id":"repo-b","relative_path":"src/c.java","parsed_file_data":"oops","variables":[{"name":"v","source":"padding"}]}`) && ok {
			t.Fatalf("payload %d: non-object parsed_file_data must project absent", i)
		}
		for _, ballast := range []string{"variables", "source", "symbols", "tokens"} {
			if fileData, ok := typed.Payload["parsed_file_data"].(map[string]any); ok {
				if _, ok := fileData[ballast]; ok {
					t.Fatalf("payload %d: ballast key %q survives the typed projection", i, ballast)
				}
			}
			if _, ok := typed.Payload[ballast]; ok {
				t.Fatalf("payload %d: top-level ballast key %q survives the typed projection", i, ballast)
			}
		}
	}
}

// TestFoldSupplyChainImpactFilePageTypedDecodeMatchesMap proves the wired
// file-fold page folds the same index as map-decoded fold.Add calls with
// identical raw-byte accounting.
func TestFoldSupplyChainImpactFilePageTypedDecodeMatchesMap(t *testing.T) {
	t.Parallel()

	bodies := typedFileScanPayloads(t)
	routed := &supplyChainImpactRoutingDB{
		branchRows: map[string][][2]string{},
		facts:      map[string]string{},
		payloads:   map[string][]byte{},
	}
	var page []string
	var wantBytes int64
	for i, body := range bodies {
		id := string(rune('a'+i)) + "-file"
		routed.facts[id] = factload.FactKindFile
		routed.payloads[id] = []byte(body)
		page = append(page, id)
		wantBytes += int64(len(body))
	}
	sort.Strings(page)

	fold := supplychaincore.NewFileReachabilityFold(nil)
	stats := &contractsupply.SupplyChainImpactActiveEvidenceLoadStats{}
	gotBytes, err := foldFilePage(context.Background(), &supplyChainImpactRoutingTx{db: routed}, page, fold, stats)
	if err != nil {
		t.Fatalf("foldFilePage() error = %v", err)
	}
	if gotBytes != wantBytes {
		t.Fatalf("page bytes = %d, want raw total %d", gotBytes, wantBytes)
	}
	if stats.FoldedPayloadBytes != wantBytes {
		t.Fatalf("FoldedPayloadBytes = %d, want raw total %d", stats.FoldedPayloadBytes, wantBytes)
	}

	wantFold := supplychaincore.NewFileReachabilityFold(nil)
	for _, id := range page {
		wantFold.Add(decodeMapScanEnvelope(t, id, "scope:"+id, false, routed.payloads[id]))
	}
	if fold.Files() != wantFold.Files() {
		t.Fatalf("fold files = %d, want %d", fold.Files(), wantFold.Files())
	}
	if !reflect.DeepEqual(fold, wantFold) {
		t.Fatalf("typed fold differs from map fold:\n got %#v\nwant %#v", fold, wantFold)
	}

	// Malformed JSON still fails the page exactly like the map path.
	bad := &supplyChainImpactRoutingDB{
		branchRows: map[string][][2]string{},
		facts:      map[string]string{"bad-file": factload.FactKindFile},
		payloads:   map[string][]byte{"bad-file": []byte(`{"repo_id":`)},
	}
	if _, err := foldFilePage(context.Background(), &supplyChainImpactRoutingTx{db: bad}, []string{"bad-file"}, supplychaincore.NewFileReachabilityFold(nil), &contractsupply.SupplyChainImpactActiveEvidenceLoadStats{}); err == nil {
		t.Fatal("foldFilePage(malformed) error = nil, want failure")
	}
}
