// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
)

// Exact-set golden pin for awsRelationshipVerbsAll (aws_relationship_verbs_a.go
// + aws_relationship_verbs_b.go). Update intentionally when syncing the
// canonical AWS relationship-verb catalog from the eshu-collector-aws-cloud
// satellite.
const (
	wantAWSRelationshipVerbCount  = 703
	wantAWSRelationshipVerbSHA256 = "6f3e9695646b7b3c80d26e54cfee59f3f38e697273d9fa47f122d68ca2298656"
)

func TestAWSRelationshipVerbsSortedUniqueAndCaseInsensitiveLookup(t *testing.T) {
	t.Parallel()

	verbs := awsRelationshipVerbsAll
	if len(verbs) == 0 {
		t.Fatal("awsRelationshipVerbsAll is empty")
	}
	if !slices.IsSorted(verbs) {
		t.Fatal("awsRelationshipVerbsAll must be sorted lexicographically")
	}
	seen := make(map[string]struct{}, len(verbs))
	for _, verb := range verbs {
		if !strings.HasPrefix(verb, "AWS_") {
			t.Fatalf("verb %q must start with AWS_", verb)
		}
		upper := strings.ToUpper(verb)
		if _, dup := seen[upper]; dup {
			t.Fatalf("duplicate verb %q", verb)
		}
		seen[upper] = struct{}{}
	}

	got, ok := LookupAWSRelationshipVerb("aws_ec2_network_interface_uses_security_group")
	if !ok || got != "AWS_ec2_network_interface_uses_security_group" {
		t.Fatalf("LookupAWSRelationshipVerb(lower) = (%q, %v), want (AWS_ec2_network_interface_uses_security_group, true)", got, ok)
	}
	got, ok = LookupAWSRelationshipVerb("  AWS_EC2_NETWORK_INTERFACE_USES_SECURITY_GROUP  ")
	if !ok || got != "AWS_ec2_network_interface_uses_security_group" {
		t.Fatalf("LookupAWSRelationshipVerb(upper) = (%q, %v), want (AWS_ec2_network_interface_uses_security_group, true)", got, ok)
	}
	if _, ok := LookupAWSRelationshipVerb("AWS_does_not_exist"); ok {
		t.Fatal("LookupAWSRelationshipVerb accepted unknown verb")
	}
}

// TestAWSRelationshipVerbsExactSet pins the exact count and canonical SHA-256
// digest of the sorted AWS relationship-verb set so adding, dropping, or
// mutating any single verb fails loudly.
func TestAWSRelationshipVerbsExactSet(t *testing.T) {
	t.Parallel()

	verbs := awsRelationshipVerbsAll
	if !slices.IsSorted(verbs) {
		t.Fatal("awsRelationshipVerbsAll must be sorted lexicographically")
	}

	h := sha256.New()
	for _, verb := range verbs {
		got, ok := LookupAWSRelationshipVerb(verb)
		if !ok || got != verb {
			t.Fatalf("LookupAWSRelationshipVerb(%q) = (%q, %v), want (%q, true)", verb, got, ok, verb)
		}
		_, _ = h.Write([]byte(verb))
		_, _ = h.Write([]byte{'\n'})
	}

	if got := len(verbs); got != wantAWSRelationshipVerbCount {
		t.Errorf("AWS relationship verb count = %d, want %d", got, wantAWSRelationshipVerbCount)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != wantAWSRelationshipVerbSHA256 {
		t.Errorf("AWS relationship verb exact-set SHA-256 = %s, want %s", got, wantAWSRelationshipVerbSHA256)
	}
}
