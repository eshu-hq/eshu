// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import "testing"

func TestLiveFamiliesIncludesCloudflare(t *testing.T) {
	t.Parallel()

	var found *liveFamily
	for _, fam := range liveFamilies() {
		if fam.name == "cloudflare" {
			f := fam
			found = &f
			break
		}
	}
	if found == nil {
		t.Fatal("liveFamilies() missing cloudflare family")
	}
	kinds := found.kinds()
	if len(kinds) != 8 {
		t.Fatalf("len(cloudflare kinds) = %d, want 8", len(kinds))
	}
	for _, kind := range kinds {
		ver, ok := found.version(kind)
		if !ok || ver != "1.0.0" {
			t.Fatalf("schemaVersion(%q) = (%q, %v), want (\"1.0.0\", true)", kind, ver, ok)
		}
	}
}

func TestLiveFamiliesIncludesCloudSecurityFinding(t *testing.T) {
	t.Parallel()

	var found *liveFamily
	for _, fam := range liveFamilies() {
		if fam.name == "cloud_security_finding" {
			f := fam
			found = &f
			break
		}
	}
	if found == nil {
		t.Fatal("liveFamilies() missing cloud_security_finding family")
	}
	want := []string{
		"cloud_security_finding",
		"cloud_resource_vulnerability_posture",
		"cloud_trusted_advisor_check",
		"cloud_trusted_advisor_resource",
	}
	kinds := found.kinds()
	if len(kinds) != len(want) {
		t.Fatalf("cloud_security_finding kinds = %v, want %v", kinds, want)
	}
	for i, kind := range want {
		if kinds[i] != kind {
			t.Fatalf("cloud_security_finding kinds[%d] = %q, want %q (all=%v)", i, kinds[i], kind, kinds)
		}
		ver, ok := found.version(kind)
		if !ok || ver != "1.0.0" {
			t.Fatalf("schemaVersion(%q) = (%q, %v), want (\"1.0.0\", true)", kind, ver, ok)
		}
	}
}
