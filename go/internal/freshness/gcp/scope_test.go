// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcp

import (
	"testing"
)

func TestNormalizeAssetTypeFamily(t *testing.T) {
	cases := map[string]string{
		"compute.googleapis.com/Instance":   "compute",
		"storage.googleapis.com/Bucket":     "storage",
		"iam.googleapis.com/ServiceAccount": "iam",
		"":                                  "unknown",
		"malformed":                         "unknown",
	}
	for assetType, want := range cases {
		if got := AssetTypeFamily(assetType); got != want {
			t.Fatalf("AssetTypeFamily(%q) = %q, want %q", assetType, got, want)
		}
	}
}

func TestNormalizeLocationBucket(t *testing.T) {
	cases := map[string]string{
		"us-central1":   "us-central1",
		"US-CENTRAL1-A": "us-central1-a",
		"":              "global",
		"  ":            "global",
	}
	for location, want := range cases {
		if got := LocationBucket(location); got != want {
			t.Fatalf("LocationBucket(%q) = %q, want %q", location, got, want)
		}
	}
}

func TestDeriveScopeID(t *testing.T) {
	got := DeriveScopeID(ParentScopeProject, "my-project", "compute", "metadata", "us-central1")
	want := "gcp:project:my-project:compute:metadata:us-central1"
	if got != want {
		t.Fatalf("DeriveScopeID = %q, want %q", got, want)
	}
}

func TestParentScopeKindValid(t *testing.T) {
	for _, kind := range []ParentScopeKind{ParentScopeOrganization, ParentScopeFolder, ParentScopeProject} {
		if !kind.Valid() {
			t.Fatalf("%q should be valid", kind)
		}
	}
	if ParentScopeKind("tenant").Valid() {
		t.Fatal("unknown kind should be invalid")
	}
}
