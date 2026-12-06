// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudjoin

import "testing"

func TestParseAWSScopeID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		scopeID     string
		wantAccount string
		wantRegion  string
		wantSlice   string
		wantOK      bool
	}{
		{name: "3-part regional", scopeID: "aws:123456789012:us-east-1", wantAccount: "123456789012", wantRegion: "us-east-1", wantOK: true},
		{name: "4-part slice", scopeID: "aws:123456789012:us-east-1:lambda", wantAccount: "123456789012", wantRegion: "us-east-1", wantSlice: "lambda", wantOK: true},
		{name: "5-part legacy", scopeID: "aws:account:123456789012:region:us-east-1", wantOK: false},
		{name: "2-part", scopeID: "aws:123456789012", wantOK: false},
		{name: "empty slice", scopeID: "aws:123456789012:us-east-1:", wantOK: false},
		{name: "non-aws", scopeID: "gcp:proj:us-central1:compute", wantOK: false},
		{name: "blank", scopeID: "", wantOK: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			acct, reg, slice, ok := ParseAWSScopeID(tc.scopeID)
			if acct != tc.wantAccount || reg != tc.wantRegion || slice != tc.wantSlice || ok != tc.wantOK {
				t.Fatalf("ParseAWSScopeID(%q) = (%q, %q, %q, %v), want (%q, %q, %q, %v)",
					tc.scopeID, acct, reg, slice, ok, tc.wantAccount, tc.wantRegion, tc.wantSlice, tc.wantOK)
			}
		})
	}
}

func TestSameAWSAccountRegionScope(t *testing.T) {
	t.Parallel()

	if !SameAWSAccountRegionScope("aws:111122223333:us-east-1:lambda", "aws:111122223333:us-east-1:kms") {
		t.Fatal("same account+region slices must match")
	}
	if !SameAWSAccountRegionScope("aws:111122223333:us-east-1", "aws:111122223333:us-east-1:ecs") {
		t.Fatal("3-part and 4-part same account+region must match")
	}
	if SameAWSAccountRegionScope("aws:111122223333:us-east-1:lambda", "aws:999988887777:us-east-1:kms") {
		t.Fatal("different accounts must not match")
	}
	if SameAWSAccountRegionScope("aws:111122223333:us-east-1:lambda", "aws:111122223333:eu-west-1:kms") {
		t.Fatal("different regions must not match")
	}
	if SameAWSAccountRegionScope("aws:account:111122223333:region:us-east-1", "aws:account:111122223333:region:us-east-1") {
		t.Fatal("5-part non-canonical scopes must fail closed")
	}
}
