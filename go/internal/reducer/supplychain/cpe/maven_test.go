// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cpe

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

func TestMatchMavenDependencyPositiveNegativeAndAmbiguous(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		dep            correlation.PackageManifestDependency
		product        supplychainmodel.AffectedProduct
		wantMatch      bool
		wantStatus     string
		wantConfidence string
		wantReason     string
	}{
		{
			name: "positive curated struts2-core exact range match",
			dep: correlation.PackageManifestDependency{
				RepositoryID:    "repo-legacy",
				PackageManager:  "maven",
				DependencyName:  "org.apache.struts:struts2-core",
				ObservedVersion: "2.3.30",
			},
			product: supplychainmodel.AffectedProduct{
				FactID:                "prod-struts",
				CVEID:                 "CVE-2017-5638",
				Criteria:              "cpe:2.3:a:apache:struts:*:*:*:*:*:*:*:*",
				VersionStartIncluding: "2.3.5",
				VersionEndExcluding:   "2.3.32",
				Vulnerable:            true,
			},
			wantMatch:      true,
			wantStatus:     "affected_exact",
			wantConfidence: ConfidenceCPEExact,
			wantReason:     "maven_cpe_version_range_match",
		},
		{
			name: "positive curated jboss-seam exact match",
			dep: correlation.PackageManifestDependency{
				RepositoryID:    "repo-legacy",
				PackageManager:  "maven",
				DependencyName:  "org.jboss.seam:jboss-seam",
				ObservedVersion: "2.3.1.Final",
			},
			product: supplychainmodel.AffectedProduct{
				FactID:              "prod-seam",
				CVEID:               "CVE-2014-3500",
				Criteria:            "cpe:2.3:a:redhat:jboss_seam:*:*:*:*:*:*:*:*",
				VersionEndIncluding: "2.3.1",
				Vulnerable:          true,
			},
			wantMatch:      true,
			wantStatus:     "affected_exact",
			wantConfidence: ConfidenceCPEExact,
		},
		{
			name: "positive curated shindig exact version match",
			dep: correlation.PackageManifestDependency{
				RepositoryID:    "repo-legacy",
				PackageManager:  "maven",
				DependencyName:  "org.apache.shindig:shindig-server",
				ObservedVersion: "2.5.2",
			},
			product: supplychainmodel.AffectedProduct{
				FactID:     "prod-shindig",
				CVEID:      "CVE-2013-4295",
				Criteria:   "cpe:2.3:a:apache:shindig:2.5.2:*:*:*:*:*:*:*",
				Vulnerable: true,
			},
			wantMatch:      true,
			wantStatus:     "affected_exact",
			wantConfidence: ConfidenceCPEExact,
		},
		{
			name: "positive curated log4j-core exact match",
			dep: correlation.PackageManifestDependency{
				RepositoryID:    "repo-legacy",
				PackageManager:  "maven",
				DependencyName:  "org.apache.logging.log4j:log4j-core",
				ObservedVersion: "2.14.1",
			},
			product: supplychainmodel.AffectedProduct{
				FactID:              "prod-log4j",
				CVEID:               "CVE-2021-44228",
				Criteria:            "cpe:2.3:a:apache:log4j:*:*:*:*:*:*:*:*",
				VersionEndExcluding: "2.15.0",
				Vulnerable:          true,
			},
			wantMatch:      true,
			wantStatus:     "affected_exact",
			wantConfidence: ConfidenceCPEExact,
		},
		{
			name: "positive unambiguous reverse-dns match",
			dep: correlation.PackageManifestDependency{
				RepositoryID:    "repo-app",
				PackageManager:  "maven",
				DependencyName:  "com.fasterxml.jackson.core:jackson-databind",
				ObservedVersion: "2.12.3",
			},
			product: supplychainmodel.AffectedProduct{
				FactID:              "prod-jackson",
				CVEID:               "CVE-2022-42003",
				Criteria:            "cpe:2.3:a:fasterxml:jackson-databind:*:*:*:*:*:*:*:*",
				VersionEndExcluding: "2.13.4",
				Vulnerable:          true,
			},
			wantMatch:      true,
			wantStatus:     "affected_exact",
			wantConfidence: ConfidenceCPEExact,
		},
		{
			name: "positive fixed version yields not_affected_known_fixed",
			dep: correlation.PackageManifestDependency{
				RepositoryID:    "repo-legacy",
				PackageManager:  "maven",
				DependencyName:  "org.apache.struts:struts2-core",
				ObservedVersion: "2.5.33",
			},
			product: supplychainmodel.AffectedProduct{
				FactID:              "prod-struts-fixed",
				CVEID:               "CVE-2017-5638",
				Criteria:            "cpe:2.3:a:apache:struts:*:*:*:*:*:*:*:*",
				VersionEndExcluding: "2.3.32",
				Vulnerable:          true,
			},
			wantMatch:      true,
			wantStatus:     "not_affected_known_fixed",
			wantConfidence: ConfidenceCPEExact,
		},
		{
			name: "negative contradicting vendor struts-utils does not match apache:struts",
			dep: correlation.PackageManifestDependency{
				RepositoryID:    "repo-other",
				PackageManager:  "maven",
				DependencyName:  "com.other:struts-utils",
				ObservedVersion: "2.3.30",
			},
			product: supplychainmodel.AffectedProduct{
				FactID:     "prod-struts",
				CVEID:      "CVE-2017-5638",
				Criteria:   "cpe:2.3:a:apache:struts:2.3.30:*:*:*:*:*:*:*",
				Vulnerable: true,
			},
			wantMatch: false,
		},
		{
			name: "negative generic artifact name com.example:core never matches",
			dep: correlation.PackageManifestDependency{
				RepositoryID:    "repo-other",
				PackageManager:  "maven",
				DependencyName:  "com.example:core",
				ObservedVersion: "2.3.30",
			},
			product: supplychainmodel.AffectedProduct{
				FactID:     "prod-generic",
				CVEID:      "CVE-2025-9999",
				Criteria:   "cpe:2.3:a:example:core:2.3.30:*:*:*:*:*:*:*",
				Vulnerable: true,
			},
			wantMatch: false,
		},
		{
			name: "negative wrong target_sw npm rejected for maven dependency",
			dep: correlation.PackageManifestDependency{
				RepositoryID:    "repo-legacy",
				PackageManager:  "maven",
				DependencyName:  "org.apache.struts:struts2-core",
				ObservedVersion: "2.3.30",
			},
			product: supplychainmodel.AffectedProduct{
				FactID:     "prod-npm",
				CVEID:      "CVE-2025-1111",
				Criteria:   "cpe:2.3:a:apache:struts:2.3.30:*:*:*:*:node.js:*:*",
				Vulnerable: true,
			},
			wantMatch: false,
		},
		{
			name: "ambiguous missing groupId rejected",
			dep: correlation.PackageManifestDependency{
				RepositoryID:    "repo-legacy",
				PackageManager:  "maven",
				DependencyName:  "struts2-core",
				ObservedVersion: "2.3.30",
			},
			product: supplychainmodel.AffectedProduct{
				FactID:     "prod-struts",
				CVEID:      "CVE-2017-5638",
				Criteria:   "cpe:2.3:a:apache:struts:2.3.30:*:*:*:*:*:*:*",
				Vulnerable: true,
			},
			wantMatch: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := MatchMavenDependency(tc.dep, tc.product)
			if ok != tc.wantMatch {
				t.Fatalf("MatchMavenDependency ok = %v, want %v (got=%+v)", ok, tc.wantMatch, got)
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
			if tc.wantReason != "" && got.MatchReason != tc.wantReason {
				t.Errorf("MatchReason = %q, want %q", got.MatchReason, tc.wantReason)
			}
		})
	}
}

func TestCandidateMavenCoordinatesAndHostNames(t *testing.T) {
	t.Parallel()
	products := []supplychainmodel.AffectedProduct{
		{Criteria: "cpe:2.3:a:apache:struts:*:*:*:*:*:*:*:*", Vulnerable: true},
		{Criteria: "cpe:2.3:a:apache:tomcat:8.5.50:*:*:*:*:*:*:*", Vulnerable: true},
		{Criteria: "cpe:2.3:a:redhat:jboss_seam:2.3.1:*:*:*:*:*:*:*", Vulnerable: true},
	}
	coords := CandidateMavenCoordinates(products)
	wantCoords := map[string]bool{
		"org.apache.struts:struts2-core":    false,
		"org.apache.tomcat:tomcat-catalina": false,
		"org.jboss.seam:jboss-seam":         false,
	}
	for _, c := range coords {
		if _, ok := wantCoords[c]; ok {
			wantCoords[c] = true
		}
	}
	for coord, seen := range wantCoords {
		if !seen {
			t.Errorf("CandidateMavenCoordinates missing %q in %v", coord, coords)
		}
	}

	hostNames := CandidateHostApplicationNames(products)
	wantHost := false
	for _, name := range hostNames {
		if name == "apache-tomcat" {
			wantHost = true
		}
	}
	if !wantHost {
		t.Errorf("CandidateHostApplicationNames missing apache-tomcat in %v", hostNames)
	}
}

func TestCPEComparatorAndVendorTighteningRegressions(t *testing.T) {
	t.Parallel()

	t.Run("com.apache spoofed vendor rejected against org.apache CPE", func(t *testing.T) {
		t.Parallel()
		dep := correlation.PackageManifestDependency{
			RepositoryID:    "repo-spoof",
			PackageManager:  "maven",
			DependencyName:  "com.apache:kafka-clients",
			ObservedVersion: "3.5.0",
		}
		prod := supplychainmodel.AffectedProduct{
			FactID:              "prod-kafka",
			CVEID:               "CVE-2024-9999",
			Criteria:            "cpe:2.3:a:apache:kafka-clients:*:*:*:*:*:*:*:*",
			VersionEndExcluding: "3.6.0",
			Vulnerable:          true,
		}
		if got, ok := MatchMavenDependency(dep, prod); ok {
			t.Fatalf("com.apache matched org.apache CPE unexpectedly: %+v", got)
		}
		spoofStruts := correlation.PackageManifestDependency{
			RepositoryID:    "repo-spoof",
			PackageManager:  "maven",
			DependencyName:  "com.apache:struts",
			ObservedVersion: "2.3.30",
		}
		strutsProd := supplychainmodel.AffectedProduct{
			FactID:              "prod-struts",
			CVEID:               "CVE-2017-5638",
			Criteria:            "cpe:2.3:a:apache:struts:*:*:*:*:*:*:*:*",
			VersionEndExcluding: "2.3.32",
			Vulnerable:          true,
		}
		if got, ok := MatchMavenDependency(spoofStruts, strutsProd); ok {
			t.Fatalf("com.apache:struts matched org.apache CPE unexpectedly: %+v", got)
		}
	})

	t.Run("13-segment wildcard probes and single-segment groupId", func(t *testing.T) {
		t.Parallel()
		curated := WildcardProbesForMavenDependency(correlation.PackageManifestDependency{
			PackageManager: "maven",
			DependencyName: "org.apache.struts:struts2-core",
		})
		wantCurated := "cpe:2.3:a:apache:struts:*:*:*:*:*:*:*:*"
		if len(curated) == 0 || curated[0] != wantCurated {
			t.Fatalf("WildcardProbesForMavenDependency(struts2-core) = %v, want [%s]", curated, wantCurated)
		}
		singleSeg := WildcardProbesForMavenDependency(correlation.PackageManifestDependency{
			PackageManager: "maven",
			DependencyName: "tomcat:tomcat-catalina",
		})
		if len(singleSeg) == 0 {
			t.Fatalf("WildcardProbesForMavenDependency(tomcat:tomcat-catalina) = nil, want 13-segment probes")
		}
		for _, probe := range singleSeg {
			if _, ok := ParseCPE23(probe); !ok {
				t.Fatalf("probe %q failed ParseCPE23", probe)
			}
			if gotSegs := len(splitUnescapedColons(probe)); gotSegs != 13 {
				t.Fatalf("probe %q has %d segments, want 13", probe, gotSegs)
			}
		}

		shindigProbes := WildcardProbesForMavenDependency(correlation.PackageManifestDependency{
			PackageManager:  "maven",
			DependencyName:  "org.apache.shindig:shindig-server",
			ObservedVersion: "2.5.2",
		})
		if !containsString(shindigProbes, "cpe:2.3:a:apache:shindig:*:*:*:*:*:*:*:*") ||
			!containsString(shindigProbes, "cpe:2.3:a:apache:shindig:2.5.2:*:*:*:*:*:*:*") {
			t.Fatalf("WildcardProbesForMavenDependency(shindig@2.5.2) = %v, want both wildcard and exact-version 13-segment probes", shindigProbes)
		}
	})

	t.Run("prerelease rc/rev vs release r1, .SP1 < .SP2, +build metadata, and 8u382", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name     string
			obs      string
			prod     supplychainmodel.AffectedProduct
			wantStat string
		}{
			{
				name: "rc1 is pre-release less than 2.0.0",
				obs:  "2.0.0-rc1",
				prod: supplychainmodel.AffectedProduct{
					Criteria:            "cpe:2.3:a:fasterxml:jackson-databind:*:*:*:*:*:*:*:*",
					VersionEndExcluding: "2.0.0",
					Vulnerable:          true,
				},
				wantStat: "affected_exact",
			},
			{
				name: "rev is pre-release less than 2.0.0",
				obs:  "2.0.0-rev",
				prod: supplychainmodel.AffectedProduct{
					Criteria:            "cpe:2.3:a:fasterxml:jackson-databind:*:*:*:*:*:*:*:*",
					VersionEndExcluding: "2.0.0",
					Vulnerable:          true,
				},
				wantStat: "affected_exact",
			},
			{
				name: "r1 numeric release qualifier is equal to 2.0.0",
				obs:  "2.0.0-r1",
				prod: supplychainmodel.AffectedProduct{
					Criteria:            "cpe:2.3:a:fasterxml:jackson-databind:*:*:*:*:*:*:*:*",
					VersionEndExcluding: "2.0.0",
					Vulnerable:          true,
				},
				wantStat: "not_affected_known_fixed",
			},
			{
				name: "SP1 < SP2 affected under end excluding SP2",
				obs:  "1.0.0.SP1",
				prod: supplychainmodel.AffectedProduct{
					Criteria:            "cpe:2.3:a:fasterxml:jackson-databind:*:*:*:*:*:*:*:*",
					VersionEndExcluding: "1.0.0.SP2",
					Vulnerable:          true,
				},
				wantStat: "affected_exact",
			},
			{
				name: "SP2 >= SP2 fixed under end excluding SP2",
				obs:  "1.0.0.SP2",
				prod: supplychainmodel.AffectedProduct{
					Criteria:            "cpe:2.3:a:fasterxml:jackson-databind:*:*:*:*:*:*:*:*",
					VersionEndExcluding: "1.0.0.SP2",
					Vulnerable:          true,
				},
				wantStat: "not_affected_known_fixed",
			},
			{
				name: "build metadata +7 stripped equals 17.0.8 exact match",
				obs:  "17.0.8+7",
				prod: supplychainmodel.AffectedProduct{
					Criteria:   "cpe:2.3:a:fasterxml:jackson-databind:17.0.8:*:*:*:*:*:*:*",
					Vulnerable: true,
				},
				wantStat: "affected_exact",
			},
			{
				name: "build metadata +7 stripped fixed at end excluding 17.0.8",
				obs:  "17.0.8+7",
				prod: supplychainmodel.AffectedProduct{
					Criteria:            "cpe:2.3:a:fasterxml:jackson-databind:*:*:*:*:*:*:*:*",
					VersionEndExcluding: "17.0.8",
					Vulnerable:          true,
				},
				wantStat: "not_affected_known_fixed",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				dep := correlation.PackageManifestDependency{
					RepositoryID:    "repo-app",
					PackageManager:  "maven",
					DependencyName:  "com.fasterxml.jackson.core:jackson-databind",
					ObservedVersion: tc.obs,
				}
				got, ok := MatchMavenDependency(dep, tc.prod)
				if !ok || got.Status != tc.wantStat {
					t.Fatalf("MatchMavenDependency(%q) = (%+v, %v), want status %q", tc.obs, got, ok, tc.wantStat)
				}
			})
		}

		if cmp, ok := compareVersions("8u382", "1.8.0_382"); !ok || cmp != 0 {
			t.Fatalf("compareVersions(8u382, 1.8.0_382) = (%d, %v), want (0, true)", cmp, ok)
		}
		if cmp, ok := compareVersions("8u382", "1.8.0_391"); !ok || cmp >= 0 {
			t.Fatalf("compareVersions(8u382, 1.8.0_391) = (%d, %v), want (-1, true)", cmp, ok)
		}
		if cmp, ok := compareVersions("8u382-1.amzn2", "1.8.0_382"); !ok || cmp != 0 {
			t.Fatalf("compareVersions(8u382-1.amzn2, 1.8.0_382) = (%d, %v), want (0, true)", cmp, ok)
		}
		for _, qual := range []string{"8u382-1.amzn2023", "8u382-2.el9", "8u382-1.el8"} {
			if cmp, ok := compareVersions(qual, "1.8.0_382"); !ok || cmp != 0 {
				t.Fatalf("compareVersions(%q, 1.8.0_382) = (%d, %v), want (0, true)", qual, cmp, ok)
			}
		}
		for _, pair := range [][2]string{
			{"2.0.0-rc2", "2.0.0-rc10"},
			{"2.0.0-alpha2", "2.0.0-alpha10"},
			{"2.0.0-beta2", "2.0.0-beta10"},
			{"2.0.0-m2", "2.0.0-m10"},
			{"2.0.0-sp2", "2.0.0-sp10"},
		} {
			if cmp, ok := compareVersions(pair[0], pair[1]); !ok || cmp >= 0 {
				t.Fatalf("compareVersions(%q, %q) = (%d, %v), want (-1, true)", pair[0], pair[1], cmp, ok)
			}
			if cmp, ok := compareVersions(pair[1], pair[0]); !ok || cmp <= 0 {
				t.Fatalf("compareVersions(%q, %q) = (%d, %v), want (1, true)", pair[1], pair[0], cmp, ok)
			}
		}
	})
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}
