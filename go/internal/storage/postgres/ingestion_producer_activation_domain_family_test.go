// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func expectedProducerDomainFamilyPredicate(t *testing.T, alias string, kinds []string) string {
	t.Helper()
	if len(kinds) == 0 {
		t.Fatalf("empty fact_kind list for alias %q", alias)
	}
	seen := make(map[string]struct{}, len(kinds))
	families := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q) for alias %q: %v", kind, alias, err)
		}
		if _, dup := seen[family]; dup {
			continue
		}
		seen[family] = struct{}{}
		families = append(families, family)
	}
	slices.Sort(families)
	if len(families) == 1 {
		return fmt.Sprintf("(%s.domain_family = '%s' OR %s.domain_family IS NULL)", alias, families[0], alias)
	}
	return fmt.Sprintf("(%s.domain_family IN (%s) OR %s.domain_family IS NULL)", alias, producerQuoteKindListSQL(families), alias)
}

// TestProducerActivationDomainFamilyPruningShape pins Surface 2 (#13121, Refs
// #11231): every production fact_records scan in
// ingestion_producer_activation_config.go and
// ingestion_producer_activation_sql.go must carry a NULL-admitting
// domain_family partition-pruning predicate matching the exact sorted family
// set derived from facts.DomainFamilyForFactKind.
func TestProducerActivationDomainFamilyPruningShape(t *testing.T) {
	t.Parallel()

	keyedKinds := producerEvidenceFactKindsFromFilter("fact_kind IN " + producerKeyedFactKinds)
	identityKinds := producerEvidenceFactKindsFromFilter(identityFactFilterSQL)
	coreKinds := producerEvidenceFactKindsFromFilter(producerEvidenceCoreSQL)

	type aliasExpectation struct {
		alias string
		kinds []string
	}
	cases := []struct {
		name    string
		query   string
		aliases []aliasExpectation
	}{
		{
			name:  "producerOwedConfigKindsQuery",
			query: producerOwedConfigKindsQuery,
			aliases: []aliasExpectation{
				{alias: "config_fact", kinds: []string{"file"}},
			},
		},
		{
			name:  "producerConfigLinkageConjunct",
			query: producerConfigLinkageConjunct,
			aliases: []aliasExpectation{
				{alias: "aws_fact", kinds: []string{"aws_resource"}},
				{alias: "state_fact", kinds: []string{"terraform_state_resource"}},
			},
		},
		{
			name:  "listProducerDependentDriftItemsByConfigQuery",
			query: listProducerDependentDriftItemsByConfigQuery,
			aliases: []aliasExpectation{
				{alias: "aws_fact", kinds: []string{"aws_resource"}},
				{alias: "state_fact", kinds: []string{"terraform_state_resource"}},
			},
		},
		{
			name:  "producerOwedOCIKeysQuery",
			query: producerOwedOCIKeysQuery,
			aliases: []aliasExpectation{
				{alias: "owed_fact", kinds: keyedKinds},
				{alias: "tomb", kinds: keyedKinds},
				{alias: "prev", kinds: keyedKinds},
			},
		},
		{
			name:  "producerOCILinkageConjunct",
			query: producerOCILinkageConjunct,
			aliases: []aliasExpectation{
				{alias: "consumer_fact", kinds: keyedKinds},
			},
		},
		{
			name:  "listProducerDependentOCIItemsQuery",
			query: listProducerDependentOCIItemsQuery,
			aliases: []aliasExpectation{
				{alias: "consumer_fact", kinds: keyedKinds},
			},
		},
		{
			name:  "producerOwedDriftARNsQuery",
			query: producerOwedDriftARNsQuery,
			aliases: []aliasExpectation{
				{alias: "state_fact", kinds: []string{"terraform_state_resource"}},
			},
		},
		{
			name:  "producerDriftLinkageConjunct",
			query: producerDriftLinkageConjunct,
			aliases: []aliasExpectation{
				{alias: "aws_fact", kinds: []string{"aws_resource"}},
			},
		},
		{
			name:  "listProducerDependentDriftItemsQuery",
			query: listProducerDependentDriftItemsQuery,
			aliases: []aliasExpectation{
				{alias: "aws_fact", kinds: []string{"aws_resource"}},
			},
		},
		{
			name:  "producerTombstoneEvidenceArmSQL",
			query: producerTombstoneEvidenceArmSQL,
			aliases: []aliasExpectation{
				{alias: "prev", kinds: identityKinds},
			},
		},
		{
			name:  "producerEvidenceExistsQuery",
			query: producerEvidenceExistsQuery,
			aliases: []aliasExpectation{
				{alias: "fact", kinds: coreKinds},
				{alias: "prev", kinds: identityKinds},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, expect := range tc.aliases {
				wantPred := expectedProducerDomainFamilyPredicate(t, expect.alias, expect.kinds)
				if !strings.Contains(tc.query, wantPred) {
					t.Errorf("%s missing domain_family pruning predicate for alias %q:\nwant: %s\nquery:\n%s",
						tc.name, expect.alias, wantPred, tc.query)
				}
			}
		})
	}

	// Unprefiltered differential probe must keep no outer fact.domain_family
	// prefilter so TestProducerEvidenceKindPrefilterDifferential still proves
	// both fact_kind and domain_family prefilters are outcome-preserving.
	if strings.Contains(producerEvidenceExistsUnprefilteredQuery, "fact.domain_family") {
		t.Errorf("producerEvidenceExistsUnprefilteredQuery must not add an outer fact.domain_family prefilter:\n%s",
			producerEvidenceExistsUnprefilteredQuery)
	}
}

// TestProducerOwedOCIKeysHoistShape pins the #13153 hoisted tombstone CTEs.
func TestProducerOwedOCIKeysHoistShape(t *testing.T) {
	t.Parallel()
	for _, want := range []string{
		"WITH tomb_keys AS MATERIALIZED",
		`tomb.fact_kind NOT LIKE 'reducer\_%'`,
		"older_generations AS MATERIALIZED",
		"EXISTS (SELECT 1 FROM tomb_keys)",
		"JOIN LATERAL",
		"OFFSET 0",
	} {
		if !strings.Contains(producerOwedOCIKeysQuery, want) {
			t.Errorf("producerOwedOCIKeysQuery missing %q:\n%s", want, producerOwedOCIKeysQuery)
		}
	}
	keyedKinds := producerEvidenceFactKindsFromFilter("fact_kind IN " + producerKeyedFactKinds)
	for _, alias := range []string{"owed_fact", "tomb", "prev"} {
		wantPred := expectedProducerDomainFamilyPredicate(t, alias, keyedKinds)
		if !strings.Contains(producerOwedOCIKeysQuery, wantPred) {
			t.Errorf("producerOwedOCIKeysQuery missing domain_family predicate for %q: %s", alias, wantPred)
		}
	}
	for _, kind := range producerKeyedFactKindList {
		if strings.HasPrefix(kind, "reducer_") {
			t.Errorf("keyed kind %q would be excluded by tombstone NOT LIKE filter", kind)
		}
	}
}

var producerFactRecordsAliasPattern = regexp.MustCompile(`\b(?:FROM|JOIN)\s+fact_records\s+AS\s+([a-zA-Z_][a-zA-Z0-9_]*)`)

// TestProducerActivationEveryFactRecordsScanAccountedFor fails closed if a
// future edit adds a new FROM/JOIN fact_records scan in either
// ingestion_producer_activation_config.go or
// ingestion_producer_activation_sql.go without enrolling it in the
// domain_family pruning contract above.
func TestProducerActivationEveryFactRecordsScanAccountedFor(t *testing.T) {
	t.Parallel()

	wantAliasesByFile := map[string][]string{
		"ingestion_producer_activation_config.go": {
			"config_fact",
			"aws_fact",
			"state_fact",
		},
		"ingestion_producer_activation_sql.go": {
			"tomb",
			"owed_fact",
			"prev",
			"consumer_fact",
			"state_fact",
			"aws_fact",
			"prev",
			"fact",
			"fact", // producerEvidenceExistsUnprefilteredQuery (differential baseline)
		},
	}

	for file, want := range wantAliasesByFile {
		raw, err := os.ReadFile(filepath.Clean(file))
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		var codeLines []string
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			codeLines = append(codeLines, line)
		}
		matches := producerFactRecordsAliasPattern.FindAllStringSubmatch(strings.Join(codeLines, "\n"), -1)
		got := make([]string, 0, len(matches))
		for _, m := range matches {
			got = append(got, m[1])
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s fact_records scan aliases = %v, want %v (update domain_family pruning and TestProducerActivationDomainFamilyPruningShape)",
				file, got, want)
		}
	}
}
