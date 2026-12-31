// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/drift"
	cloudevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/evidence"
)

const awsDriftStateARNBoundary = "),\nstate_arn_matches AS MATERIALIZED ("

// TestCloudInventoryAndAWSDriftQueriesPruneDomainFamily13121 pins Slice 3 of
// #13121: every fact_records scan in cloud_inventory_evidence_sql.go and
// aws/drift/evidence_sql.go carries a
// (<alias>.domain_family = 'cloud_infra' OR <alias>.domain_family IS NULL)
// predicate inside its scan scope (including inside CROSS JOIN LATERAL ...
// OFFSET 0 and LEFT JOIN LATERAL snapshot probes) while preserving the
// #7666 prefix boundary and migration 180 partial-index probe.
func TestCloudInventoryAndAWSDriftQueriesPruneDomainFamily13121(t *testing.T) {
	t.Parallel()

	cloudPred := func(alias string) string {
		return "(" + alias + ".domain_family = 'cloud_infra' OR " + alias + ".domain_family IS NULL)"
	}

	t.Run("ListCloudInventorySourceFactsForGenerationQuery", func(t *testing.T) {
		t.Parallel()
		if got := strings.Count(cloudevidence.ListCloudInventorySourceFactsForGenerationQuery, "FROM fact_records AS fact"); got != 1 {
			t.Fatalf("fact_records scan count = %d, want 1", got)
		}
		if got := strings.Count(cloudevidence.ListCloudInventorySourceFactsForGenerationQuery, cloudPred("fact")); got != 1 {
			t.Fatalf("cloud_infra predicate count = %d, want 1", got)
		}
	})

	t.Run("ListActiveTerraformStateMatchesForAWSARNsQuery", func(t *testing.T) {
		t.Parallel()
		q := cloudevidence.ListActiveTerraformStateMatchesForAWSARNsQuery
		if got := strings.Count(q, "FROM fact_records AS "); got != 2 {
			t.Fatalf("fact_records scan count = %d, want 2", got)
		}
		if got := strings.Count(q, cloudPred("fact")); got != 1 {
			t.Fatalf("fact cloud_infra predicate count = %d, want 1", got)
		}
		if got := strings.Count(q, cloudPred("s")); got != 1 {
			t.Fatalf("snapshot alias s cloud_infra predicate count = %d, want 1", got)
		}
		compact := strings.Join(strings.Fields(q), " ")
		for _, want := range []string{
			"CROSS JOIN LATERAL ( SELECT fact.fact_id, fact.scope_id, fact.generation_id, fact.is_tombstone, fact.payload FROM fact_records AS fact WHERE fact.fact_kind = 'terraform_state_resource' AND btrim(COALESCE(fact.payload->'attributes'->>'arn', '')) <> '' AND fact.payload->'attributes'->>'arn' = aws_arn.arn AND " + cloudPred("fact") + " OFFSET 0 ) AS state",
			"LEFT JOIN LATERAL ( SELECT btrim(COALESCE(s.payload->>'lineage', '')) AS lineage FROM fact_records AS s WHERE s.scope_id = state.scope_id AND s.generation_id = state.generation_id AND s.fact_kind = 'terraform_state_snapshot' AND s.is_tombstone = FALSE AND " + cloudPred("s") + " ORDER BY s.observed_at DESC, s.fact_id DESC LIMIT 1 ) AS snap ON TRUE",
		} {
			if !strings.Contains(compact, want) {
				t.Fatalf("missing expected pruned lateral scan %q:\n%s", want, q)
			}
		}
	})

	t.Run("drift.ListAWSCloudRuntimeResourcesForGenerationQuery", func(t *testing.T) {
		t.Parallel()
		if got := strings.Count(drift.ListAWSCloudRuntimeResourcesForGenerationQuery, "FROM fact_records AS fact"); got != 1 {
			t.Fatalf("fact_records scan count = %d, want 1", got)
		}
		if got := strings.Count(drift.ListAWSCloudRuntimeResourcesForGenerationQuery, cloudPred("fact")); got != 1 {
			t.Fatalf("cloud_infra predicate count = %d, want 1", got)
		}
	})

	t.Run("drift.ListActiveStateResourcesForAWSARNsQuery", func(t *testing.T) {
		t.Parallel()
		q := drift.ListActiveStateResourcesForAWSARNsQuery
		if got := strings.Count(q, "FROM fact_records AS fact"); got != 2 {
			t.Fatalf("fact_records scan count = %d, want 2", got)
		}
		if got := strings.Count(q, cloudPred("fact")); got != 2 {
			t.Fatalf("fact cloud_infra predicate count = %d, want 2", got)
		}
		prefix, suffix, ok := strings.Cut(q, awsDriftStateARNBoundary)
		if !ok {
			t.Fatalf("missing %q boundary", awsDriftStateARNBoundary)
		}
		if got := strings.Count(prefix, cloudPred("fact")); got != 1 {
			t.Fatalf("aws_generation_arns prefix predicate count = %d, want 1", got)
		}
		if got := strings.Count(suffix, cloudPred("fact")); got != 1 {
			t.Fatalf("state_arn_matches suffix predicate count = %d, want 1", got)
		}
		compactSuffix := strings.Join(strings.Fields(suffix), " ")
		wantLateral := "WHERE fact.fact_kind = 'terraform_state_resource' AND btrim(COALESCE(fact.payload->'attributes'->>'arn', '')) <> '' AND fact.payload->'attributes'->>'arn' = aws_arn.arn AND " + cloudPred("fact") + " OFFSET 0 ) AS state"
		if !strings.Contains(compactSuffix, wantLateral) {
			t.Fatalf("state_arn_matches lateral missing %q:\n%s", wantLateral, suffix)
		}
	})

	t.Run("every_file_scan_is_pruned", func(t *testing.T) {
		t.Parallel()
		scanRe := regexp.MustCompile(`\b(?:FROM|JOIN)\s+fact_records\b`)
		predRe := regexp.MustCompile(`\([a-z_]+\.domain_family = 'cloud_infra' OR [a-z_]+\.domain_family IS NULL\)`)
		for _, tc := range []struct {
			file      string
			wantScans int
		}{
			{"cloud/evidence/inventory_sql.go", 3},
			{"aws/drift/evidence_sql.go", 3},
		} {
			raw, err := os.ReadFile(tc.file)
			if err != nil {
				t.Fatalf("read %s: %v", tc.file, err)
			}
			// Strip line comments so doc comments referencing fact_records do not skew counts.
			code := regexp.MustCompile(`(?m)^\s*//.*$`).ReplaceAllString(string(raw), "")
			scans := len(scanRe.FindAllString(code, -1))
			preds := len(predRe.FindAllString(code, -1))
			if scans != tc.wantScans {
				t.Errorf("%s: fact_records scans = %d, want %d", tc.file, scans, tc.wantScans)
			}
			if preds != scans {
				t.Errorf("%s: domain_family predicates = %d, want %d (one per fact_records scan)", tc.file, preds, scans)
			}
		}
	})
}

// TestCloudInventoryAndAWSDriftFactKindsMatchDomainFamilyRegistry13121 guards
// every fact_kind referenced by cloud_inventory_evidence_sql.go and
// aws/drift/evidence_sql.go against facts.DomainFamilyForFactKind
// so adding a kind from another partition family fails hermetically.
func TestCloudInventoryAndAWSDriftFactKindsMatchDomainFamilyRegistry13121(t *testing.T) {
	t.Parallel()

	eqKindRe := regexp.MustCompile(`fact_kind\s*=\s*'([^']+)'`)
	inBlockRe := regexp.MustCompile(`(?s)fact_kind\s+IN\s*\(([^)]+)\)`)
	litRe := regexp.MustCompile(`'([^']+)'`)

	queries := []struct {
		name      string
		sql       string
		wantKinds []string
	}{
		{
			name: "ListCloudInventorySourceFactsForGenerationQuery",
			sql:  cloudevidence.ListCloudInventorySourceFactsForGenerationQuery,
			wantKinds: []string{
				"aws_resource",
				"gcp_cloud_resource",
				"azure_cloud_resource",
				"cloudflare_zone",
				"cloudflare_dns_record",
				"cloudflare_waf_ruleset",
				"cloudflare_zero_trust_tunnel",
				"cloudflare_access_app",
				"cloudflare_logpush_job",
			},
		},
		{
			name: "ListActiveTerraformStateMatchesForAWSARNsQuery",
			sql:  cloudevidence.ListActiveTerraformStateMatchesForAWSARNsQuery,
			wantKinds: []string{
				"terraform_state_resource",
				"terraform_state_snapshot",
			},
		},
		{
			name: "drift.ListAWSCloudRuntimeResourcesForGenerationQuery",
			sql:  drift.ListAWSCloudRuntimeResourcesForGenerationQuery,
			wantKinds: []string{
				"aws_resource",
			},
		},
		{
			name: "drift.ListActiveStateResourcesForAWSARNsQuery",
			sql:  drift.ListActiveStateResourcesForAWSARNsQuery,
			wantKinds: []string{
				"aws_resource",
				"terraform_state_resource",
			},
		},
	}

	for _, tc := range queries {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			found := map[string]bool{}
			for _, m := range eqKindRe.FindAllStringSubmatch(tc.sql, -1) {
				found[m[1]] = true
			}
			for _, block := range inBlockRe.FindAllStringSubmatch(tc.sql, -1) {
				for _, m := range litRe.FindAllStringSubmatch(block[1], -1) {
					found[m[1]] = true
				}
			}
			if len(found) != len(tc.wantKinds) {
				t.Fatalf("discovered fact_kinds = %v, want %v", found, tc.wantKinds)
			}
			for _, kind := range tc.wantKinds {
				if !found[kind] {
					t.Errorf("expected fact_kind %q not found in %s", kind, tc.name)
				}
				family, err := facts.DomainFamilyForFactKind(kind)
				if err != nil {
					t.Fatalf("DomainFamilyForFactKind(%q) error = %v", kind, err)
				}
				if family != string(facts.DomainFamilyCloudInfra) {
					t.Errorf("fact_kind %q resolves to %q, want %q", kind, family, facts.DomainFamilyCloudInfra)
				}
			}
		})
	}
}
