// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package domain

import "testing"

func TestRegisterRulePackDomainFailsClosed(t *testing.T) {
	cases := map[string]struct {
		domain Domain
		lane   string
	}{
		"bad identifier":   {"Bad-Domain", WorkerLaneCloudInfra},
		"unknown lane":     {"rp_unknown_lane", "reducer-nope"},
		"static collision": {DomainS3LogsToMaterialization, WorkerLaneCloudInfra},
		"projection":       {DomainCodeCalls, WorkerLaneCloudInfra},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if undo, err := RegisterRulePackDomain(tc.domain, tc.lane); err == nil {
				undo()
				t.Fatalf("RegisterRulePackDomain(%q,%q) succeeded, want error", tc.domain, tc.lane)
			}
		})
	}
}

func TestRegisterRulePackDomainMakesDomainKnown(t *testing.T) {
	const d Domain = "rp_test_domain"
	if err := d.Validate(); err == nil {
		t.Fatal("unregistered domain validated")
	}
	undo, err := RegisterRulePackDomain(d, WorkerLaneCorrelation)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Validate(); err != nil {
		t.Fatalf("registered domain failed Validate: %v", err)
	}
	if again, err := RegisterRulePackDomain(d, WorkerLaneCorrelation); err != nil {
		t.Fatalf("idempotent re-register: %v", err)
	} else {
		again()
	}
	if _, err := RegisterRulePackDomain(d, WorkerLaneCloudInfra); err == nil {
		t.Fatal("re-registering on a different lane must fail")
	}
	found := false
	for _, k := range KnownDomains() {
		found = found || k == d
	}
	if !found || len(RulePackDomainsByLane()[WorkerLaneCorrelation]) != 1 {
		t.Fatalf("domain missing from catalog: found=%v", found)
	}
	undo()
	if err := d.Validate(); err == nil {
		t.Fatal("domain still known after undo")
	}
}
