// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codemodel

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// Wave 45B (#12920/#11944) drift guard: ListActiveCodeFlowFactsSQL reads
// only code_taint_evidence, code_interproc_evidence, and
// code_dataflow_function. All three map to the code family (verified
// below), and the $1 array is always drawn from that same closed set by
// CodeFlowFactKinds, so the literal code predicate can never false-prune.

func TestCodeFlowDomainFamilyPruning(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{
		"code_taint_evidence", "code_interproc_evidence", "code_dataflow_function",
	} {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		if family != string(facts.DomainFamilyCode) {
			t.Fatalf("DomainFamilyForFactKind(%q) = %q, want code", kind, family)
		}
		if !strings.Contains(ListActiveCodeFlowFactsSQL, "'"+kind+"'") {
			t.Fatalf("ListActiveCodeFlowFactsSQL no longer names %q; re-verify the closed kind set", kind)
		}
	}
	scans := strings.Count(ListActiveCodeFlowFactsSQL, "FROM fact_records")
	predicate := "fact.domain_family = 'code'"
	if got := strings.Count(ListActiveCodeFlowFactsSQL, predicate); got != scans {
		t.Errorf("%q count = %d, want %d (one per fact_records scan)", predicate, got, scans)
	}
}
