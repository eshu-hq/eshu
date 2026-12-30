// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"

	"github.com/eshu-hq/eshu/go/internal/reducer/facts/write/testutil"
	sctestutil "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	scwriter "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

func retractTestWrite() scwriter.SupplyChainImpactWrite {
	return scwriter.SupplyChainImpactWrite{
		FencingToken: 7,
		IntentID:     "intent-6831",
		ScopeID:      "vuln-intel://osv/debian",
		GenerationID: "generation-6831",
		SourceSystem: "vulnerability_intelligence",
		Findings: []finding.SupplyChainImpactFinding{
			{CVEID: "CVE-2026-1", PackageID: sctestutil.PackageID, Status: finding.SupplyChainImpactAffectedExact, RepositoryID: sctestutil.RepositoryID},
			{CVEID: "CVE-2026-2", PackageID: sctestutil.PackageID, Status: finding.SupplyChainImpactAffectedExact, RepositoryID: sctestutil.RepositoryID},
		},
	}
}

func TestWriteSupplyChainImpactDerivedRequiresProtectedPublication(t *testing.T) {
	inserts := &testutil.FakeExecer{}
	beginner := newFakeImpactBeginner(inserts)
	write := retractTestWrite()
	write.Findings = write.Findings[:1]
	write.Findings[0].ScanTargetID = "image://derived/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	write.Findings[0].ScanGenerationID = "scan-generation"

	_, err := (scwriter.PostgresSupplyChainImpactWriter{DB: beginner}).WriteSupplyChainImpactFindings(context.Background(), write)
	if err == nil {
		t.Fatal("derived finding published without protected target association")
	}
	if len(inserts.Execs) != 0 || beginner.state.commits != 0 {
		t.Fatal("derived finding wrote public facts before protected publication was available")
	}
}

// TestWriteSupplyChainImpactFindingsLocksUpsertsThenRetracts pins the #6831
// and #7142 statement order inside the one transaction: conflict-domain lock
// first, then the fencing admission, then the read of the rows about to be
// overwritten (#9695), then the batched upsert, then the retraction keyed to
// exactly the fact ids just written, then the per-scope pass-state fence
// (#10422, last so it decides on the freshest snapshot), then one commit.
func TestWriteSupplyChainImpactFindingsLocksUpsertsThenRetracts(t *testing.T) {
	t.Parallel()

	inserts := &testutil.FakeExecer{}
	beginner := newFakeImpactBeginner(inserts)
	writer := scwriter.PostgresSupplyChainImpactWriter{DB: beginner}
	write := retractTestWrite()

	result, err := writer.WriteSupplyChainImpactFindings(context.Background(), write)
	if err != nil {
		t.Fatalf("WriteSupplyChainImpactFindings() error = %v", err)
	}
	all := beginner.state.all
	if got, want := len(all), 6; got != want {
		t.Fatalf("statements = %d, want %d (lock, admit, stored read, upsert, retract, pass state)", got, want)
	}
	if all[0].Query != scwriter.LockSupplyChainImpactConflictDomainQuery {
		t.Fatalf("statement 0 = %q, want the conflict-domain lock", all[0].Query)
	}
	if got, want := all[0].Args[0], scwriter.SupplyChainImpactConflictDomainKeyExported(write.ScopeID, write.GenerationID); got != want {
		t.Fatalf("lock key = %q, want %q", got, want)
	}
	if all[1].Query != scwriter.SupplyChainImpactAdmissionQuery {
		t.Fatalf("statement 1 = %q, want the fencing admission", all[1].Query)
	}
	if all[2].Query != scwriter.ListStoredSupplyChainImpactFindingsQuery {
		t.Fatalf("statement 2 = %q, want the stored-row read", all[2].Query)
	}
	if all[3].Query != fakeSupportsUpsertQuery {
		t.Fatalf("statement 3 = %q, want the supports upsert", all[3].Query)
	}
	retract := all[4]
	if retract.Query != scwriter.RetractSupersededSupplyChainImpactFindingsQuery {
		t.Fatalf("statement 4 = %q, want the retraction", retract.Query)
	}
	// The pass-state fence runs last (#10422): it must decide on the
	// freshest READ COMMITTED snapshot, after the bulk writes, so a newer
	// generation that commits mid-pass is seen and the stale write
	// skipped instead of committing over the newer clear.
	if all[5].Query != scwriter.SupplyChainImpactScopePassStateQuery {
		t.Fatalf("statement 5 = %q, want the per-scope pass-state fence last", all[5].Query)
	}
	wantArgs := []any{write.ScopeID, write.GenerationID}
	for i, want := range wantArgs {
		if retract.Args[i] != want {
			t.Fatalf("retract arg %d = %v, want %v", i, retract.Args[i], want)
		}
	}
	keep, ok := retract.Args[2].([]string)
	if !ok {
		t.Fatalf("retract keep arg = %T, want []string", retract.Args[2])
	}
	wantKeep := []string{
		scwriter.SupplyChainImpactFactID(write, write.Findings[0]),
		scwriter.SupplyChainImpactFactID(write, write.Findings[1]),
	}
	if !slices.Equal(keep, wantKeep) {
		t.Fatalf("retract keep set = %q, want the written fact ids %q", keep, wantKeep)
	}
	if beginner.state.commits != 1 || beginner.state.rollbacks != 0 {
		t.Fatalf("commits=%d rollbacks=%d, want 1/0", beginner.state.commits, beginner.state.rollbacks)
	}
	if result.FactsRetracted != 1 {
		t.Fatalf("FactsRetracted = %d, want the retraction's tombstoned CTE count (1)", result.FactsRetracted)
	}
}

// TestWriteSupplyChainImpactFindingsEmptyPassRetractsAll proves a pass that
// derives no findings still retracts: an empty keep set tombstones every
// prior finding of the (scope, generation).
func TestWriteSupplyChainImpactFindingsEmptyPassRetractsAll(t *testing.T) {
	t.Parallel()

	beginner := newFakeImpactBeginner(&testutil.FakeExecer{})
	write := retractTestWrite()
	write.Findings = nil
	if _, err := (scwriter.PostgresSupplyChainImpactWriter{DB: beginner}).WriteSupplyChainImpactFindings(context.Background(), write); err != nil {
		t.Fatalf("WriteSupplyChainImpactFindings() error = %v", err)
	}
	control := beginner.state.control.Execs
	if len(control) != 4 || control[2].Query != scwriter.RetractSupersededSupplyChainImpactFindingsQuery ||
		control[3].Query != scwriter.SupplyChainImpactScopePassStateQuery {
		t.Fatalf("control statements = %#v, want lock, admission, retraction, pass-state fence last", control)
	}
	if keep := control[2].Args[2].([]string); len(keep) != 0 {
		t.Fatalf("keep set = %q, want empty", keep)
	}
}

// TestWriteSupplyChainImpactFindingsPartialEvidenceSkipsRetraction proves a
// truncated pass upserts but never retracts.
func TestWriteSupplyChainImpactFindingsPartialEvidenceSkipsRetraction(t *testing.T) {
	t.Parallel()

	beginner := newFakeImpactBeginner(&testutil.FakeExecer{})
	write := retractTestWrite()
	write.PartialEvidence = true
	result, err := (scwriter.PostgresSupplyChainImpactWriter{DB: beginner}).WriteSupplyChainImpactFindings(context.Background(), write)
	if err != nil {
		t.Fatalf("WriteSupplyChainImpactFindings() error = %v", err)
	}
	for _, call := range beginner.state.all {
		if call.Query == scwriter.RetractSupersededSupplyChainImpactFindingsQuery {
			t.Fatal("partial-evidence pass issued the retraction")
		}
	}
	if result.FactsRetracted != 0 || beginner.state.commits != 1 {
		t.Fatalf("FactsRetracted=%d commits=%d, want 0/1", result.FactsRetracted, beginner.state.commits)
	}
}

// TestWriteSupplyChainImpactFindingsRollsBackOnFailure proves a failure at
// any statement rolls the whole pass back instead of committing a half-
// applied upsert or retraction.
func TestWriteSupplyChainImpactFindingsRollsBackOnFailure(t *testing.T) {
	t.Parallel()

	for _, failOn := range []string{
		scwriter.LockSupplyChainImpactConflictDomainQuery,
		scwriter.SupplyChainImpactAdmissionQuery,
		scwriter.SupplyChainImpactScopePassStateQuery,
		fakeSupportsUpsertQuery,
		scwriter.RetractSupersededSupplyChainImpactFindingsQuery,
	} {
		beginner := newFakeImpactBeginner(&testutil.FakeExecer{})
		beginner.state.failOn = failOn
		_, err := (scwriter.PostgresSupplyChainImpactWriter{DB: beginner}).WriteSupplyChainImpactFindings(context.Background(), retractTestWrite())
		if !errors.Is(err, errFakeImpactStatement) {
			t.Fatalf("failOn %.40q: err = %v, want the injected failure", failOn, err)
		}
		if beginner.state.commits != 0 || beginner.state.rollbacks != 1 {
			t.Fatalf("failOn %.40q: commits=%d rollbacks=%d, want 0/1", failOn, beginner.state.commits, beginner.state.rollbacks)
		}
	}
}
