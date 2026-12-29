// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codedivergence

import "testing"

func TestSuppressGeneratedPinsPairAndNearMiss(t *testing.T) {
	t.Parallel()

	suppressed := Member{EntityName: "helper", RelativePath: "gen/helper.pb.go", Language: "go"}
	if !SuppressGenerated(suppressed) {
		t.Fatal("generated member must suppress")
	}
	nearMiss := Member{EntityName: "helper", RelativePath: "gen/helper.go", Language: "go"}
	if SuppressGenerated(nearMiss) {
		t.Fatal("non-generated path must not suppress")
	}
}

func TestSuppressVendoredPinsPairAndNearMiss(t *testing.T) {
	t.Parallel()

	suppressed := Member{EntityName: "helper", RelativePath: "vendor/lib/help.go", Language: "go"}
	if !SuppressVendored(suppressed) {
		t.Fatal("vendored member must suppress")
	}
	nearMiss := Member{EntityName: "helper", RelativePath: "lib/help.go", Language: "go"}
	if SuppressVendored(nearMiss) {
		t.Fatal("non-vendored path must not suppress")
	}
}

func TestSuppressTestFilePinsPairAndNearMiss(t *testing.T) {
	t.Parallel()

	suppressed := Member{EntityName: "helper", RelativePath: "a/helper_test.go", Language: "go"}
	if !SuppressTestFile(suppressed, false) {
		t.Fatal("test file must suppress by default")
	}
	if SuppressTestFile(suppressed, true) {
		t.Fatal("opted-in test file must survive")
	}
	nearMiss := Member{EntityName: "helper", RelativePath: "a/helper.go", Language: "go"}
	if SuppressTestFile(nearMiss, false) {
		t.Fatal("non-test file must not suppress")
	}
}

func TestSuppressTrivialAccessorPinsPairAndNearMiss(t *testing.T) {
	t.Parallel()

	suppressed := Member{EntityName: "getName", RelativePath: "a/user.go", Language: "go", TokenCount: 60}
	if !SuppressTrivialAccessor(suppressed) {
		t.Fatal("small getter must suppress")
	}
	nearMiss := Member{EntityName: "getName", RelativePath: "a/user.go", Language: "go", TokenCount: 150}
	if SuppressTrivialAccessor(nearMiss) {
		t.Fatal("large getter must not suppress")
	}
	plain := Member{EntityName: "computeTotal", RelativePath: "a/user.go", Language: "go", TokenCount: 60}
	if SuppressTrivialAccessor(plain) {
		t.Fatal("non-accessor name must not suppress")
	}
}

func TestSuppressWrapperFamilyPinsPairAndNearMiss(t *testing.T) {
	t.Parallel()

	family := []Member{
		{EntityName: "recordAPICall", RelativePath: "svc/a/x.go"},
		{EntityName: "recordAPICall", RelativePath: "svc/b/x.go"},
		{EntityName: "recordAPICall", RelativePath: "svc/c/x.go"},
		{EntityName: "recordAPICall", RelativePath: "svc/d/x.go"},
		{EntityName: "recordAPICall", RelativePath: "svc/e/x.go"},
	}
	if !SuppressWrapperFamily(family) {
		t.Fatal("five-copy same-name family must suppress")
	}
	if SuppressWrapperFamily(family[:3]) {
		t.Fatal("three-copy same-name group must not suppress")
	}
}
