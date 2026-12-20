// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"slices"
	"strings"
	"testing"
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
