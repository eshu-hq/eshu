// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factimpact

import (
	"fmt"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func init() {
	mustValidateKindsDomainFamilies(Kinds())
}

func mustValidateKindsDomainFamilies(kinds []KindInfo) {
	for _, info := range kinds {
		if _, err := facts.DomainFamilyForFactKind(info.Kind); err != nil {
			panic(fmt.Errorf("factimpact: unmapped kind %q: %w", info.Kind, err))
		}
	}
}

// domainFamilyPredicate derives the fact_records LIST-partition pruning
// predicate for kinds from facts.DomainFamilyForFactKind (#13035). Single-family
// kind sets render an equality literal (`<col> = '<fam>'`); multi-family sets
// render a deterministically sorted IN list so PostgreSQL prunes partitions at
// plan time in both plan_cache_mode = auto and force_generic_plan.
func domainFamilyPredicate(column string, kinds []string) (string, error) {
	if len(kinds) == 0 {
		return "", fmt.Errorf("factimpact: cannot derive domain_family predicate for empty kind list")
	}
	seen := make(map[string]struct{}, len(kinds))
	families := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			return "", fmt.Errorf("factimpact: derive domain_family for kind %q: %w", kind, err)
		}
		if _, ok := seen[family]; ok {
			continue
		}
		seen[family] = struct{}{}
		families = append(families, family)
	}
	slices.Sort(families)
	if len(families) == 1 {
		return column + " = '" + families[0] + "'", nil
	}
	quoted := make([]string, 0, len(families))
	for _, family := range families {
		quoted = append(quoted, "'"+family+"'")
	}
	return column + " IN (" + strings.Join(quoted, ", ") + ")", nil
}

func mustDomainFamilyPredicate(column string, kinds []string) string {
	pred, err := domainFamilyPredicate(column, kinds)
	if err != nil {
		panic(err)
	}
	return pred
}
