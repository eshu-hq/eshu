// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package domain

import (
	"testing"
)

func TestLayer0DomainContract(t *testing.T) {
	if RationaleEvidenceSource != "reducer/rationale" {
		t.Fatalf("RationaleEvidenceSource = %q, want %q", RationaleEvidenceSource, "reducer/rationale")
	}
	if DomainAdvisoryGroupProjection != "advisory_group_projection" {
		t.Fatalf("DomainAdvisoryGroupProjection = %q, want %q", DomainAdvisoryGroupProjection, "advisory_group_projection")
	}
	if DomainCodeCallMaterialization != "code_call_materialization" {
		t.Fatalf("DomainCodeCallMaterialization = %q, want %q", DomainCodeCallMaterialization, "code_call_materialization")
	}
	if DomainWorkloadMaterialization != "workload_materialization" {
		t.Fatalf("DomainWorkloadMaterialization = %q, want %q", DomainWorkloadMaterialization, "workload_materialization")
	}
	domains := ProjectionDomains()
	if len(domains) != 14 {
		t.Fatalf("ProjectionDomains len = %d, want 14", len(domains))
	}
	seen := map[Domain]bool{}
	for _, d := range domains {
		if string(d) == "" {
			t.Fatalf("domain must not be empty")
		}
		seen[d] = true
	}
	if !seen[DomainRepoDependency] || !seen[DomainCodeCalls] || !seen[DomainHandlesRoute] {
		t.Fatalf("ProjectionDomains missing expected entries: %v", domains)
	}
	known := KnownDomains()
	if len(known) == 0 {
		t.Fatalf("KnownDomains must not be empty")
	}
	for _, d := range known {
		if err := d.Validate(); err != nil {
			t.Fatalf("Validate(%q) = %v, want nil", d, err)
		}
	}
	parsed, err := ParseDomain(string(known[0]))
	if err != nil {
		t.Fatalf("ParseDomain(%q) = %v, want nil", known[0], err)
	}
	if parsed != known[0] {
		t.Fatalf("ParseDomain round-trip = %q, want %q", parsed, known[0])
	}
	if _, err := ParseDomain("definitely-not-a-domain-xyz"); err == nil {
		t.Fatalf("ParseDomain unknown must return error")
	}
}
