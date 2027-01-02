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
	lane, ok := RulePackLane(d)
	if !found || !ok || lane != WorkerLaneCorrelation {
		t.Fatalf("domain missing from catalog: found=%v lane=(%q,%v)", found, lane, ok)
	}
	undo()
	if err := d.Validate(); err == nil {
		t.Fatal("domain still known after undo")
	}
}

func TestRegisterEmbeddedRulePackDomainAllowsBuiltinAndRejectsInvalid(t *testing.T) {
	undo, err := RegisterEmbeddedRulePackDomain(DomainS3LogsToMaterialization, WorkerLaneCloudInfra)
	if err != nil {
		t.Fatalf("embedded built-in domain rejected: %v", err)
	}
	undo()
	if _, err := RegisterEmbeddedRulePackDomain("Bad-Domain", WorkerLaneCloudInfra); err == nil {
		t.Fatal("bad identifier accepted")
	}
	if _, err := RegisterEmbeddedRulePackDomain(DomainS3LogsToMaterialization, "reducer-unknown"); err == nil {
		t.Fatal("unknown lane accepted")
	}
	if _, err := RegisterEmbeddedRulePackDomain(DomainS3LogsToMaterialization, WorkerLaneCorrelation); err == nil {
		t.Fatal("mismatched static lane accepted for built-in domain")
	}
	if _, err := RegisterEmbeddedRulePackDomain(DomainCodeCalls, WorkerLaneCloudInfra); err == nil {
		t.Fatal("projection domain accepted")
	}
	const novel Domain = "rp_embedded_novel"
	undoNovel, err := RegisterEmbeddedRulePackDomain(novel, WorkerLaneCloudInfra)
	if err != nil {
		t.Fatalf("novel embedded domain rejected: %v", err)
	}
	defer undoNovel()
	if err := novel.Validate(); err != nil {
		t.Fatalf("novel embedded domain did not validate: %v", err)
	}
}
