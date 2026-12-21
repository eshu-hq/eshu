// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

var factRecordsScanAliasPattern = regexp.MustCompile(`(?i)\b(?:FROM|JOIN)\s+fact_records\s+AS\s+([a-z_][a-z0-9_]*)\b`)

// TestCloudInventoryAndAWSDriftDomainFamilyDriftGuard pins #13121 Surface 3
// partition pruning across EVERY fact_records scan in
// cloud_inventory_evidence_sql.go and aws_cloud_runtime_drift_evidence_sql.go.
//
// Each scan must:
//   - derive its target domain_family from facts.DomainFamilyForFactKind for
//     every fact_kind it reads (failing if any kind crosses families),
//   - carry the pre-524 NULL-safe predicate
//     `(<alias>.domain_family = '<family>' OR <alias>.domain_family IS NULL)`
//     for every FROM/JOIN fact_records scan in the statement, and
//   - preserve migration 180's partial-index predicate and LATERAL/MATERIALIZED
//     fences on both ARN probes.
func TestCloudInventoryAndAWSDriftDomainFamilyDriftGuard(t *testing.T) {
	t.Parallel()

	inventoryKinds := make([]string, 0, len(cloudInventorySourceFactMappings))
	for kind := range cloudInventorySourceFactMappings {
		inventoryKinds = append(inventoryKinds, kind)
	}
	sort.Strings(inventoryKinds)

	type scanSpec struct {
		alias  string
		kinds  []string
		family string
	}
	queries := []struct {
		name  string
		file  string
		sql   string
		scans []scanSpec
	}{
		{
			name: "listCloudInventorySourceFactsForGenerationQuery",
			file: "cloud_inventory_evidence_sql.go",
			sql:  listCloudInventorySourceFactsForGenerationQuery,
			scans: []scanSpec{
				{alias: "fact", kinds: inventoryKinds, family: string(facts.DomainFamilyCloudInfra)},
			},
		},
		{
			name: "listActiveTerraformStateMatchesForAWSARNsQuery",
			file: "cloud_inventory_evidence_sql.go",
			sql:  listActiveTerraformStateMatchesForAWSARNsQuery,
			scans: []scanSpec{
				{alias: "fact", kinds: []string{"terraform_state_resource"}, family: string(facts.DomainFamilyCloudInfra)},
				{alias: "s", kinds: []string{"terraform_state_snapshot"}, family: string(facts.DomainFamilyCloudInfra)},
			},
		},
		{
			name: "listAWSCloudRuntimeResourcesForGenerationQuery",
			file: "aws_cloud_runtime_drift_evidence_sql.go",
			sql:  listAWSCloudRuntimeResourcesForGenerationQuery,
			scans: []scanSpec{
				{alias: "fact", kinds: []string{"aws_resource"}, family: string(facts.DomainFamilyCloudInfra)},
			},
		},
		{
			name: "listActiveStateResourcesForAWSARNsQuery",
			file: "aws_cloud_runtime_drift_evidence_sql.go",
			sql:  listActiveStateResourcesForAWSARNsQuery,
			scans: []scanSpec{
				{alias: "fact", kinds: []string{"aws_resource"}, family: string(facts.DomainFamilyCloudInfra)},
				{alias: "fact", kinds: []string{"terraform_state_resource"}, family: string(facts.DomainFamilyCloudInfra)},
			},
		},
	}

	expectedScansByFile := map[string]int{}
	for _, q := range queries {
		expectedScansByFile[q.file] += len(q.scans)
		t.Run(q.name, func(t *testing.T) {
			t.Parallel()

			matches := factRecordsScanAliasPattern.FindAllStringSubmatch(q.sql, -1)
			if len(matches) != len(q.scans) {
				t.Fatalf("%s has %d fact_records scans, drift guard expects %d (update guard when adding/removing scans)",
					q.name, len(matches), len(q.scans))
			}

			wantPredCounts := map[string]int{}
			for i, scan := range q.scans {
				if gotAlias := matches[i][1]; gotAlias != scan.alias {
					t.Errorf("%s scan[%d] alias = %q, want %q", q.name, i, gotAlias, scan.alias)
				}
				for _, kind := range scan.kinds {
					resolved, err := facts.DomainFamilyForFactKind(kind)
					if err != nil {
						t.Fatalf("%s scan[%d]: DomainFamilyForFactKind(%q): %v", q.name, i, kind, err)
					}
					if resolved != scan.family {
						t.Errorf("%s scan[%d]: kind %q resolves to %q, want pinned %q",
							q.name, i, kind, resolved, scan.family)
					}
					if !strings.Contains(q.sql, "'"+kind+"'") {
						t.Errorf("%s scan[%d]: SQL missing expected fact_kind literal %q", q.name, i, kind)
					}
				}
				pred := "(" + scan.alias + ".domain_family = '" + scan.family + "' OR " + scan.alias + ".domain_family IS NULL)"
				wantPredCounts[pred]++
			}

			for pred, wantCount := range wantPredCounts {
				if gotCount := strings.Count(q.sql, pred); gotCount != wantCount {
					t.Errorf("%s has %d occurrences of %q, want %d\nSQL:\n%s", q.name, gotCount, pred, wantCount, q.sql)
				}
			}

			// Every domain_family mention in the SQL must belong to a NULL-safe
			// predicate so pre-524 NULL rows remain visible.
			totalMentions := strings.Count(q.sql, ".domain_family")
			if wantMentions := 2 * len(q.scans); totalMentions != wantMentions {
				t.Errorf("%s has %d .domain_family references, want %d (2 per NULL-safe OR predicate)",
					q.name, totalMentions, wantMentions)
			}
		})
	}

	// File-level census: catch any new fact_records scan added to either SQL
	// file that is not listed in the table above.
	for file, wantScans := range expectedScansByFile {
		t.Run("census/"+file, func(t *testing.T) {
			t.Parallel()
			raw, err := os.ReadFile(file)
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
			gotScans := len(factRecordsScanAliasPattern.FindAllString(strings.Join(codeLines, "\n"), -1))
			if gotScans != wantScans {
				t.Fatalf("%s contains %d fact_records scans, drift guard covers %d", file, gotScans, wantScans)
			}
		})
	}
}

// TestCloudInventoryARNProbePreservesMigration180IndexShape locks migration
// 180's partial ARN index predicate and the #7666 LATERAL + MATERIALIZED
// fences on listActiveTerraformStateMatchesForAWSARNsQuery alongside the
// cloud_infra domain_family pruning predicate.
func TestCloudInventoryARNProbePreservesMigration180IndexShape(t *testing.T) {
	t.Parallel()

	compact := strings.Join(strings.Fields(listActiveTerraformStateMatchesForAWSARNsQuery), " ")
	for _, want := range []string{
		"state_arn_matches AS MATERIALIZED (",
		"CROSS JOIN LATERAL (",
		"WHERE fact.fact_kind = 'terraform_state_resource'" +
			" AND btrim(COALESCE(fact.payload->'attributes'->>'arn', '')) <> ''" +
			" AND fact.payload->'attributes'->>'arn' = aws_arn.arn" +
			" AND (fact.domain_family = 'cloud_infra' OR fact.domain_family IS NULL)" +
			" OFFSET 0 ) AS state",
		"AND s.fact_kind = 'terraform_state_snapshot'" +
			" AND s.is_tombstone = FALSE" +
			" AND (s.domain_family = 'cloud_infra' OR s.domain_family IS NULL)",
	} {
		if !strings.Contains(compact, want) {
			t.Errorf("listActiveTerraformStateMatchesForAWSARNsQuery missing %q:\n%s",
				want, listActiveTerraformStateMatchesForAWSARNsQuery)
		}
	}
}
