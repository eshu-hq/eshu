// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestPackageManifestConsumptionKeyRowsHonorReducerAdmission(t *testing.T) {
	t.Parallel()

	rows := packageManifestConsumptionKeyRows([]facts.Envelope{
		manifestConsumptionTestEnvelope("accepted", false, map[string]any{
			"entity_type":     "Variable",
			"repo_id":         "repository:app",
			"entity_name":     "Friendly_Bard...Plugin",
			"config_kind":     "dependency",
			"package_manager": "python",
			"entity_metadata": map[string]any{
				"config_kind":     "not-a-dependency",
				"package_manager": "npm",
			},
		}),
		func() facts.Envelope {
			envelope := manifestConsumptionTestEnvelope("non-git", false, map[string]any{
				"entity_type": "Variable", "repo_id": "repository:app",
				"entity_name": "must-not-match", "config_kind": "dependency",
				"package_manager": "npm",
			})
			envelope.SourceRef.SourceSystem = "scanner"
			return envelope
		}(),
		manifestConsumptionTestEnvelope("ambiguous", false, map[string]any{
			"entity_type": "Variable",
			"repo_id":     "repository:app",
			"entity_name": "ignored",
			"entity_metadata": map[string]any{
				"config_kind":      "dependency",
				"package_manager":  "npm",
				"source_ambiguous": true,
			},
		}),
		manifestConsumptionTestEnvelope("unsupported", false, map[string]any{
			"entity_type": "Variable",
			"repo_id":     "repository:app",
			"entity_name": "ignored",
			"entity_metadata": map[string]any{
				"config_kind":                  "dependency",
				"package_manager":              "npm",
				"lockfile_unsupported_feature": "patch",
			},
		}),
		manifestConsumptionTestEnvelope("tombstone", true, map[string]any{
			"entity_type": "Variable",
			"repo_id":     "repository:app",
			"entity_name": "ignored",
			"entity_metadata": map[string]any{
				"config_kind":     "dependency",
				"package_manager": "npm",
			},
		}),
		manifestConsumptionTestEnvelope("metadata-only-anchor", false, map[string]any{
			"entity_metadata": map[string]any{
				"entity_type":     "Variable",
				"repo_id":         "repository:app",
				"entity_name":     "must-not-match",
				"config_kind":     "dependency",
				"package_manager": "npm",
			},
		}),
	})

	want := []packageManifestConsumptionKeyRow{
		{
			FactID:       "accepted",
			ScopeID:      "git-repository-scope:repository:app",
			GenerationID: "generation-1",
			RepositoryID: "repository:app",
			Ecosystem:    "pypi",
			PackageName:  "friendly-bard-plugin",
		},
		{
			FactID:       "accepted",
			ScopeID:      "git-repository-scope:repository:app",
			GenerationID: "generation-1",
			RepositoryID: "repository:app",
			Ecosystem:    "pypi",
			PackageName:  "friendly_bard...plugin",
		},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("packageManifestConsumptionKeyRows() = %#v, want %#v", rows, want)
	}
}

func TestRefreshPackageManifestConsumptionKeysReplacesEveryAcceptedFact(t *testing.T) {
	t.Parallel()

	database := &manifestConsumptionExecRecorder{}
	err := refreshPackageManifestConsumptionKeys(context.Background(), database, []facts.Envelope{
		manifestConsumptionTestEnvelope("live", false, map[string]any{
			"entity_type": "Variable",
			"repo_id":     "repository:app",
			"entity_name": "example",
			"entity_metadata": map[string]any{
				"config_kind":     "dependency",
				"package_manager": "npm",
			},
		}),
		manifestConsumptionTestEnvelope("tombstone", true, map[string]any{}),
	})
	if err != nil {
		t.Fatalf("refreshPackageManifestConsumptionKeys() error = %v, want nil", err)
	}
	if got, want := len(database.execs), 2; got != want {
		t.Fatalf("exec count = %d, want %d", got, want)
	}
	if !strings.Contains(database.execs[0].query, "DELETE FROM package_manifest_consumption_keys") {
		t.Fatalf("first query = %q, want sidecar delete", database.execs[0].query)
	}
	if !strings.Contains(database.execs[1].query, "INSERT INTO package_manifest_consumption_keys") {
		t.Fatalf("second query = %q, want sidecar insert", database.execs[1].query)
	}
	if got, want := len(database.execs[1].args), 6; got != want {
		t.Fatalf("insert args = %d, want %d", got, want)
	}
	if !strings.Contains(database.execs[1].query, "($1, $2, $3, $4, $5, $6)") {
		t.Fatalf("second query = %q, want 6-column VALUES placeholders", database.execs[1].query)
	}
	if !strings.Contains(database.execs[1].query, "ON CONFLICT (fact_id, ecosystem, package_name) DO UPDATE SET") {
		t.Fatalf("second query = %q, want upsert conflict suffix", database.execs[1].query)
	}
}

func TestInsertPackageManifestConsumptionKeyBatchWrapsExecError(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("boom")
	database := &manifestConsumptionExecRecorder{execErr: sentinel}
	err := insertPackageManifestConsumptionKeyBatch(context.Background(), database, []packageManifestConsumptionKeyRow{
		{
			FactID:       "fact-1",
			ScopeID:      "scope-1",
			GenerationID: "gen-1",
			RepositoryID: "repo-1",
			Ecosystem:    "npm",
			PackageName:  "example",
		},
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("insertPackageManifestConsumptionKeyBatch() error = %v, want wrapped %v", err, sentinel)
	}
}

func manifestConsumptionTestEnvelope(factID string, tombstone bool, payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID:       factID,
		ScopeID:      "git-repository-scope:repository:app",
		GenerationID: "generation-1",
		FactKind:     "content_entity",
		IsTombstone:  tombstone,
		Payload:      payload,
		SourceRef:    facts.Ref{SourceSystem: "git"},
	}
}

type manifestConsumptionExecRecorder struct {
	execs   []manifestConsumptionExecCall
	execErr error
}

type manifestConsumptionExecCall struct {
	query string
	args  []any
}

func (r *manifestConsumptionExecRecorder) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	r.execs = append(r.execs, manifestConsumptionExecCall{query: query, args: append([]any(nil), args...)})
	return nil, r.execErr
}

func (r *manifestConsumptionExecRecorder) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("manifestConsumptionExecRecorder.QueryContext must not be called")
}

func TestWarnIfPreSBTRepairHopSkipped(t *testing.T) {
	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(origOut)

	t.Run("warns when pre-8961 v2 marker lacks sbt repair marker", func(t *testing.T) {
		buf.Reset()
		q := &singleBoolQueryStub{hasRow: true, val: true}
		if err := warnIfPreSBTRepairHopSkipped(context.Background(), q); err != nil {
			t.Fatalf("warnIfPreSBTRepairHopSkipped() error = %v", err)
		}
		if !strings.Contains(buf.String(), "event_name=package_manifest_consumption_keys.sbt_repair.upgrade_hop_skipped") {
			t.Fatalf("log = %q, want upgrade_hop_skipped warning", buf.String())
		}
		if len(q.args) != 3 || q.args[0] != PackageManifestConsumptionKeyBackfillMarker || q.args[1] != packageManifestConsumptionKeySBTRepairCutoffRFC3339 || q.args[2] != retiredSBTRepairMarkerName {
			t.Fatalf("args = %v, want [v2 cutoff sbt_v1]", q.args)
		}
	})

	t.Run("silent when hop not skipped or no rows returned", func(t *testing.T) {
		for _, stub := range []*singleBoolQueryStub{
			{hasRow: true, val: false},
			{hasRow: false},
		} {
			buf.Reset()
			if err := warnIfPreSBTRepairHopSkipped(context.Background(), stub); err != nil {
				t.Fatalf("warnIfPreSBTRepairHopSkipped() error = %v", err)
			}
			if buf.Len() != 0 {
				t.Fatalf("unexpected log %q", buf.String())
			}
		}
	})

	t.Run("wraps query and scan errors and returns false", func(t *testing.T) {
		sentinel := errors.New("db down")
		if skipped, err := packageManifestConsumptionKeyPreSBTRepairHopSkipped(context.Background(), &singleBoolQueryStub{queryErr: sentinel}); skipped || !errors.Is(err, sentinel) {
			t.Fatalf("query error = (%v, %v), want (false, wrapped %v)", skipped, err, sentinel)
		}
		if skipped, err := packageManifestConsumptionKeyPreSBTRepairHopSkipped(context.Background(), &singleBoolQueryStub{hasRow: true, scanErr: sentinel}); skipped || !errors.Is(err, sentinel) {
			t.Fatalf("scan error = (%v, %v), want (false, wrapped %v)", skipped, err, sentinel)
		}
		if err := warnIfPreSBTRepairHopSkipped(context.Background(), &singleBoolQueryStub{queryErr: sentinel}); !errors.Is(err, sentinel) {
			t.Fatalf("warn query error = %v, want wrapped %v", err, sentinel)
		}
	})
}

func TestPackageManifestConsumptionKeyBackfillRunReadyAndQueryError(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("ready probe failed")
	if err := (PackageManifestConsumptionKeyBackfill{}).Run(context.Background(), &backfillRunStubDB{queryErr: sentinel}); !errors.Is(err, sentinel) {
		t.Fatalf("Run(ready error) = %v, want wrapped %v", err, sentinel)
	}
	stub := &backfillRunStubDB{ready: true}
	if err := (PackageManifestConsumptionKeyBackfill{}).Run(context.Background(), stub); err != nil {
		t.Fatalf("Run(ready) = %v, want nil", err)
	}
	if stub.queries != 2 {
		t.Fatalf("Run(ready) queries = %d, want 2 (ready + pre-sbt hop check)", stub.queries)
	}
}

type backfillRunStubDB struct {
	ready    bool
	queryErr error
	queries  int
}

func (d *backfillRunStubDB) Begin(context.Context) (db.Transaction, error) {
	return nil, errors.New("Begin must not be called")
}

func (d *backfillRunStubDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("ExecContext must not be called")
}

func (d *backfillRunStubDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	d.queries++
	if d.queryErr != nil {
		return nil, d.queryErr
	}
	if d.queries == 1 {
		return &singleBoolRowsStub{hasRow: true, val: d.ready}, nil
	}
	return &singleBoolRowsStub{hasRow: true, val: false}, nil
}

type singleBoolQueryStub struct {
	args     []any
	hasRow   bool
	val      bool
	queryErr error
	scanErr  error
}

func (s *singleBoolQueryStub) QueryContext(_ context.Context, _ string, args ...any) (db.Rows, error) {
	s.args = append([]any(nil), args...)
	if s.queryErr != nil {
		return nil, s.queryErr
	}
	return &singleBoolRowsStub{hasRow: s.hasRow, val: s.val, scanErr: s.scanErr}, nil
}

type singleBoolRowsStub struct {
	hasRow  bool
	read    bool
	val     bool
	scanErr error
}

func (r *singleBoolRowsStub) Next() bool {
	if r.read || !r.hasRow {
		return false
	}
	r.read = true
	return true
}

func (r *singleBoolRowsStub) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	*dest[0].(*bool) = r.val
	return nil
}

func (r *singleBoolRowsStub) Err() error   { return nil }
func (r *singleBoolRowsStub) Close() error { return nil }
