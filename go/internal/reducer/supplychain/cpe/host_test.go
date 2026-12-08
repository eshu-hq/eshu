// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cpe

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

func TestHostWildcardProbesAndPrefixLookup(t *testing.T) {
	t.Parallel()

	for _, app := range []string{
		"apache-tomcat-8.5.90",
		"tomcat-9",
		"java-11-amazon-corretto-headless",
		"jdk-11",
		"nginx",
	} {
		probes := WildcardProbesForAppName(app)
		if len(probes) == 0 {
			t.Fatalf("WildcardProbesForAppName(%q) = empty", app)
		}
		for _, probe := range probes {
			if segs := len(splitUnescapedColons(probe)); segs != 13 {
				t.Fatalf("WildcardProbesForAppName(%q) probe %q has %d segments, want 13", app, probe, segs)
			}
		}
	}

	tomcatProbes := WildcardProbesForHostApplication("apache-tomcat", "9.0.31")
	if !slices.Contains(tomcatProbes, "cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*") ||
		!slices.Contains(tomcatProbes, "cpe:2.3:a:apache:tomcat:9.0.31:*:*:*:*:*:*:*") {
		t.Fatalf("WildcardProbesForHostApplication(apache-tomcat, 9.0.31) = %v, want wildcard and exact-version probes", tomcatProbes)
	}
	unversionedProbes := WildcardProbesForHostApplication("apache-tomcat", "")
	if !slices.Equal(unversionedProbes, []string{"cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*"}) {
		t.Fatalf("WildcardProbesForHostApplication(apache-tomcat, \"\") = %v, want wildcard probe only", unversionedProbes)
	}

	prefixes := CandidateHostApplicationNamePrefixes([]supplychainmodel.AffectedProduct{
		{Criteria: "cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*", Vulnerable: true},
		{Criteria: "cpe:2.3:a:amazon:corretto:*:*:*:*:*:*:*:*", Vulnerable: true},
		{Criteria: "cpe:2.3:a:oracle:jdk:*:*:*:*:*:*:*:*", Vulnerable: true},
	})
	for _, want := range []string{"apache-tomcat-", "tomcat-", "java-11-amazon-corretto", "jdk-"} {
		if !slices.Contains(prefixes, want) {
			t.Fatalf("CandidateHostApplicationNamePrefixes missing %q in %v", want, prefixes)
		}
	}

	got, ok := MatchHostApplication("jdk-8", "8u382", supplychainmodel.AffectedProduct{
		FactID:              "prod-jdk8",
		CVEID:               "CVE-2024-0008",
		Criteria:            "cpe:2.3:a:oracle:jdk:*:*:*:*:*:*:*:*",
		VersionEndExcluding: "1.8.0_391",
		Vulnerable:          true,
	})
	if !ok || got.Status != "affected_exact" {
		t.Fatalf("MatchHostApplication(8u382 < 1.8.0_391) = (%+v, %v), want affected_exact", got, ok)
	}

	corretto, ok := MatchHostApplication("java-1.8.0-amazon-corretto", "8u382-1.amzn2", supplychainmodel.AffectedProduct{
		FactID:                "prod-corretto8",
		CVEID:                 "CVE-2024-0009",
		Criteria:              "cpe:2.3:a:amazon:corretto:*:*:*:*:*:*:*:*",
		VersionStartIncluding: "1.8.0_382",
		VersionEndExcluding:   "1.8.0_391",
		Vulnerable:            true,
	})
	if !ok || corretto.Status != "affected_exact" {
		t.Fatalf("MatchHostApplication(8u382-1.amzn2 in [1.8.0_382, 1.8.0_391)) = (%+v, %v), want affected_exact", corretto, ok)
	}
}

func TestMatchHostApplicationPositiveNegativeAndAmbiguous(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		appName        string
		appVersion     string
		product        supplychainmodel.AffectedProduct
		wantMatch      bool
		wantStatus     string
		wantConfidence string
	}{
		{
			name:       "positive apache-tomcat host package mapped to apache:tomcat",
			appName:    "apache-tomcat",
			appVersion: "8.5.50",
			product: supplychainmodel.AffectedProduct{
				FactID:              "prod-tomcat",
				CVEID:               "CVE-2020-1938",
				Criteria:            "cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*",
				VersionEndExcluding: "8.5.51",
				Vulnerable:          true,
			},
			wantMatch:      true,
			wantStatus:     "affected_exact",
			wantConfidence: ConfidenceCPEMapped,
		},
		{
			name:       "positive tomcat9 host package mapped",
			appName:    "tomcat9",
			appVersion: "9.0.31",
			product: supplychainmodel.AffectedProduct{
				FactID:                "prod-tomcat9",
				CVEID:                 "CVE-2020-9484",
				Criteria:              "cpe:2.3:a:apache:tomcat:*:*:*:*:*:*:*:*",
				VersionStartIncluding: "9.0.0",
				VersionEndExcluding:   "9.0.35",
				Vulnerable:            true,
			},
			wantMatch:      true,
			wantStatus:     "affected_exact",
			wantConfidence: ConfidenceCPEMapped,
		},
		{
			name:       "positive amazon-corretto java package",
			appName:    "java-11-amazon-corretto",
			appVersion: "11.0.20.8.1",
			product: supplychainmodel.AffectedProduct{
				FactID:                "prod-corretto",
				CVEID:                 "CVE-2024-20918",
				Criteria:              "cpe:2.3:a:amazon:corretto:*:*:*:*:*:*:*:*",
				VersionStartIncluding: "11.0.0",
				VersionEndExcluding:   "11.0.22",
				Vulnerable:            true,
			},
			wantMatch:      true,
			wantStatus:     "affected_exact",
			wantConfidence: ConfidenceCPEMapped,
		},
		{
			name:       "negative unrelated custom server package does not match apache:tomcat",
			appName:    "custom-app-server",
			appVersion: "8.5.50",
			product: supplychainmodel.AffectedProduct{
				FactID:     "prod-tomcat",
				CVEID:      "CVE-2020-1938",
				Criteria:   "cpe:2.3:a:apache:tomcat:8.5.50:*:*:*:*:*:*:*",
				Vulnerable: true,
			},
			wantMatch: false,
		},
		{
			name:       "negative contradicting vendor corretto package rejected against oracle weblogic",
			appName:    "java-11-amazon-corretto",
			appVersion: "11.0.20",
			product: supplychainmodel.AffectedProduct{
				FactID:     "prod-weblogic",
				CVEID:      "CVE-2023-21839",
				Criteria:   "cpe:2.3:a:oracle:weblogic_server:*:*:*:*:*:*:*:*",
				Vulnerable: true,
			},
			wantMatch: false,
		},
		{
			name:       "ambiguous unmapped generic binary name rejected",
			appName:    "server",
			appVersion: "1.0.0",
			product: supplychainmodel.AffectedProduct{
				FactID:     "prod-server",
				CVEID:      "CVE-2024-0001",
				Criteria:   "cpe:2.3:a:vendor:server:1.0.0:*:*:*:*:*:*:*",
				Vulnerable: true,
			},
			wantMatch: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := MatchHostApplication(tc.appName, tc.appVersion, tc.product)
			if ok != tc.wantMatch {
				t.Fatalf("MatchHostApplication ok = %v, want %v (got=%+v)", ok, tc.wantMatch, got)
			}
			if !tc.wantMatch {
				return
			}
			if got.Status != tc.wantStatus {
				t.Errorf("Status = %q, want %q", got.Status, tc.wantStatus)
			}
			if got.Confidence != tc.wantConfidence {
				t.Errorf("Confidence = %q, want %q", got.Confidence, tc.wantConfidence)
			}
		})
	}
}
