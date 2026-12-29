// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package eol

import (
	"testing"
	"time"
)

func TestNormalizeJavaVariants(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		runtime    string
		vendor     string
		version    string
		wantOK     bool
		wantMajor  int
		wantCycle  string
		wantVendor string
	}{
		{name: "legacy 1.8", runtime: "java", version: "1.8", wantOK: true, wantMajor: 8, wantCycle: "8"},
		{name: "legacy 1.8.0_292", runtime: "java", version: "1.8.0_292", wantOK: true, wantMajor: 8, wantCycle: "8"},
		{name: "bare 8", runtime: "jdk", version: "8", wantOK: true, wantMajor: 8, wantCycle: "8"},
		{name: "update 8u382", runtime: "jre", version: "8u382", wantOK: true, wantMajor: 8, wantCycle: "8"},
		{name: "update 8u382-b05", runtime: "java", version: "8u382-b05", wantOK: true, wantMajor: 8, wantCycle: "8"},
		{name: "legacy 1.6", runtime: "java", version: "1.6", wantOK: true, wantMajor: 6, wantCycle: "6"},
		{name: "update 6u45", runtime: "java", version: "6u45", wantOK: true, wantMajor: 6, wantCycle: "6"},
		{name: "legacy 1.7", runtime: "java", version: "1.7", wantOK: true, wantMajor: 7, wantCycle: "7"},
		{name: "update 7u80", runtime: "java", version: "7u80", wantOK: true, wantMajor: 7, wantCycle: "7"},
		{name: "java 11.0.20", runtime: "java", version: "11.0.20", wantOK: true, wantMajor: 11, wantCycle: "11"},
		{name: "java 17.0.8", runtime: "java", version: "17.0.8", wantOK: true, wantMajor: 17, wantCycle: "17"},
		{name: "java 21", runtime: "java", version: "21", wantOK: true, wantMajor: 21, wantCycle: "21"},
		{name: "java 21.0.2", runtime: "java", version: "21.0.2", wantOK: true, wantMajor: 21, wantCycle: "21"},
		{name: "java 25.0.1", runtime: "java", version: "25.0.1", wantOK: true, wantMajor: 25, wantCycle: "25"},
		{name: "corretto prefix in version", runtime: "java", version: "corretto-11.0.20", wantOK: true, wantMajor: 11, wantCycle: "11", wantVendor: "corretto"},
		{name: "amazon-corretto runtime", runtime: "amazon-corretto", version: "17.0.8.8.1", wantOK: true, wantMajor: 17, wantCycle: "17", wantVendor: "corretto"},
		{name: "temurin prefix in version", runtime: "java", version: "temurin-17", wantOK: true, wantMajor: 17, wantCycle: "17", wantVendor: "temurin"},
		{name: "eclipse-temurin runtime", runtime: "eclipse-temurin", version: "21.0.2+13", wantOK: true, wantMajor: 21, wantCycle: "21", wantVendor: "temurin"},
		{name: "adoptium runtime", runtime: "adoptium", version: "11.0.20", wantOK: true, wantMajor: 11, wantCycle: "11", wantVendor: "temurin"},
		{name: "openjdk runtime", runtime: "openjdk", version: "17.0.8", wantOK: true, wantMajor: 17, wantCycle: "17", wantVendor: "openjdk"},
		{name: "oracle prefix in version", runtime: "java", version: "oracle-1.7", wantOK: true, wantMajor: 7, wantCycle: "7", wantVendor: "oracle"},
		{name: "oracle-jdk runtime", runtime: "oracle-jdk", version: "1.8.0_292", wantOK: true, wantMajor: 8, wantCycle: "8", wantVendor: "oracle"},
		{name: "explicit vendor overrides empty", runtime: "java", vendor: "Amazon-Corretto", version: "21.0.2", wantOK: true, wantMajor: 21, wantCycle: "21", wantVendor: "corretto"},
		{name: "explicit temurin vendor", runtime: "java", vendor: "Eclipse-Temurin", version: "17.0.8", wantOK: true, wantMajor: 17, wantCycle: "17", wantVendor: "temurin"},
		{name: "explicit openjdk vendor", runtime: "java", vendor: "open-jdk", version: "21", wantOK: true, wantMajor: 21, wantCycle: "21", wantVendor: "openjdk"},
		{name: "explicit oracle vendor", runtime: "java", vendor: "oracle-jdk", version: "1.8.0_292", wantOK: true, wantMajor: 8, wantCycle: "8", wantVendor: "oracle"},
		{name: "unknown explicit vendor ignored", runtime: "java", vendor: "custom-jdk", version: "17.0.8", wantOK: true, wantMajor: 17, wantCycle: "17", wantVendor: ""},
		{name: "jdk prefix in version", runtime: "java", version: "jdk1.8.0_292", wantOK: true, wantMajor: 8, wantCycle: "8"},
		{name: "v-prefixed java version", runtime: "java", version: "v17.0.8", wantOK: true, wantMajor: 17, wantCycle: "17"},
		{name: "prerelease qualifier", runtime: "java", version: "21-ea", wantOK: true, wantMajor: 21, wantCycle: "21"},
		{name: "build metadata", runtime: "java", version: "17+35", wantOK: true, wantMajor: 17, wantCycle: "17"},
		{name: "update build qualifier", runtime: "java", version: "8u382+05", wantOK: true, wantMajor: 8, wantCycle: "8"},
		{name: "vendor suffix in version", runtime: "java", version: "17.0.8-amzn", wantOK: true, wantMajor: 17, wantCycle: "17", wantVendor: "corretto"},
		{name: "prefix only without digits", runtime: "java", version: "corretto", wantOK: false},
		{name: "bare major 1 is ambiguous", runtime: "java", version: "1", wantOK: false},
		{name: "invalid 1.9 version", runtime: "java", version: "1.9", wantOK: false},
		{name: "zero major", runtime: "java", version: "0", wantOK: false},
		{name: "empty version", runtime: "java", version: "", wantOK: false},
		{name: "latest alias", runtime: "java", version: "latest", wantOK: false},
		{name: "range gte", runtime: "java", version: ">=11", wantOK: false},
		{name: "range hyphen", runtime: "java", version: "11-17", wantOK: false},
		{name: "range plus", runtime: "java", version: "17+", wantOK: false},
		{name: "wildcard", runtime: "java", version: "1.8.x", wantOK: false},
		{name: "maven property expression", runtime: "java", version: "${java.version}", wantOK: false},
		{name: "dangling update", runtime: "java", version: "8u", wantOK: false},
		{name: "garbage after update", runtime: "java", version: "8u382abc", wantOK: false},
		{name: "bad underscore tail", runtime: "java", version: "1.8.0_abc", wantOK: false},
		{name: "garbage suffix", runtime: "java", version: "17abc", wantOK: false},
		{name: "invalid qualifier char", runtime: "java", version: "17-ea!bad", wantOK: false},
		{name: "non-java runtime", runtime: "python", version: "3.12", wantOK: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := NormalizeJava(tc.runtime, tc.vendor, tc.version)
			if ok != tc.wantOK {
				t.Fatalf("NormalizeJava(%q, %q, %q) ok = %v, want %v (got %+v)", tc.runtime, tc.vendor, tc.version, ok, tc.wantOK, got)
			}
			if !tc.wantOK {
				return
			}
			if got.Major != tc.wantMajor || got.Cycle != tc.wantCycle || got.Vendor != tc.wantVendor {
				t.Fatalf("NormalizeJava(%q, %q, %q) = %+v, want major=%d cycle=%q vendor=%q",
					tc.runtime, tc.vendor, tc.version, got, tc.wantMajor, tc.wantCycle, tc.wantVendor)
			}
		})
	}
}

func TestResolveJavaEmbeddedLifecycleAndVendors(t *testing.T) {
	t.Parallel()
	asOf := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name            string
		product         string
		vendor          string
		version         string
		wantStatus      string
		wantMaint       string
		wantCycle       string
		wantVendor      string
		wantEOLDate     string
		wantSupportDate string
	}{
		{
			name:            "java 1.6 EOL",
			product:         "java",
			version:         "1.6",
			wantStatus:      StatusEOL,
			wantMaint:       MaintenanceEOL,
			wantCycle:       "6",
			wantEOLDate:     "2018-12-31",
			wantSupportDate: "2013-02-28",
		},
		{
			name:            "oracle 1.7 EOL",
			product:         "java",
			version:         "oracle-1.7",
			wantStatus:      StatusEOL,
			wantMaint:       MaintenanceEOL,
			wantCycle:       "7",
			wantVendor:      "oracle",
			wantEOLDate:     "2022-07-31",
			wantSupportDate: "2015-04-30",
		},
		{
			name:            "java 1.8.0_292 security-only",
			product:         "java",
			version:         "1.8.0_292",
			wantStatus:      StatusSupportEnding,
			wantMaint:       MaintenanceSecurityOnly,
			wantCycle:       "8",
			wantEOLDate:     "2030-12-31",
			wantSupportDate: "2022-03-31",
		},
		{
			name:            "java 8u382 security-only",
			product:         "java",
			version:         "8u382",
			wantStatus:      StatusSupportEnding,
			wantMaint:       MaintenanceSecurityOnly,
			wantCycle:       "8",
			wantEOLDate:     "2030-12-31",
			wantSupportDate: "2022-03-31",
		},
		{
			name:            "corretto-11.0.20 vendor EOL 2032",
			product:         "java",
			version:         "corretto-11.0.20",
			wantStatus:      StatusSupportEnding,
			wantMaint:       MaintenanceSecurityOnly,
			wantCycle:       "11",
			wantVendor:      "corretto",
			wantEOLDate:     "2032-01-31",
			wantSupportDate: "2023-09-30",
		},
		{
			name:            "temurin-17 vendor EOL 2027",
			product:         "java",
			version:         "temurin-17",
			wantStatus:      StatusSupported,
			wantMaint:       MaintenanceActive,
			wantCycle:       "17",
			wantVendor:      "temurin",
			wantEOLDate:     "2027-10-31",
			wantSupportDate: "2026-09-30",
		},
		{
			name:            "openjdk 21 active",
			product:         "openjdk",
			version:         "21.0.2",
			wantStatus:      StatusSupported,
			wantMaint:       MaintenanceActive,
			wantCycle:       "21",
			wantVendor:      "openjdk",
			wantEOLDate:     "2029-12-31",
			wantSupportDate: "2028-09-30",
		},
		{
			name:        "java 22 non-LTS EOL",
			product:     "java",
			version:     "22.0.1",
			wantStatus:  StatusEOL,
			wantMaint:   MaintenanceEOL,
			wantCycle:   "22",
			wantEOLDate: "2024-09-17",
		},
		{
			name:            "java 25 LTS active",
			product:         "java",
			version:         "25",
			wantStatus:      StatusSupported,
			wantMaint:       MaintenanceActive,
			wantCycle:       "25",
			wantEOLDate:     "2033-09-30",
			wantSupportDate: "2030-09-30",
		},
		{
			name:       "unknown java cycle 99",
			product:    "java",
			version:    "99.0.1",
			wantStatus: StatusUnknown,
			wantMaint:  MaintenanceUnknown,
		},
		{
			name:       "malformed java version",
			product:    "corretto",
			version:    ">=17",
			wantStatus: StatusUnknown,
			wantMaint:  MaintenanceUnknown,
			wantVendor: "corretto",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ans := ResolveProduct(tc.product, tc.vendor, tc.version, asOf)
			if ans.Status != tc.wantStatus {
				t.Fatalf("Status = %q, want %q (ans=%+v)", ans.Status, tc.wantStatus, ans)
			}
			if ans.MaintenanceStatus != tc.wantMaint {
				t.Fatalf("MaintenanceStatus = %q, want %q", ans.MaintenanceStatus, tc.wantMaint)
			}
			if ans.Cycle != tc.wantCycle {
				t.Fatalf("Cycle = %q, want %q", ans.Cycle, tc.wantCycle)
			}
			if ans.Product != "java" {
				t.Fatalf("Product = %q, want %q", ans.Product, "java")
			}
			if ans.Vendor != tc.wantVendor {
				t.Fatalf("Vendor = %q, want %q", ans.Vendor, tc.wantVendor)
			}
			if ans.EOLDate != tc.wantEOLDate {
				t.Fatalf("EOLDate = %q, want %q", ans.EOLDate, tc.wantEOLDate)
			}
			if ans.SupportDate != tc.wantSupportDate {
				t.Fatalf("SupportDate = %q, want %q", ans.SupportDate, tc.wantSupportDate)
			}
			if ans.Reason == "" {
				t.Fatal("Reason must be non-empty")
			}
		})
	}
}

func TestResolveSignatureHandlesJavaAndVendorAliases(t *testing.T) {
	t.Parallel()
	sn, err := LoadSnapshot()
	if err != nil {
		t.Fatalf("LoadSnapshot: %v", err)
	}
	asOf := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	// Legacy 1.8 passed as major=1, minor=8, hasMinor=true.
	ans := Resolve(sn, "java", 1, 8, true, asOf)
	if ans.Status != StatusSupportEnding || ans.Cycle != "8" || ans.Product != "java" {
		t.Fatalf("Resolve(java 1.8) = %+v", ans)
	}

	// Vendor alias passed directly to Resolve.
	corretto := Resolve(sn, "corretto", 11, 0, true, asOf)
	if corretto.Status != StatusSupportEnding || corretto.Cycle != "11" || corretto.Vendor != "corretto" || corretto.EOLDate != "2032-01-31" {
		t.Fatalf("Resolve(corretto 11.0) = %+v", corretto)
	}

	// Bare major 1 without minor is ambiguous for Java.
	ambig := Resolve(sn, "java", 1, 0, false, asOf)
	if ambig.Status != StatusUnknown {
		t.Fatalf("Resolve(java 1) = %+v, want unknown", ambig)
	}

	// Non-positive major is invalid for Java.
	if bad := Resolve(sn, "java", 0, 0, false, asOf); bad.Status != StatusUnknown {
		t.Fatalf("Resolve(java 0) = %+v, want unknown", bad)
	}
}

func TestResolveJavaCustomVendorSnapshotOverride(t *testing.T) {
	t.Parallel()
	sn, err := ParseSnapshot(map[string][]byte{
		"java":     []byte(`[{"cycle":"17","eol":"2029-09-30"}]`),
		"corretto": []byte(`[{"cycle":"17","eol":"2035-10-31"}]`),
	}, fixtureSnapshotDate)
	if err != nil {
		t.Fatalf("ParseSnapshot: %v", err)
	}
	asOf := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	ans := ResolveVersion(sn, "corretto", "17.0.8", asOf)
	if ans.Status != StatusSupported || ans.EOLDate != "2035-10-31" || ans.Vendor != "corretto" {
		t.Fatalf("ResolveVersion(corretto 17.0.8) = %+v", ans)
	}
}
