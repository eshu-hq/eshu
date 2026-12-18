// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// Wave 45B (#12920/#11944) drift guard: the extended IaC inventory readers
// read terraform_state_* facts (cloud_infra) and file facts (code), verified
// against facts.DomainFamilyForFactKind. Each fact_records scan carries the
// matching alias-qualified partition-pruning predicate.

func TestIaCDomainFamilyKindMapping(t *testing.T) {
	t.Parallel()
	for kind, want := range map[string]facts.DomainFamily{
		"terraform_state_resource": facts.DomainFamilyCloudInfra,
		"terraform_state_snapshot": facts.DomainFamilyCloudInfra,
		"file":                     facts.DomainFamilyCode,
	} {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("DomainFamilyForFactKind(%q): %v", kind, err)
		}
		if family != string(want) {
			t.Fatalf("DomainFamilyForFactKind(%q) = %q, want %q", kind, family, want)
		}
	}
}

func TestIaCDomainFamilyPruningOnePerScan(t *testing.T) {
	t.Parallel()
	for name, sql := range map[string]string{
		"stateResourceInventorySearch": stateResourceInventorySearchSQL,
		"moduleMetadataLookup":         moduleMetadataLookupSQL,
		"stateResourceSummaryCTEs":     stateResourceSummaryCTEs,
	} {
		scans := strings.Count(sql, "fact_records AS fact") +
			strings.Count(sql, "fact_records AS sf")
		if scans == 0 {
			t.Fatalf("%s: no aliased fact_records scan", name)
		}
		got := strings.Count(sql, ".domain_family = '")
		if got < scans {
			t.Errorf("%s: domain_family predicates = %d, want at least %d (one per scan):\n%s", name, got, scans, sql)
		}
	}
	if !strings.Contains(stateResourceInventorySearchSQL, "fact.domain_family = 'cloud_infra'") ||
		!strings.Contains(stateResourceInventorySearchSQL, "sf.domain_family = 'cloud_infra'") {
		t.Errorf("stateResourceInventorySearchSQL missing cloud_infra predicates")
	}
	if !strings.Contains(moduleMetadataLookupSQL, "fact.domain_family = 'code'") {
		t.Errorf("moduleMetadataLookupSQL missing code predicate for file facts")
	}
	if strings.Contains(moduleMetadataLookupSQL, "cloud_infra") {
		t.Errorf("moduleMetadataLookupSQL false-pruned file facts to cloud_infra")
	}
	if !strings.Contains(stateResourceSummaryCTEs, "fact.domain_family = 'cloud_infra'") ||
		!strings.Contains(stateResourceSummaryCTEs, "sf.domain_family = 'cloud_infra'") {
		t.Errorf("stateResourceSummaryCTEs missing cloud_infra predicates")
	}
}
