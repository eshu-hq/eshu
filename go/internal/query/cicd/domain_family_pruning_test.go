// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicd

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

var cicdFactRecordsScanRE = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+fact_records(?:\s+(?:AS\s+)?([a-z_][a-z0-9_]*))?\b`)

// TestRunCorrelationsDomainFamilyPruningMatchesFactKind is the #12920/#11944
// fail-closed 1:1 scan-to-predicate drift guard for run_correlations.go and
// run_correlation_aggregates.go.
func TestRunCorrelationsDomainFamilyPruningMatchesFactKind(t *testing.T) {
	t.Parallel()

	family, err := facts.DomainFamilyForFactKind(cicdRunCorrelationFactKind)
	if err != nil {
		t.Fatalf("DomainFamilyForFactKind(%q): %v", cicdRunCorrelationFactKind, err)
	}
	if family != string(facts.DomainFamilyReducerDerived) {
		t.Fatalf("cicdRunCorrelationFactKind %q maps to %q, want reducer_derived", cicdRunCorrelationFactKind, family)
	}
	predicate := "fact.domain_family = '" + family + "'"

	for name, query := range map[string]string{
		"listRunCorrelationsQuery":                      listRunCorrelationsQuery,
		"cicdRunCorrelationAggregateTotalQuery":         cicdRunCorrelationAggregateTotalQuery,
		"cicdRunCorrelationAggregateGroupQueryTemplate": cicdRunCorrelationAggregateGroupQueryTemplate,
		"cicdRunCorrelationInventoryQueryTemplate":      cicdRunCorrelationInventoryQueryTemplate,
	} {
		matches := cicdFactRecordsScanRE.FindAllStringSubmatchIndex(query, -1)
		if len(matches) != 1 {
			t.Fatalf("%s: fact_records scan count = %d, want 1", name, len(matches))
		}
		window := query[matches[0][0]:]
		if got := strings.Count(window, predicate); got != 1 {
			t.Errorf("%s: predicate %q count in bounded window = %d, want 1", name, predicate, got)
		}
	}
}
