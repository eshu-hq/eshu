// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factkeys

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

type packageManifestConsumptionBatchErrExec struct {
	execErr error
}

func (r *packageManifestConsumptionBatchErrExec) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, r.execErr
}

func (r *packageManifestConsumptionBatchErrExec) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("QueryContext must not be called")
}

type fakeKeyExecCall struct {
	query string
	args  []any
}

type fakeKeyExecQueryer struct {
	calls          []fakeKeyExecCall
	execErrors     map[int]error
	queryResponses []db.Rows
	queryErr       error
}

func (f *fakeKeyExecQueryer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	idx := len(f.calls)
	f.calls = append(f.calls, fakeKeyExecCall{query: query, args: args})
	if err := f.execErrors[idx]; err != nil {
		return nil, err
	}
	return rowsResult(1), nil
}

func (f *fakeKeyExecQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	f.calls = append(f.calls, fakeKeyExecCall{query: query, args: args})
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	if len(f.queryResponses) == 0 {
		return &fakeBoolRows{}, nil
	}
	resp := f.queryResponses[0]
	f.queryResponses = f.queryResponses[1:]
	return resp, nil
}

type fakeBoolRows struct {
	values  []bool
	idx     int
	scanErr error
	rowsErr error
}

func (r *fakeBoolRows) Next() bool {
	if r.idx >= len(r.values) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeBoolRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	if len(dest) == 1 {
		if ptr, ok := dest[0].(*bool); ok {
			*ptr = r.values[r.idx-1]
		}
	}
	return nil
}

func (r *fakeBoolRows) Err() error   { return r.rowsErr }
func (r *fakeBoolRows) Close() error { return nil }

func validPackageManifestEnvelope(factID, name, ecosystem string, extraMeta map[string]any) facts.Envelope {
	meta := map[string]any{
		"config_kind":     "dependency",
		"package_manager": ecosystem,
	}
	for k, v := range extraMeta {
		meta[k] = v
	}
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		FactKind:     "content_entity",
		SourceRef:    facts.Ref{SourceSystem: "git", FactKey: "pkg/" + factID},
		Payload: map[string]any{
			"entity_type":     "Variable",
			"entity_name":     name,
			"repo_id":         "repo-1",
			"entity_metadata": meta,
		},
	}
}

func TestInsertPackageManifestConsumptionKeyBatchWrapsExecError(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("boom")
	database := &packageManifestConsumptionBatchErrExec{execErr: sentinel}
	err := insertPackageManifestConsumptionKeyBatch(context.Background(), database, []PackageManifestConsumptionKeyRow{
		{FactID: "fact-1", ScopeID: "scope-1", GenerationID: "gen-1", RepositoryID: "repo-1", Ecosystem: "npm", PackageName: "example"},
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("insertPackageManifestConsumptionKeyBatch() error = %v, want wrapped %v", err, sentinel)
	}
}

func TestPackageManifestConsumptionKeyRowsFilteringAndNormalization(t *testing.T) {
	valid := validPackageManifestEnvelope("fact-valid", "lodash", "npm", map[string]any{"namespace": " @scope "})
	nonASCII := validPackageManifestEnvelope("fact-nonascii", "pk\u00e9mon", "npm", nil)
	central := validPackageManifestEnvelope("fact-central", "junit", "maven", map[string]any{"central_version_declaration": " TRUE "})
	centralTop := validPackageManifestEnvelope("fact-central-top", "junit2", "maven", nil)
	centralTop.Payload["central_version_declaration"] = true
	unsupported := validPackageManifestEnvelope("fact-unsup", "foo", "npm", map[string]any{"lockfile_unsupported_feature": "workspaces"})
	ambiguous := validPackageManifestEnvelope("fact-ambig", "bar", "npm", map[string]any{"source_ambiguous": "true"})
	tombstone := validPackageManifestEnvelope("fact-tomb", "baz", "npm", nil)
	tombstone.IsTombstone = true
	wrongKind := validPackageManifestEnvelope("fact-file", "x", "npm", nil)
	wrongKind.FactKind = "file"
	wrongSource := validPackageManifestEnvelope("fact-src", "x", "npm", nil)
	wrongSource.SourceRef.SourceSystem = "github"
	missingName := validPackageManifestEnvelope("fact-noname", "", "npm", nil)
	wrongEntity := validPackageManifestEnvelope("fact-ent", "x", "npm", nil)
	wrongEntity.Payload["entity_type"] = "Function"

	rows := PackageManifestConsumptionKeyRows([]facts.Envelope{
		valid, nonASCII, central, centralTop, unsupported, ambiguous, tombstone, wrongKind, wrongSource, missingName, wrongEntity,
	})
	if len(rows) != 3 {
		t.Fatalf("rows len = %d, want 3 (2 from fact-valid + 1 from fact-nonascii): %+v", len(rows), rows)
	}
	factCounts := make(map[string]int, 2)
	for _, r := range rows {
		if r.FactID != "fact-valid" && r.FactID != "fact-nonascii" {
			t.Fatalf("unexpected row included: %+v", r)
		}
		factCounts[r.FactID]++
	}
	if factCounts["fact-valid"] != 2 || factCounts["fact-nonascii"] != 1 {
		t.Fatalf("row counts by FactID = %v, want fact-valid=2 fact-nonascii=1", factCounts)
	}

	if IsCentralVersionDeclaration(nil) || IsCentralVersionDeclaration(map[string]any{"other": "x"}) {
		t.Fatal("IsCentralVersionDeclaration(nil/missing) = true, want false")
	}
	if !IsCentralVersionDeclaration(map[string]any{
		"central_version_declaration": nil,
		"entity_metadata":             map[string]any{"central_version_declaration": "true"},
	}) {
		t.Fatal("IsCentralVersionDeclaration(nil top-level with true metadata) = false, want true")
	}
	if PackageManifestPayloadString(map[string]any{"nil": (*string)(nil)}, "nil") != "" ||
		PackageManifestPayloadString(map[string]any{"other": "v"}, "missing") != "" {
		t.Fatal("PackageManifestPayloadString typed nil or missing key should return empty")
	}
	if got := packageManifestDependencyNames(map[string]any{"entity_name": "pkg"}); len(got) != 1 || got[0] != "pkg" {
		t.Fatalf("packageManifestDependencyNames without namespace = %v", got)
	}
	if got := packageManifestDependencyNames(map[string]any{"entity_name": "", "namespace": "@s"}); len(got) != 1 || got[0] != "" {
		t.Fatalf("packageManifestDependencyNames empty name = %v, want [\"\"]", got)
	}
	counts := packageManifestNonASCIINameCounts([]PackageManifestConsumptionKeyRow{
		{FactID: "f1", Ecosystem: "npm", PackageName: "p\u00e9"},
		{FactID: "f1", Ecosystem: "npm", PackageName: "@s/p\u00e9"},
		{FactID: "f2", Ecosystem: "npm", PackageName: "ascii"},
	})
	if counts["npm"] != 1 {
		t.Fatalf("non-ASCII counts = %v, want npm=1 (deduped by FactID)", counts)
	}
	logBuf := logging.CaptureStandardLogger(t)
	RecordPackageManifestNonASCIINames(context.Background(), nil, "s1", "g1", map[string]int64{"npm": 0, "pypi": 1})
	if strings.Contains(logBuf.String(), `ecosystem="npm"`) || !strings.Contains(logBuf.String(), `ecosystem="pypi"`) {
		t.Fatalf("RecordPackageManifestNonASCIINames logs = %q, want only pypi (>0)", logBuf.String())
	}
}

func TestWriteAndRefreshPackageManifestConsumptionKeys(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	envelopes := make([]facts.Envelope, 0, packageManifestConsumptionKeyBatchSize+2)
	for i := 0; i < packageManifestConsumptionKeyBatchSize+2; i++ {
		envelopes = append(envelopes, validPackageManifestEnvelope(
			"f-"+string(rune('a'+i%26))+"-"+strings.Repeat("x", i%5+1)+"-"+string(rune('0'+i/100))+string(rune('0'+(i/10)%10))+string(rune('0'+i%10)),
			"pk\u00e9",
			"npm",
			nil,
		))
	}
	if got, err := WritePackageManifestConsumptionKeys(ctx, nil, envelopes[:1]); err != nil || got != nil {
		t.Fatalf("nil db with envelopes = (%v, %v), want nil, nil", got, err)
	}
	dbExec := &fakeKeyExecQueryer{}
	if got, err := WritePackageManifestConsumptionKeys(ctx, dbExec, nil); err != nil || got != nil || len(dbExec.calls) != 0 {
		t.Fatalf("db with nil envelopes = (%v, %v, calls=%d), want nil, nil, 0", got, err, len(dbExec.calls))
	}
	if got, err := WritePackageManifestConsumptionKeys(ctx, dbExec, []facts.Envelope{{FactID: "  "}}); err != nil || got != nil {
		t.Fatalf("blank fact ID = (%v, %v), want nil, nil", got, err)
	}
	counts, err := WritePackageManifestConsumptionKeys(ctx, dbExec, envelopes)
	if err != nil {
		t.Fatalf("WritePackageManifestConsumptionKeys() error = %v", err)
	}
	if counts["npm"] != int64(len(envelopes)) {
		t.Fatalf("counts[npm] = %d, want %d", counts["npm"], len(envelopes))
	}
	if len(dbExec.calls) != 3 {
		t.Fatalf("exec calls = %d, want 3 (1 delete + 2 batches)", len(dbExec.calls))
	}

	delErr := errors.New("delete boom")
	if err := RefreshPackageManifestConsumptionKeys(ctx, &fakeKeyExecQueryer{execErrors: map[int]error{0: delErr}}, envelopes[:1]); !errors.Is(err, delErr) {
		t.Fatalf("delete error = %v, want wrapped %v", err, delErr)
	}
	insErr := errors.New("insert boom")
	if err := RefreshPackageManifestConsumptionKeys(ctx, &fakeKeyExecQueryer{execErrors: map[int]error{1: insErr}}, envelopes[:1]); !errors.Is(err, insErr) {
		t.Fatalf("insert error = %v, want wrapped %v", err, insErr)
	}
	if err := insertPackageManifestConsumptionKeyBatch(ctx, dbExec, nil); err != nil {
		t.Fatalf("empty insert batch = %v, want nil", err)
	}
}
