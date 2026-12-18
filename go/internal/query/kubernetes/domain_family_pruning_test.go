// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

var k8sFactRecordsScanRE = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+fact_records(?:\s+(?:AS\s+)?([a-z_][a-z0-9_]*))?\b`)

// TestCorrelationsDomainFamilyPruningMatchesFactKind is the #12920/#11944
// fail-closed 1:1 scan-to-predicate drift guard for kubernetes/correlations.go.
// Both queries bind $1 exclusively to kubernetesCorrelationFactKind.
func TestCorrelationsDomainFamilyPruningMatchesFactKind(t *testing.T) {
	t.Parallel()

	family, err := facts.DomainFamilyForFactKind(kubernetesCorrelationFactKind)
	if err != nil {
		t.Fatalf("DomainFamilyForFactKind(%q): %v", kubernetesCorrelationFactKind, err)
	}
	if family != string(facts.DomainFamilyReducerDerived) {
		t.Fatalf("kubernetesCorrelationFactKind %q maps to %q, want reducer_derived", kubernetesCorrelationFactKind, family)
	}
	predicate := "fact.domain_family = '" + family + "'"

	for name, query := range map[string]string{
		"listKubernetesCorrelationsQuery":       listKubernetesCorrelationsQuery,
		"listKubernetesCorrelationsScopedQuery": listKubernetesCorrelationsScopedQuery,
	} {
		matches := k8sFactRecordsScanRE.FindAllStringSubmatchIndex(query, -1)
		if len(matches) != 1 {
			t.Fatalf("%s: fact_records scan count = %d, want 1", name, len(matches))
		}
		window := query[matches[0][0]:]
		if got := strings.Count(window, predicate); got != 1 {
			t.Errorf("%s: predicate %q count in bounded window = %d, want 1", name, predicate, got)
		}
	}
}
