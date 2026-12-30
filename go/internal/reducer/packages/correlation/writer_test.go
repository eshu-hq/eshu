// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/write/testutil"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	postgresdb "github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestPostgresPackageWriterPersistsOwnershipAndConsumptionFacts(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	db := &testutil.FakeExecer{}
	writer := PostgresPackageWriter{
		DB:  db,
		Now: func() time.Time { return now },
	}

	result, err := writer.WriteCorrelations(context.Background(), PackageWrite{
		IntentID:     "intent-package",
		ScopeID:      "scope-package",
		GenerationID: "generation-package",
		SourceSystem: "package_registry",
		Cause:        "package source hints observed",
		OwnershipDecisions: []PackageSourceDecision{
			{
				PackageID:       "pkg:npm://registry.example/team-api",
				HintKind:        "repository",
				SourceURL:       "https://github.com/acme/team-api",
				RepositoryID:    "repo-team-api",
				RepositoryName:  "team-api",
				Outcome:         PackageSourceExact,
				Reason:          "source hint matches repository remote exactly",
				ProvenanceOnly:  true,
				CanonicalWrites: 0,
			},
		},
		ConsumptionDecisions: []PackageConsumptionDecision{
			{
				PackageID:        "pkg:npm://registry.example/team-api",
				Ecosystem:        "npm",
				PackageName:      "team-api",
				RepositoryID:     "repo-web",
				RepositoryName:   "web",
				RelativePath:     "package.json",
				ManifestSection:  "dependencies",
				DependencyRange:  "^1.2.0",
				DependencyScope:  "runtime",
				PrivateAssets:    "all",
				DevelopmentOnly:  true,
				DependencyPath:   []string{"platform-api", "team-api"},
				DependencyDepth:  2,
				DirectDependency: boolPtr(false),
				Outcome:          PackageConsumptionManifestDeclared,
				Reason:           "git manifest dependency matches package registry identity",
				CanonicalWrites:  1,
				EvidenceFactIDs:  []string{"dep-fact"},
			},
		},
		PublicationDecisions: []PackagePublicationDecision{
			{
				PackageID:       "pkg:npm://registry.example/team-api",
				VersionID:       "pkg:npm://registry.example/team-api@1.2.0",
				Version:         "1.2.0",
				RepositoryID:    "repo-team-api",
				RepositoryName:  "team-api",
				SourceURL:       "https://github.com/acme/team-api",
				Outcome:         PackageSourceExact,
				Reason:          "source hint matches repository remote exactly",
				ProvenanceOnly:  true,
				CanonicalWrites: 0,
				EvidenceFactIDs: []string{"package-version-fact"},
			},
		},
	})
	if err != nil {
		t.Fatalf("WriteCorrelations() error = %v, want nil", err)
	}
	if got, want := result.CanonicalWrites, 1; got != want {
		t.Fatalf("CanonicalWrites = %d, want %d", got, want)
	}
	if got, want := result.FactsWritten, 3; got != want {
		t.Fatalf("FactsWritten = %d, want %d", got, want)
	}
	factExecs, keyDeletes, keyInserts := splitPackageWriterExecs(t, db.Execs)
	// One fact_records batched insert across ownership, consumption, and
	// publication, plus one sidecar delete and one sidecar insert for the
	// consumption row (#5317, #12012).
	if got, want := len(factExecs), 1; got != want {
		t.Fatalf("fact_records ExecContext calls = %d, want %d (batched insert)", got, want)
	}
	if len(keyDeletes) != 1 || len(keyInserts) != 1 {
		t.Fatalf("security_alert_reconciliation_keys calls = delete:%d insert:%d, want 1/1", len(keyDeletes), len(keyInserts))
	}
	if !strings.Contains(factExecs[0].Query, "schema_version") {
		t.Fatalf("query missing schema_version column for governed package correlation fact: %s", factExecs[0].Query)
	}
	rows := testutil.DecodeBatchedVersionedFactCalls(t, factExecs)
	if got, want := len(rows), 3; got != want {
		t.Fatalf("decoded rows = %d, want %d", got, want)
	}
	for i, row := range rows {
		if got, want := row.SchemaVersion, facts.ReducerDerivedSchemaVersionV1; got != want {
			t.Fatalf("row %d schema_version = %v, want %v", i, got, want)
		}
	}
	ownershipPayload := unmarshalPackageCorrelationPayload(t, rows[0].Payload)
	if got, want := ownershipPayload["correlation_kind"], PackageOwnershipFactKind; got != want {
		t.Fatalf("correlation_kind = %#v, want %#v", got, want)
	}
	if got, want := ownershipPayload["relationship_kind"], "ownership"; got != want {
		t.Fatalf("relationship_kind = %#v, want %#v", got, want)
	}
	if got, want := ownershipPayload["provenance_only"], true; got != want {
		t.Fatalf("provenance_only = %#v, want %#v", got, want)
	}
	consumptionPayload := unmarshalPackageCorrelationPayload(t, rows[1].Payload)
	if got, want := consumptionPayload["correlation_kind"], PackageConsumptionFactKind; got != want {
		t.Fatalf("correlation_kind = %#v, want %#v", got, want)
	}
	if got, want := consumptionPayload["canonical_writes"], float64(1); got != want {
		t.Fatalf("canonical_writes = %#v, want %#v", got, want)
	}
	if got, want := stringSliceFromAny(consumptionPayload["dependency_path"]), []string{"platform-api", "team-api"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("dependency_path = %#v, want %#v", got, want)
	}
	if got, want := consumptionPayload["dependency_depth"], float64(2); got != want {
		t.Fatalf("dependency_depth = %#v, want %#v", got, want)
	}
	if got, want := consumptionPayload["direct_dependency"], false; got != want {
		t.Fatalf("direct_dependency = %#v, want %#v", got, want)
	}
	if got, want := consumptionPayload["dependency_scope"], "runtime"; got != want {
		t.Fatalf("dependency_scope = %#v, want %#v", got, want)
	}
	if got, want := consumptionPayload["private_assets"], "all"; got != want {
		t.Fatalf("private_assets = %#v, want %#v", got, want)
	}
	if got, want := consumptionPayload["development_dependency"], true; got != want {
		t.Fatalf("development_dependency = %#v, want %#v", got, want)
	}
	publicationPayload := unmarshalPackageCorrelationPayload(t, rows[2].Payload)
	if got, want := publicationPayload["correlation_kind"], PackagePublicationFactKind; got != want {
		t.Fatalf("correlation_kind = %#v, want %#v", got, want)
	}
	if got, want := publicationPayload["relationship_kind"], "publication"; got != want {
		t.Fatalf("relationship_kind = %#v, want %#v", got, want)
	}
	if got, want := publicationPayload["version_id"], "pkg:npm://registry.example/team-api@1.2.0"; got != want {
		t.Fatalf("version_id = %#v, want %#v", got, want)
	}
	if got, want := publicationPayload["provenance_only"], true; got != want {
		t.Fatalf("provenance_only = %#v, want %#v", got, want)
	}
}

type fakePackageWriterTx struct {
	execs      []testutil.ExecCall
	failOnSQL  string
	failErr    error
	committed  bool
	rolledBack bool
}

func (f *fakePackageWriterTx) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	f.execs = append(f.execs, testutil.ExecCall{Query: query, Args: args})
	if f.failOnSQL != "" && strings.Contains(query, f.failOnSQL) {
		return nil, f.failErr
	}
	return fakeRowsAffected(1), nil
}

func (f *fakePackageWriterTx) QueryContext(context.Context, string, ...any) (postgresdb.Rows, error) {
	return nil, errors.New("unexpected QueryContext")
}

func (f *fakePackageWriterTx) Commit() error {
	f.committed = true
	return nil
}

func (f *fakePackageWriterTx) Rollback() error {
	if !f.committed {
		f.rolledBack = true
	}
	return nil
}

type fakeRowsAffected int64

func (n fakeRowsAffected) LastInsertId() (int64, error) { return 0, nil }
func (n fakeRowsAffected) RowsAffected() (int64, error) { return int64(n), nil }

type fakePackageWriterBeginner struct {
	tx         *fakePackageWriterTx
	beginCount int
	directExec int
}

func (b *fakePackageWriterBeginner) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	b.directExec++
	return fakeRowsAffected(1), nil
}

func (b *fakePackageWriterBeginner) Begin(context.Context) (postgresdb.Transaction, error) {
	b.beginCount++
	return b.tx, nil
}

func TestPostgresPackageWriterRefreshesSecurityAlertReconciliationKeysAtomically(t *testing.T) {
	t.Parallel()

	tx := &fakePackageWriterTx{}
	db := &fakePackageWriterBeginner{tx: tx}
	writer := PostgresPackageWriter{
		DB:  db,
		Now: func() time.Time { return time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC) },
	}
	write := PackageWrite{
		IntentID:     "intent-pkg",
		ScopeID:      "scope-pkg",
		GenerationID: "gen-pkg",
		SourceSystem: "package_registry",
		ConsumptionDecisions: []PackageConsumptionDecision{
			{
				PackageID:    "pkg:npm://registry.example/team-api",
				RepositoryID: "repo-web",
				RelativePath: "package.json",
				Outcome:      PackageConsumptionManifestDeclared,
			},
		},
	}

	if _, err := writer.WriteCorrelations(context.Background(), write); err != nil {
		t.Fatalf("WriteCorrelations() error = %v", err)
	}
	if db.beginCount != 1 || db.directExec != 0 || !tx.committed || tx.rolledBack {
		t.Fatalf("tx lifecycle = begin:%d direct:%d committed:%v rolledBack:%v, want 1/0/true/false",
			db.beginCount, db.directExec, tx.committed, tx.rolledBack)
	}
	if len(tx.execs) != 3 {
		t.Fatalf("tx execs = %d, want 3 (fact_records insert, key delete, key insert)", len(tx.execs))
	}
	if !strings.Contains(tx.execs[0].Query, "INSERT INTO fact_records") {
		t.Fatalf("exec[0] = %q, want fact_records insert first (lock order)", tx.execs[0].Query)
	}
	if !strings.Contains(tx.execs[1].Query, "DELETE FROM security_alert_reconciliation_keys") {
		t.Fatalf("exec[1] = %q, want security_alert_reconciliation_keys delete second", tx.execs[1].Query)
	}
	if !strings.Contains(tx.execs[2].Query, "INSERT INTO security_alert_reconciliation_keys") {
		t.Fatalf("exec[2] = %q, want security_alert_reconciliation_keys insert third", tx.execs[2].Query)
	}
	wantFactID := packageConsumptionFactID(write, write.ConsumptionDecisions[0])
	gotDeleteIDs, ok := tx.execs[1].Args[0].(array.StringArray)
	if !ok || !reflect.DeepEqual([]string(gotDeleteIDs), []string{wantFactID}) {
		t.Fatalf("delete fact_ids = %#v, want [%q]", tx.execs[1].Args[0], wantFactID)
	}
	gotKeyKinds, ok := tx.execs[2].Args[3].(array.StringArray)
	if !ok {
		t.Fatalf("insert key_kinds type = %T, want array.StringArray", tx.execs[2].Args[3])
	}
	gotKeyValues, ok := tx.execs[2].Args[4].(array.StringArray)
	if !ok {
		t.Fatalf("insert key_values type = %T, want array.StringArray", tx.execs[2].Args[4])
	}
	if !reflect.DeepEqual([]string(gotKeyKinds), []string{"repository", "package"}) ||
		!reflect.DeepEqual([]string(gotKeyValues), []string{"repo-web", "pkg:npm://registry.example/team-api"}) {
		t.Fatalf("inserted keys = kinds:%v values:%v, want [repository package] / [repo-web pkg:npm://registry.example/team-api]",
			gotKeyKinds, gotKeyValues)
	}

	// Rollback atomicity when key refresh fails inside the transaction.
	boom := errors.New("sidecar failure")
	failTx := &fakePackageWriterTx{failOnSQL: "INSERT INTO security_alert_reconciliation_keys", failErr: boom}
	failDB := &fakePackageWriterBeginner{tx: failTx}
	failWriter := PostgresPackageWriter{DB: failDB, Now: writer.Now}
	if _, err := failWriter.WriteCorrelations(context.Background(), write); !errors.Is(err, boom) {
		t.Fatalf("WriteCorrelations(key insert fail) error = %v, want %v", err, boom)
	}
	if failTx.committed || !failTx.rolledBack {
		t.Fatalf("failed tx committed=%v rolledBack=%v, want false/true", failTx.committed, failTx.rolledBack)
	}
}

func splitPackageWriterExecs(
	t *testing.T,
	execs []testutil.ExecCall,
) (factExecs, keyDeletes, keyInserts []testutil.ExecCall) {
	t.Helper()
	for _, call := range execs {
		switch {
		case strings.Contains(call.Query, "INSERT INTO fact_records"):
			factExecs = append(factExecs, call)
		case strings.Contains(call.Query, "DELETE FROM security_alert_reconciliation_keys"):
			keyDeletes = append(keyDeletes, call)
		case strings.Contains(call.Query, "INSERT INTO security_alert_reconciliation_keys"):
			keyInserts = append(keyInserts, call)
		default:
			t.Fatalf("unexpected ExecContext query: %s", call.Query)
		}
	}
	return factExecs, keyDeletes, keyInserts
}
