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
	kinds := found.kinds()
	if len(kinds) != 1 || kinds[0] != "cloud_security_finding" {
		t.Fatalf("cloud_security_finding kinds = %v, want [cloud_security_finding]", kinds)
	}
	ver, ok := found.version(kinds[0])
	if !ok || ver != "1.0.0" {
		t.Fatalf("schemaVersion(%q) = (%q, %v), want (\"1.0.0\", true)", kinds[0], ver, ok)
	}
}
