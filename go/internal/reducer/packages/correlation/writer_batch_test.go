// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/write/testutil"
)

// TestPostgresPackageWriterPersistsBatchedFacts proves
// WriteCorrelations combines ownership, consumption, and publication
// decisions into ONE reducerBatchInsertVersionedFacts bulk-insert call (issue
// #5317) instead of one ExecContext per decision spread across three
// separate loops, and that the decoded rows carry byte-identical content —
// including the governed schema_version — to what the retired per-row
// canonicalVersionedReducerFactInsertQuery loops produced, in the SAME order
// (ownership, then consumption, then publication) the original three loops
// wrote them: the row-building helpers (packageOwnership/Consumption/
// PublicationFactID/StableFactKey/Payload) are unchanged, only the
// ExecContext call site moved and consolidated.
func TestPostgresPackageWriterPersistsBatchedFacts(t *testing.T) {
	t.Parallel()

	db := &testutil.FakeExecer{}
	writer := PostgresPackageWriter{DB: db}

	write := PackageWrite{
		IntentID:     "intent-package-batch",
		ScopeID:      "scope-package-batch",
		GenerationID: "generation-package-batch",
		SourceSystem: "package_registry",
		Cause:        "package source hints observed",
		OwnershipDecisions: []PackageSourceDecision{
			{
				PackageID: "pkg:npm://registry.example/team-api",
				SourceURL: "https://github.com/acme/team-api",
				Outcome:   PackageSourceExact,
			},
		},
		ConsumptionDecisions: []PackageConsumptionDecision{
			{
				PackageID:    "pkg:npm://registry.example/team-api",
				RepositoryID: "repo-web",
				RelativePath: "package.json",
				Outcome:      PackageConsumptionManifestDeclared,
			},
		},
		PublicationDecisions: []PackagePublicationDecision{
			{
				PackageID:    "pkg:npm://registry.example/team-api",
				VersionID:    "pkg:npm://registry.example/team-api@1.2.0",
				SourceURL:    "https://github.com/acme/team-api",
				RepositoryID: "repo-team-api",
				Outcome:      PackageSourceExact,
			},
		},
	}

	result, err := writer.WriteCorrelations(context.Background(), write)
	if err != nil {
		t.Fatalf("WriteCorrelations() error = %v, want nil", err)
	}
	if got, want := result.FactsWritten, 3; got != want {
		t.Fatalf("FactsWritten = %d, want %d", got, want)
	}

	factExecs, keyDeletes, keyInserts := splitPackageWriterExecs(t, db.Execs)
	// One fact_records batched insert for three decisions across ownership,
	// consumption, and publication, plus one sidecar delete and one sidecar
	// insert for the consumption decision (#5317, #12012).
	if got, want := len(factExecs), 1; got != want {
		t.Fatalf("fact_records ExecContext calls = %d, want %d (batched insert)", got, want)
	}
	if len(keyDeletes) != 1 || len(keyInserts) != 1 {
		t.Fatalf("security_alert_reconciliation_keys calls = delete:%d insert:%d, want 1/1", len(keyDeletes), len(keyInserts))
	}
	rows := testutil.DecodeBatchedVersionedFactCalls(t, factExecs)
	if got, want := len(rows), 3; got != want {
		t.Fatalf("decoded rows = %d, want %d", got, want)
	}

	wantOwnershipPayload, err := json.Marshal(packageOwnershipPayload(write, write.OwnershipDecisions[0]))
	if err != nil {
		t.Fatalf("marshal expected ownership payload: %v", err)
	}
	wantConsumptionPayload, err := json.Marshal(packageConsumptionPayload(write, write.ConsumptionDecisions[0]))
	if err != nil {
		t.Fatalf("marshal expected consumption payload: %v", err)
	}
	wantPublicationPayload, err := json.Marshal(packagePublicationPayload(write, write.PublicationDecisions[0]))
	if err != nil {
		t.Fatalf("marshal expected publication payload: %v", err)
	}

	ownershipRow, consumptionRow, publicationRow := rows[0], rows[1], rows[2]

	if got, want := ownershipRow.FactID, packageOwnershipFactID(write, write.OwnershipDecisions[0]); got != want {
		t.Fatalf("ownership row FactID = %q, want %q (byte-identical to per-row loop)", got, want)
	}
	if got, want := ownershipRow.StableFactKey, packageOwnershipStableFactKey(write, write.OwnershipDecisions[0]); got != want {
		t.Fatalf("ownership row StableFactKey = %q, want %q", got, want)
	}
	if got, want := ownershipRow.FactKind, PackageOwnershipFactKind; got != want {
		t.Fatalf("ownership row FactKind = %q, want %q", got, want)
	}
	if got, want := string(ownershipRow.Payload), string(wantOwnershipPayload); got != want {
		t.Fatalf("ownership row Payload = %s, want %s (byte-identical to per-row loop)", got, want)
	}

	if got, want := consumptionRow.FactID, packageConsumptionFactID(write, write.ConsumptionDecisions[0]); got != want {
		t.Fatalf("consumption row FactID = %q, want %q (byte-identical to per-row loop)", got, want)
	}
	if got, want := consumptionRow.StableFactKey, packageConsumptionStableFactKey(write, write.ConsumptionDecisions[0]); got != want {
		t.Fatalf("consumption row StableFactKey = %q, want %q", got, want)
	}
	if got, want := consumptionRow.FactKind, PackageConsumptionFactKind; got != want {
		t.Fatalf("consumption row FactKind = %q, want %q", got, want)
	}
	if got, want := string(consumptionRow.Payload), string(wantConsumptionPayload); got != want {
		t.Fatalf("consumption row Payload = %s, want %s (byte-identical to per-row loop)", got, want)
	}

	if got, want := publicationRow.FactID, packagePublicationFactID(write, write.PublicationDecisions[0]); got != want {
		t.Fatalf("publication row FactID = %q, want %q (byte-identical to per-row loop)", got, want)
	}
	if got, want := publicationRow.StableFactKey, packagePublicationStableFactKey(write, write.PublicationDecisions[0]); got != want {
		t.Fatalf("publication row StableFactKey = %q, want %q", got, want)
	}
	if got, want := publicationRow.FactKind, PackagePublicationFactKind; got != want {
		t.Fatalf("publication row FactKind = %q, want %q", got, want)
	}
	if got, want := string(publicationRow.Payload), string(wantPublicationPayload); got != want {
		t.Fatalf("publication row Payload = %s, want %s (byte-identical to per-row loop)", got, want)
	}

	for i, row := range rows {
		if got, want := row.SchemaVersion, facts.ReducerDerivedSchemaVersionV1; got != want {
			t.Fatalf("row %d SchemaVersion = %q, want %q (governed reducer-derived fact must keep its schema version)", i, got, want)
		}
		if got, want := row.ScopeID, write.ScopeID; got != want {
			t.Fatalf("row %d ScopeID = %q, want %q", i, got, want)
		}
		if got, want := row.GenerationID, write.GenerationID; got != want {
			t.Fatalf("row %d GenerationID = %q, want %q", i, got, want)
		}
	}
}

// TestWriteCorrelationsBoundedExecCount guards issue #5317: N
// decisions across the three decision lists combined must be persisted in
// O(N/batchSize) bulk inserts rather than one ExecContext per decision.
func TestWriteCorrelationsBoundedExecCount(t *testing.T) {
	t.Parallel()

	const perListCount = 500
	ownership := make([]PackageSourceDecision, perListCount)
	consumption := make([]PackageConsumptionDecision, perListCount)
	publication := make([]PackagePublicationDecision, perListCount)
	for i := 0; i < perListCount; i++ {
		ownership[i] = PackageSourceDecision{
			PackageID: fmt.Sprintf("pkg:npm://registry.example/svc-%d", i),
			SourceURL: fmt.Sprintf("https://github.com/acme/svc-%d", i),
			Outcome:   PackageSourceExact,
		}
		consumption[i] = PackageConsumptionDecision{
			PackageID:    fmt.Sprintf("pkg:npm://registry.example/svc-%d", i),
			RepositoryID: fmt.Sprintf("repo-%d", i),
			RelativePath: "package.json",
			Outcome:      PackageConsumptionManifestDeclared,
		}
		publication[i] = PackagePublicationDecision{
			PackageID:    fmt.Sprintf("pkg:npm://registry.example/svc-%d", i),
			VersionID:    fmt.Sprintf("pkg:npm://registry.example/svc-%d@1.0.0", i),
			SourceURL:    fmt.Sprintf("https://github.com/acme/svc-%d", i),
			RepositoryID: fmt.Sprintf("repo-%d", i),
			Outcome:      PackageSourceExact,
		}
	}

	db := &testutil.FakeExecer{}
	writer := PostgresPackageWriter{DB: db}

	result, err := writer.WriteCorrelations(context.Background(), PackageWrite{
		IntentID:             "intent-package-batch",
		ScopeID:              "scope-package-batch",
		GenerationID:         "generation-batch",
		SourceSystem:         "package_registry",
		OwnershipDecisions:   ownership,
		ConsumptionDecisions: consumption,
		PublicationDecisions: publication,
	})
	if err != nil {
		t.Fatalf("WriteCorrelations() error = %v", err)
	}
	const totalDecisions = perListCount * 3
	if got, want := result.FactsWritten, totalDecisions; got != want {
		t.Fatalf("FactsWritten = %d, want %d", got, want)
	}

	factExecs, keyDeletes, keyInserts := splitPackageWriterExecs(t, db.Execs)
	wantFactExecs := testutil.ExpectedBatchedExecCount(totalDecisions)
	if got := len(factExecs); got != wantFactExecs {
		t.Fatalf("fact_records ExecContext calls = %d for %d decisions, want %d (bounded batched inserts)", got, totalDecisions, wantFactExecs)
	}
	wantKeyDeletes := testutil.ExpectedBatchedExecCount(perListCount)
	wantKeyInserts := testutil.ExpectedBatchedExecCount(perListCount * 2)
	if len(keyDeletes) != wantKeyDeletes || len(keyInserts) != wantKeyInserts {
		t.Fatalf("security_alert_reconciliation_keys calls = delete:%d insert:%d, want %d/%d",
			len(keyDeletes), len(keyInserts), wantKeyDeletes, wantKeyInserts)
	}
	if rows := testutil.DecodeBatchedVersionedFactCalls(t, factExecs); len(rows) != totalDecisions {
		t.Fatalf("decoded rows = %d, want %d", len(rows), totalDecisions)
	}
}
