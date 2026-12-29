// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package domain

import (
	"testing"
)

func TestLayer0DomainContract(t *testing.T) {
	domains := ProjectionDomains()
	if len(domains) == 0 {
		t.Fatalf("ProjectionDomains must not be empty")
	}
	seen := map[Domain]bool{}
	for _, d := range domains {
		if string(d) == "" {
			t.Fatalf("domain must not be empty")
		}
		seen[d] = true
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
	if RationaleEvidenceSource == "" {
		t.Fatalf("RationaleEvidenceSource must not be empty")
	}
}
