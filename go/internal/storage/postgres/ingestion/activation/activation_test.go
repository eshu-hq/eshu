// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation

import (
	"slices"
	"strings"
	"testing"
)

func TestProducerActivationSQLAndDomainPredicates(t *testing.T) {
	t.Parallel()

	if got := ProducerQuoteKindListSQL([]string{"file", "aws_resource"}); got != "'file', 'aws_resource'" {
		t.Fatalf("ProducerQuoteKindListSQL = %q", got)
	}

	if got := ProducerDomainFamilyPredicateSQL("aws_fact", []string{"aws_resource"}); !strings.Contains(got, "aws_fact.domain_family = 'cloud_infra'") {
		t.Fatalf("single-family predicate = %q", got)
	}
	if got := ProducerDomainFamilyPredicateSQL("f", []string{"aws_resource", "file"}); !strings.Contains(got, "IN ('cloud_infra', 'code')") {
		t.Fatalf("multi-family predicate = %q", got)
	}

	filtered := ProducerEvidenceFactKindsFromFilter("fact.fact_kind IN ('aws_resource', 'terraform_state_resource')")
	if !slices.Contains(filtered, "aws_resource") || !slices.Contains(filtered, "terraform_state_resource") {
		t.Fatalf("ProducerEvidenceFactKindsFromFilter returned %v", filtered)
	}

	if listSQL := ProducerEvidenceFactKindListSQL(); listSQL == "" || !strings.Contains(listSQL, "terraform_state_resource") {
		t.Fatalf("ProducerEvidenceFactKindListSQL = %q", listSQL)
	}

	if !strings.Contains(ListProducerDependentDriftItemsByConfigQuery, "aws_fact") {
		t.Fatalf("ListProducerDependentDriftItemsByConfigQuery missing config linkage conjunct")
	}
	if !strings.Contains(ProducerParseRefProbeSQL, "repo_key") {
		t.Fatalf("ProducerParseRefProbeSQL missing parsed columns")
	}
}
