// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer_test

import (
	"context"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"

	"github.com/eshu-hq/eshu/go/internal/reducer/facts/write/testutil"
	sctestutil "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	scwriter "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

// TestSBOMMultiSubjectWriterKeepsFullSetAndRefreshesWinner proves one writer
// call carries both image identities, replay keeps their IDs stable, and a
// later one-subject pass retracts only the absent subject.
func TestSBOMMultiSubjectWriterKeepsFullSetAndRefreshesWinner(t *testing.T) {
	t.Parallel()
	facts := sctestutil.SBOMVersionGuardEnvelopes("4.17.12", "pkg:npm/lodash@4.17.12")
	const digestFixed = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	facts = append(facts,
		sctestutil.SBOMComponentImpactFactWithPackageIDVersion("fixed-writer", "doc-fixed-writer", "pkg:npm/lodash@4.17.21", sctestutil.CrossScopeAffectedPackageID, "4.17.21"),
		sctestutil.SBOMAttachmentImpactFact("attachment-fixed-writer", "doc-fixed-writer", digestFixed),
		sctestutil.ContainerImageIdentityImpactFact("image-fixed-writer", digestFixed, sctestutil.RepositoryID),
	)
	findings := evaluate.BuildSupplyChainImpactFindings(facts)
	if len(findings) != 2 {
		t.Fatalf("findings=%#v", findings)
	}
	beginner := newFakeImpactBeginner(&testutil.FakeExecer{})
	writer := scwriter.PostgresSupplyChainImpactWriter{DB: beginner}
	write := retractTestWrite()
	write.Findings = findings
	ids := []string{scwriter.SupplyChainImpactFactID(write, findings[0]), scwriter.SupplyChainImpactFactID(write, findings[1])}
	for pass := range 2 {
		write.FencingToken = int64(pass + 7)
		if _, err := writer.WriteSupplyChainImpactFindings(context.Background(), write); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		keep := lastSupplyChainImpactKeepSet(t, beginner)
		if !slices.Equal(keep, ids) {
			t.Fatalf("pass %d keep=%q, want %q", pass, keep, ids)
		}
	}
	write.Findings = findings[:1]
	write.FencingToken++
	if _, err := writer.WriteSupplyChainImpactFindings(context.Background(), write); err != nil {
		t.Fatal(err)
	}
	if keep := lastSupplyChainImpactKeepSet(t, beginner); !slices.Equal(keep, ids[:1]) {
		t.Fatalf("winner refresh keep=%q, want %q", keep, ids[:1])
	}
	if beginner.state.commits != 3 {
		t.Fatalf("commits=%d, want one per complete pass", beginner.state.commits)
	}
}

func lastSupplyChainImpactKeepSet(t *testing.T, beginner fakeImpactBeginner) []string {
	t.Helper()
	for i := len(beginner.state.all) - 1; i >= 0; i-- {
		call := beginner.state.all[i]
		if call.Query == scwriter.RetractSupersededSupplyChainImpactFindingsQuery {
			return call.Args[2].([]string)
		}
	}
	t.Fatal("no retraction statement")
	return nil
}
