// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/write/testutil"
	sctestutil "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	scwriter "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

// TestPostgresSupplyChainImpactWriterPersistsBatchedFacts proves
// WriteSupplyChainImpactFindings upserts findings through the shared
// factwrite.BatchInsertVersionedFacts bulk-insert path (issue #5317) rather than
// one ExecContext per finding, and that the decoded rows carry byte-identical
// content — including the governed schema_version — to what the retired
// per-row canonicalVersionedReducerFactInsertQuery loop produced: the
// row-building helpers (supplyChainImpactFactID/StableFactKey/
// TypedPayload) are unchanged, only the ExecContext call site moved.
func TestPostgresSupplyChainImpactWriterPersistsBatchedFacts(t *testing.T) {
	t.Parallel()

	db := &testutil.FakeExecer{}
	writer := scwriter.PostgresSupplyChainImpactWriter{DB: newFakeImpactBeginner(db)}

	write := scwriter.SupplyChainImpactWrite{
		FencingToken: 1,
		IntentID:     "intent-impact-batch",
		ScopeID:      "vuln-intel://osv/npm/example",
		GenerationID: "generation-impact-batch",
		SourceSystem: "vulnerability_intelligence",
		Cause:        "vulnerability evidence observed",
		Findings: []scfinding.SupplyChainImpactFinding{
			{
				CVEID:           "CVE-2026-1001",
				PackageID:       sctestutil.PackageID,
				PURL:            sctestutil.ImpactPURL,
				ObservedVersion: "1.2.3",
				Status:          scfinding.SupplyChainImpactAffectedExact,
				RepositoryID:    sctestutil.RepositoryID,
				CanonicalWrites: 1,
			},
			{
				CVEID:           "CVE-2026-1002",
				PackageID:       sctestutil.PackageID,
				PURL:            sctestutil.ImpactPURL,
				ObservedVersion: "1.2.4",
				Status:          scfinding.SupplyChainImpactAffectedExact,
				RepositoryID:    sctestutil.RepositoryID,
				CanonicalWrites: 1,
			},
		},
	}

	result, err := writer.WriteSupplyChainImpactFindings(context.Background(), write)
	if err != nil {
		t.Fatalf("WriteSupplyChainImpactFindings() error = %v, want nil", err)
	}
	if got, want := result.FactsWritten, 2; got != want {
		t.Fatalf("FactsWritten = %d, want %d", got, want)
	}
	if got, want := result.CanonicalWrites, 2; got != want {
		t.Fatalf("CanonicalWrites = %d, want %d", got, want)
	}

	// One ExecContext call for two findings: proves the batched path replaced
	// the retired per-finding loop.
	if got, want := len(db.Execs), 1; got != want {
		t.Fatalf("ExecContext calls = %d, want %d (batched insert)", got, want)
	}
	rows := testutil.DecodeBatchedVersionedFactCalls(t, db.Execs)
	if got, want := len(rows), 2; got != want {
		t.Fatalf("decoded rows = %d, want %d", got, want)
	}

	for i, finding := range write.Findings {
		row := rows[i]
		if got, want := row.FactID, scwriter.SupplyChainImpactFactID(write, finding); got != want {
			t.Fatalf("row %d FactID = %q, want %q (byte-identical to per-row loop)", i, got, want)
		}
		if got, want := row.StableFactKey, scwriter.SupplyChainImpactStableFactKey(write, finding); got != want {
			t.Fatalf("row %d StableFactKey = %q, want %q", i, got, want)
		}
		if got, want := row.FactKind, scwriter.SupplyChainImpactFactKind; got != want {
			t.Fatalf("row %d FactKind = %q, want %q", i, got, want)
		}
		if got, want := row.SchemaVersion, facts.ReducerDerivedSchemaVersionV1; got != want {
			t.Fatalf("row %d SchemaVersion = %q, want %q (governed reducer-derived fact must keep its schema version)", i, got, want)
		}
		wantMap := scwriter.SupplyChainImpactPayload(write, finding)
		wantProvenance, _ := wantMap["provenance"].(map[string]any)
		if wantProvenance == nil {
			wantProvenance = map[string]any{}
			wantMap["provenance"] = wantProvenance
		}
		wantProvenance["content_digest"] = scwriter.SupplyChainImpactContentDigest(write, finding)
		// The D7 identity digest rides beside it (#10972, fanout_identity_gate.go).
		wantProvenance["identity_digest"] = scwriter.IdentityDigestOf(scwriter.SupplyChainImpactTypedPayload(write, finding))
		wantPayload, err := json.Marshal(wantMap)
		if err != nil {
			t.Fatalf("marshal expected payload: %v", err)
		}
		if got, want := string(row.Payload), string(wantPayload); got != want {
			t.Fatalf("row %d Payload = %s, want %s (byte-identical to per-row loop)", i, got, want)
		}
	}
}

// TestWriteSupplyChainImpactFindingsBoundedExecCount guards issue #5317: N
// findings must be persisted in O(N/batchSize) bulk inserts rather than one
// ExecContext per finding.
func TestWriteSupplyChainImpactFindingsBoundedExecCount(t *testing.T) {
	t.Parallel()

	const findingCount = 1500
	findings := make([]scfinding.SupplyChainImpactFinding, findingCount)
	for i := range findings {
		findings[i] = scfinding.SupplyChainImpactFinding{
			CVEID:           fmt.Sprintf("CVE-2026-%d", i),
			PackageID:       sctestutil.PackageID,
			PURL:            sctestutil.ImpactPURL,
			ObservedVersion: "1.2.3",
			Status:          scfinding.SupplyChainImpactAffectedExact,
			RepositoryID:    sctestutil.RepositoryID,
			CanonicalWrites: 1,
		}
	}

	db := &testutil.FakeExecer{}
	writer := scwriter.PostgresSupplyChainImpactWriter{DB: newFakeImpactBeginner(db)}

	result, err := writer.WriteSupplyChainImpactFindings(context.Background(), scwriter.SupplyChainImpactWrite{
		FencingToken: 1,
		IntentID:     "intent-impact-batch",
		ScopeID:      "vuln-intel://osv/npm/example",
		GenerationID: "generation-batch",
		SourceSystem: "vulnerability_intelligence",
		Findings:     findings,
	})
	if err != nil {
		t.Fatalf("WriteSupplyChainImpactFindings() error = %v", err)
	}
	if got, want := result.FactsWritten, findingCount; got != want {
		t.Fatalf("FactsWritten = %d, want %d", got, want)
	}

	wantExecs := testutil.ExpectedBatchedExecCount(findingCount)
	if got := len(db.Execs); got != wantExecs {
		t.Fatalf("ExecContext calls = %d for %d findings, want %d (bounded batched inserts)", got, findingCount, wantExecs)
	}
	if rows := testutil.DecodeBatchedVersionedFactCalls(t, db.Execs); len(rows) != findingCount {
		t.Fatalf("decoded rows = %d, want %d", len(rows), findingCount)
	}
}
